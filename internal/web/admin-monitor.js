/* SEAN 管理台 · 运行监控页布局改版（设计稿 2026-12-31）
 *
 * 契约：
 *   window.SeanMonitorUI.render(root, m, opts)
 *   - root = #monitor-root；m = GET /api/admin/monitor 的 JSON；
 *   - opts.systemStatus / opts.monitorError / opts.reloadMonitor / opts.api / opts.toast。
 *
 * 约定：
 *   - 所有服务端文本一律经 textContent / DOM 文本节点写入，不拼接 innerHTML；
 *   - 不使用内联 style 属性（CSP style-src 'self'），动态宽度与 tooltip 定位走 CSSOM；
 *   - 自动刷新重绘时保留滚动位置、<details> 展开状态、当前 tooltip 焦点与人工复核表单草稿；
 *   - 本文件只负责运行监控页，不触碰其他管理页面。
 */
(function () {
  'use strict';

  var MB = 1024 * 1024;
  var GB = 1024 * MB;
  var SVG_NS = 'http://www.w3.org/2000/svg';
  var XLINK_NS = 'http://www.w3.org/1999/xlink';

  // 生命周期状态 → 页面头 pill / 状态条文案与色调。
  var STATE_META = {
    READY: { label: '服务正常', tone: 'ok', desc: '就绪' },
    DEGRADED: { label: '服务降级', tone: 'warn', desc: '降级运行' },
    FAILED: { label: '服务故障', tone: 'danger', desc: '故障' },
    DRAINING: { label: '服务排空中', tone: 'warn', desc: '排空中' },
    STOPPING: { label: '服务停止中', tone: 'warn', desc: '停止中' },
    STOPPED: { label: '服务已停止', tone: 'neutral', desc: '已停止' },
    BOOTING: { label: '服务启动中', tone: 'info', desc: '启动中' },
    VALIDATING: { label: '服务校验中', tone: 'info', desc: '校验中' },
    INITIALIZING: { label: '服务初始化中', tone: 'info', desc: '初始化中' }
  };

  // Embedding 索引状态（与 admin.js 的 EMBEDDING_STATUS_META 保持一致）。
  var EMBED_META = {
    ok: { label: '正常', tone: 'ok', ringTone: 'emerald' },
    rebuild_required: { label: '待重建', tone: 'warn', ringTone: 'amber' },
    rebuilding: { label: '重建中', tone: 'info', ringTone: 'blue' },
    failed: { label: '重建失败', tone: 'danger', ringTone: 'rose' }
  };
  var EMBED_UNKNOWN = { label: '未知', tone: 'neutral', ringTone: 'slate' };
  var PHASE_LABEL = { db: '重算 DB 向量', baseline: '重建基线索引', baseline_pending: '等待启动后基线' };

  // 状态 / 结果中文标签与色调（覆盖监控里可能出现的状态值）。
  var STATUS_LABEL = {
    queued: '排队中', parsing: '解析中', chunking: '分块中', indexing: '索引中', ready: '就绪', failed: '失败',
    active: '有效', disabled: '已停用', deleted: '已删除', revoked: '已吊销', expired: '已过期',
    draft: '草稿', proposed: '候选', provisional: '暂定', published: '已发布', approved: '已通过', rejected: '已拒绝',
    deprecated: '已废弃', superseded: '已被取代', pending: '等待中', open: '待处理', observed: '观察中',
    running: '运行中', done: '已完成', scheduled: '已调度', cancelled: '已取消', skipped: '已跳过',
    success: '成功', partial: '部分完成', unknown: '未知'
  };
  var STATUS_TONE = {
    queued: 'warn', parsing: 'info', chunking: 'info', indexing: 'info', ready: 'ok', failed: 'danger',
    active: 'ok', disabled: 'neutral', deleted: 'danger', revoked: 'danger', expired: 'warn',
    draft: 'neutral', proposed: 'info', provisional: 'info', published: 'ok', approved: 'ok', rejected: 'danger',
    deprecated: 'warn', superseded: 'neutral', pending: 'warn', open: 'info', observed: 'info',
    running: 'info', done: 'ok', scheduled: 'info', cancelled: 'neutral', skipped: 'neutral',
    success: 'ok', partial: 'warn', unknown: 'neutral'
  };

  var TONE_RANK = { ok: 0, neutral: 1, info: 1, warn: 2, danger: 3 };
  var STATUS_PALETTE = ['emerald', 'rose', 'amber', 'violet', 'blue', 'teal', 'indigo', 'slate'];
  var DOMAIN_PALETTE = ['blue', 'indigo', 'teal', 'amber', 'violet', 'slate', 'emerald', 'rose'];
  var PROJECT_PALETTE = ['indigo', 'teal', 'amber', 'rose', 'blue', 'violet', 'emerald', 'slate'];
  var JOB_ORDER = ['queued', 'parsing', 'chunking', 'indexing', 'ready', 'failed'];

  // 模块级状态。
  var TIP_REGISTRY = {};
  var tooltipEl = null;
  var tooltipBound = false;
  var submitting = false;
  var tooltipShowTimer = null;
  var suppressScrollUntil = 0;
  var resetDialog = null;
  var resetDialogKeyHandler = null;
  var resetDialogState = { open: false, busy: false, trigger: null };

  // ===========================================================================
  // 基础工具（与 admin.js 的约定一致：动态文本只走 DOM 文本节点）
  // ===========================================================================
  function isObj(v) { return v !== null && typeof v === 'object' && !Array.isArray(v); }
  function hasOwn(obj, key) { return Object.prototype.hasOwnProperty.call(obj, key); }

  function pick(obj) {
    if (!isObj(obj)) return undefined;
    for (var i = 1; i < arguments.length; i++) {
      var v = obj[arguments[i]];
      if (v !== undefined && v !== null && v !== '') return v;
    }
    return undefined;
  }

  function str(v) {
    if (v === undefined || v === null) return '';
    if (typeof v === 'string') return v;
    if (typeof v === 'number' || typeof v === 'boolean') return String(v);
    try { return JSON.stringify(v); } catch (e) { return String(v); }
  }

  function append(node, child) {
    if (child === undefined || child === null || child === false || child === '') return;
    if (Array.isArray(child)) {
      child.forEach(function (c) { append(node, c); });
      return;
    }
    if (child instanceof Node) node.appendChild(child);
    else node.appendChild(document.createTextNode(String(child)));
  }

  // el('tag', attrs, child...) —— 属性经 setAttribute 设置；不接受 innerHTML / style / href / src。
  function el(tag, attrs) {
    var node = document.createElement(tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (key) {
        var value = attrs[key];
        if (value === undefined || value === null || value === false) return;
        if (key === 'class') { node.className = String(value); return; }
        if (key === 'text') { node.textContent = String(value); return; }
        if (key === 'dataset') {
          Object.keys(value).forEach(function (k) { node.dataset[k] = String(value[k]); });
          return;
        }
        if (key === 'style' || key === 'href' || key === 'src' || key === 'innerHTML') return;
        node.setAttribute(key, value === true ? '' : String(value));
      });
    }
    for (var i = 2; i < arguments.length; i++) append(node, arguments[i]);
    return node;
  }

  function icon(name, cls) {
    var svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('class', 'ico' + (cls ? ' ' + cls : ''));
    svg.setAttribute('aria-hidden', 'true');
    svg.setAttribute('focusable', 'false');
    var use = document.createElementNS(SVG_NS, 'use');
    var ref = '#i-' + name;
    use.setAttribute('href', ref);
    use.setAttributeNS(XLINK_NS, 'xlink:href', ref);
    svg.appendChild(use);
    return svg;
  }

  function badge(text, tone, title) {
    var b = el('span', { class: 'badge badge-' + (tone || 'neutral') }, text);
    if (title) b.setAttribute('title', title);
    return b;
  }

  function statusLabel(key) {
    var k = str(key);
    if (!k) return '（未设置）';
    return STATUS_LABEL[k.toLowerCase()] || k;
  }

  function statusTone(key) {
    return STATUS_TONE[str(key).toLowerCase()] || 'neutral';
  }

  function statusBadge(raw) {
    var text = str(raw).trim();
    if (!text) return el('span', { class: 'muted' }, '—');
    return badge(statusLabel(text), statusTone(text), text);
  }

  function fmtTime(value) {
    if (value === undefined || value === null || value === '') return '—';
    var date;
    if (typeof value === 'number') date = new Date(value < 100000000000 ? value * 1000 : value);
    else date = new Date(String(value));
    if (isNaN(date.getTime())) return str(value);
    try {
      return date.toLocaleString('zh-CN', {
        year: 'numeric', month: '2-digit', day: '2-digit',
        hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false
      });
    } catch (e) { return date.toISOString(); }
  }

  function fmtInt(v) {
    if (v === undefined || v === null || v === '') return '—';
    var n = Number(v);
    if (!isFinite(n)) return str(v);
    try { return Math.trunc(n).toLocaleString('en-US'); } catch (e) { return String(Math.trunc(n)); }
  }

  function countOrNull(v) {
    if (v === undefined || v === null || v === '') return null;
    var n = Number(v);
    if (!isFinite(n)) return null;
    return Math.max(0, Math.trunc(n));
  }

  function countOr(v, fallback) {
    var n = countOrNull(v);
    return n === null ? fallback : n;
  }

  function numOrNull(v) {
    if (v === undefined || v === null || v === '') return null;
    var n = Number(v);
    return isFinite(n) ? n : null;
  }

  function sumMap(map) {
    if (!isObj(map)) return null;
    var total = 0;
    Object.keys(map).forEach(function (k) { total += countOr(map[k], 0); });
    return total;
  }

  function mapEntries(map) {
    var list = [];
    if (isObj(map)) {
      Object.keys(map).forEach(function (k) {
        var c = countOr(map[k], 0);
        if (c > 0) list.push({ key: k, count: c });
      });
    }
    list.sort(function (a, b) { return b.count - a.count || String(a.key).localeCompare(String(b.key)); });
    return list;
  }

  function fmtBytes(v) {
    var n = numOrNull(v);
    if (n === null || n < 0) return '—';
    if (n < 1024) return Math.round(n) + ' B';
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB';
    if (n < 1024 * 1024 * 1024) return (n / (1024 * 1024)).toFixed(1) + ' MB';
    return (n / (1024 * 1024 * 1024)).toFixed(2) + ' GB';
  }

  function fmtRate(rate) {
    var n = numOrNull(rate);
    if (n === null) return '—';
    return (Math.round(n * 1000) / 10).toFixed(1) + '%';
  }

  function fmtPercentOf(part, total) {
    var p = numOrNull(part);
    var t = numOrNull(total);
    if (p === null || t === null || t <= 0) return '—';
    return fmtRate(p / t);
  }

  function fmtRate2(rate) {
    var n = numOrNull(rate);
    if (n === null) return '—';
    return (Math.round(n * 10000) / 100).toFixed(2) + '%';
  }

  function fmtPercentOf2(part, total) {
    var p = numOrNull(part);
    var t = numOrNull(total);
    if (p === null || t === null || t <= 0) return '—';
    return fmtRate2(p / t);
  }

  function statusSummaryText(map, preferred) {
    if (!isObj(map)) return '';
    var keys = Object.keys(map).filter(function (k) { return countOr(map[k], 0) > 0; });
    var ordered = [];
    (preferred || []).forEach(function (k) { if (keys.indexOf(k) !== -1) ordered.push(k); });
    keys.forEach(function (k) { if (ordered.indexOf(k) === -1) ordered.push(k); });
    return ordered.map(function (k) { return statusLabel(k) + ' ' + fmtInt(map[k]); }).join(' · ');
  }

  function prettyVersion(v) {
    var t = str(v).trim();
    if (!t) return '—';
    return /^\d/.test(t) ? 'v' + t : t;
  }

  function prettyBackend(v) {
    var t = str(v).trim();
    if (!t) return '—';
    var k = t.toLowerCase();
    if (k === 'sqlite') return 'SQLite';
    if (k === 'postgres' || k === 'postgresql') return 'PostgreSQL';
    if (k === 'lancedb') return 'LanceDB';
    if (k === 'embedded') return 'embedded';
    return t;
  }

  function fmtDecimal(v, digits) {
    var n = numOrNull(v);
    if (n === null) return '—';
    var d = digits === undefined ? 2 : digits;
    var f = Math.pow(10, d);
    return String(Math.round(n * f) / f);
  }

  function fmtCompact(v) {
    var n = numOrNull(v);
    if (n === null) return '—';
    var abs = Math.abs(n);
    if (abs >= 1000000) return (n / 1000000).toFixed(1).replace(/\.0$/, '') + 'M';
    if (abs >= 1000) return (n / 1000).toFixed(abs >= 10000 ? 0 : 1).replace(/\.0$/, '') + 'k';
    return String(Math.round(n));
  }

  function fmtMs(v) {
    var n = numOrNull(v);
    if (n === null) return '—';
    if (n >= 1000) return (n / 1000).toFixed(2) + ' s';
    return Math.round(n) + ' ms';
  }

  function fmtDuration(seconds) {
    var n = numOrNull(seconds);
    if (n === null || n < 0) return '—';
    n = Math.floor(n);
    var d = Math.floor(n / 86400);
    var h = Math.floor((n % 86400) / 3600);
    var m = Math.floor((n % 3600) / 60);
    var sec = n % 60;
    if (d > 0) return d + ' 天 ' + h + ' 小时';
    if (h > 0) return h + ' 小时 ' + m + ' 分';
    if (m > 0) return m + ' 分 ' + sec + ' 秒';
    return sec + ' 秒';
  }

  function formatConfidence(v) {
    var n = numOrNull(v);
    if (n === null) return '—';
    var pct = n <= 1 ? n * 100 : n;
    return (Math.round(pct * 10) / 10).toFixed(1) + '%';
  }

  function truncate(text, max) {
    var t = str(text);
    if (t.length <= max) return t;
    return t.slice(0, Math.max(0, max - 1)) + '…';
  }

  function prettyJson(value) {
    if (value === undefined) return '—';
    if (typeof value === 'string') {
      var t = value.trim();
      if (t && (t.charAt(0) === '{' || t.charAt(0) === '[')) {
        try { return JSON.stringify(JSON.parse(t), null, 2); } catch (e) { return value; }
      }
      return value;
    }
    try { return JSON.stringify(value, null, 2); } catch (e) { return String(value); }
  }

  function safeLink(url, label) {
    var raw = str(url).trim();
    if (!raw) return el('span', { class: 'mon-url-text' }, label || '—');
    var parsed = null;
    try { parsed = new URL(raw, window.location.href); } catch (e) { parsed = null; }
    if (!parsed || (parsed.protocol !== 'http:' && parsed.protocol !== 'https:')) {
      return el('span', { class: 'mon-url-text' }, label || raw);
    }
    var a = el('a', { class: 'text-link', target: '_blank', rel: 'noopener noreferrer' }, label || parsed.href);
    a.href = parsed.href;
    return a;
  }

  function worseTone(a, b) {
    var ra = TONE_RANK[a];
    var rb = TONE_RANK[b];
    if (ra === undefined) ra = 1;
    if (rb === undefined) rb = 1;
    return rb > ra ? b : a;
  }

  function emptyState(message, hint) {
    return el('div', { class: 'mon-empty' },
      el('p', { class: 'mon-empty-msg' }, message),
      hint ? el('p', { class: 'mon-empty-hint' }, hint) : null);
  }

  function groupHead(eyebrow, note) {
    return el('div', { class: 'mon-group-head' },
      el('span', { class: 'mon-group-eyebrow' }, eyebrow),
      el('span', { class: 'mon-group-line', 'aria-hidden': 'true' }),
      note ? el('span', { class: 'mon-group-note' }, note) : null);
  }

  // ===========================================================================
  // Tooltip（真实 button + 单一 #mon-tooltip；hover / focus 显示，Esc / 滚动关闭）
  // ===========================================================================
  function tipSpec(title, code, lines, foot) {
    var list = [];
    (lines || []).forEach(function (line) {
      if (line === undefined || line === null || line === '') return;
      list.push(String(line));
    });
    return { title: title || '', code: code || '', lines: list, foot: foot || '' };
  }

  function tipButton(tips, key, spec, label) {
    var btn = el('button', {
      type: 'button',
      class: 'mon-tip',
      'data-tip-key': key,
      'aria-label': (label || spec.title || '指标') + '：查看公式与口径',
      'aria-describedby': 'mon-tooltip'
    }, icon('info'));
    tips[key] = spec;
    return btn;
  }

  function closestTip(target) {
    if (!target || typeof target.closest !== 'function') return null;
    var btn = target.closest('.mon-tip');
    if (!btn) return null;
    if (typeof btn.closest === 'function' && !btn.closest('#panel-monitor')) return null;
    return btn;
  }

  function ensureTooltip() {
    if (!tooltipEl) {
      tooltipEl = document.getElementById('mon-tooltip');
      if (!tooltipEl) {
        tooltipEl = el('div', { id: 'mon-tooltip', class: 'mon-tooltip', role: 'tooltip', hidden: true });
        document.body.appendChild(tooltipEl);
      }
    }
    if (!tooltipBound) {
      bindTooltipEvents();
      tooltipBound = true;
    }
  }

  function bindTooltipEvents() {
    document.addEventListener('mouseover', function (ev) {
      var btn = closestTip(ev.target);
      if (btn) showTip(btn);
    });
    document.addEventListener('mouseout', function (ev) {
      var btn = closestTip(ev.target);
      if (!btn) return;
      var to = ev.relatedTarget;
      if (to && typeof btn.contains === 'function' && btn.contains(to)) return;
      hideTip();
    });
    document.addEventListener('focusin', function (ev) {
      var btn = closestTip(ev.target);
      if (!btn) return;
      // 键盘聚焦 / 移动端点击可能让浏览器滚动到触发器；这次滚动不应把刚打开的 tooltip 关掉。
      suppressScrollUntil = Date.now() + 250;
      showTip(btn);
    });
    document.addEventListener('focusout', function (ev) {
      var btn = closestTip(ev.target);
      if (!btn) return;
      var to = ev.relatedTarget;
      if (to && typeof btn.contains === 'function' && btn.contains(to)) return;
      hideTip();
    });
    document.addEventListener('keydown', function (ev) {
      var key = ev && ev.key;
      if (key === 'Escape' || key === 'Esc') {
        if (tooltipEl && !tooltipEl.hidden) hideTip();
      }
    });
    window.addEventListener('scroll', function () {
      if (Date.now() < suppressScrollUntil) return;
      hideTip();
    }, true);
    window.addEventListener('resize', hideTip);
    document.addEventListener('visibilitychange', function () {
      if (document.hidden) hideTip();
    });
  }

  function positionTooltip(btn) {
    if (!tooltipEl) return;
    var rect = btn.getBoundingClientRect();
    if (!rect || (rect.width === 0 && rect.height === 0)) return;
    var tw = tooltipEl.offsetWidth;
    var th = tooltipEl.offsetHeight;
    var vw = window.innerWidth || document.documentElement.clientWidth || 1024;
    var vh = window.innerHeight || document.documentElement.clientHeight || 768;
    var left = rect.left + rect.width / 2 - tw / 2;
    if (left + tw > vw - 8) left = vw - tw - 8;
    if (left < 8) left = 8;
    var top = rect.top - th - 8;
    if (top < 8) top = rect.bottom + 8;
    if (top + th > vh - 8) top = Math.max(8, vh - th - 8);
    tooltipEl.style.left = Math.round(left) + 'px';
    tooltipEl.style.top = Math.round(top) + 'px';
  }

  function showTip(btn) {
    if (!tooltipEl || !btn) return;
    var key = btn.getAttribute('data-tip-key') || '';
    var spec = TIP_REGISTRY[key];
    if (!spec) return;
    var rect = btn.getBoundingClientRect();
    if (!rect || (rect.width === 0 && rect.height === 0)) return;
    if (tooltipShowTimer) { window.clearTimeout(tooltipShowTimer); tooltipShowTimer = null; }
    tooltipEl.replaceChildren();
    tooltipEl.appendChild(el('strong', { class: 'mon-tip-title' }, spec.title || ''));
    if (spec.code) tooltipEl.appendChild(el('code', { class: 'mon-tip-code' }, spec.code));
    (spec.lines || []).forEach(function (line) {
      tooltipEl.appendChild(el('div', { class: 'mon-tip-line' }, line));
    });
    if (spec.foot) tooltipEl.appendChild(el('div', { class: 'mon-tip-foot' }, spec.foot));
    tooltipEl.hidden = false;
    tooltipEl.classList.remove('is-visible');
    positionTooltip(btn);
    // 等一帧再加 is-visible，让透明度过渡生效（reduced-motion 下 CSS 会关闭过渡）。
    tooltipShowTimer = window.setTimeout(function () {
      tooltipShowTimer = null;
      if (tooltipEl && !tooltipEl.hidden) tooltipEl.classList.add('is-visible');
    }, 0);
    tooltipEl.setAttribute('data-tip-key', key);
  }

  function hideTip() {
    if (tooltipShowTimer) { window.clearTimeout(tooltipShowTimer); tooltipShowTimer = null; }
    if (!tooltipEl) return;
    tooltipEl.classList.remove('is-visible');
    tooltipEl.hidden = true;
    tooltipEl.removeAttribute('data-tip-key');
  }

  // ===========================================================================
  // 数据归一化
  // ===========================================================================
  function hasEmbeddingFields(obj) {
    if (!isObj(obj)) return false;
    return ['embedding_status', 'rebuild_required', 'current_model', 'index_model', 'current_dim', 'index_dim', 'progress'].some(function (k) {
      return hasOwn(obj, k);
    });
  }

  function unwrapEmbedding(value) {
    if (!isObj(value)) return null;
    if (isObj(value.index)) return value.index;
    if (isObj(value.system)) {
      if (isObj(value.system.index)) return value.system.index;
      if (hasEmbeddingFields(value.system)) return value.system;
    }
    if (hasEmbeddingFields(value)) return value;
    return null;
  }

  function normalizeEmbeddingStatus(raw) {
    var k = str(raw).trim().toLowerCase().replace(/-/g, '_');
    if (k === 'ok') return 'ok';
    if (k === 'rebuild_required' || k === 'required') return 'rebuild_required';
    if (k === 'rebuilding') return 'rebuilding';
    if (k === 'failed' || k === 'error') return 'failed';
    return '';
  }

  function embeddingStatusOf(index) {
    if (!isObj(index)) return '';
    var status = normalizeEmbeddingStatus(index.embedding_status !== undefined ? index.embedding_status : index.status);
    if (index.rebuild_required === true && (!status || status === 'ok')) status = 'rebuild_required';
    return status;
  }

  function embeddingProgressInfo(progress) {
    if (!isObj(progress)) return { hasProgress: false, text: '', pct: null, error: '', phase: '' };
    var phaseRaw = str(progress.phase).trim();
    var phase = phaseRaw ? (PHASE_LABEL[phaseRaw.toLowerCase()] || phaseRaw) : '';
    var done = numOrNull(progress.done);
    var total = numOrNull(progress.total);
    var pct = (done !== null && total !== null && total > 0) ? Math.min(100, Math.max(0, (done / total) * 100)) : null;
    var parts = [];
    if (phase) parts.push('阶段 ' + phase);
    if (done !== null && total !== null) parts.push(fmtInt(done) + ' / ' + fmtInt(total));
    else if (done !== null) parts.push('已完成 ' + fmtInt(done));
    else if (total !== null) parts.push('总计 ' + fmtInt(total));
    if (pct !== null) parts.push((Math.round(pct * 10) / 10).toFixed(1) + '%');
    if (progress.started_at !== undefined && progress.started_at !== null && progress.started_at !== '') {
      parts.push('开始于 ' + fmtTime(progress.started_at));
    }
    return { hasProgress: parts.length > 0, text: parts.join(' · '), pct: pct, error: str(progress.error).trim(), phase: phase };
  }

  function embeddingModelText(model, dim) {
    var m = (model === undefined || model === null || model === '') ? '—' : str(model);
    var d = (dim === undefined || dim === null || dim === '') ? '—' : (fmtInt(dim) + ' 维');
    return m + ' · ' + d;
  }

  function analyzeService(m, embed) {
    var svc = isObj(m.service) ? m.service : null;
    var rawState = svc ? str(svc.state).trim() : '';
    var key = rawState.toUpperCase();
    var meta = STATE_META[key] || (rawState ? { label: rawState, tone: 'neutral', desc: '' } : { label: '服务状态未知', tone: 'neutral', desc: '' });
    var uptimeRaw = svc ? numOrNull(svc.uptime_seconds) : null;
    if (uptimeRaw === null && svc && svc.started_at) {
      var startedMs = new Date(str(svc.started_at)).getTime();
      if (isFinite(startedMs)) uptimeRaw = Math.max(0, (Date.now() - startedMs) / 1000);
    }
    var worker;
    if (svc && svc.worker_ok === true) worker = { text: '正常', tone: 'ok', title: '' };
    else if (svc && svc.worker_ok === false) worker = { text: '异常', tone: 'danger', title: str(svc.worker_error).trim() || 'Worker 健康检查失败' };
    else worker = { text: '未上报', tone: 'neutral', title: '服务端未返回 worker_ok（可能未启用独立 Worker）' };
    var schema = svc && svc.schema_version !== undefined && svc.schema_version !== null && svc.schema_version !== ''
      ? 'v' + str(svc.schema_version) : '—';
    var embedMeta = embed ? (EMBED_META[embeddingStatusOf(embed)] || EMBED_UNKNOWN) : null;
    return {
      present: !!svc,
      rawState: rawState,
      meta: meta,
      title: rawState ? ('生命周期状态：' + rawState + (meta.desc ? ' · ' + meta.desc : '')) : '服务端未返回生命周期状态',
      dbBackend: svc ? prettyBackend(svc.db_backend) : '—',
      searchBackend: svc ? prettyBackend(svc.search_backend) : '—',
      version: svc ? prettyVersion(svc.version) : '—',
      schema: schema,
      uptime: fmtDuration(uptimeRaw),
      uptimeTitle: svc && svc.started_at ? '启动于 ' + fmtTime(svc.started_at) : '',
      worker: worker,
      reason: svc ? str(svc.reason).trim() : '',
      workerError: svc ? str(svc.worker_error).trim() : '',
      embedBadgeText: embed ? ('Embedding ' + embedMeta.label) : 'Embedding 未上报',
      embedTone: embed ? embedMeta.tone : 'neutral',
      embedModel: embed ? embeddingModelText(embed.current_model, embed.current_dim) : '—'
    };
  }

  function analyzeStorage(m) {
    var storage = isObj(m.storage) ? m.storage : null;
    var topScheduler = isObj(m.scheduler) ? m.scheduler : null;
    var schedBlock = storage && isObj(storage.scheduler) ? storage.scheduler : null;
    var db = storage && isObj(storage.db) ? storage.db : {};
    var backups = storage && isObj(storage.backups) ? storage.backups : {};
    var index = storage && isObj(storage.index) ? storage.index : {};
    var lancedb = storage && isObj(storage.lancedb) ? storage.lancedb : {};
    var jobsByStatus = topScheduler && isObj(topScheduler.jobs_by_status) ? topScheduler.jobs_by_status
      : (schedBlock && isObj(schedBlock.jobs_by_status) ? schedBlock.jobs_by_status : null);

    var pendingChains = null;
    if (schedBlock && hasOwn(schedBlock, 'pending_chains') && schedBlock.pending_chains !== undefined && schedBlock.pending_chains !== null) {
      pendingChains = schedBlock.pending_chains;
    } else if (topScheduler && hasOwn(topScheduler, 'pending_chains')) {
      pendingChains = topScheduler.pending_chains;
    }
    if (!isObj(pendingChains) && !Array.isArray(pendingChains)) pendingChains = {};
    var chainEntries = [];
    if (isObj(pendingChains)) {
      Object.keys(pendingChains).forEach(function (k) {
        chainEntries.push({ key: k, count: countOr(pendingChains[k], 0) });
      });
    } else if (Array.isArray(pendingChains)) {
      pendingChains.forEach(function (item, i) {
        if (isObj(item)) {
          chainEntries.push({
            key: str(pick(item, 'job_type', 'type', 'kind')) || ('#' + (i + 1)),
            count: countOr(pick(item, 'count', 'value', 'pending'), 0)
          });
        } else {
          chainEntries.push({ key: '#' + (i + 1), count: countOr(item, 0) });
        }
      });
    }
    chainEntries.sort(function (a, b) { return b.count - a.count || String(a.key).localeCompare(String(b.key)); });
    var hasChains = chainEntries.length > 0;
    var dup = chainEntries.some(function (e) { return e.count > 1; });

    var terminalRows = pick(schedBlock, 'terminal_rows');
    if (terminalRows === undefined) terminalRows = pick(topScheduler, 'terminal_rows');
    terminalRows = countOrNull(terminalRows);

    var recentRuns = [];
    if (schedBlock && Array.isArray(schedBlock.recent_runs)) recentRuns = schedBlock.recent_runs;
    else if (storage && Array.isArray(storage.recent_runs)) recentRuns = storage.recent_runs;
    else if (topScheduler && Array.isArray(topScheduler.recent_runs)) recentRuns = topScheduler.recent_runs;

    var schedulerAvailable = null;
    if (topScheduler && topScheduler.available === false) schedulerAvailable = false;
    else if (topScheduler && topScheduler.available === true) schedulerAvailable = true;
    else if (schedBlock || topScheduler) schedulerAvailable = true;

    var pendingFromJobs = jobsByStatus && hasOwn(jobsByStatus, 'pending') ? countOrNull(jobsByStatus.pending) : null;
    var pendingFromChains = hasChains ? chainEntries.reduce(function (s, e) { return s + e.count; }, 0) : null;
    var pending = pendingFromJobs !== null ? pendingFromJobs : pendingFromChains;
    var running = null;
    if (jobsByStatus) running = hasOwn(jobsByStatus, 'running') ? countOr(jobsByStatus.running, 0) : 0;

    var dbSize = countOrNull(db.size_bytes);
    var dbWal = countOrNull(db.wal_bytes);
    var dbShm = countOrNull(db.shm_bytes);
    var dbFree = countOrNull(db.freelist_bytes);
    var backupCount = countOrNull(backups.count);
    var backupTotal = countOrNull(backups.total_bytes);
    var backupKeep = countOrNull(backups.keep);
    var backupMaxMb = numOrNull(backups.max_total_mb);
    var ldbVersion = countOrNull(lancedb.version);
    var ldbRows = countOrNull(lancedb.rows);
    var ldbDeleted = countOrNull(lancedb.deleted_rows);
    var ldbFragments = countOrNull(lancedb.fragments);
    var ldbSmall = countOrNull(lancedb.small_fragments);
    var ldbTotal = countOrNull(lancedb.total_bytes);
    var dirty = countOrNull(index.dirty);
    var stale = countOrNull(index.stale);
    var indexIssues = (dirty !== null || stale !== null) ? ((dirty || 0) + (stale || 0)) : null;

    var warnings = [];
    var areas = { db: '', backups: '', lancedb: '', scheduler: '' };
    function warn(key, text, tone, area) {
      warnings.push({ key: key, text: text, tone: tone, area: area });
      if (areas[area] === undefined) areas[area] = tone;
      else areas[area] = worseTone(areas[area] || 'ok', tone) === tone ? tone : areas[area];
    }

    if (dbSize !== null) {
      if (dbSize > 512 * MB) warn('db-size', 'SQLite 偏大', 'danger', 'db');
      else if (dbSize > 100 * MB) warn('db-size', 'SQLite 偏大', 'warn', 'db');
    }
    if (backupCount !== null && backupKeep !== null && backupKeep > 0 && backupCount > backupKeep) {
      warn('backup-count', '备份份数超限', 'danger', 'backups');
    }
    if (backupMaxMb !== null && backupMaxMb > 0 && backupTotal !== null && backupTotal > backupMaxMb * MB) {
      warn('backup-cap', '备份总量超限', 'danger', 'backups');
    } else if (backupTotal !== null && backupTotal > 1.5 * GB) {
      warn('backup-total', '备份总量偏高', 'warn', 'backups');
    }
    if (ldbTotal !== null) {
      if (ldbTotal > 1 * GB) warn('ldb-total', 'LanceDB 偏大', 'danger', 'lancedb');
      else if (ldbTotal > 200 * MB) warn('ldb-total', 'LanceDB 偏大', 'warn', 'lancedb');
    }
    if (ldbVersion !== null) {
      if (ldbVersion > 1000) warn('ldb-version', 'LanceDB 版本偏高', 'danger', 'lancedb');
      else if (ldbVersion > 200) warn('ldb-version', 'LanceDB 版本偏高', 'warn', 'lancedb');
    }
    if (ldbDeleted !== null) {
      if (ldbDeleted > 1000) warn('ldb-deleted', 'LanceDB 删除行偏多', 'danger', 'lancedb');
      else if (ldbDeleted > 100) warn('ldb-deleted', 'LanceDB 删除行偏多', 'warn', 'lancedb');
    }
    if (dup) warn('sched-dup', '调度链重复', 'danger', 'scheduler');
    else if (pending !== null && pending > 50) warn('sched-pending', '调度链偏多', 'warn', 'scheduler');
    if (terminalRows !== null && terminalRows > 50000) warn('sched-terminal', '调度终态行偏多', 'warn', 'scheduler');

    return {
      present: !!storage,
      db: db,
      backups: backups,
      index: index,
      lancedb: lancedb,
      dbSize: dbSize,
      dbWal: dbWal,
      dbShm: dbShm,
      dbFree: dbFree,
      backupCount: backupCount,
      backupTotal: backupTotal,
      backupKeep: backupKeep,
      backupMaxMb: backupMaxMb,
      ldbVersion: ldbVersion,
      ldbRows: ldbRows,
      ldbDeleted: ldbDeleted,
      ldbFragments: ldbFragments,
      ldbSmall: ldbSmall,
      ldbTotal: ldbTotal,
      dirty: dirty,
      stale: stale,
      indexIssues: indexIssues,
      pendingChains: pendingChains,
      chainEntries: chainEntries,
      hasChains: hasChains,
      dup: dup,
      pending: pending,
      running: running,
      terminalRows: terminalRows,
      jobsByStatus: jobsByStatus,
      schedulerAvailable: schedulerAvailable,
      recentRuns: recentRuns,
      warnings: warnings,
      areas: areas
    };
  }

  function buildContext(root, m, opts, tips) {
    var embed = unwrapEmbedding(opts.systemStatus) || unwrapEmbedding(m.system && m.system.index) ||
      unwrapEmbedding(m.system) || unwrapEmbedding(m.index) || null;
    var embedStatus = embeddingStatusOf(embed);
    var embedAbnormal = embedStatus === 'rebuild_required' || embedStatus === 'rebuilding' || embedStatus === 'failed';
    var banner = document.getElementById('system-status-banner');
    var bannerVisible = !!(banner && !banner.hidden && banner.getAttribute('aria-hidden') !== 'true');
    var storageInfo = analyzeStorage(m);
    var svc = analyzeService(m, embed);
    return {
      root: root,
      m: m,
      opts: opts,
      tips: tips,
      metrics: isObj(m.metrics) ? m.metrics : null,
      knowledge: isObj(m.knowledge) ? m.knowledge : null,
      review: isObj(m.review) ? m.review : null,
      observation: isObj(m.observation) ? m.observation : null,
      sources: isObj(m.sources) ? m.sources : null,
      scheduler: isObj(m.scheduler) ? m.scheduler : null,
      apiKeys: isObj(m.api_keys) ? m.api_keys : null,
      wiki: isObj(m.wiki) ? m.wiki : null,
      feedback: isObj(m.feedback) ? m.feedback : null,
      usage: isObj(m.usage) ? m.usage : null,
      activation: isObj(m.activation) ? m.activation : null,
      gate: isObj(m.gate) ? m.gate : null,
      breaker: isObj(m.auto_publish_breaker) ? m.auto_publish_breaker : null,
      budget: isObj(m.distill_budget) ? m.distill_budget : (isObj(m.budget) ? m.budget : null),
      storage: storageInfo,
      embed: embed,
      embedStatus: embedStatus,
      embedAbnormal: embedAbnormal,
      bannerVisible: bannerVisible,
      hideStrip: embedAbnormal || bannerVisible,
      svc: svc,
      update: isObj(m.update) ? m.update : null
    };
  }

  // ===========================================================================
  // 页面头 pill 与错误条
  // ===========================================================================
  function updateHeadPill(ctx) {
    var pill = document.getElementById('monitor-head-pill');
    if (!pill) return;
    var svc = ctx.svc;
    var text = svc.meta.label;
    var tone = svc.meta.tone;
    if (ctx.embedAbnormal) {
      var em = EMBED_META[ctx.embedStatus] || EMBED_UNKNOWN;
      text += ' · 检索暂停';
      tone = worseTone(tone, em.tone);
    } else if (ctx.storage && ctx.storage.warnings.length) {
      text += ' · 存储需关注';
      tone = worseTone(tone, 'warn');
    }
    pill.textContent = text;
    pill.className = 'monitor-head-pill is-' + tone;
    pill.hidden = false;
    pill.setAttribute('data-tone', tone);
  }

  function reloadMonitor(opts) {
    try {
      if (opts && typeof opts.reloadMonitor === 'function') { opts.reloadMonitor(); return; }
      var admin = window.SeanAdmin;
      if (admin && typeof admin.loadMonitor === 'function') admin.loadMonitor({ silent: true });
    } catch (e) { /* 忽略 */ }
  }

  function showToast(opts, message, kind) {
    try {
      if (opts && typeof opts.toast === 'function') { opts.toast(message, kind, 4000); return; }
      var admin = window.SeanAdmin;
      if (admin && typeof admin.toast === 'function') admin.toast(message, kind, 4000);
    } catch (e) { /* 忽略 */ }
  }

  // 累计计数器手动重置（设计稿 §4.9）：确认层打开期间暂停重绘。
  function resetBaselineText(ctx) {
    var resetAt = ctx && ctx.m ? ctx.m.metrics_reset_at : null;
    return resetAt ? fmtTime(resetAt) : '尚未重置';
  }

  function resetFocusables() {
    if (!resetDialog) return [];
    return Array.prototype.slice.call(resetDialog.querySelectorAll('button'));
  }

  function closeResetDialog(restoreFocus) {
    if (resetDialog) {
      if (resetDialogKeyHandler) resetDialog.removeEventListener('keydown', resetDialogKeyHandler);
      if (resetDialog.parentNode) resetDialog.parentNode.removeChild(resetDialog);
    }
    resetDialog = null;
    resetDialogKeyHandler = null;
    resetDialogState.open = false;
    resetDialogState.busy = false;
    var trigger = resetDialogState.trigger;
    resetDialogState.trigger = null;
    if (restoreFocus && trigger && typeof trigger.focus === 'function') {
      try { trigger.focus(); } catch (e) { /* 忽略 */ }
    }
  }

  function submitResetCounters(ctx, confirmBtn, cancelBtn, errorEl) {
    if (resetDialogState.busy) return;
    resetDialogState.busy = true;
    confirmBtn.disabled = true;
    cancelBtn.disabled = true;
    confirmBtn.textContent = '重置中…';
    errorEl.hidden = true;
    callApi(ctx.opts, '/api/admin/monitor/reset', { method: 'POST' }).then(function () {
      resetDialogState.busy = false;
      closeResetDialog(false);
      showToast(ctx.opts, '累计计数已重置。', 'success');
      reloadMonitor(ctx.opts);
    }).catch(function (err) {
      resetDialogState.busy = false;
      confirmBtn.disabled = false;
      cancelBtn.disabled = false;
      confirmBtn.textContent = '确认重置';
      var msg = (err && err.message) ? err.message : '重置失败';
      if (err && err.status === 403) msg = '无权限：需要系统维护权限（system/* maintain）。';
      errorEl.textContent = '重置失败：' + msg;
      errorEl.hidden = false;
      try { confirmBtn.focus(); } catch (e) { /* 忽略 */ }
    });
  }

  function openResetDialog(ctx, trigger) {
    if (resetDialogState.open) return;
    resetDialogState.open = true;
    resetDialogState.busy = false;
    resetDialogState.trigger = trigger || null;
    var errorEl = el('p', { class: 'mon-reset-error', id: 'monitor-reset-error', role: 'alert' }, '');
    errorEl.hidden = true;
    var cancelBtn = el('button', { class: 'btn btn-secondary', type: 'button', id: 'monitor-reset-cancel' }, '取消');
    var confirmBtn = el('button', { class: 'btn btn-danger', type: 'button', id: 'monitor-reset-confirm' }, '确认重置');
    var dialog = el('div', { class: 'mon-reset-dialog', role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': 'monitor-reset-title', 'aria-describedby': 'monitor-reset-desc', tabindex: '-1' },
      el('h2', { id: 'monitor-reset-title' }, '重置累计计数？'),
      el('div', { id: 'monitor-reset-desc' },
        el('p', null, '将把以下累计计数器归零（重启后仍保持已归零状态）：'),
        el('ul', null,
          el('li', null, 'MCP 检索调用（mcp_search_total）'),
          el('li', null, 'MCP 提案调用（mcp_propose_total）'),
          el('li', null, 'MCP 错误合计（mcp_search_error_total + mcp_propose_error_total）'),
          el('li', null, 'HTTP 请求（http_requests_total）')),
        el('p', null, '不影响知识、检索与反馈记录、审计、调度历史、预算与使用率；质量门失败率与熔断状态不会清空或解除。操作会写入审计，且不可撤销。'),
        el('p', { class: 'mon-reset-hint' }, '重置后刷新页面会让 HTTP 请求计数从 0 重新累计，显示 1 或更多属于正常。')),
      errorEl,
      el('div', { class: 'mon-reset-actions' }, cancelBtn, confirmBtn));
    var overlay = el('div', { class: 'mon-reset-overlay', id: 'monitor-reset-dialog' }, dialog);
    overlay.addEventListener('mousedown', function (e) {
      if (e.target === overlay) { closeResetDialog(true); reloadMonitor(ctx.opts); }
    });
    cancelBtn.addEventListener('click', function () { closeResetDialog(true); reloadMonitor(ctx.opts); });
    confirmBtn.addEventListener('click', function () { submitResetCounters(ctx, confirmBtn, cancelBtn, errorEl); });
    resetDialogKeyHandler = function (e) {
      if (e.key === 'Escape' || e.key === 'Esc') {
        if (resetDialogState.busy) return;
        e.preventDefault();
        closeResetDialog(true);
        reloadMonitor(ctx.opts);
        return;
      }
      if (e.key === 'Tab') {
        var f = resetFocusables();
        if (!f.length) return;
        var first = f[0], last = f[f.length - 1];
        if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
        else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
      }
    };
    overlay.addEventListener('keydown', resetDialogKeyHandler);
    resetDialog = overlay;
    document.body.appendChild(overlay);
    try { cancelBtn.focus(); } catch (e) { /* 忽略 */ }
  }

  function fetchJson(path, options) {
    var o = options || {};
    var init = { method: o.method || 'GET', credentials: 'include', headers: {} };
    if (o.json !== undefined) {
      init.headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(o.json);
    }
    return window.fetch(path, init).then(function (res) {
      return res.text().then(function (text) {
        var data = null;
        if (text) { try { data = JSON.parse(text); } catch (e) { data = null; } }
        if (!res.ok) {
          var msg = (data && (data.error || data.message)) ? (data.error || data.message) : ('HTTP ' + res.status);
          var err = new Error(msg);
          err.status = res.status;
          err.data = data;
          throw err;
        }
        return data;
      });
    });
  }

  function callApi(opts, path, options) {
    if (opts && typeof opts.api === 'function') return opts.api(path, options);
    var admin = window.SeanAdmin;
    if (admin && typeof admin.api === 'function') return admin.api(path, options);
    return fetchJson(path, options);
  }

  function errorBar(message, opts) {
    var bar = el('div', { class: 'mon-errorbar', role: 'alert' },
      el('span', { class: 'mon-errorbar-text' }, '刷新失败：' + message + '（显示上次数据）'));
    var retry = el('button', { class: 'btn btn-secondary btn-sm mon-errorbar-btn', type: 'button' }, '重试');
    retry.addEventListener('click', function () { reloadMonitor(opts); });
    bar.appendChild(retry);
    return bar;
  }

  function errorState(message, opts) {
    var box = el('div', { class: 'mon-error-state', role: 'alert' },
      el('p', { class: 'mon-empty-msg' }, message || '运行监控加载失败'));
    var retry = el('button', { class: 'btn btn-secondary btn-sm', type: 'button' }, '重试');
    retry.addEventListener('click', function () { reloadMonitor(opts); });
    box.appendChild(retry);
    return box;
  }

  // ===========================================================================
  // 服务状态条
  // ===========================================================================
  function stripFact(iconName, label, value, title, valueClass) {
    var v = el('strong', { class: 'mon-fact-value' + (valueClass ? ' ' + valueClass : '') }, value === undefined || value === null || value === '' ? '—' : value);
    if (title) v.setAttribute('title', title);
    return el('span', { class: 'mon-fact' }, icon(iconName), el('span', { class: 'mon-fact-label' }, label), v);
  }

  function stripEmbeddingTip(ctx) {
    var e = ctx.embed;
    var lines = [];
    if (e) {
      var prog = embeddingProgressInfo(e.progress);
      lines.push('当前生效模型 / 维度：' + embeddingModelText(e.current_model, e.current_dim));
      lines.push('索引模型 / 维度：' + embeddingModelText(e.index_model, e.index_dim));
      if (prog.hasProgress) lines.push('重建进度：' + prog.text);
      if (str(e.last_error).trim()) lines.push('最近错误：' + str(e.last_error).trim());
      if (str(e.action).trim()) lines.push('建议操作：' + str(e.action).trim());
      if (e.built_at) lines.push('基线构建：' + fmtTime(e.built_at));
      if (e.last_rebuild_at) lines.push('最近重建：' + fmtTime(e.last_rebuild_at));
      if (e.updated_at) lines.push('状态更新：' + fmtTime(e.updated_at));
    } else {
      lines.push('服务端未返回 Embedding 索引状态（monitor.system.index）。');
    }
    if (ctx.svc && ctx.svc.present) {
      var svcRaw = isObj(ctx.m.service) ? ctx.m.service : {};
      lines.push('LLM：' + (str(svcRaw.llm_provider) || '—') + ' · ' + (str(svcRaw.llm_model) || '—'));
      lines.push('Embedding 提供方：' + (str(svcRaw.embedding_provider) || '—'));
    }
    lines.push('重建态下向量 / 混合检索 fail-closed；FTS-only 降级默认关闭。');
    return tipSpec('Embedding 与检索', 'system.index', lines, '状态机：ok / rebuild_required / rebuilding / failed · 数据来自 monitor.system.index 与 /api/admin/system-status。');
  }

  function buildStrip(ctx) {
    var svc = ctx.svc;
    var facts = el('div', { class: 'mon-strip-facts' },
      stripFact('database', '数据库', svc.dbBackend, '数据库后端'),
      stripFact('search', '检索', svc.searchBackend, '检索后端'),
      stripFact('server', 'Worker', svc.worker.text, svc.worker.title, svc.worker.tone === 'ok' ? 'is-ok' : (svc.worker.tone === 'danger' ? 'is-danger' : 'is-muted')),
      stripFact('layers', 'Schema', svc.schema, 'Schema 版本'),
      stripFact('clock', '运行', svc.uptime, svc.uptimeTitle),
      stripFact('tag', '版本', svc.version, '服务版本'));

    var main = el('div', { class: 'mon-strip-main', title: svc.title },
      el('span', { class: 'mon-strip-dot is-' + svc.meta.tone, 'aria-hidden': 'true' }),
      el('strong', { class: 'mon-strip-state' }, svc.meta.label),
      ctx.storage.warnings.length
        ? badge('存储告警 ' + ctx.storage.warnings.length, 'warn', ctx.storage.warnings.map(function (w) { return w.text; }).join('；'))
        : null);

    var embedTip = tipButton(ctx.tips, 'strip-embedding', stripEmbeddingTip(ctx), 'Embedding 状态');
    var embed = el('div', { class: 'mon-strip-embed' },
      badge(svc.embedBadgeText, svc.embedTone),
      el('span', { class: 'mon-strip-embed-model', title: svc.embedModel }, svc.embedModel),
      embedTip);

    var strip = el('section', { class: 'mon-strip', id: 'monitor-status', 'aria-label': '服务状态' },
      el('div', { class: 'mon-strip-row' }, main, facts, embed));

    if (svc.reason) strip.appendChild(el('p', { class: 'mon-strip-extra is-warn' }, '状态说明：' + svc.reason));
    if (svc.workerError) strip.appendChild(el('p', { class: 'mon-strip-extra is-danger', role: 'alert' }, 'Worker 错误：' + svc.workerError));

    var update = ctx.update;
    if (update) {
      if (update.update_available === true) {
        var line = el('p', { class: 'mon-strip-extra', role: 'status' },
          '发现新版本 ' + (str(update.latest_version) || '—') + '（当前 ' + (str(update.current_version) || svc.version) + '）');
        if (str(update.latest_url)) {
          line.appendChild(document.createTextNode(' · '));
          line.appendChild(safeLink(update.latest_url, '查看 Release'));
        }
        strip.appendChild(line);
      } else if (str(update.status) === 'error' && str(update.error)) {
        strip.appendChild(el('p', { class: 'mon-strip-extra is-muted' },
          '更新检查失败：' + str(update.error) + (str(update.checked_at) ? '（' + fmtTime(update.checked_at) + '）' : '')));
      }
    }
    return strip;
  }

  // ===========================================================================
  // KPI（12 项）
  // ===========================================================================
  function metricCount(ctx, key) {
    if (!ctx.metrics) return null;
    return countOr(ctx.metrics[key], 0);
  }

  function kpiTile(ctx, spec) {
    return el('div', { class: 'mon-kpi mon-tone-' + spec.tone },
      el('div', { class: 'mon-kpi-head' },
        el('span', { class: 'mon-kpi-icon' }, icon(spec.icon)),
        el('span', { class: 'mon-kpi-label', title: spec.label }, spec.label),
        tipButton(ctx.tips, spec.key, spec.tip, spec.label)),
      el('div', { class: 'mon-kpi-value' + (spec.value === '—' ? ' is-empty' : '') }, spec.value),
      el('div', { class: 'mon-kpi-foot' },
        spec.flag ? el('span', { class: 'mon-flag is-' + spec.flag.tone }, spec.flag.text) : null,
        spec.sub ? el('span', { class: 'mon-kpi-sub', title: spec.subTitle || spec.sub }, spec.sub) : null));
  }

  function buildKpiSpecs(ctx) {
    var metrics = ctx.metrics;
    var k = ctx.knowledge;
    var review = ctx.review;
    var obs = ctx.observation;
    var src = ctx.sources;
    var keys = ctx.apiKeys;
    var wiki = ctx.wiki;
    var budget = ctx.budget;
    var st = ctx.storage;

    var searchTotal = metricCount(ctx, 'mcp_search_total');
    var searchErr = metricCount(ctx, 'mcp_search_error_total');
    var proposeTotal = metricCount(ctx, 'mcp_propose_total');
    var proposeErr = metricCount(ctx, 'mcp_propose_error_total');
    var httpTotal = metricCount(ctx, 'http_requests_total');
    var errTotal = (searchErr === null && proposeErr === null) ? null : ((searchErr || 0) + (proposeErr || 0));
    var searchErrRate = (searchTotal !== null && searchErr !== null) ? fmtPercentOf2(searchErr, searchTotal) : '—';
    var proposeErrRate = (proposeTotal !== null && proposeErr !== null) ? fmtPercentOf2(proposeErr, proposeTotal) : '—';

    var knowledgeTotal = null;
    var knowledgeActive = null;
    if (k) {
      knowledgeTotal = countOrNull(k.total);
      if (knowledgeTotal === null) knowledgeTotal = sumMap(k.by_status);
      knowledgeActive = isObj(k.by_status) ? countOr(k.by_status.active, 0) : null;
    }
    var knowledgeByStatus = k && isObj(k.by_status) ? statusSummaryText(k.by_status, ['active', 'observed', 'provisional', 'rejected', 'superseded', 'deprecated', 'disabled', 'deleted']) : '';

    var reviewOpen = null;
    if (review) {
      reviewOpen = countOrNull(review.open);
      if (reviewOpen === null && isObj(review.by_status)) reviewOpen = countOr(review.by_status.open, 0);
    }
    var observed = obs ? countOrNull(obs.observed) : null;
    var due = obs ? countOrNull(obs.due) : null;

    var jobsMap = src && isObj(src.jobs_by_status) ? src.jobs_by_status : null;
    var importTotal = jobsMap ? sumMap(jobsMap) : null;
    var importFailed = jobsMap ? countOr(jobsMap.failed, 0) : null;
    var docsTotal = src ? countOrNull(src.documents) : null;

    var schedTotal = null;
    if (st.schedulerAvailable !== false && (st.pending !== null || st.running !== null)) {
      schedTotal = (st.pending || 0) + (st.running || 0);
    }
    var schedFlag;
    if (st.schedulerAvailable === false) schedFlag = { text: '不可用', tone: 'neutral' };
    else if (st.schedulerAvailable === null) schedFlag = { text: '未上报', tone: 'neutral' };
    else if (st.dup) schedFlag = { text: '重复链', tone: 'danger' };
    else if (st.hasChains) schedFlag = { text: '每类 1', tone: 'ok' };
    else schedFlag = { text: '暂无周期链', tone: 'neutral' };

    var keysMap = keys && isObj(keys.by_status) ? keys.by_status : null;
    var keyTotal = keysMap ? sumMap(keysMap) : null;
    var keyActive = keysMap ? countOr(keysMap.active, 0) : null;
    var keySummary = keysMap ? statusSummaryText(keysMap, ['active', 'revoked', 'expired', 'disabled']) : '';

    var wikiNodes = wiki ? countOrNull(wiki.nodes) : null;

    var budgetUsed = budget ? countOrNull(budget.used) : null;
    var budgetLimit = budget ? countOrNull(budget.limit) : null;
    var budgetRemainingRaw = budget ? countOrNull(budget.remaining) : null;
    var budgetRemaining = budgetRemainingRaw !== null ? budgetRemainingRaw
      : ((budgetLimit !== null && budgetUsed !== null) ? Math.max(0, budgetLimit - budgetUsed) : null);
    var budgetValue = '—';
    var budgetFlag = { text: '未上报', tone: 'neutral' };
    var budgetSub = '—';
    if (budget) {
      if (budgetLimit === 0) {
        budgetValue = '不限';
        budgetFlag = { text: '不限', tone: 'neutral' };
        budgetSub = '已用 ' + fmtInt(budgetUsed) + ' 次 · 上限不限';
      } else if (budgetLimit !== null && budgetLimit > 0) {
        budgetValue = fmtInt(budgetRemaining);
        var low = budgetRemaining !== null && (budgetRemaining / budgetLimit) < 0.2;
        budgetFlag = { text: low ? '额度偏低' : '充足', tone: low ? 'warn' : 'ok' };
        budgetSub = '已用 ' + fmtInt(budgetUsed) + ' / ' + fmtInt(budgetLimit) + ' 次';
      } else {
        budgetValue = fmtInt(budgetRemaining);
        budgetSub = '已用 ' + fmtInt(budgetUsed) + ' 次';
      }
    }

    var specs = [];

    specs.push({
      key: 'kpi-search', label: 'MCP 检索调用', icon: 'search', tone: 'blue',
      value: fmtInt(searchTotal),
      flag: searchErr !== null ? (searchErr > 0 ? { text: '错误 ' + fmtInt(searchErr), tone: 'danger' } : { text: '无错误', tone: 'ok' }) : null,
      sub: '错误率 ' + searchErrRate,
      tip: tipSpec('MCP 检索调用', 'mcp_search_total',
        ['search_knowledge 的累计调用次数（已落库，重启不清零）；自上次重置（' + resetBaselineText(ctx) + '）起累计。',
          '错误率 = mcp_search_error_total / mcp_search_total',
          '当前：错误 ' + fmtInt(searchErr) + ' / 调用 ' + fmtInt(searchTotal) + ' = ' + searchErrRate],
        '数据来源：/api/admin/monitor · 每 15 秒刷新')
    });

    specs.push({
      key: 'kpi-propose', label: 'MCP 提案调用', icon: 'plus-square', tone: 'indigo',
      value: fmtInt(proposeTotal),
      flag: proposeErr !== null ? (proposeErr > 0 ? { text: '错误 ' + fmtInt(proposeErr), tone: 'danger' } : { text: '无错误', tone: 'ok' }) : null,
      sub: '错误率 ' + proposeErrRate,
      tip: tipSpec('MCP 提案调用', 'mcp_propose_total',
        ['propose_knowledge 的累计调用次数（已落库，重启不清零）；自上次重置（' + resetBaselineText(ctx) + '）起累计。',
          '错误率 = mcp_propose_error_total / mcp_propose_total',
          '当前：错误 ' + fmtInt(proposeErr) + ' / 调用 ' + fmtInt(proposeTotal) + ' = ' + proposeErrRate],
        '数据来源：/api/admin/monitor · 每 15 秒刷新')
    });

    specs.push({
      key: 'kpi-errors', label: 'MCP 错误合计', icon: 'alert-triangle', tone: 'rose',
      value: fmtInt(errTotal),
      flag: errTotal === null ? null : (errTotal > 0 ? { text: '需关注', tone: 'warn' } : { text: '无错误', tone: 'ok' }),
      sub: '检索 ' + fmtInt(searchErr) + ' · 提案 ' + fmtInt(proposeErr),
      tip: tipSpec('MCP 错误合计', 'mcp_search_error_total + mcp_propose_error_total',
        ['检索错误 + 提案错误。',
          '= 检索 ' + fmtInt(searchErr) + ' + 提案 ' + fmtInt(proposeErr) + ' = 合计 ' + fmtInt(errTotal),
          '少量错误先看日志与 trace；持续增长需告警。'],
        '数据来源：/api/admin/monitor')
    });

    specs.push({
      key: 'kpi-knowledge', label: '知识总数', icon: 'book-open', tone: 'teal',
      value: fmtInt(knowledgeTotal),
      flag: knowledgeActive !== null ? { text: '有效 ' + fmtInt(knowledgeActive), tone: 'info' } : null,
      sub: '分块 ' + fmtInt(k && k.chunks) + ' · 证据 ' + fmtInt(k && k.evidence),
      tip: tipSpec('知识总数', 'knowledge.total',
        ['knowledge 表中全部状态条目（含 rejected / superseded 等）。',
          '分块 = knowledge.chunks；证据 = knowledge.evidence。',
          '按状态：' + (knowledgeByStatus || '—')],
        '按状态 / 知识域 / 项目的分布见下方「资产与队列」。')
    });

    specs.push({
      key: 'kpi-review', label: '待复核', icon: 'clipboard-check', tone: 'amber',
      value: fmtInt(reviewOpen),
      flag: review ? (reviewOpen > 0 ? { text: '待处理', tone: 'warn' } : { text: '无待办', tone: 'ok' }) : { text: '未上报', tone: 'neutral' },
      sub: '复核工单 open',
      tip: tipSpec('待复核', 'review.open',
        ['复核工单中 status=open 的数量。',
          '含冲突裁决、低置信度、自动发布熔断等转人工的条目。',
          '当前 open：' + fmtInt(reviewOpen)],
        '数量持续增长时优先处理「知识复核」页。')
    });

    specs.push({
      key: 'kpi-observation', label: '观察期', icon: 'eye', tone: 'violet',
      value: fmtInt(observed),
      flag: obs ? (due > 0 ? { text: '到期 ' + fmtInt(due), tone: 'warn' } : { text: '无到期', tone: 'ok' }) : { text: '未上报', tone: 'neutral' },
      sub: '已观察 · 到期 ' + fmtInt(due),
      tip: tipSpec('观察期', 'observation.observed / observation.due',
        ['status=observed 的知识数；到期 = 观察期已结束、待转 active 的数量。',
          '由 promote_observations 周期任务处理。',
          '当前：已观察 ' + fmtInt(observed) + ' · 到期 ' + fmtInt(due)],
        '观察期时长在配置 → 检索与激活中调整。')
    });

    specs.push({
      key: 'kpi-import', label: '导入任务', icon: 'upload', tone: 'blue',
      value: fmtInt(importTotal),
      flag: src ? (importFailed > 0 ? { text: '失败 ' + fmtInt(importFailed), tone: 'danger' } : { text: '全部正常', tone: 'ok' }) : { text: '未上报', tone: 'neutral' },
      sub: '资料 ' + fmtInt(docsTotal) + ' 份',
      tip: tipSpec('导入任务', 'sources.jobs_by_status',
        ['按状态统计的导入任务总数；资料 = source_document 数量。',
          '当前失败数：' + fmtInt(importFailed) + '。',
          '失败任务可在「资料导入」页重试。'],
        '数据来源：/api/admin/monitor')
    });

    specs.push({
      key: 'kpi-scheduler', label: '调度队列', icon: 'clock', tone: 'teal',
      value: st.schedulerAvailable === false || st.schedulerAvailable === null ? '—' : fmtInt(schedTotal),
      flag: schedFlag,
      sub: st.schedulerAvailable === false ? '调度任务统计不可用' : ('终态 ' + fmtInt(st.terminalRows) + ' 行'),
      tip: tipSpec('调度队列', 'scheduler.jobs_by_status.pending + running',
        ['pending + running 的调度任务数。',
          '周期任务每类应恰好 1 条 pending 链；终态行数只统计一次性任务，按 scheduler_retention_days 清理。',
          '当前：pending ' + fmtInt(st.pending) + ' · running ' + fmtInt(st.running) + ' · 终态 ' + fmtInt(st.terminalRows) + ' 行。'],
        st.dup ? '检测到重复周期链：请检查调度与迁移。' : '周期任务单行模型运行中；最近运行见下方「调度与审计」。')
    });

    specs.push({
      key: 'kpi-apikeys', label: 'API Key', icon: 'key', tone: 'slate',
      value: fmtInt(keyTotal),
      flag: keysMap ? { text: '有效 ' + fmtInt(keyActive), tone: 'ok' } : { text: '未上报', tone: 'neutral' },
      sub: keySummary || (keysMap ? '暂无 API Key' : '—'),
      tip: tipSpec('API Key', 'api_keys.by_status',
        ['按状态统计的 API Key 总数；有效 = active。',
          '吊销的 Key 保留用于审计追溯。',
          '按状态：' + (keySummary || '—')],
        '动态角色绑定与权限策略在「API Key / 权限策略」页。')
    });

    specs.push({
      key: 'kpi-http', label: 'HTTP 请求', icon: 'activity', tone: 'indigo',
      value: fmtInt(httpTotal),
      flag: null,
      sub: '累计（已落库）',
      tip: tipSpec('HTTP 请求总数', 'http_requests_total',
        ['累计 HTTP 请求数（已落库，重启不清零）；自上次重置（' + resetBaselineText(ctx) + '）起累计。',
          '含管理端、MCP HTTP 与 Agent HTTP 接口。'],
        '数据来源：/api/admin/monitor')
    });

    specs.push({
      key: 'kpi-wiki', label: 'LLM-Wiki 节点', icon: 'file-text', tone: 'violet',
      value: fmtInt(wikiNodes),
      flag: wiki ? { text: '已发布', tone: 'info' } : { text: '未上报', tone: 'neutral' },
      sub: '独立 Wiki 存储',
      tip: tipSpec('LLM-Wiki 节点', 'wiki.nodes',
        ['已发布 Wiki 节点数（Answer / Procedure 等七类 Patch 的产物）。',
          '独立于 knowledge 表存储。',
          '当前节点数：' + fmtInt(wikiNodes)],
        '维护计划在配置 → 运维与计划。')
    });

    specs.push({
      key: 'kpi-budget', label: '今日剩余提炼', icon: 'gauge', tone: 'amber',
      value: budgetValue,
      flag: budgetFlag,
      sub: budgetSub,
      tip: tipSpec('今日剩余提炼', 'distill_budget.remaining',
        ['每日提炼次数上限 - 已用；按 UTC 日统计，0 表示不限。',
          '达到上限后蒸馏 / 维护回退本地确定性路径。',
          '已用 ' + fmtInt(budgetUsed) + ' / 上限 ' + (budgetLimit === 0 ? '不限' : fmtInt(budgetLimit)) + ' 次 · 剩余 ' + fmtInt(budgetRemaining) + ' · 日期 ' + (budget ? (str(budget.date) || '—') : '—')],
        '预算详情见下方「质量门与预算」卡片；可在配置 → 检索与激活调整上限。')
    });

    return specs;
  }

  function buildKpis(ctx) {
    var specs = buildKpiSpecs(ctx);
    var resetBtn = el('button', { class: 'btn btn-secondary btn-sm mon-reset-btn', id: 'monitor-reset-counters', type: 'button', 'aria-haspopup': 'dialog' }, '重置累计');
    resetBtn.addEventListener('click', function () { openResetDialog(ctx, resetBtn); });
    return el('section', { class: 'card mon-card mon-kpi-card', id: 'monitor-metrics', 'aria-label': '关键指标' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('gauge')),
          el('h2', null, '关键指标'),
          badge(specs.length + ' 项', 'neutral')),
        el('div', { class: 'mon-head-actions' },
          el('span', { class: 'mon-head-note' }, '累计计数器已落库，重启不清零 · 上次重置：' + resetBaselineText(ctx)),
          resetBtn)),
      el('div', { class: 'mon-kpi-grid', id: 'monitor-kpis' }, specs.map(function (s) { return kpiTile(ctx, s); })));
  }

  // ===========================================================================
  // 环形指标
  // ===========================================================================
  function ringRate(rate, num, den) {
    if (den !== null && den !== undefined && den <= 0) return null;
    var r = numOrNull(rate);
    if (r !== null) return r;
    if (num !== null && num !== undefined && den !== null && den !== undefined && den > 0) return num / den;
    return null;
  }

  function buildRingSvg(o) {
    var pct = ratePct(o.rate);
    var arc = pct === null ? 0 : pct;
    var svg = document.createElementNS(SVG_NS, 'svg');
    svg.setAttribute('class', 'mon-ring-svg');
    svg.setAttribute('viewBox', '0 0 100 100');
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', o.ariaLabel);
    svg.setAttribute('focusable', 'false');
    var bg = document.createElementNS(SVG_NS, 'circle');
    bg.setAttribute('class', 'mon-ring-bg');
    bg.setAttribute('cx', '50');
    bg.setAttribute('cy', '50');
    bg.setAttribute('r', '42');
    svg.appendChild(bg);
    if (pct !== null && arc > 0) {
      var fg = document.createElementNS(SVG_NS, 'circle');
      fg.setAttribute('class', 'mon-ring-fg mon-tone-' + o.tone);
      fg.setAttribute('cx', '50');
      fg.setAttribute('cy', '50');
      fg.setAttribute('r', '42');
      fg.setAttribute('pathLength', '100');
      fg.setAttribute('stroke-dasharray', Math.max(0.01, arc).toFixed(2) + ' 100');
      svg.appendChild(fg);
    }
    return svg;
  }

  function ratePct(rate) {
    var n = numOrNull(rate);
    if (n === null) return null;
    return Math.min(100, Math.max(0, n * 100));
  }

  function ringItem(ctx, o) {
    var pct = ratePct(o.rate);
    var valueText = pct === null ? '—' : fmtRate(o.rate);
    var numText = o.num === null || o.num === undefined ? '—' : fmtInt(o.num);
    var denText = o.den === null || o.den === undefined ? '—' : fmtInt(o.den);
    var aria = o.label + ' ' + valueText + '，分子 ' + numText + ' / 分母 ' + denText + (o.ariaExtra ? '，' + o.ariaExtra : '');
    return el('div', { class: 'mon-ring-item' },
      el('div', { class: 'mon-ring-wrap' },
        buildRingSvg({ rate: o.rate, tone: o.tone, ariaLabel: aria }),
        el('div', { class: 'mon-ring-center', 'aria-hidden': 'true' }, el('strong', null, valueText))),
      el('div', { class: 'mon-ring-name' },
        el('span', null, o.label),
        tipButton(ctx.tips, o.key, o.tip, o.label)),
      el('div', { class: 'mon-ring-sub', title: o.sub }, o.sub));
  }

  function buildQuality(ctx) {
    var fb = ctx.feedback;
    var usage = ctx.usage;
    var wh = usage && isObj(usage.wiki_hint) ? usage.wiki_hint : {};
    var days = fb && fb.window_days !== undefined && fb.window_days !== null ? fb.window_days
      : (usage && usage.window_days !== undefined && usage.window_days !== null ? usage.window_days : 30);
    var fbSince = fb && str(fb.since) ? fmtTime(fb.since) : '—';
    var usageSince = usage && str(usage.window_since) ? fmtTime(usage.window_since) : '—';

    var adopted = fb ? countOrNull(fb.adopted) : null;
    var returned = fb ? countOrNull(fb.returned_items) : null;
    var rejected = fb ? countOrNull(fb.rejected) : null;
    var ao = fb ? countOrNull(fb.activation_only_items) : null;
    var aoAdopted = fb ? countOrNull(fb.activation_only_adopted) : null;
    var aoRejected = fb ? countOrNull(fb.activation_only_rejected) : null;
    var aoUnused = fb ? countOrNull(fb.activation_only_unused) : null;
    // 噪声率分母为 activation_only_items；未采纳 = items - adopted（与 rejected + unused 等价，
    // 与后端 noise_rate = (activation_only_items - activation_only_adopted) / activation_only_items 一致）。
    var aoNoiseNum = null;
    if (ao !== null && aoAdopted !== null) aoNoiseNum = Math.max(0, ao - aoAdopted);
    else if (aoRejected !== null || aoUnused !== null) aoNoiseNum = (aoRejected || 0) + (aoUnused || 0);

    var withFb = fb ? countOrNull(fb.searches_with_feedback) : null;
    var searchesTotal = fb ? countOrNull(fb.searches_total) : null;
    var usageSessionsWithSearch = usage ? countOrNull(usage.sessions_with_search) : null;
    var usageSessionsTotal = usage ? countOrNull(usage.sessions_total) : null;
    var usageSessionsTurn = usage ? countOrNull(usage.sessions_with_turn) : null;
    if (usageSessionsTotal === null) usageSessionsTotal = usageSessionsTurn;
    var hintedWithSearch = wh ? countOrNull(wh.hinted_turns_with_search) : null;
    var hintedTurns = wh ? countOrNull(wh.hinted_turns) : null;
    var hintAdopted = wh ? countOrNull(wh.hint_adopted_exposures) : null;
    var hintExposure = wh ? countOrNull(wh.hint_exposure_count) : null;
    var adoptedKnowledge = wh ? countOrNull(wh.adopted_knowledge) : null;
    var activeKnowledge = wh ? countOrNull(wh.active_knowledge) : null;

    var fbMissingLine = '暂无反馈数据（monitor.feedback 未返回或请求失败）。';
    var usageMissingLine = '暂无使用率数据（monitor.usage 未返回或请求失败）。';

    var specs = [
      {
        key: 'ring-adoption', label: '采纳率', tone: 'blue',
        rate: fb ? ringRate(fb.adoption_rate, adopted, returned) : null,
        num: adopted, den: returned,
        sub: fb ? (fmtInt(adopted) + ' / ' + fmtInt(returned)) : '—',
        ariaExtra: '越高越好',
        tip: tipSpec('采纳率', 'adoption_rate · feedback.adoption_rate',
          fb ? ['adopted / returned_items', '= ' + fmtInt(adopted) + ' / ' + fmtInt(returned) + ' = ' + fmtRate(ringRate(fb.adoption_rate, adopted, returned)),
            '采纳项占全部返回项的比例；越高越好。',
            '分子 = 已采纳 adopted；分母 = 已反馈检索的返回项总数 returned_items。',
            (returned !== null && returned <= 0 ? '当前分母为 0，显示 —（无数据，不显示 0%）。' : '')]
            : [fbMissingLine],
          '近 ' + days + ' 天 · 来源 search_feedback · 窗口起点 ' + fbSince)
      },
      {
        key: 'ring-noise', label: '噪声率', tone: 'teal',
        rate: fb ? ringRate(fb.noise_rate, aoNoiseNum, ao) : null,
        num: aoNoiseNum, den: ao,
        sub: fb ? (ao !== null && ao > 0 ? (fmtInt(aoNoiseNum) + ' / ' + fmtInt(ao)) : '无激活浮出项') : '—',
        ariaExtra: '越低越好',
        tip: tipSpec('噪声率', 'noise_rate · feedback.noise_rate',
          fb ? ['(activation_only 未采纳) / activation_only_items',
            '= ' + fmtInt(aoNoiseNum) + ' / ' + fmtInt(ao) + ' = ' + fmtRate(ringRate(fb.noise_rate, aoNoiseNum, ao)),
            '激活浮出项中未被采纳的占比；越低越好。',
            '未采纳 = activation_only_items - activation_only_adopted（' + fmtInt(ao) + ' - ' + fmtInt(aoAdopted) + '）；拆分：已拒绝 ' + fmtInt(aoRejected) + ' + 未采纳 ' + fmtInt(aoUnused) + '。',
            (ao !== null && ao <= 0 ? '无激活浮出项，分母为 0，显示 —（不显示 0%）。' : '')]
            : [fbMissingLine],
          '近 ' + days + ' 天 · 只统计 activation_only 返回项')
      },
      {
        key: 'ring-feedback-coverage', label: '反馈覆盖率', tone: 'indigo',
        rate: fb ? ringRate(fb.feedback_coverage_rate, withFb, searchesTotal) : null,
        num: withFb, den: searchesTotal,
        sub: fb ? (fmtInt(withFb) + ' / ' + fmtInt(searchesTotal)) : '—',
        ariaExtra: '越高越好',
        tip: tipSpec('反馈覆盖率', 'feedback_coverage_rate · feedback.feedback_coverage_rate',
          fb ? ['已反馈检索 / 总检索', '= ' + fmtInt(withFb) + ' / ' + fmtInt(searchesTotal) + ' = ' + fmtRate(ringRate(fb.feedback_coverage_rate, withFb, searchesTotal)),
            '有 search_feedback 的 search 占比；越高越能反映真实使用效果。',
            (searchesTotal !== null && searchesTotal <= 0 ? '当前总检索为 0，显示 —（不显示 0%）。' : '')]
            : [fbMissingLine],
          '近 ' + days + ' 天 · 来源 search_feedback · 窗口起点 ' + fbSince)
      },
      {
        key: 'ring-rejection', label: '明确拒绝率', tone: 'rose',
        rate: fb ? ringRate(fb.rejection_rate, rejected, returned) : null,
        num: rejected, den: returned,
        sub: fb ? (fmtInt(rejected) + ' / ' + fmtInt(returned)) : '—',
        ariaExtra: '越低越好',
        tip: tipSpec('明确拒绝率', 'rejection_rate · feedback.rejection_rate',
          fb ? ['rejected / returned_items', '= ' + fmtInt(rejected) + ' / ' + fmtInt(returned) + ' = ' + fmtRate(ringRate(fb.rejection_rate, rejected, returned)),
            '被明确标记为 rejected 的返回项占比；越低越好。',
            (returned !== null && returned <= 0 ? '当前分母为 0，显示 —（不显示 0%）。' : '')]
            : [fbMissingLine],
          '近 ' + days + ' 天 · 来源 search_feedback · 窗口起点 ' + fbSince)
      },
      {
        key: 'ring-search-coverage', label: '检索覆盖率', tone: 'blue',
        rate: usage ? ringRate(usage.search_task_coverage, usageSessionsWithSearch, usageSessionsTotal) : null,
        num: usageSessionsWithSearch, den: usageSessionsTotal,
        sub: usage ? (fmtInt(usageSessionsWithSearch) + ' / ' + fmtInt(usageSessionsTotal)) : '—',
        ariaExtra: '越高越好',
        tip: tipSpec('检索覆盖率', 'search_task_coverage · usage.search_task_coverage',
          usage ? ['有检索且有 turn 的 session / 有 turn 的 session',
            '= ' + fmtInt(usageSessionsWithSearch) + ' / ' + fmtInt(usageSessionsTotal) + ' = ' + fmtRate(ringRate(usage.search_task_coverage, usageSessionsWithSearch, usageSessionsTotal)),
            '衡量 Agent 是否在任务中使用了记忆检索；越高越好。',
            (usageSessionsTotal !== null && usageSessionsTotal <= 0 ? '当前分母为 0，显示 —（不显示 0%）。' : '')]
            : [usageMissingLine],
          '近 ' + days + ' 天 UTC · 排除 smoke/selftest/eval 会话 · 窗口起点 ' + usageSince)
      },
      {
        key: 'ring-hint-search', label: '提示→检索', tone: 'teal',
        rate: usage ? ringRate(wh.hint_to_search_rate, hintedWithSearch, hintedTurns) : null,
        num: hintedWithSearch, den: hintedTurns,
        sub: usage ? (fmtInt(hintedWithSearch) + ' / ' + fmtInt(hintedTurns)) : '—',
        ariaExtra: '越高越好',
        tip: tipSpec('提示→检索率', 'hint_to_search_rate · usage.wiki_hint.hint_to_search_rate',
          usage ? ['提示后同 session 检索的 turn / 有 hint 的 turn',
            '= ' + fmtInt(hintedWithSearch) + ' / ' + fmtInt(hintedTurns) + ' = ' + fmtRate(ringRate(wh.hint_to_search_rate, hintedWithSearch, hintedTurns)),
            'Wiki-Hint 是否促成后续检索的近似归因；越高越好。',
            '服务端 exact-first：优先 hint_id 精确关联，无精确关联时回退同 session 30 分钟近似。',
            (hintedTurns !== null && hintedTurns <= 0 ? '当前分母为 0，显示 —（不显示 0%）。' : '')]
            : [usageMissingLine],
          '近 ' + days + ' 天 UTC · 近似归因 · 窗口起点 ' + usageSince)
      },
      {
        key: 'ring-hint-adoption', label: '提示→采纳', tone: 'violet',
        rate: usage ? ringRate(wh.hint_to_adoption_rate, hintAdopted, hintExposure) : null,
        num: hintAdopted, den: hintExposure,
        sub: usage ? (fmtInt(hintAdopted) + ' / ' + fmtInt(hintExposure)) : '—',
        ariaExtra: '越高越好',
        tip: tipSpec('提示→采纳率', 'hint_to_adoption_rate · usage.wiki_hint.hint_to_adoption_rate',
          usage ? ['提示后被 adopted 的曝光 / 总曝光',
            '= ' + fmtInt(hintAdopted) + ' / ' + fmtInt(hintExposure) + ' = ' + fmtRate(ringRate(wh.hint_to_adoption_rate, hintAdopted, hintExposure)),
            '提示内容是否最终被采纳；越高越好。',
            '分母为 hint 曝光条数（hint_count 合计）；当前为近似归因（exact-first）。',
            (hintExposure !== null && hintExposure <= 0 ? '当前分母为 0，显示 —（不显示 0%）。' : '')]
            : [usageMissingLine],
          '近 ' + days + ' 天 UTC · 近似归因 · 窗口起点 ' + usageSince)
      },
      {
        key: 'ring-knowledge-util', label: '知识利用率', tone: 'amber',
        rate: usage ? ringRate(wh.knowledge_utilization_rate, adoptedKnowledge, activeKnowledge) : null,
        num: adoptedKnowledge, den: activeKnowledge,
        sub: usage ? (fmtInt(adoptedKnowledge) + ' / ' + fmtInt(activeKnowledge)) : '—',
        ariaExtra: '越高越好',
        tip: tipSpec('知识利用率', 'knowledge_utilization_rate · usage.wiki_hint.knowledge_utilization_rate',
          usage ? ['adopted distinct knowledge / active knowledge',
            '= ' + fmtInt(adoptedKnowledge) + ' / ' + fmtInt(activeKnowledge) + ' = ' + fmtRate(ringRate(wh.knowledge_utilization_rate, adoptedKnowledge, activeKnowledge)),
            '活跃知识中被实际用到的比例；越高越好。',
            '分子 = 窗口内通过 search_feedback 被 adopted 的 distinct knowledge；分母 = 当前 status=active 的知识数。',
            (activeKnowledge !== null && activeKnowledge <= 0 ? '当前分母为 0，显示 —（不显示 0%）。' : '')]
            : [usageMissingLine],
          '近 ' + days + ' 天 UTC · 分母为当前 active 知识数 · 窗口起点 ' + usageSince)
      }
    ];

    return el('section', { class: 'card mon-card mon-ring-card', id: 'monitor-quality', 'aria-label': '质量与使用率' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('target')),
          el('h2', null, '质量与使用率'),
          badge('近 ' + days + ' 天', 'info')),
        el('span', { class: 'mon-head-note' }, '环形进度 · 数值居中 · 悬停 ⓘ 查看定义、公式与分母')),
      el('div', { class: 'mon-ring-grid' }, specs.map(function (s) { return ringItem(ctx, s); })));
  }

  // ===========================================================================
  // 系统与存储 / 质量门与预算
  // ===========================================================================
  function miniGauge(ctx, o) {
    var pct = o.pct === null || o.pct === undefined ? null : Math.min(100, Math.max(0, Number(o.pct)));
    var aria = o.label + ' ' + o.center + (o.sub ? '，' + o.sub : '');
    return el('div', { class: 'mon-mini' },
      el('div', { class: 'mon-ring-wrap' },
        buildRingSvg({ rate: pct === null ? null : pct / 100, tone: o.tone, ariaLabel: aria }),
        el('div', { class: 'mon-ring-center', 'aria-hidden': 'true' }, el('strong', null, o.center))),
      el('div', { class: 'mon-mini-text' },
        el('div', { class: 'mon-mini-label' },
          el('span', null, o.label),
          o.tip ? tipButton(ctx.tips, o.key, o.tip, o.label) : null),
        el('div', { class: 'mon-mini-sub' }, o.sub)));
  }

  function statCell(ctx, o) {
    return el('div', { class: 'mon-stat' + (o.tone ? ' is-' + o.tone : '') },
      el('span', { class: 'mon-stat-label' },
        el('span', null, o.label),
        o.tip ? tipButton(ctx.tips, o.key, o.tip, o.label) : null),
      el('strong', null, o.value),
      el('small', null, o.sub));
  }

  function buildStorageCard(ctx) {
    var st = ctx.storage;
    var e = ctx.embed;
    var embedStatus = ctx.embedStatus;
    var em = e ? (EMBED_META[embedStatus] || EMBED_UNKNOWN) : EMBED_UNKNOWN;
    var prog = e ? embeddingProgressInfo(e.progress) : { hasProgress: false, text: '', pct: null, error: '', phase: '' };

    var backupTone = st.areas.backups || '';
    var dbTone = st.areas.db || '';
    var ldbTone = st.areas.lancedb || '';
    var schedTone = st.areas.scheduler || '';
    var storageBadge;
    if (!st.present) storageBadge = badge('未上报', 'neutral');
    else if (st.warnings.length) storageBadge = badge('存储需关注', 'warn');
    else storageBadge = badge('正常', 'ok');

    // 备份份数
    var backupPct = null;
    if (st.backupCount !== null) {
      if (st.backupKeep !== null && st.backupKeep > 0) backupPct = Math.min(100, (st.backupCount / st.backupKeep) * 100);
      else backupPct = st.backupCount > 0 ? 100 : 0;
    }
    var backupCenter = st.backupCount === null ? '—'
      : (st.backupKeep !== null && st.backupKeep > 0 ? (fmtInt(st.backupCount) + '/' + fmtInt(st.backupKeep)) : fmtInt(st.backupCount));
    var backupRingTone = backupTone === 'danger' ? 'rose' : (backupTone === 'warn' ? 'amber' : (st.present ? 'blue' : 'slate'));
    var backupSub = st.backupCount === null
      ? '未上报'
      : ('总量 ' + fmtBytes(st.backupTotal) + ' · 保留 ' + (st.backupKeep !== null && st.backupKeep > 0 ? fmtInt(st.backupKeep) + ' 份' : '不限'));
    var backupMaxText = st.backupMaxMb === null ? '—' : (st.backupMaxMb === 0 ? '0（不限）' : fmtInt(st.backupMaxMb) + ' MB');
    var backupTip = tipSpec('备份保留', 'storage.backups',
      ['当前份数 / backup_keep（保留上限）。',
        '达到上限后每次备份自动裁剪最旧一份，最新一份永不删除。',
        '当前 ' + fmtInt(st.backupCount) + ' 份 / 保留 ' + (st.backupKeep === null ? '—' : fmtInt(st.backupKeep)) + ' 份；总量 ' + fmtBytes(st.backupTotal) + '；总量上限 backup_max_total_mb = ' + backupMaxText + '。',
        '最近成功备份：' + fmtTime(st.backups.last_success_at)],
      '超过保留上限或总量上限会标记为需关注。');

    // Embedding 基线
    var embPct = null;
    var embCenter = '—';
    var embSub = '未上报';
    var embRingTone = 'slate';
    if (e) {
      embRingTone = em.ringTone;
      if (embedStatus === 'ok') {
        embPct = 100;
        embCenter = '100%';
        embSub = embeddingModelText(e.current_model, e.current_dim);
      } else if (embedStatus === 'rebuild_required') {
        embPct = 0;
        embCenter = '待重建';
        embSub = '当前 ' + (e.current_dim !== undefined && e.current_dim !== null && e.current_dim !== '' ? fmtInt(e.current_dim) + ' 维' : '—') +
          ' · 索引 ' + (e.index_dim !== undefined && e.index_dim !== null && e.index_dim !== '' ? fmtInt(e.index_dim) + ' 维' : '—');
      } else if (embedStatus === 'rebuilding') {
        embPct = prog.pct === null ? 0 : prog.pct;
        embCenter = prog.pct === null ? '重建中' : (Math.round(prog.pct) + '%');
        embSub = prog.hasProgress ? prog.text : '正在重建索引';
      } else if (embedStatus === 'failed') {
        embPct = prog.pct === null ? 0 : prog.pct;
        embCenter = '失败';
        embSub = prog.hasProgress ? ('失败于 ' + prog.text) : '最近错误已记录 · 支持断点续跑';
      } else {
        embPct = null;
        embCenter = '—';
        embSub = '状态未知';
      }
    }
    var embTip = stripEmbeddingTip(ctx);

    // 索引健康
    var issues = st.indexIssues;
    var idxCenter = issues === null ? '—' : (issues === 0 ? '100%' : fmtInt(issues));
    var idxLabel = issues === null ? '索引健康' : (issues === 0 ? '索引健康' : '索引待处理');
    var idxTone = issues === null ? 'slate' : (issues === 0 ? 'emerald' : (issues > 10 ? 'rose' : 'amber'));
    var idxPct = issues === null ? null : (issues === 0 ? 100 : 0);
    var idxTip = tipSpec('索引健康', 'storage.index.dirty / stale',
      ['dirty = 待重新索引的知识数；stale = 待清理的旧索引项。',
        '两者均为 0 时视为健康；否则按待处理数量显示。',
        '当前：dirty ' + fmtInt(st.dirty) + ' · stale ' + fmtInt(st.stale) + '。',
        '最近对账：' + fmtTime(st.index.last_reconcile_at)],
      '索引状态行包含知识 ID / 指纹 / 错误，不含正文。');

    // 统计格
    var dbTip = tipSpec('SQLite 数据库', 'storage.db',
      ['数据库文件大小；WAL 是预写日志；freelist 为空闲页。',
        '当前：' + fmtBytes(st.dbSize) + '；WAL ' + fmtBytes(st.dbWal) + '；SHM ' + fmtBytes(st.dbShm) + '；freelist ' + fmtBytes(st.dbFree) + '。',
        '后端：' + (str(st.db.backend) || '—') + '；路径：' + (str(st.db.path) || '—'),
        'VACUUM 需停服执行 sean maintenance db vacuum。'],
      '大小超过 100 MB 标记为需关注，超过 512 MB 标记为严重。');
    var ldbTip = tipSpec('LanceDB 派生索引', 'storage.lancedb',
      ['LanceDB 是派生索引，不纳入数据库备份。',
        '版本数 / fragments 持续增长时由 lance_maintenance 周期任务 optimize / cleanup 回收。',
        '版本 ' + fmtInt(st.ldbVersion) + ' · 行 ' + fmtInt(st.ldbRows) + ' · 删除行 ' + fmtInt(st.ldbDeleted) + ' · fragments ' + fmtInt(st.ldbFragments) + '（small ' + fmtInt(st.ldbSmall) + '）· 大小 ' + fmtBytes(st.ldbTotal) + '。',
        'FTS：' + (st.lancedb.fts_ready === true ? '就绪' : (st.lancedb.fts_ready === false ? '未就绪' : '—')) + ' · 索引：' + (Array.isArray(st.lancedb.indices) && st.lancedb.indices.length ? st.lancedb.indices.map(function (x) { return str(x); }).join('、') : '无')],
      '体积超过 1 GB、版本数超过 1,000 或删除行超过 1,000 标记为严重。');
    var backupTotalTip = tipSpec('备份总量', 'storage.backups.total_bytes',
      ['sean-*.db.gz 备份文件的总大小。',
        'backup_max_total_mb = 0 表示不限；>0 时按总量从最旧开始裁剪。',
        '当前 ' + fmtInt(st.backupCount) + ' 份 / 保留上限 ' + (st.backupKeep === null ? '—' : fmtInt(st.backupKeep)) + ' 份 · 总量上限 ' + backupMaxText + '。',
        '最近成功备份：' + fmtTime(st.backups.last_success_at)],
      '份数超过保留上限或总量超过上限标记为严重；总量超过 1.5 GB 标记为需关注。');
    var schedTip = tipSpec('调度队列', 'storage.scheduler',
      ['周期任务应每类恰好 1 条 pending 链；终态行只统计一次性任务，按 scheduler_retention_days 清理。',
        'scheduler_run 保存逐次运行历史，按 scheduler_run_retention_days 清理。',
        '当前 pending ' + fmtInt(st.pending) + ' · running ' + fmtInt(st.running) + ' · 终态 ' + fmtInt(st.terminalRows) + ' 行。',
        'pending 链：' + (st.chainEntries.length ? st.chainEntries.map(function (x) { return x.key + ' ' + fmtInt(x.count); }).join(' · ') : '暂无')],
      '存在 >1 的 pending 链标记为严重；pending 超过 50 或终态行超过 50,000 标记为需关注。');

    var miniRings = el('div', { class: 'mon-mini-rings', id: 'monitor-system' },
      miniGauge(ctx, {
        key: 'mini-backup', pct: backupPct, tone: backupRingTone, center: backupCenter,
        label: '备份份数', sub: backupSub, tip: backupTip
      }),
      miniGauge(ctx, {
        key: 'mini-embedding', pct: embPct, tone: embRingTone, center: embCenter,
        label: 'Embedding 基线', sub: embSub, tip: embTip
      }),
      miniGauge(ctx, {
        key: 'mini-index', pct: idxPct, tone: idxTone, center: idxCenter,
        label: idxLabel, sub: 'dirty ' + fmtInt(st.dirty) + ' · stale ' + fmtInt(st.stale), tip: idxTip
      }));

    var stats = el('div', { class: 'mon-stats' },
      statCell(ctx, {
        key: 'stat-sqlite', label: 'SQLite 数据库', value: fmtBytes(st.dbSize),
        sub: 'WAL ' + fmtBytes(st.dbWal) + ' · 空闲页 ' + fmtBytes(st.dbFree), tone: dbTone, tip: dbTip
      }),
      statCell(ctx, {
        key: 'stat-lancedb', label: 'LanceDB 派生索引', value: fmtBytes(st.ldbTotal),
        sub: fmtInt(st.ldbVersion) + ' 版本 · ' + fmtInt(st.ldbFragments) + ' fragments', tone: ldbTone, tip: ldbTip
      }),
      statCell(ctx, {
        key: 'stat-backup-total', label: '备份总量', value: fmtBytes(st.backupTotal),
        sub: fmtInt(st.backupCount) + ' 份 · 上限 ' + (st.backupMaxMb === null ? '—' : (st.backupMaxMb === 0 ? '不限' : fmtInt(st.backupMaxMb) + ' MB')),
        tone: backupTone, tip: backupTotalTip
      }),
      statCell(ctx, {
        key: 'stat-scheduler', label: '调度队列',
        value: st.pending === null ? '—' : (fmtInt(st.pending) + ' pending'),
        sub: '终态 ' + fmtInt(st.terminalRows) + ' 行 · running ' + fmtInt(st.running), tone: schedTone, tip: schedTip
      }));

    var warnList = null;
    if (st.warnings.length) {
      warnList = el('div', { class: 'mon-warn-list', role: 'note', 'aria-label': '存储告警' },
        el('span', { class: 'mon-warn-title' }, '需关注：'),
        st.warnings.map(function (w) {
          return el('span', { class: 'mon-warn-item is-' + w.tone }, w.text);
        }));
    }

    var lm = isObj(st.lancedb.last_maintenance) ? st.lancedb.last_maintenance : {};
    var lmAt = str(lm.at);
    var lmResult = lmAt ? (lm.ok === true ? '成功' : (lm.ok === false ? '失败' : '—')) : '暂无记录';
    var lmError = str(lm.error).trim();
    var ldbError = str(st.lancedb.error).trim();
    var foot = el('div', { class: 'mon-foot' },
      el('span', null, icon('wrench'), '最近维护 ' + (lmAt ? fmtTime(lmAt) : '—') + ' · ' + lmResult),
      el('span', null, icon('refresh'), '最近对账 ' + fmtTime(st.index.last_reconcile_at)),
      lmError ? el('span', { class: 'is-danger' }, '维护错误：' + truncate(lmError, 80)) : null,
      ldbError ? el('span', { class: 'is-danger' }, 'LanceDB 错误：' + truncate(ldbError, 80)) : null);

    return el('section', { class: 'card mon-card mon-storage-card', id: 'monitor-storage', 'aria-label': '系统与存储' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('hard-drive')),
          el('h2', null, '系统与存储'),
          storageBadge),
        (function () {
          var a = el('a', { class: 'mon-card-link' }, '最近运行', icon('chevron-right'));
          a.href = '#monitor-runs';
          return a;
        })()),
      miniRings,
      stats,
      warnList,
      foot);
  }

  function buildGateCard(ctx) {
    var gate = ctx.gate;
    var breaker = ctx.breaker;
    var budget = ctx.budget;
    var attempts = gate ? countOrNull(gate.attempts) : null;
    var failures = gate ? countOrNull(gate.failures) : null;
    var gateOpen = gate && gate.open === true;
    var threshold = gate ? numOrNull(gate.threshold) : null;
    var rate = (attempts !== null && attempts > 0) ? ((failures || 0) / attempts) : null;
    var rateText = fmtRate(rate);

    var used = budget ? countOrNull(budget.used) : null;
    var limit = budget ? countOrNull(budget.limit) : null;
    var remainingRaw = budget ? countOrNull(budget.remaining) : null;
    var remaining = remainingRaw !== null ? remainingRaw : ((limit !== null && used !== null) ? Math.max(0, limit - used) : null);
    var distillPct = (limit !== null && limit > 0 && used !== null) ? Math.min(100, Math.max(0, (used / limit) * 100)) : null;
    var tokenUsed = budget ? countOrNull(budget.tokens_used) : null;
    var tokenLimit = budget ? countOrNull(budget.token_limit) : null;
    var tokenPct = (tokenLimit !== null && tokenLimit > 0 && tokenUsed !== null) ? Math.min(100, Math.max(0, (tokenUsed / tokenLimit) * 100)) : null;
    var tokenRemainingRaw = budget ? countOrNull(budget.token_remaining) : null;
    var tokenRemaining = tokenRemainingRaw !== null ? tokenRemainingRaw : ((tokenLimit !== null && tokenUsed !== null) ? Math.max(0, tokenLimit - tokenUsed) : null);

    var gateBadge = !gate ? badge('未上报', 'neutral') : (gateOpen ? badge('已熔断', 'danger') : badge('未熔断', 'ok'));

    var gateTone;
    if (!gate) gateTone = 'slate';
    else if (gateOpen) gateTone = 'rose';
    else if (rate !== null && threshold !== null && threshold > 0 && rate >= threshold) gateTone = 'rose';
    else if (rate !== null && threshold !== null && threshold > 0 && rate > threshold / 2) gateTone = 'amber';
    else if (rate === null) gateTone = 'slate';
    else gateTone = 'emerald';

    var gateTip = tipSpec('质量门失败率', 'gate.failures / gate.attempts',
      gate ? ['failures / attempts', '= ' + fmtInt(failures) + ' / ' + fmtInt(attempts) + ' = ' + rateText,
        '达到熔断阈值时自动发布质量门强制转人工复核。',
        '当前熔断阈值 ' + formatConfidence(threshold) + '；状态：' + (gateOpen ? '已熔断' : '未熔断') + '。',
        '最近 20 次自动发布质量门结果；已落库，重启保留；reset 不清空、不解除熔断。',
        (attempts !== null && attempts <= 0 ? '当前尝试数为 0，显示 —（不显示 0%）。' : '')]
        : ['monitor.gate 未返回。'],
      '数据来源：/api/admin/monitor');

    var distillCenter = '—';
    var distillTone = 'slate';
    var distillSub = '未上报';
    if (budget) {
      if (limit === null) { distillCenter = '—'; distillSub = '上限未上报'; }
      else if (limit === 0) { distillCenter = '不限'; distillSub = '已用 ' + fmtInt(used) + ' 次 · 不限'; distillTone = 'slate'; }
      else {
        distillCenter = Math.round(distillPct) + '%';
        distillTone = distillPct >= 90 ? 'rose' : (distillPct >= 70 ? 'amber' : 'blue');
        distillSub = fmtInt(used) + ' / ' + fmtInt(limit) + ' 次';
      }
    }
    var distillTip = tipSpec('每日提炼预算', 'distill_budget.used / limit',
      budget ? ['已用 / 上限', '= ' + fmtInt(used) + ' / ' + (limit !== null && limit > 0 ? fmtInt(limit) : '不限'),
        '按成功可复用提炼计；达到上限后回退本地确定性路径。',
        '剩余 ' + fmtInt(remaining) + ' 次 · 按 UTC 日统计 · ' + (str(budget.date) || '—')]
        : ['monitor.distill_budget 未返回。'],
      '按 UTC 日统计；达到上限后蒸馏 / 维护回退本地确定性路径。');

    var tokenCenter = '—';
    var tokenTone = 'slate';
    var tokenSub = '未上报';
    if (budget) {
      if (tokenLimit === null) { tokenCenter = '—'; tokenSub = '上限未上报'; }
      else if (tokenLimit === 0) { tokenCenter = '不限'; tokenSub = '已用 ' + fmtCompact(tokenUsed) + ' · 不限'; tokenTone = 'slate'; }
      else {
        tokenCenter = Math.round(tokenPct) + '%';
        tokenTone = tokenPct >= 90 ? 'rose' : (tokenPct >= 70 ? 'amber' : 'blue');
        tokenSub = fmtCompact(tokenUsed) + ' / ' + fmtCompact(tokenLimit);
      }
    }
    var tokenTip = tipSpec('每日 Token 预算', 'distill_budget.tokens_used / token_limit',
      budget ? ['已用 / 上限', '= ' + fmtInt(tokenUsed) + ' / ' + (tokenLimit !== null && tokenLimit > 0 ? fmtInt(tokenLimit) : '不限'),
        '统计全部 LLM 调用；缓存命中不计 provider token。',
        '当前缓存命中 ' + fmtInt(budget.cache_hits) + ' 次 · 失败 ' + fmtInt(budget.failures) + ' 次 · 重试 ' + fmtInt(budget.retries) + ' 次。']
        : ['monitor.distill_budget 未返回。'],
      '按 UTC 日统计 · 剩余 ' + fmtInt(tokenRemaining) + ' tokens');

    var miniRings = el('div', { class: 'mon-mini-rings' },
      miniGauge(ctx, {
        key: 'mini-gate', pct: rate === null ? null : Math.min(100, rate * 100), tone: gateTone,
        center: rate === null ? '—' : rateText,
        label: '质量门失败率', sub: '失败 ' + fmtInt(failures) + ' / 尝试 ' + fmtInt(attempts), tip: gateTip
      }),
      miniGauge(ctx, {
        key: 'mini-distill', pct: distillPct, tone: distillTone, center: distillCenter,
        label: '每日提炼', sub: distillSub, tip: distillTip
      }),
      miniGauge(ctx, {
        key: 'mini-token', pct: tokenPct, tone: tokenTone, center: tokenCenter,
        label: '每日 Token', sub: tokenSub, tip: tokenTip
      }));

    // 会话断路器
    var bEnabled = breaker ? breaker.enabled !== false : null;
    var bThreshold = breaker ? countOrNull(breaker.threshold) : null;
    var bWindow = breaker ? countOrNull(breaker.window_minutes) : null;
    var bCooldown = breaker ? countOrNull(breaker.cooldown_minutes) : null;
    var bOpen = breaker ? countOrNull(breaker.open_sessions) : null;
    var bTracked = breaker ? countOrNull(breaker.tracked_sessions) : null;
    var bSessions = breaker && Array.isArray(breaker.sessions) ? breaker.sessions : [];
    var bOpenIds = [];
    bSessions.forEach(function (row) {
      if (isObj(row) && row.open === true && str(row.session_id)) bOpenIds.push(str(row.session_id));
    });
    var breakerTone = bOpen !== null && bOpen > 0 ? 'warn' : '';
    var breakerTip = tipSpec('会话自动发布断路器', 'auto_publish_breaker',
      breaker ? ['按 session 统计坏事件；达到阈值后该 session 的自动发布暂存 provisional 并转人工复核。',
        '打开 ' + fmtInt(bOpen) + ' / 跟踪 ' + fmtInt(bTracked) + ' 个 session；阈值 ' + fmtInt(bThreshold) + ' 次 / 窗口 ' + fmtInt(bWindow) + ' 分钟；冷却 ' + fmtInt(bCooldown) + ' 分钟。',
        '状态：' + (bEnabled ? '已启用' : '已停用') + '。',
        (bOpenIds.length ? '已熔断 session（' + bOpenIds.length + '）：' + truncate(bOpenIds.join('、'), 160) : '当前没有 session 处于熔断状态；会话级滑动窗口按 session 隔离。')]
        : ['monitor.auto_publish_breaker 未返回。'],
      '会话自动发布断路器与全局质量门熔断相互独立。');

    var stats = el('div', { class: 'mon-stats mon-stats-3' },
      statCell(ctx, {
        key: 'stat-threshold', label: '熔断阈值', value: gate && threshold !== null ? formatConfidence(threshold) : '—',
        sub: '当前失败率 ' + rateText,
        tip: tipSpec('熔断阈值', 'gate.threshold',
          ['自动发布质量门失败率达到该值时熔断，强制转人工复核。',
            '当前失败率 ' + rateText + '；熔断阈值 ' + formatConfidence(threshold) + '。',
            '状态：' + (gate ? (gateOpen ? '已熔断' : '未熔断') : '未上报')],
          '数据来源：/api/admin/monitor')
      }),
      statCell(ctx, {
        key: 'stat-breaker', label: '会话断路器',
        value: breaker ? (fmtInt(bOpen) + ' / ' + fmtInt(bTracked)) : '—',
        sub: breaker ? ('打开 / 跟踪 · 阈值 ' + fmtInt(bThreshold) + ' 次 / ' + fmtInt(bWindow) + ' 分钟') : '未上报',
        tone: breakerTone, tip: breakerTip
      }),
      statCell(ctx, {
        key: 'stat-remaining', label: '今日剩余提炼',
        value: budget ? (limit !== null && limit > 0 ? fmtInt(remaining) : (limit === 0 ? '不限' : fmtInt(remaining))) : '—',
        sub: budget ? (limit !== null && limit > 0 ? ('已用 ' + fmtInt(used) + ' · 上限 ' + fmtInt(limit)) : ('已用 ' + fmtInt(used) + ' 次 · 上限不限')) : '未上报',
        tip: tipSpec('今日剩余提炼', 'distill_budget.remaining',
          ['每日提炼次数上限 - 已用；按 UTC 日统计。',
            '已用 ' + fmtInt(used) + ' / 上限 ' + (limit === 0 ? '不限' : fmtInt(limit)) + ' · 剩余 ' + fmtInt(remaining) + ' 次。',
            '达到上限后蒸馏 / 维护回退本地确定性路径。'],
          '日期 ' + (budget ? (str(budget.date) || '—') : '—'))
      }));

    var extraNotes = [];
    if (breaker) {
      if (!bEnabled) {
        extraNotes.push(el('p', { class: 'mon-note is-warn' }, '会话自动发布断路器已停用：不统计坏事件，也不拦截自动发布。'));
      } else if (bOpenIds.length) {
        extraNotes.push(el('p', { class: 'mon-note is-warn' }, '已熔断 session：' + truncate(bOpenIds.join('、'), 160) + '（' + bOpenIds.length + ' 个）；冷却结束前自动发布候选转人工复核。'));
      }
    }

    var foot = el('div', { class: 'mon-foot' },
      el('span', null, icon('info'), '预算按 UTC 日统计；达到上限后回退本地确定性路径，冲突裁决 fail-closed。'));

    // 预算与限额明细（折叠）：保留旧预算卡与质量门卡的全部计数 / 口径；
    // 与脚注同排（默认收起），避免为折叠入口额外占一行高度。
    foot.appendChild(buildBudgetDetails(ctx, {
      gate: gate, gateOpen: gateOpen, attempts: attempts, failures: failures, rateText: rateText, threshold: threshold,
      breaker: breaker, bEnabled: bEnabled, bThreshold: bThreshold, bWindow: bWindow, bCooldown: bCooldown,
      bOpen: bOpen, bTracked: bTracked, bOpenIds: bOpenIds
    }));

    return el('section', { class: 'card mon-card mon-gate-card', id: 'monitor-gate', 'aria-label': '质量门与预算' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('shield')),
          el('h2', null, '质量门与预算'),
          gateBadge),
        (function () {
          var a = el('a', { class: 'mon-card-link' }, '调整上限', icon('chevron-right'));
          a.href = '#config';
          a.setAttribute('data-config-tab', 'search');
          return a;
        })()),
      miniRings,
      stats,
      extraNotes,
      foot);
  }

  function scopeBudgetLines(scopeMap, kind) {
    if (!isObj(scopeMap)) return [];
    var lines = [];
    Object.keys(scopeMap).sort().forEach(function (name) {
      var row = isObj(scopeMap[name]) ? scopeMap[name] : {};
      var used = countOr(row.used, 0);
      var limit = countOr(row.limit, 0);
      lines.push(kind + ' ' + name + '：已用 ' + fmtInt(used) + ' / ' + (limit > 0 ? fmtInt(limit) + ' 次' : '不限'));
    });
    return lines;
  }

  function tokenScopeLines(scopeMap, kind) {
    if (!isObj(scopeMap)) return [];
    var lines = [];
    Object.keys(scopeMap).sort().forEach(function (name) {
      var row = isObj(scopeMap[name]) ? scopeMap[name] : {};
      var used = countOr(row.tokens_used, 0);
      var limit = countOr(row.token_limit, 0);
      lines.push(kind + ' ' + name + '：已用 ' + fmtInt(used) + ' / ' + (limit > 0 ? fmtInt(limit) + ' tokens' : '不限'));
    });
    return lines;
  }

  function buildBudgetDetails(ctx, info) {
    var budget = ctx.budget;
    var det = el('details', { class: 'mon-det mon-det-foot', id: 'monitor-budget', 'data-details-key': 'budget-details' });
    det.appendChild(el('summary', null, '预算与限额明细'));
    var list = el('ul', { class: 'mon-def-list' });
    function li(text) { if (text) list.appendChild(el('li', null, text)); }

    if (budget) {
      li('提炼次数：已用 ' + fmtInt(budget.used) + ' / 上限 ' + (countOrNull(budget.limit) === 0 ? '不限' : fmtInt(budget.limit)) + ' 次，剩余 ' + fmtInt(budget.remaining) + ' 次 · 日期 ' + (str(budget.date) || '—') + '（UTC 日）。');
      li('Token：已用 ' + fmtInt(budget.tokens_used) + ' / 上限 ' + (countOrNull(budget.token_limit) === 0 ? '不限' : fmtInt(budget.token_limit)) + '，剩余 ' + fmtInt(budget.token_remaining) + ' · 估算 token ' + fmtInt(budget.tokens_estimated) + '。');
      var callLine = 'LLM 尝试 ' + fmtInt(budget.attempts) + ' 次 · 失败 ' + fmtInt(budget.failures) + ' 次 · 重试 ' + fmtInt(budget.retries) + ' 次 · 缓存命中 ' + fmtInt(budget.cache_hits) + ' 次';
      if (countOr(budget.llm_call_limit, 0) > 0) callLine += ' · 调用上限 ' + fmtInt(budget.llm_call_limit) + ' 次/日';
      li(callLine + '。');
      var scopeLines = scopeBudgetLines(budget.project_limits, '项目').concat(scopeBudgetLines(budget.domain_limits, '知识域'));
      scopeLines = scopeLines.concat(tokenScopeLines(budget.project_token_limits, '项目 token'), tokenScopeLines(budget.domain_token_limits, '知识域 token'));
      if (scopeLines.length) li('Scope 限额：' + scopeLines.join('；') + '。');
      li('提炼次数按成功可复用提炼计；token 统计全部 LLM 调用（蒸馏、冲突裁决、Wiki-M、taxonomy 重规划），失败/重试按返回用量或估算计入，缓存命中不计 provider token。达到任一上限后蒸馏/维护回退本地确定性路径，冲突裁决 fail-closed；按 UTC 日统计。项目/知识域限额只约束已配置的 scope，其余仅受全局上限约束。可在「配置」页动态调整，保存后即时生效。');
    } else {
      li('预算数据未上报（monitor.distill_budget 缺失）。');
    }

    var gate = info.gate;
    if (gate) {
      li('质量门：失败 ' + fmtInt(info.failures) + ' / 尝试 ' + fmtInt(info.attempts) + '（失败率 ' + info.rateText + '）· 熔断阈值 ' + formatConfidence(info.threshold) + ' · 状态：' + (info.gateOpen ? '已熔断（自动发布质量门处于保护状态）' : '未熔断') + '。');
    } else {
      li('质量门数据未上报（monitor.gate 缺失）。');
    }
    if (info.breaker) {
      var bl = '会话自动发布断路器：' + (info.bEnabled ? '已启用' : '已停用') + ' · 打开 ' + fmtInt(info.bOpen) + ' / 跟踪 ' + fmtInt(info.bTracked) + ' · 阈值 ' + fmtInt(info.bThreshold) + ' 次 / 窗口 ' + fmtInt(info.bWindow) + ' 分钟 · 冷却 ' + fmtInt(info.bCooldown) + ' 分钟';
      if (info.bOpenIds.length) bl += ' · 已熔断 session：' + truncate(info.bOpenIds.join('、'), 200);
      li(bl + '。');
      if (!info.bEnabled) li('会话自动发布断路器已停用：不统计坏事件，也不拦截自动发布。');
      else if (!info.bOpenIds.length) li('当前没有 session 处于熔断状态；会话级滑动窗口按 session 隔离。');
    } else {
      li('会话自动发布断路器数据未上报（monitor.auto_publish_breaker 缺失）。');
    }

    det.appendChild(list);
    return det;
  }

  // ===========================================================================
  // 资产与队列
  // ===========================================================================
  function stackGroup(ctx, title, map, palette, opts) {
    var options = opts || {};
    var entries = mapEntries(map);
    var total = 0;
    if (isObj(map)) Object.keys(map).forEach(function (k) { total += countOr(map[k], 0); });
    var group = el('div', { class: 'mon-stack-group' });
    group.appendChild(el('div', { class: 'mon-stack-head' },
      el('div', { class: 'mon-stack-title' }, title),
      el('span', { class: 'mon-stack-total' }, '共 ' + fmtInt(total))));
    if (!entries.length) {
      group.appendChild(el('p', { class: 'mon-stack-empty' }, options.emptyText || '暂无数据。'));
      return group;
    }
    var labelFor = options.kind === 'status' ? statusLabel : function (k) { return str(k); };
    var aria = entries.map(function (e) { return labelFor(e.key) + ' ' + fmtInt(e.count); }).join('，');
    var bar = el('div', { class: 'mon-stack-bar', role: 'img', 'aria-label': title + '：' + aria });
    entries.forEach(function (e, i) {
      var tone = palette[i % palette.length];
      var pct = total > 0 ? (e.count / total) * 100 : 0;
      var seg = el('span', { class: 'mon-stack-seg mon-tone-' + tone, title: labelFor(e.key) + '：' + fmtInt(e.count) });
      seg.style.width = pct.toFixed(2) + '%';
      bar.appendChild(seg);
    });
    group.appendChild(bar);
    var legend = el('div', { class: 'mon-stack-legend' });
    entries.forEach(function (e, i) {
      var tone = palette[i % palette.length];
      legend.appendChild(el('span', { class: 'mon-legend-item', title: str(e.key) },
        el('span', { class: 'mon-legend-dot mon-tone-' + tone, 'aria-hidden': 'true' }),
        el('span', { class: 'mon-legend-label' }, labelFor(e.key)),
        el('strong', null, fmtInt(e.count))));
    });
    group.appendChild(legend);
    return group;
  }

  function buildKnowledgeCard(ctx) {
    var k = ctx.knowledge;
    var headNote = k
      ? ('总数 ' + fmtInt(k.total) + ' · 分块 ' + fmtInt(k.chunks) + ' · 证据 ' + fmtInt(k.evidence))
      : '未上报';
    var body;
    if (!k) {
      body = emptyState('暂无知识资产数据。', 'monitor.knowledge 未返回。');
    } else {
      body = [
        stackGroup(ctx, '按状态', k.by_status, STATUS_PALETTE, { kind: 'status', emptyText: '暂无知识条目。' }),
        stackGroup(ctx, '按知识域', k.by_domain, DOMAIN_PALETTE, { emptyText: '暂无知识域数据。' }),
        stackGroup(ctx, '按项目', k.by_project, PROJECT_PALETTE, { emptyText: '暂无项目数据。' })
      ];
    }
    return el('section', { class: 'card mon-card', id: 'monitor-knowledge', 'aria-label': '知识资产分布' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('layers')),
          el('h2', null, '知识资产分布')),
        el('span', { class: 'mon-head-note' }, headNote)),
      body);
  }

  function buildQueueCard(ctx) {
    var st = ctx.storage;
    var src = ctx.sources;
    var jobsMap = src && isObj(src.jobs_by_status) ? src.jobs_by_status : null;
    var docs = src ? countOrNull(src.documents) : null;

    var queueBadge;
    if (st.schedulerAvailable === false) queueBadge = badge('调度不可用', 'neutral');
    else if (st.dup) queueBadge = badge('重复周期链', 'danger');
    else if (st.hasChains) queueBadge = badge('周期单行', 'ok');
    else queueBadge = badge('暂无周期链', 'neutral');

    var importEntries = [];
    if (jobsMap) {
      JOB_ORDER.forEach(function (key) {
        if (hasOwn(jobsMap, key) && countOr(jobsMap[key], 0) > 0) importEntries.push({ key: key, count: countOr(jobsMap[key], 0) });
      });
      Object.keys(jobsMap).forEach(function (key) {
        if (JOB_ORDER.indexOf(key) === -1 && countOr(jobsMap[key], 0) > 0) importEntries.push({ key: key, count: countOr(jobsMap[key], 0) });
      });
    }
    var importBlock = el('div', { class: 'mon-qblock' },
      el('div', { class: 'mon-qblock-title' }, el('span', null, '导入任务状态'), el('span', { class: 'mon-qblock-code' }, 'jobs_by_status')),
      jobsMap
        ? (importEntries.length
          ? el('div', { class: 'mon-qchips' }, importEntries.map(function (e) {
            return el('div', { class: 'mon-qchip' + (e.key === 'failed' ? ' is-danger' : '') },
              el('span', { class: 'mon-qchip-label' }, statusLabel(e.key), el('code', null, e.key)),
              el('strong', null, fmtInt(e.count)));
          }))
          : el('p', { class: 'mon-empty-line' }, '暂无导入任务。'))
        : el('p', { class: 'mon-empty-line' }, '导入任务数据未上报。'));

    // 调度任务状态摘要（保留 jobs_by_status 的全部计数）
    var schedSummaryParts = [];
    if (jobsMap) {
      ['pending', 'running', 'done', 'failed'].forEach(function (key) {
        if (hasOwn(jobsMap, key)) schedSummaryParts.push(key + ' ' + fmtInt(jobsMap[key]));
      });
      Object.keys(jobsMap).forEach(function (key) {
        if (['pending', 'running', 'done', 'failed'].indexOf(key) === -1) schedSummaryParts.push(key + ' ' + fmtInt(jobsMap[key]));
      });
    }
    var pendingBlock = el('div', { class: 'mon-qblock' },
      el('div', { class: 'mon-qblock-title' },
        el('span', null, '调度 pending 链（按类型）'),
        el('span', { class: 'mon-qblock-code' }, st.schedulerAvailable === false ? 'scheduler.available = false' : '每个周期任务应为 1')),
      st.schedulerAvailable === false
        ? el('p', { class: 'mon-empty-line' }, '调度任务统计不可用（scheduler.available = false）。')
        : (st.hasChains
          ? el('div', { class: 'mon-pending-grid' }, st.chainEntries.map(function (e) {
            var cls = e.count > 1 ? ' is-danger' : (e.count === 0 ? ' is-warn' : '');
            return el('div', {
              class: 'mon-pending-chip' + cls,
              title: e.key + '：' + fmtInt(e.count) + ' 条 pending 链' + (e.count > 1 ? '（重复）' : (e.count === 0 ? '（缺失）' : ''))
            },
              el('code', null, e.key),
              el('strong', null, fmtInt(e.count)));
          }))
          : el('p', { class: 'mon-empty-line' }, '暂无调度 pending 链。')),
      schedSummaryParts.length ? el('div', { class: 'mon-qsummary' }, '调度任务状态：' + schedSummaryParts.join(' · ')) : null);

    var link = el('a', { class: 'mon-card-link' }, '最近运行', icon('chevron-right'));
    link.href = '#monitor-runs';
    return el('section', { class: 'card mon-card', id: 'monitor-queue', 'aria-label': '任务与队列' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('list')),
          el('h2', null, '任务与队列'),
          queueBadge),
        el('span', { class: 'mon-head-note' }, '资料 ' + fmtInt(docs) + ' 份')),
      importBlock,
      pendingBlock,
      el('div', { class: 'mon-foot' },
        el('span', null, icon('info'), '周期任务单行保活；一次性任务终态按 scheduler_retention_days 清理。'),
        link));
  }

  function buildAssets(ctx) {
    return el('div', { class: 'mon-cols mon-cols-assets' }, buildKnowledgeCard(ctx), buildQueueCard(ctx));
  }

  // ===========================================================================
  // 治理与实验
  // ===========================================================================
  function chip(ctx, code, value, label, tone) {
    return el('span', { class: 'mon-chip' + (tone ? ' tone-' + tone : '') },
      el('code', null, code),
      el('strong', null, value),
      label ? el('span', { class: 'mon-chip-label' }, label) : null);
  }

  function metricTile(ctx, o) {
    return el('div', { class: 'mon-metric' + (o.tone ? ' is-' + o.tone : '') },
      el('span', { class: 'mon-metric-label' },
        el('span', null, o.label),
        o.code ? el('code', null, o.code) : null,
        o.tip ? tipButton(ctx.tips, o.key, o.tip, o.label) : null),
      el('strong', { class: 'mon-metric-value' }, o.value),
      el('span', { class: 'mon-metric-sub' }, o.sub));
  }

  function buildErrorCitation(ctx) {
    var fb = ctx.feedback;
    var ec = fb && isObj(fb.error_citation) ? fb.error_citation : null;
    var block = el('div', { class: 'mon-block', id: 'monitor-error-citation' },
      el('h3', { class: 'mon-subhead' }, '人工错误引用复核（error_citation_rate）'));
    if (!ec) {
      block.appendChild(el('p', { class: 'mon-ao' }, '尚未接入人工复核数据；提交复核后，此处显示 reviewed adopted 项、错误引用率与 on/off 分组。'));
    } else {
      var by = isObj(ec.by_activation_enabled) ? ec.by_activation_enabled : {};
      var on = isObj(by.on) ? by.on : {};
      var off = isObj(by.off) ? by.off : {};
      var ecTip = function (title, code, num, den, label) {
        return tipSpec(title, code,
          ['errors / reviewed_adopted_items',
            '= ' + fmtInt(num) + ' / ' + fmtInt(den) + ' = ' + fmtPercentOf(num, den),
            '只复核 verdict=adopted 的返回项；同一 (search_id, knowledge_id) 只要有任一条非 correct 复核即计为错误。',
            (den !== null && den <= 0 ? '当前分母为 0，显示 —（不显示 0%）。' : '')],
          '近 ' + (fb && fb.window_days !== undefined ? fb.window_days : 30) + ' 天 · ' + label);
      };
      block.appendChild(el('div', { class: 'mon-metric-grid mon-metric-grid-3' },
        metricTile(ctx, {
          key: 'ec-overall', label: '错误引用率', code: 'error_citation_rate',
          value: fmtRate(ec.error_citation_rate),
          sub: '错误 ' + fmtInt(ec.errors) + ' / 已复核 adopted ' + fmtInt(ec.reviewed_adopted_items),
          tone: 'danger',
          tip: ecTip('错误引用率', 'feedback.error_citation.error_citation_rate', ec.errors, ec.reviewed_adopted_items, '全部臂')
        }),
        metricTile(ctx, {
          key: 'ec-on', label: 'on 臂错误引用率', code: 'by_activation_enabled.on',
          value: fmtRate(on.error_citation_rate),
          sub: '错误 ' + fmtInt(on.errors) + ' / 已复核 ' + fmtInt(on.reviewed_adopted_items),
          tone: 'info',
          tip: ecTip('on 臂错误引用率', 'feedback.error_citation.by_activation_enabled.on', on.errors, on.reviewed_adopted_items, 'activation_enabled=on')
        }),
        metricTile(ctx, {
          key: 'ec-off', label: 'off 臂错误引用率', code: 'by_activation_enabled.off',
          value: fmtRate(off.error_citation_rate),
          sub: '错误 ' + fmtInt(off.errors) + ' / 已复核 ' + fmtInt(off.reviewed_adopted_items),
          tone: 'info',
          tip: ecTip('off 臂错误引用率', 'feedback.error_citation.by_activation_enabled.off', off.errors, off.reviewed_adopted_items, 'activation_enabled=off')
        })));
      block.appendChild(el('p', { class: 'mon-ao' }, '口径：只复核 verdict=adopted 的返回项；同一 (search_id, knowledge_id) 只要有任一条非 correct 复核即计为错误；样本不足时仅作参考，不用 rejection_rate 代替。'));
    }
    block.appendChild(buildReviewForm(ctx));
    return block;
  }

  function buildReviewForm(ctx) {
    var form = el('form', { class: 'form monitor-error-form mon-review-form', id: 'error-citation-form', novalidate: true });
    var searchID = el('input', { id: 'ec-search-id', type: 'text', placeholder: 'srch_…', autocomplete: 'off', spellcheck: 'false', 'aria-required': 'true' });
    var knowledgeID = el('input', { id: 'ec-knowledge-id', type: 'text', placeholder: 'k_…', autocomplete: 'off', spellcheck: 'false', 'aria-required': 'true' });
    var reviewer = el('input', { id: 'ec-reviewer', type: 'text', placeholder: '复核人（不能是反馈提交者）', autocomplete: 'off', 'aria-required': 'true' });
    var verdict = el('select', { id: 'ec-verdict' },
      el('option', { value: 'correct' }, 'correct · 正确'),
      el('option', { value: 'wrong' }, 'wrong · 错误'),
      el('option', { value: 'outdated' }, 'outdated · 已过期'),
      el('option', { value: 'conflict' }, 'conflict · 与权威事实冲突'),
      el('option', { value: 'irrelevant' }, 'irrelevant · 明显不适用'));
    var note = el('input', { id: 'ec-note', type: 'text', placeholder: '备注（可选）', autocomplete: 'off' });
    var err = el('p', { class: 'form-error', id: 'ec-error', role: 'alert', hidden: true });
    var submit = el('button', { class: 'btn btn-secondary btn-sm', type: 'submit' }, '提交人工复核');
    if (submitting) { submit.disabled = true; submit.textContent = '提交中…'; }
    var exportLink = el('a', { class: 'text-link mon-jsonl-link', target: '_blank', rel: 'noopener noreferrer' }, '导出复核 JSONL');
    exportLink.href = '/api/admin/error-citation/reviews?format=jsonl';

    form.appendChild(el('div', { class: 'mon-form-grid' },
      el('div', { class: 'field' }, el('label', { class: 'field-label', for: 'ec-search-id' }, 'search_id'), searchID),
      el('div', { class: 'field' }, el('label', { class: 'field-label', for: 'ec-knowledge-id' }, 'knowledge_id'), knowledgeID),
      el('div', { class: 'field' }, el('label', { class: 'field-label', for: 'ec-reviewer' }, '复核人'), reviewer),
      el('div', { class: 'field' }, el('label', { class: 'field-label', for: 'ec-verdict' }, '复核结论'), verdict)));
    form.appendChild(el('div', { class: 'field' }, el('label', { class: 'field-label', for: 'ec-note' }, '备注'), note));
    form.appendChild(err);
    form.appendChild(el('div', { class: 'form-actions mon-form-actions' }, submit, exportLink));

    form.addEventListener('submit', function (ev) {
      ev.preventDefault();
      if (submitting) return;
      var opts = ctx.opts || {};
      err.hidden = true;
      err.textContent = '';
      var payload = {
        search_id: searchID.value.trim(),
        knowledge_id: knowledgeID.value.trim(),
        reviewer: reviewer.value.trim(),
        verdict: verdict.value,
        note: note.value.trim()
      };
      if (!payload.search_id || !payload.knowledge_id || !payload.reviewer) {
        err.textContent = 'search_id、knowledge_id、reviewer 均为必填。';
        err.hidden = false;
        var first = !payload.search_id ? searchID : (!payload.knowledge_id ? knowledgeID : reviewer);
        try { first.focus(); } catch (e) { /* 忽略 */ }
        return;
      }
      submitting = true;
      submit.disabled = true;
      submit.textContent = '提交中…';
      var p;
      try {
        p = callApi(opts, '/api/admin/error-citation/reviews', { method: 'POST', json: payload });
      } catch (e) {
        p = Promise.reject(e);
      }
      Promise.resolve(p).then(function () {
        submitting = false;
        showToast(opts, '已保存人工复核。', 'success');
        clearReviewForm(ctx.root);
        reloadMonitor(opts);
      }).catch(function (e) {
        submitting = false;
        var msg = (e && e.message) ? e.message : '未知错误';
        var curForm = ctx.root.querySelector('#error-citation-form');
        var curErr = curForm ? curForm.querySelector('#ec-error') : null;
        var curBtn = curForm ? curForm.querySelector('button[type="submit"]') : null;
        if (curErr) { curErr.textContent = '提交失败：' + msg; curErr.hidden = false; }
        else { err.textContent = '提交失败：' + msg; err.hidden = false; }
        if (curBtn) { curBtn.disabled = false; curBtn.textContent = '提交人工复核'; }
        else { submit.disabled = false; submit.textContent = '提交人工复核'; }
      });
    });
    return form;
  }

  function clearReviewForm(root) {
    if (!root) return;
    var form = root.querySelector('#error-citation-form');
    if (!form) return;
    ['ec-search-id', 'ec-knowledge-id', 'ec-note'].forEach(function (id) {
      var f = form.querySelector('#' + id);
      if (f) f.value = '';
    });
    var err = form.querySelector('#ec-error');
    if (err) { err.textContent = ''; err.hidden = true; }
  }

  function buildFeedbackArms(ctx) {
    var fb = ctx.feedback;
    var by = fb && isObj(fb.by_activation_enabled) ? fb.by_activation_enabled : null;
    if (!by) return null;
    function armRow(arm) {
      var a = isObj(by[arm]) ? by[arm] : {};
      var returned = countOr(a.returned_items, 0);
      var adopted = countOr(a.adopted, 0);
      var rejected = countOr(a.rejected, 0);
      var unused = countOr(a.unused, 0);
      var ao = countOr(a.activation_only_items, 0);
      var aoAdopted = countOr(a.activation_only_adopted, 0);
      var noiseNum = Math.max(0, ao - aoAdopted);
      var noiseText = ao > 0 ? fmtRate(ringRate(a.noise_rate, noiseNum, ao)) : '—';
      var noiseSub = ao > 0 ? ('未采纳 ' + fmtInt(noiseNum) + ' / 浮出 ' + fmtInt(ao)) : '无激活浮出项';
      var tr = el('tr', null,
        cell('臂', badge(arm === 'on' ? 'on' : 'off', arm === 'on' ? 'ok' : 'neutral'), el('span', { class: 'mon-arm-label' }, arm === 'on' ? '激活开启' : '激活关闭')),
        cell('检索', fmtInt(a.searches_total) + ' · 已反馈 ' + fmtInt(a.searches_with_feedback)),
        cell('返回项', fmtInt(returned)),
        cell('采纳 / 拒绝 / 未采纳', fmtInt(adopted) + ' / ' + fmtInt(rejected) + ' / ' + fmtInt(unused)),
        cell('采纳率', fmtRate(ringRate(a.adoption_rate, adopted, returned))),
        cell('噪声率', noiseText, el('span', { class: 'mon-cell-sub' }, noiseSub)));
      return tr;
    }
    return el('div', { class: 'mon-block', id: 'monitor-feedback-arms' },
      el('h3', { class: 'mon-subhead' }, '按 activation_enabled 分组（SNN A/B 对照）'),
      el('p', { class: 'mon-ao' }, '服务端按 session（无 session 时为 api_key + UTC 日期）hash 分配实验臂；调用方不能自选。在线实验开启时按 experiment 校验；本表按实际生效的 activation_enabled 统计。'),
      buildTable(['臂', '检索', '返回项', '采纳 / 拒绝 / 未采纳', '采纳率', '噪声率'], [armRow('on'), armRow('off')], 'mon-arms-table'));
  }

  function buildFeedbackDefinitions(ctx) {
    var fb = ctx.feedback;
    var det = el('details', { class: 'mon-det', 'data-details-key': 'feedback-defs' });
    det.appendChild(el('summary', null, '定义与统计口径'));
    det.appendChild(el('ul', { class: 'mon-def-list' },
      el('li', null, '采纳 = Agent 通过 search_feedback 显式标记 adopted；rejected = 明确判为错误/不相关；unused = 返回但未采用（未在 items 中列出的返回项默认按 unused 记）。task_outcome ∈ success | partial | failed | unknown。'),
      el('li', null, '采纳率 = adopted / 已反馈检索的返回项总数；噪声率 = 激活浮出项中未采纳（rejected+unused）的占比；无激活浮出项时显示 —；明确拒绝率 = rejected / 返回项总数。'),
      el('li', null, '只统计已提交反馈的检索（最近 30 天 UTC）；未反馈的检索不计入采纳/噪声率分母，但计入总检索数用于反馈覆盖率。属于自选样本、非随机对照。'),
      el('li', null, '错误引用率 = 人工复核为非 correct 的 adopted 项 / 已复核 adopted 项；只复核 adopted，按 activation_enabled=on/off 分层，不能以明确拒绝率 rejection_rate 代替。'),
      el('li', null, '如何产生反馈：search_knowledge 的返回含 search_id；Agent 调用 MCP 工具 search_feedback（或 POST /api/search/feedback）提交 search_id + task_outcome + items[{knowledge_id, verdict}]。')));
    if (fb && str(fb.since)) {
      det.appendChild(el('p', { class: 'mon-since' }, '统计窗口：最近 ' + (fb.window_days !== undefined && fb.window_days !== null ? str(fb.window_days) : '30') + ' 天（UTC），起点 ' + fmtTime(fb.since)));
    }
    return det;
  }

  function buildFeedbackCard(ctx) {
    var fb = ctx.feedback;
    var days = fb && fb.window_days !== undefined && fb.window_days !== null ? fb.window_days : 30;
    var card = el('section', { class: 'card mon-card', id: 'monitor-feedback', 'aria-label': '检索采纳反馈' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('flask')),
          el('h2', null, '检索采纳与噪声'),
          badge('近 ' + days + ' 天', 'info')),
        el('span', { class: 'mon-head-note' }, fb
          ? ('已反馈检索 ' + fmtInt(fb.searches_with_feedback) + ' / 总检索 ' + fmtInt(fb.searches_total))
          : '未上报')));

    if (!fb) {
      card.appendChild(emptyState('暂无反馈数据', 'monitor.feedback 未返回；请稍后刷新。'));
      card.appendChild(buildErrorCitation(ctx));
      card.appendChild(buildFeedbackDefinitions(ctx));
      return card;
    }

    var withFb = countOr(fb.searches_with_feedback, 0);
    var total = countOr(fb.searches_total, 0);
    if (withFb <= 0) {
      var howHint = '如何产生反馈：search_knowledge 的返回含 search_id；Agent 调用 MCP 工具 search_feedback（或 POST /api/search/feedback）提交 search_id + task_outcome + items[{knowledge_id, verdict}]。';
      var hint = total > 0
        ? ('近 ' + days + ' 天共 ' + fmtInt(total) + ' 次检索，但尚未收到任何检索反馈。' + howHint)
        : ('近 ' + days + ' 天暂无检索记录，尚未收到任何检索反馈。' + howHint);
      card.appendChild(el('p', { class: 'mon-inline-empty', role: 'status' }, hint));
    }

    var adopted = countOr(fb.adopted, 0);
    var rejected = countOr(fb.rejected, 0);
    var unused = countOr(fb.unused, 0);
    var ao = countOr(fb.activation_only_items, 0);
    var aoAdopted = countOr(fb.activation_only_adopted, 0);
    var aoRejected = countOr(fb.activation_only_rejected, 0);
    var aoUnused = countOr(fb.activation_only_unused, 0);

    card.appendChild(el('div', { class: 'mon-chip-row', 'aria-label': '返回项计数' },
      chip(ctx, 'adopted', fmtInt(adopted), '已采纳', 'ok'),
      chip(ctx, 'rejected', fmtInt(rejected), '已拒绝', 'danger'),
      chip(ctx, 'unused', fmtInt(unused), '未采纳', 'neutral'),
      chip(ctx, 'activation_only_items', fmtInt(ao), '激活浮出', 'info')));
    card.appendChild(el('div', { class: 'mon-chip-row' },
      chip(ctx, 'returned_items', fmtInt(fb.returned_items), '返回项', 'neutral'),
      el('span', { class: 'mon-ao mon-ao-inline' }, '激活浮出项拆分：已采纳 ' + fmtInt(aoAdopted) + ' · 已拒绝 ' + fmtInt(aoRejected) + ' · 未采纳 ' + fmtInt(aoUnused) + '（activation_only 未采纳占比 = 噪声率）')));

    var outcomes = isObj(fb.task_outcomes) ? fb.task_outcomes : {};
    var outcomeDefs = [['success', '成功', 'ok'], ['partial', '部分完成', 'warn'], ['failed', '失败', 'danger'], ['unknown', '未知', 'neutral']];
    card.appendChild(el('div', { class: 'mon-block' },
      el('h3', { class: 'mon-subhead' }, '任务结果'),
      el('div', { class: 'mon-chip-row' }, outcomeDefs.map(function (o) {
        return el('span', { class: 'mon-chip tone-' + o[2], title: 'task_outcome = ' + o[0] },
          el('code', null, o[0]),
          el('strong', null, fmtInt(countOr(outcomes[o[0]], 0))),
          el('span', { class: 'mon-chip-label' }, o[1]));
      }))));

    var armsBlock = buildFeedbackArms(ctx);
    if (armsBlock) card.appendChild(armsBlock);
    card.appendChild(buildErrorCitation(ctx));
    card.appendChild(buildFeedbackDefinitions(ctx));
    return card;
  }

  function buildUsageDefinitions(ctx) {
    var u = ctx.usage;
    var wh = u && isObj(u.wiki_hint) ? u.wiki_hint : {};
    var det = el('details', { class: 'mon-det', 'data-details-key': 'usage-defs' });
    det.appendChild(el('summary', null, '指标定义与统计口径'));
    det.appendChild(el('ul', { class: 'mon-def-list' },
      el('li', null, '窗口：最近 30 天（UTC）；排除 smoke-*、selftest*、eval-* 会话（不区分大小写的前缀），与检索采纳反馈使用同一规则。'),
      el('li', null, 'search_task_coverage = 有 ≥1 次检索且 ≥1 条 turn_conclusion 的 session / 有 turn_conclusion 的 session；session_id_coverage = 非空 session_id 的检索 / 全部检索，用于衡量 session 关联缺口。'),
      el('li', null, 'search_calls_per_turn = search_event 数 / turn_conclusion 数；feedback_coverage_rate = 有 search_feedback 的 search_id 数 / 有结果的 search_id 数。'),
      el('li', null, 'Wiki-Hint 只是不可引用的概要提示，不写入 search_event；hint 不是检索，不会改变 search_task_coverage。'),
      el('li', null, 'wiki_hint_turn_coverage = 有 wiki_hint 的 (session_id, turn_id) / 通过 POST /api/agent/turn 上报的 agent_turn；平台 hook 负责上报每个 turn 作为分母。'),
      el('li', null, 'hint_to_search_rate / hint_to_adoption_rate 目前为近似归因：search_event 尚未记录 hint_id，按同 session 且事件时间在 hint 之后（检索限 30 分钟内）推断，不是精确因果；提示→采纳率分母为 hint 曝光条数（hint_count 合计）。服务端当前为 exact-first：优先 hint_id 精确关联，无精确关联时回退上述近似。'),
      el('li', null, 'knowledge_utilization_rate = 窗口内通过 search_feedback 被 adopted 的 distinct knowledge / 当前 status=active 的知识数。'),
      el('li', null, '空分母显示「—」而不是 0%；上方同时给出原始计数与分母，所有比率均可复算。')));
    if (u && str(u.window_since)) {
      det.appendChild(el('p', { class: 'mon-since' }, '统计窗口：最近 ' + (u.window_days !== undefined && u.window_days !== null ? str(u.window_days) : '30') + ' 天（UTC），起点 ' + fmtTime(u.window_since)));
    }
    if (u && wh && str(wh.attribution_mode)) {
      det.appendChild(el('p', { class: 'mon-since' }, 'Wiki-Hint 归因：' + str(wh.attribution_mode) +
        (wh.exact_attributed_turns !== undefined ? ' · 精确归因 turn ' + fmtInt(wh.exact_attributed_turns) : '') +
        (wh.approx_fallback_turns !== undefined ? ' · 近似回退 turn ' + fmtInt(wh.approx_fallback_turns) : '') +
        (wh.hint_id_linked_searches !== undefined ? ' · hint_id 关联检索 ' + fmtInt(wh.hint_id_linked_searches) : '') +
        (wh.search_lookahead_minutes !== undefined ? ' · 回退窗口 ' + fmtInt(wh.search_lookahead_minutes) + ' 分钟' : '')));
    }
    return det;
  }

  function buildUsageCard(ctx) {
    var u = ctx.usage;
    var wh = u && isObj(u.wiki_hint) ? u.wiki_hint : {};
    var days = u && u.window_days !== undefined && u.window_days !== null ? u.window_days : 30;
    var card = el('section', { class: 'card mon-card', id: 'monitor-usage', 'aria-label': 'AUC 使用率与 Wiki-Hint 指标' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('bar-chart')),
          el('h2', null, 'AUC 使用率与 Wiki-Hint'),
          badge('近 ' + days + ' 天 UTC', 'info')),
        el('span', { class: 'mon-head-note' }, u && str(u.window_since) ? ('窗口起点 ' + fmtTime(u.window_since)) : '持久事件统计')));

    if (!u || u.error) {
      card.appendChild(emptyState('暂无使用率数据', u && u.error ? ('使用率统计不可用：' + str(u.error)) : 'monitor.usage 尚未返回；请稍后刷新。'));
      card.appendChild(buildUsageDefinitions(ctx));
      return card;
    }

    var usageTip = function (title, code, lines, foot) { return tipSpec(title, code, lines, foot); };
    var sinceText = '窗口起点 ' + fmtTime(u.window_since) + ' · 近 ' + days + ' 天 UTC';

    card.appendChild(el('div', { class: 'mon-metric-grid mon-metric-grid-2' },
      metricTile(ctx, {
        key: 'auc-task-coverage', label: '任务检索覆盖率', code: 'search_task_coverage',
        value: fmtRate(u.search_task_coverage),
        sub: '有检索且有 turn 的 session ' + fmtInt(u.sessions_with_search) + ' / 有 turn 的 session ' + fmtInt(u.sessions_total),
        tip: usageTip('任务检索覆盖率', 'usage.search_task_coverage',
          ['有检索且有 turn 的 session / 有 turn 的 session',
            '= ' + fmtInt(u.sessions_with_search) + ' / ' + fmtInt(u.sessions_total) + ' = ' + fmtRate(u.search_task_coverage),
            '衡量 Agent 是否在任务中使用了记忆检索；越高越好。'],
          sinceText)
      }),
      metricTile(ctx, {
        key: 'auc-calls-per-turn', label: '每 turn 检索次数', code: 'search_calls_per_turn',
        value: fmtDecimal(u.search_calls_per_turn),
        sub: 'search_event ' + fmtInt(u.searches) + ' / turn_conclusion ' + fmtInt(u.turn_conclusions),
        tip: usageTip('每 turn 检索次数', 'usage.search_calls_per_turn',
          ['search_event 数 / turn_conclusion 数',
            '= ' + fmtInt(u.searches) + ' / ' + fmtInt(u.turn_conclusions) + ' = ' + fmtDecimal(u.search_calls_per_turn),
            '衡量每个 turn 平均发起多少次检索；仅作参考，不设方向。'],
          sinceText)
      }),
      metricTile(ctx, {
        key: 'auc-feedback-coverage', label: '反馈覆盖率', code: 'feedback_coverage_rate',
        value: fmtRate(u.feedback_coverage_rate),
        sub: '已反馈 search ' + fmtInt(u.feedback_searches) + ' / 有结果 search ' + fmtInt(u.searches_with_results),
        tip: usageTip('反馈覆盖率（AUC）', 'usage.feedback_coverage_rate',
          ['有 search_feedback 的 search_id 数 / 有结果的 search_id 数',
            '= ' + fmtInt(u.feedback_searches) + ' / ' + fmtInt(u.searches_with_results) + ' = ' + fmtRate(u.feedback_coverage_rate),
            '与上方「反馈覆盖率」口径不同：这里的分母是有结果的 search_id。'],
          sinceText)
      }),
      metricTile(ctx, {
        key: 'auc-session-coverage', label: 'session_id 覆盖率', code: 'session_id_coverage',
        value: fmtRate(u.session_id_coverage),
        sub: '带 session 检索 ' + fmtInt(u.searches_with_session) + ' / 全部检索 ' + fmtInt(u.searches),
        tip: usageTip('session_id 覆盖率', 'usage.session_id_coverage',
          ['非空 session_id 的检索 / 全部检索',
            '= ' + fmtInt(u.searches_with_session) + ' / ' + fmtInt(u.searches) + ' = ' + fmtRate(u.session_id_coverage),
            '用于衡量 session 关联缺口；越高越能支撑按 session 的归因与实验。'],
          sinceText)
      })));

    card.appendChild(el('div', { class: 'mon-chip-row', 'aria-label': 'AUC 使用率原始计数' },
      chip(ctx, 'turn_conclusion', fmtInt(u.turn_conclusions), null, 'neutral'),
      chip(ctx, 'search_event', fmtInt(u.searches), null, 'info'),
      chip(ctx, 'sessions_total', fmtInt(u.sessions_total), null, 'neutral'),
      chip(ctx, 'sessions_with_search', fmtInt(u.sessions_with_search), null, 'ok'),
      chip(ctx, '带 session 检索', fmtInt(u.searches_with_session), null, 'info'),
      chip(ctx, '无 session 检索', fmtInt(u.searches_without_session), null, 'warn'),
      chip(ctx, '有结果检索', fmtInt(u.searches_with_results), null, 'neutral'),
      chip(ctx, '已反馈检索', fmtInt(u.feedback_searches), null, 'ok')));

    var whBlock = el('div', { class: 'mon-block', id: 'monitor-usage-wikihint' },
      el('h3', { class: 'mon-subhead' }, 'Wiki-Hint 提示指标'));
    if (wh.error) whBlock.appendChild(el('p', { class: 'mon-alert' }, 'Wiki-Hint 指标读取失败：' + str(wh.error)));
    whBlock.appendChild(el('div', { class: 'mon-metric-grid mon-metric-grid-2' },
      metricTile(ctx, {
        key: 'wh-turn-coverage', label: '提示 turn 覆盖率', code: 'wiki_hint_turn_coverage',
        value: fmtRate(wh.wiki_hint_turn_coverage),
        sub: '有 hint 的 turn ' + fmtInt(wh.hinted_turns) + ' / agent_turn 上报 ' + fmtInt(wh.agent_turns),
        tip: usageTip('提示 turn 覆盖率', 'usage.wiki_hint.wiki_hint_turn_coverage',
          ['有 wiki_hint 的 (session_id, turn_id) / 通过 POST /api/agent/turn 上报的 agent_turn',
            '= ' + fmtInt(wh.hinted_turns) + ' / ' + fmtInt(wh.agent_turns) + ' = ' + fmtRate(wh.wiki_hint_turn_coverage),
            '平台 hook 负责上报每个 turn 作为分母。'],
          sinceText)
      }),
      metricTile(ctx, {
        key: 'wh-exposure', label: 'hint 曝光数', code: 'hint_exposure_count',
        value: fmtInt(wh.hint_exposure_count),
        sub: 'hint_event ' + fmtInt(wh.hint_events) + ' 次 · hint_count 合计',
        tip: usageTip('hint 曝光数', 'usage.wiki_hint.hint_exposure_count',
          ['hint_event 的 hint_count 合计（提示曝光条数）。',
            '当前 hint_event ' + fmtInt(wh.hint_events) + ' 次，曝光 ' + fmtInt(wh.hint_exposure_count) + ' 条。',
            '提示→采纳率的分母即本值。'],
          sinceText)
      }),
      metricTile(ctx, {
        key: 'wh-hint-search', label: '提示→检索率', code: 'hint_to_search_rate',
        value: fmtRate(wh.hint_to_search_rate),
        sub: '提示后同 session 检索的 turn ' + fmtInt(wh.hinted_turns_with_search) + ' / 有 hint 的 turn ' + fmtInt(wh.hinted_turns),
        tip: usageTip('提示→检索率', 'usage.wiki_hint.hint_to_search_rate',
          ['提示后同 session 检索的 turn / 有 hint 的 turn',
            '= ' + fmtInt(wh.hinted_turns_with_search) + ' / ' + fmtInt(wh.hinted_turns) + ' = ' + fmtRate(wh.hint_to_search_rate),
            'exact-first；无精确 hint_id 关联时回退同 session 30 分钟近似归因。'],
          sinceText)
      }),
      metricTile(ctx, {
        key: 'wh-hint-adoption', label: '提示→采纳率', code: 'hint_to_adoption_rate',
        value: fmtRate(wh.hint_to_adoption_rate),
        sub: '提示后被 adopted 的曝光 ' + fmtInt(wh.hint_adopted_exposures) + ' / 总曝光 ' + fmtInt(wh.hint_exposure_count),
        tip: usageTip('提示→采纳率', 'usage.wiki_hint.hint_to_adoption_rate',
          ['提示后被 adopted 的曝光 / 总曝光',
            '= ' + fmtInt(wh.hint_adopted_exposures) + ' / ' + fmtInt(wh.hint_exposure_count) + ' = ' + fmtRate(wh.hint_to_adoption_rate),
            'exact-first；分母为 hint 曝光条数（hint_count 合计）。'],
          sinceText)
      }),
      metricTile(ctx, {
        key: 'wh-knowledge-util', label: '知识利用率', code: 'knowledge_utilization_rate',
        value: fmtRate(wh.knowledge_utilization_rate),
        sub: 'adopted distinct knowledge ' + fmtInt(wh.adopted_knowledge) + ' / active knowledge ' + fmtInt(wh.active_knowledge),
        tip: usageTip('知识利用率', 'usage.wiki_hint.knowledge_utilization_rate',
          ['adopted distinct knowledge / active knowledge',
            '= ' + fmtInt(wh.adopted_knowledge) + ' / ' + fmtInt(wh.active_knowledge) + ' = ' + fmtRate(wh.knowledge_utilization_rate),
            '窗口内被 adopted 的 distinct knowledge 占当前 active knowledge 的比例；越高越好。'],
          sinceText)
      })));
    whBlock.appendChild(el('div', { class: 'mon-chip-row', 'aria-label': 'Wiki-Hint 原始计数' },
      chip(ctx, 'agent_turn', fmtInt(wh.agent_turns), null, 'neutral'),
      chip(ctx, 'hinted_turns', fmtInt(wh.hinted_turns), null, 'info'),
      chip(ctx, 'hint_events', fmtInt(wh.hint_events), null, 'neutral'),
      chip(ctx, 'hint_exposure_count', fmtInt(wh.hint_exposure_count), null, 'info'),
      chip(ctx, 'hinted_turns_with_search', fmtInt(wh.hinted_turns_with_search), null, 'ok'),
      chip(ctx, 'hint_adopted_exposures', fmtInt(wh.hint_adopted_exposures), null, 'ok'),
      chip(ctx, 'adopted_knowledge', fmtInt(wh.adopted_knowledge), null, 'ok'),
      chip(ctx, 'active_knowledge', fmtInt(wh.active_knowledge), null, 'neutral')));

    card.appendChild(whBlock);
    card.appendChild(buildUsageDefinitions(ctx));
    return card;
  }

  function buildActivationCard(ctx) {
    var act = ctx.activation;
    var enabled = act ? act.enabled : undefined;
    var enabledBadge = enabled === true ? badge('已启用', 'ok') : (enabled === false ? badge('已停用', 'neutral') : badge('未配置', 'neutral'));
    var guard = act ? act.self_reinforcement_guard : undefined;
    var guardBadge = guard === true ? badge('自强化保护 开启', 'ok') : (guard === false ? badge('自强化保护 关闭', 'warn') : null);
    var reach = act ? act.single_hop_reachable : undefined;
    var reachBadge = reach === true ? badge('单跳可达', 'ok') : (reach === false ? badge('单跳不可达', 'warn') : null);

    var params = [
      ['逐跳衰减 α', 'alpha', act && act.alpha !== undefined && act.alpha !== null && act.alpha !== '' ? str(act.alpha) : ''],
      ['最大跳数', 'max_hops', act && act.max_hops !== undefined && act.max_hops !== null && act.max_hops !== '' ? str(act.max_hops) : ''],
      ['激活阈值 τ_a', 'activation_threshold', act && act.activation_threshold !== undefined && act.activation_threshold !== null && act.activation_threshold !== '' ? str(act.activation_threshold) : ''],
      ['边权归一化 c', 'edge_weight_scale', act && act.edge_weight_scale !== undefined && act.edge_weight_scale !== null && act.edge_weight_scale !== '' ? str(act.edge_weight_scale) : ''],
      ['图节点', 'nodes', act && act.nodes !== undefined && act.nodes !== null && act.nodes !== '' ? fmtInt(act.nodes) : ''],
      ['图边', 'edges', act && act.edges !== undefined && act.edges !== null && act.edges !== '' ? fmtInt(act.edges) : '']
    ];

    var link = el('a', { class: 'mon-card-link' }, '调整参数', icon('chevron-right'));
    link.href = '#config';
    link.setAttribute('data-config-tab', 'search');

    var configured = act && ['enabled', 'alpha', 'max_hops', 'activation_threshold', 'edge_weight_scale', 'self_reinforcement_guard'].some(function (k) {
      return act[k] !== undefined && act[k] !== null;
    });

    var card = el('section', { class: 'card mon-card', id: 'monitor-activation', 'aria-label': 'SNN 激活层' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('cpu')),
          el('h2', null, 'SNN 激活层'),
          enabledBadge, guardBadge, reachBadge),
        link),
      el('div', { class: 'mon-act-topline' }, el('span', { class: 'mon-muted' }, '全局 global 配置')),
      el('dl', { class: 'mon-param-grid' }, params.map(function (p) {
        return el('div', { class: 'mon-param' },
          el('dt', null, p[0]),
          el('dd', null, p[2] === '' ? '—' : p[2], el('code', null, p[1])));
      })),
      (act && str(act.reachability_warning).trim())
        ? el('p', { class: 'mon-alert', role: 'status' }, '可达性提示：' + str(act.reachability_warning).trim())
        : null,
      el('p', { class: 'mon-hint' }, configured
        ? '展示全局（global）激活层配置；按项目、知识域或 API Key 的覆盖参数可在「配置」页查看。'
        : '未读取到全局激活层参数配置（可能尚未初始化）；nodes / edges 为当前激活图规模。'));
    return card;
  }

  function parseReconcileDetail(detail) {
    if (isObj(detail)) return { obj: detail, raw: null };
    if (typeof detail === 'string') {
      var t = detail.trim();
      if (!t) return { obj: null, raw: '' };
      if (t.charAt(0) === '{' || t.charAt(0) === '[') {
        try {
          var parsed = JSON.parse(t);
          if (isObj(parsed)) return { obj: parsed, raw: null };
        } catch (e) { /* 按 key=value 解析 */ }
      }
      var obj = {};
      var re = /([A-Za-z_][A-Za-z0-9_]*)=([^\s]+)/g;
      var m;
      while ((m = re.exec(t))) {
        var v = m[2];
        if (/^-?\d+(\.\d+)?$/.test(v)) obj[m[1]] = Number(v);
        else obj[m[1]] = v;
      }
      return { obj: Object.keys(obj).length ? obj : null, raw: t };
    }
    return { obj: null, raw: null };
  }

  function buildReconcileCard(ctx) {
    var rec = ctx.m.reconcile;
    var card = el('section', { class: 'card mon-card', id: 'monitor-reconcile', 'aria-label': '索引对账' });
    if (!isObj(rec)) {
      card.appendChild(el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('refresh')),
          el('h2', null, '索引对账')),
        badge('暂无记录', 'neutral')));
      card.appendChild(emptyState('尚未发现索引对账记录。', '最近审计中没有 index_reconcile 事件。'));
      return card;
    }
    var parsed = parseReconcileDetail(pick(rec, 'detail'));
    var obj = parsed.obj;
    var detailValue = pick(rec, 'detail');

    card.appendChild(el('div', { class: 'mon-head' },
      el('div', { class: 'mon-head-title' },
        el('span', { class: 'mon-head-icon' }, icon('refresh')),
        el('h2', null, '索引对账'),
        badge('最近对账已记录', 'info')),
      el('span', { class: 'mon-head-note' }, fmtTime(pick(rec, 'last_at', 'lastAt')) + ' · ' + (str(pick(rec, 'actor')) || '—'))));

    var items = [];
    if (obj) {
      if (hasOwn(obj, 'indexed') || hasOwn(obj, 'purged') || hasOwn(obj, 'cleaned')) {
        items.push({
          k: '本轮索引 / 清理',
          v: 'indexed ' + fmtInt(obj.indexed) + ' · purged ' + fmtInt(obj.purged) + (hasOwn(obj, 'cleaned') ? ' · cleaned ' + fmtInt(obj.cleaned) : '')
        });
      }
      if (hasOwn(obj, 'failed') || hasOwn(obj, 'batches') || hasOwn(obj, 'duration_ms') || hasOwn(obj, 'duration')) {
        items.push({
          k: '失败 / 批次数 / 耗时',
          v: fmtInt(obj.failed) + ' 失败 · ' + fmtInt(obj.batches) + ' 批 · ' + fmtMs(numOrNull(obj.duration_ms) !== null ? obj.duration_ms : obj.duration)
        });
      }
      if (hasOwn(obj, 'dirty') || hasOwn(obj, 'stale')) {
        items.push({ k: '索引状态', v: 'dirty ' + fmtInt(obj.dirty) + ' · stale ' + fmtInt(obj.stale) });
      }
    }
    if (items.length) {
      card.appendChild(el('div', { class: 'mon-detail-grid' }, items.map(function (it) {
        return el('div', { class: 'mon-detail-item' },
          el('span', { class: 'mon-detail-k' }, it.k),
          el('span', { class: 'mon-detail-v' }, it.v));
      })));
    } else if (parsed.raw) {
      card.appendChild(el('p', { class: 'mon-raw-text' }, parsed.raw));
    }

    if (detailValue !== undefined && detailValue !== null && detailValue !== '') {
      var det = el('details', { class: 'mon-det', 'data-details-key': 'reconcile-detail' });
      det.appendChild(el('summary', null, '查看本轮审计详情'));
      det.appendChild(el('pre', { class: 'mon-code' }, prettyJson(detailValue)));
      card.appendChild(det);
    }
    card.appendChild(el('div', { class: 'mon-foot' },
      el('span', null, icon('info'), '每轮仍写一条 index_reconcile 审计；replace_knowledge_ids 批次另写 index_replace 审计。')));
    return card;
  }

  function buildGovernance(ctx) {
    return el('div', { class: 'mon-stack' },
      el('div', { class: 'mon-cols mon-cols-governance' }, buildFeedbackCard(ctx), buildUsageCard(ctx)),
      el('div', { class: 'mon-cols mon-cols-governance2' }, buildActivationCard(ctx), buildReconcileCard(ctx)));
  }

  // ===========================================================================
  // 表格 / 调度与审计
  // ===========================================================================
  function cell(label) {
    var body = el('div', { class: 'mon-cell-body' });
    for (var i = 1; i < arguments.length; i++) append(body, arguments[i]);
    if (!body.firstChild) append(body, '—');
    return el('td', { 'data-label': label }, body);
  }

  function buildTable(columns, rows, extraClass) {
    var thead = el('thead', null, el('tr', null, columns.map(function (label) {
      return el('th', { scope: 'col' }, label);
    })));
    var tbody = el('tbody');
    rows.forEach(function (row) {
      if (row instanceof Node) { tbody.appendChild(row); return; }
      var cells = Array.isArray(row) ? row : (row && row.cells) || [];
      var tr = el('tr');
      cells.forEach(function (c) { if (c) tr.appendChild(c); });
      tbody.appendChild(tr);
    });
    return el('div', { class: 'mon-table-wrap' },
      el('table', { class: 'mon-table' + (extraClass ? ' ' + extraClass : '') }, thead, tbody));
  }

  function buildRuns(ctx) {
    var runs = ctx.storage.recentRuns;
    var rows = [];
    runs.forEach(function (run) {
      if (!isObj(run)) return;
      if (rows.length >= 100) return;
      var jobType = str(pick(run, 'job_type', 'jobType')) || '—';
      var kind = str(pick(run, 'kind'));
      var jobNode = el('code', { class: 'mono mon-run-type' }, truncate(jobType, 48));
      jobNode.setAttribute('title', jobType + (kind ? ' · ' + kind : ''));
      var jobWrap = el('span', { class: 'mon-run-job' }, jobNode);
      if (kind) jobWrap.appendChild(el('span', { class: 'mon-kind' }, kind));
      var errText = str(pick(run, 'error'));
      var errNode = errText
        ? el('span', { class: 'mono mon-run-error' }, truncate(errText, 120))
        : el('span', { class: 'muted' }, '—');
      if (errText) errNode.setAttribute('title', errText);
      rows.push([
        cell('任务类型', jobWrap),
        cell('状态', statusBadge(run.status)),
        cell('尝试', fmtInt(pick(run, 'attempt'))),
        cell('开始', el('span', { class: 'mon-nowrap' }, fmtTime(pick(run, 'started_at', 'startedAt')))),
        cell('结束', el('span', { class: 'mon-nowrap' }, fmtTime(pick(run, 'finished_at', 'finishedAt')))),
        cell('耗时', fmtMs(pick(run, 'duration_ms', 'durationMs'))),
        cell('错误', errNode)
      ]);
    });

    var RUNS_DEFAULT = 6;
    var runColumns = ['任务类型', '状态', '尝试', '开始', '结束', '耗时', '错误'];
    var body;
    if (!ctx.storage.present && !ctx.scheduler) {
      body = emptyState('调度运行历史未上报。', 'monitor.storage.scheduler.recent_runs 未返回。');
    } else if (!rows.length) {
      body = emptyState('暂无最近运行记录。', 'scheduler_run 为空，或调度运行历史尚未开启。');
    } else {
      // 默认只展示最近 6 条（与设计稿原型一致），其余收进可展开的 details；
      // details 带 data-details-key，自动刷新后展开状态不丢；展开区限高滚动，避免把 traces / 审计推远。
      var runsWrap = el('div', { id: 'monitor-recent-runs' });
      if (rows.length <= RUNS_DEFAULT) {
        runsWrap.appendChild(buildTable(runColumns, rows, 'mon-runs-table'));
      } else {
        runsWrap.appendChild(buildTable(runColumns, rows.slice(0, RUNS_DEFAULT), 'mon-runs-table'));
        var more = el('details', { class: 'mon-det mon-runs-more', 'data-details-key': 'runs-all' });
        more.appendChild(el('summary', null, '显示全部 ' + rows.length + ' 条（另有 ' + (rows.length - RUNS_DEFAULT) + ' 条）'));
        var moreScroll = el('div', { class: 'mon-runs-scroll' });
        moreScroll.appendChild(buildTable(runColumns, rows.slice(RUNS_DEFAULT), 'mon-runs-table'));
        more.appendChild(moreScroll);
        runsWrap.appendChild(more);
      }
      body = runsWrap;
    }

    var link = el('a', { class: 'mon-card-link' }, '调整保留', icon('chevron-right'));
    link.href = '#config';
    link.setAttribute('data-config-tab', 'operations');

    return el('section', { class: 'card mon-card', id: 'monitor-runs', 'aria-label': '最近运行记录' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('list')),
          el('h2', null, '最近运行记录'),
          badge(rows.length ? ('最近 ' + rows.length + ' 条') : '暂无记录', 'neutral')),
        el('span', { class: 'mon-head-note' }, rows.length > 6 ? 'scheduler_run 逐次运行历史 · 默认显示最近 6 条，可展开全部' : 'scheduler_run 逐次运行历史 · 最多展示 100 条')),
      body,
      el('div', { class: 'mon-foot' },
        el('span', null, icon('info'), '历史开关 scheduler_run_history_enabled 与保留天数 scheduler_run_retention_days 均在配置页运维配置中。'),
        link));
  }

  function buildTracesCard(ctx) {
    var act = ctx.activation;
    var traces = act && Array.isArray(act.traces) ? act.traces : [];
    var card = el('section', { class: 'card mon-card', id: 'monitor-traces', 'aria-label': '最近激活 traces' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('activity')),
          el('h2', null, '最近激活 traces')),
        el('span', { class: 'mon-head-note' }, traces.length ? ('最近 ' + traces.length + ' 条 · 按时间倒序') : '按时间倒序')));

    if (!traces.length) {
      card.appendChild(emptyState('暂无激活 traces。', 'SNN 激活层未启用，或尚未产生带激活传播的检索。'));
      return card;
    }

    var list = el('div', { class: 'mon-trace-list' });
    var count = 0;
    traces.forEach(function (t) {
      if (!isObj(t)) return;
      count += 1;
      var tid = str(pick(t, 'trace_id', 'id'));
      var query = str(pick(t, 'query'));
      var project = str(pick(t, 'project_id'));
      var domain = str(pick(t, 'knowledge_domain'));
      var paramsRaw = pick(t, 'params');
      var paramsText = str(paramsRaw);
      var durationText = fmtMs(pick(t, 'duration_ms', 'durationMs'));
      var weightRaw = pick(t, 'weight_version', 'weightVersion');
      var weightText = weightRaw === undefined || weightRaw === null || weightRaw === '' ? '—' : 'v' + str(weightRaw);

      var idNode = el('span', { class: 'mono mon-trace-id' }, truncate(tid, 28) || '—');
      if (tid) idNode.setAttribute('title', tid);
      var queryNode = el('div', { class: 'mon-trace-query' }, truncate(query, 160) || '—');
      if (query) queryNode.setAttribute('title', query);

      var meta = el('div', { class: 'mon-trace-meta' },
        el('span', null, 'Seeds ', el('strong', null, fmtInt(pick(t, 'seed_count')))),
        el('span', null, 'Lit ', el('strong', null, fmtInt(pick(t, 'lit_count')))),
        el('span', null, '路径 ', el('strong', null, fmtInt(pick(t, 'path_count')))),
        el('span', null, '权重 ', el('strong', null, weightText)));
      var scopeBits = [];
      if (project) scopeBits.push('项目 ' + project);
      if (domain) scopeBits.push('知识域 ' + domain);
      if (scopeBits.length) meta.appendChild(el('span', { class: 'mon-trace-scope' }, scopeBits.join(' · ')));
      if (paramsText) {
        var paramsNode = el('span', { class: 'mono mon-trace-params' }, truncate(paramsText, 64));
        paramsNode.setAttribute('title', paramsText);
        meta.appendChild(paramsNode);
      }

      list.appendChild(el('article', { class: 'mon-trace' },
        el('div', { class: 'mon-trace-top' },
          idNode,
          el('span', { class: 'mon-trace-time' }, fmtTime(pick(t, 'created_at', 'createdAt'))),
          el('span', { class: 'mon-trace-duration' }, durationText)),
        queryNode,
        meta));
    });
    if (!count) {
      card.appendChild(emptyState('暂无激活 traces。', 'traces 数据为空或格式无法识别。'));
      return card;
    }
    card.appendChild(list);
    return card;
  }

  function buildAuditCard(ctx) {
    var items = Array.isArray(ctx.m.recent_audit) ? ctx.m.recent_audit : [];
    var link = el('a', { class: 'mon-card-link' }, '查看全部审计', icon('chevron-right'));
    link.href = '#audit';
    var card = el('section', { class: 'card mon-card', id: 'monitor-audit', 'aria-label': '最近审计' },
      el('div', { class: 'mon-head' },
        el('div', { class: 'mon-head-title' },
          el('span', { class: 'mon-head-icon' }, icon('bell')),
          el('h2', null, '最近审计')),
        link));

    if (!items.length) {
      card.appendChild(emptyState('暂无最近审计记录。'));
      return card;
    }
    var list = el('ol', { class: 'mon-timeline' });
    items.forEach(function (item, index) {
      if (!isObj(item)) return;
      var decision = str(pick(item, 'decision')).trim();
      var dk = decision.toLowerCase();
      var dotTone = (dk === 'allow' || dk === 'allowed' || dk === 'permit') ? 'ok' : ((dk === 'deny' || dk === 'denied') ? 'danger' : 'neutral');
      var head = el('div', { class: 'mon-timeline-head' },
        el('span', { class: 'mon-timeline-action code-text' }, str(pick(item, 'action', 'event')) || '—'));
      if (decision) head.appendChild(badge(decision, dotTone === 'ok' ? 'ok' : (dotTone === 'danger' ? 'danger' : 'neutral')));
      head.appendChild(el('time', { class: 'mon-timeline-time' }, fmtTime(pick(item, 'ts', 'time', 'timestamp', 'created_at'))));

      var meta = el('div', { class: 'mon-timeline-meta' });
      var actor = str(pick(item, 'actor'));
      var actorType = str(pick(item, 'actor_type'));
      meta.appendChild(el('span', null, '操作者：' + (actor || '—') + (actorType ? '（' + actorType + '）' : '')));
      var rtype = str(pick(item, 'resource_type'));
      var rid = str(pick(item, 'resource_id'));
      if (rtype || rid) {
        meta.appendChild(el('span', { class: 'mon-sep', 'aria-hidden': 'true' }, '·'));
        meta.appendChild(el('span', null, '资源：' + (rtype || '—') + (rid ? ' ' + rid : '')));
      }
      var main = el('div', { class: 'mon-timeline-main' }, head, meta);

      var detail = pick(item, 'detail');
      if (detail !== undefined && detail !== null && detail !== '') {
        var detailStr = str(detail).trim();
        var looksJson = isObj(detail) || Array.isArray(detail) || (detailStr && (detailStr.charAt(0) === '{' || detailStr.charAt(0) === '['));
        if (looksJson) {
          var det = el('details', {
            class: 'mon-det mon-timeline-details',
            'data-details-key': 'audit-detail:' + str(pick(item, 'ts', 'time', 'timestamp', 'created_at')) + ':' + str(pick(item, 'action', 'event')) + ':' + index
          });
          det.appendChild(el('summary', null, '详情'));
          det.appendChild(el('pre', { class: 'mon-code' }, prettyJson(detail)));
          main.appendChild(det);
        } else {
          main.appendChild(el('div', { class: 'mon-timeline-detail' }, detailStr));
        }
      }
      list.appendChild(el('li', { class: 'mon-timeline-item' },
        el('span', { class: 'mon-timeline-dot tone-' + dotTone, 'aria-hidden': 'true' }),
        main));
    });
    if (!list.firstChild) {
      card.appendChild(emptyState('暂无最近审计记录。'));
      return card;
    }
    card.appendChild(list);
    return card;
  }

  function buildAuditRow(ctx) {
    return el('div', { class: 'mon-cols mon-cols-audit' }, buildTracesCard(ctx), buildAuditCard(ctx));
  }

  // ===========================================================================
  // 自动刷新状态保持
  // ===========================================================================
  function captureState(root) {
    var state = { scrollY: 0, details: {}, fields: {}, error: null, activeId: '', activeTipKey: '', selection: null };
    try { state.scrollY = window.scrollY || window.pageYOffset || 0; } catch (e) { state.scrollY = 0; }
    Array.prototype.forEach.call(root.querySelectorAll('details[data-details-key]'), function (d) {
      state.details[d.getAttribute('data-details-key')] = !!d.open;
    });
    Array.prototype.forEach.call(root.querySelectorAll('#error-citation-form input, #error-citation-form select, #error-citation-form textarea'), function (f) {
      if (f.id) state.fields[f.id] = f.value;
    });
    var errNode = root.querySelector('#ec-error');
    if (errNode) state.error = { text: errNode.textContent || '', hidden: !!errNode.hidden };
    var active = document.activeElement;
    if (active && root.contains(active)) {
      if (active.classList && active.classList.contains('mon-tip')) {
        state.activeTipKey = active.getAttribute('data-tip-key') || '';
      } else if (active.id) {
        state.activeId = active.id;
        try {
          if (typeof active.selectionStart === 'number') {
            state.selection = { start: active.selectionStart, end: active.selectionEnd, dir: active.selectionDirection || 'none' };
          }
        } catch (e) { state.selection = null; }
      }
    }
    return state;
  }

  function restoreState(root, prev) {
    // 1. <details> 展开状态
    if (prev.details) {
      var details = root.querySelectorAll('details[data-details-key]');
      Array.prototype.forEach.call(details, function (d) {
        var key = d.getAttribute('data-details-key');
        if (hasOwn(prev.details, key)) d.open = !!prev.details[key];
      });
    }
    // 2. 复核表单草稿与错误提示
    if (prev.fields) {
      Object.keys(prev.fields).forEach(function (id) {
        var f = root.querySelector('#' + id);
        if (f && 'value' in f) f.value = prev.fields[id];
      });
    }
    if (prev.error) {
      var errNode = root.querySelector('#ec-error');
      if (errNode) { errNode.textContent = prev.error.text; errNode.hidden = prev.error.hidden; }
    }
    // 3. 焦点（tooltip 触发器或表单字段）
    var target = null;
    if (prev.activeTipKey) {
      var tips = root.querySelectorAll('.mon-tip');
      Array.prototype.forEach.call(tips, function (t) {
        if (!target && t.getAttribute('data-tip-key') === prev.activeTipKey) target = t;
      });
    } else if (prev.activeId) {
      target = root.querySelector('#' + prev.activeId);
    }
    if (target && typeof target.focus === 'function') {
      try { target.focus({ preventScroll: true }); } catch (e) { try { target.focus(); } catch (e2) { /* 忽略 */ } }
      if (prev.selection && typeof target.setSelectionRange === 'function') {
        try { target.setSelectionRange(prev.selection.start, prev.selection.end, prev.selection.dir); } catch (e) { /* 忽略 */ }
      }
      if (prev.activeTipKey) showTip(target);
    }
    // 4. 滚动位置（放在焦点恢复之后，避免 focus 回滚页面）
    if (prev.scrollY > 0) {
      try { window.scrollTo(0, prev.scrollY); } catch (e) { /* 忽略 */ }
    }
    // 5. 滚动恢复后重新定位已恢复焦点的 tooltip，避免重绘瞬间滚动差异导致错位。
    if (prev.activeTipKey && target) showTip(target);
  }

  // ===========================================================================
  // 入口
  // ===========================================================================
  function render(root, m, opts) {
    if (!root) return;
    opts = isObj(opts) ? opts : {};
    ensureTooltip();
    if (resetDialogState.open) return;
    if (!isObj(m)) {
      root.replaceChildren(errorState('运行监控响应为空或格式无法识别。', opts));
      root.setAttribute('aria-busy', 'false');
      return;
    }
    var prev = captureState(root);
    hideTip();
    var tips = {};
    var ctx;
    try {
      ctx = buildContext(root, m, opts, tips);
      var nodes = [];
      if (opts.monitorError) nodes.push(errorBar(str(opts.monitorError), opts));
      if (!ctx.hideStrip) nodes.push(buildStrip(ctx));
      nodes.push(buildKpis(ctx));
      nodes.push(buildQuality(ctx));
      nodes.push(el('div', { class: 'mon-cols mon-cols-duo' }, buildStorageCard(ctx), buildGateCard(ctx)));
      nodes.push(groupHead('资产与队列', '知识分布、导入任务与调度队列'));
      nodes.push(buildAssets(ctx));
      nodes.push(groupHead('治理与实验', '检索采纳、使用率、激活参数与索引对账'));
      nodes.push(buildGovernance(ctx));
      nodes.push(groupHead('调度与审计', '最近运行、激活 traces 与审计流水'));
      nodes.push(buildRuns(ctx));
      nodes.push(buildAuditRow(ctx));

      var frag = document.createDocumentFragment();
      nodes.forEach(function (n) { if (n) append(frag, n); });
      TIP_REGISTRY = tips;
      root.replaceChildren(frag);
      root.setAttribute('aria-busy', 'false');
      restoreState(root, prev);
      updateHeadPill(ctx);
    } catch (err) {
      if (window.console && window.console.error) window.console.error('[SEAN] monitor render failed:', err);
      TIP_REGISTRY = tips;
      root.replaceChildren(errorState('运行监控渲染失败：' + ((err && err.message) || '未知错误'), opts));
      root.setAttribute('aria-busy', 'false');
      try { updateHeadPill(ctx || buildContext(root, m, opts, tips)); } catch (e2) { /* 忽略 */ }
    }
  }

  window.SeanMonitorUI = { render: render };
})();
