/* SEAN M1 管理面板逻辑 — 原生 JavaScript，无外部依赖、无构建步骤。
 *
 * 约定：
 *  - 所有服务端文本都通过 textContent / DOM 文本节点写入，绝不拼接 HTML 字符串。
 *  - 所有请求同源并携带会话 Cookie（credentials: "include"）；不向浏览器存储写入任何密钥。
 *  - 所有 ID（含 acl_policy_id）都是不透明字符串，原样透传，不做 Number 转换。
 *  - 登录态由 GET /api/admin/me 判断；401 时回到登录视图。
 */
(function () {
  'use strict';

  // ===========================================================================
  // 常量与状态
  // ===========================================================================
  var TABS = ['monitor', 'agent-guide', 'adapters', 'sources', 'api-keys', 'acls', 'knowledge', 'content', 'review', 'config', 'audit'];
  var JOB_STATUSES = { queued: 1, parsing: 1, chunking: 1, indexing: 1, ready: 1, failed: 1 };
  var TERMINAL_JOB = { ready: 1, failed: 1 };
  var POLL_INTERVAL_MS = 1500;
  var MAX_POLL_ATTEMPTS = 400; // 约 10 分钟

  var STATUS_LABEL = {
    queued: '排队中', parsing: '解析中', chunking: '分块中', indexing: '索引中', ready: '就绪', failed: '失败',
    active: '有效', disabled: '已停用', deleted: '已删除', revoked: '已吊销', expired: '已过期',
    draft: '草稿', proposed: '候选', provisional: '暂定', published: '已发布', approved: '已通过', rejected: '已拒绝',
    deprecated: '已废弃', pending: '等待中', open: '待处理', observed: '观察中',
    running: '运行中', done: '已完成', scheduled: '已调度', cancelled: '已取消', skipped: '已跳过'
  };
  var STATUS_TONE = {
    queued: 'warn', parsing: 'info', chunking: 'info', indexing: 'info', ready: 'ok', failed: 'danger',
    active: 'ok', disabled: 'neutral', deleted: 'danger', revoked: 'danger', expired: 'warn',
    draft: 'neutral', proposed: 'info', provisional: 'info', published: 'ok', approved: 'ok', rejected: 'danger',
    deprecated: 'warn', pending: 'warn', open: 'info', observed: 'info',
    running: 'info', done: 'ok', scheduled: 'info', cancelled: 'neutral', skipped: 'neutral'
  };

  // Embedding 索引重建状态（GET /api/admin/system-status 与 monitor.system.index 共用）。
  var EMBEDDING_STATUS_META = {
    ok: { label: '正常', tone: 'ok', summary: 'Embedding 索引与当前生效模型/维度一致。' },
    rebuild_required: { label: '需要重建', tone: 'warn', summary: '当前 Embedding 模型/维度与索引不一致，向量/混合检索已暂停；需停服重建索引。' },
    rebuilding: { label: '重建中', tone: 'info', summary: 'Embedding 索引正在重建；基线完成前向量/混合检索不可用。' },
    failed: { label: '重建失败', tone: 'danger', summary: 'Embedding 索引重建失败；向量/混合检索不可用，请处理后重新运行重建。' }
  };
  var EMBEDDING_PHASE_LABEL = { db: '重算 DB 向量', baseline: '重建基线索引', baseline_pending: '等待启动后基线' };
  var SYSTEM_STATUS_POLL_MS = 30000;

  var MVP_FIELDS = [
    { key: 'seed', id: 'mvp-seed', int: true },
    { key: 'version', id: 'mvp-version', int: true },
    { key: 'search_vector_weight', id: 'mvp-search-vector' },
    { key: 'search_bm25_weight', id: 'mvp-search-bm25' },
    { key: 'search_activation_weight', id: 'mvp-search-activation' },
    { key: 'confidence_publish_threshold', id: 'mvp-confidence' },
    { key: 'observation_window_hours', id: 'mvp-observation', int: true },
    { key: 'merge_window_seconds', id: 'mvp-merge-window', int: true },
    { key: 'daily_distill_limit', id: 'mvp-budget', int: true },
    { key: 'daily_token_limit', id: 'mvp-token-budget', int: true },
    { key: 'daily_llm_call_limit', id: 'mvp-llm-call-limit', int: true },
    { key: 'llm_cache_ttl_seconds', id: 'mvp-llm-cache-ttl', int: true },
    { key: 'project_daily_distill_limits', id: 'mvp-project-limits', type: 'json' },
    { key: 'domain_daily_distill_limits', id: 'mvp-domain-limits', type: 'json' },
    { key: 'project_daily_token_limits', id: 'mvp-project-token-limits', type: 'json' },
    { key: 'domain_daily_token_limits', id: 'mvp-domain-token-limits', type: 'json' },
    { key: 'circuit_breaker_failure_rate', id: 'mvp-circuit' },
    { key: 'reusable_min_confidence', id: 'mvp-reusable-min' },
    { key: 'hybrid_default_valid_days', id: 'mvp-hybrid-valid-days', int: true },
    { key: 'wiki_hint_limit', id: 'mvp-wiki-hint-limit', int: true },
    { key: 'wiki_hint_summary_chars', id: 'mvp-wiki-hint-chars', int: true },
    { key: 'auto_publish_enabled', id: 'mvp-auto-publish', type: 'checkbox' },
    { key: 'auto_publish_breaker_enabled', id: 'mvp-breaker-enabled', type: 'checkbox' },
    { key: 'auto_publish_breaker_threshold', id: 'mvp-breaker-threshold', int: true },
    { key: 'auto_publish_breaker_window_minutes', id: 'mvp-breaker-window', int: true },
    { key: 'auto_publish_breaker_cooldown_minutes', id: 'mvp-breaker-cooldown', int: true },
    { key: 'wiki_hint_enabled', id: 'mvp-wiki-hint-enabled', type: 'checkbox' }
  ];


  // 扩展设计配置组（R-03 / R-09 / Taxonomy Replan / R-12）
  var DESIGN_CONFIGS = {
    gov: {
      path: '/api/config/governance', form: 'gov-form', reload: 'gov-reload', errorId: 'gov-error', noteId: 'gov-note', label: '治理配置',
      fields: [
        { key: 'dedup_threshold', id: 'gov-dedup' },
        { key: 'conflict_similarity', id: 'gov-conflict-sim' },
        { key: 'low_confidence_threshold', id: 'gov-low-threshold', nullable: true },
        { key: 'low_confidence_factor', id: 'gov-low-factor' },
        { key: 'llm_conflict_min_confidence', id: 'gov-llm-min' },
        { key: 'expiry_review_days', id: 'gov-expiry-days', int: true },
        { key: 'llm_conflict_resolution', id: 'gov-llm-resolution', type: 'checkbox' },
        { key: 'authority_rules', id: 'gov-authority-rules', type: 'json' }
      ]
    },
    dist: {
      path: '/api/config/distill-consistency', form: 'dist-form', reload: 'dist-reload', errorId: 'dist-error', noteId: 'dist-note', label: '蒸馏一致性配置',
      fields: [
        { key: 'gap_policy', id: 'dist-gap-policy', type: 'select' },
        { key: 'gap_wait_timeout_sec', id: 'dist-gap-wait', int: true },
        { key: 'session_lease_minutes', id: 'dist-lease', int: true },
        { key: 'distill_max_retries', id: 'dist-retries', int: true }
      ]
    },
    tax: {
      path: '/api/config/taxonomy-replan', form: 'tax-form', reload: 'tax-reload', errorId: 'tax-error', noteId: 'tax-note', label: '归属重规划配置',
      fields: [
        { key: 'llm_taxonomy_replan_enabled', id: 'tax-llm-enabled', type: 'checkbox' },
        { key: 'human_override_locks', id: 'tax-human-lock', type: 'checkbox' },
        { key: 'allow_new_project', id: 'tax-allow-new-project', type: 'checkbox' },
        { key: 'allow_new_knowledge_domain', id: 'tax-allow-new-domain', type: 'checkbox' },
        { key: 'snn_relatedness_enabled', id: 'tax-snn-enabled', type: 'checkbox' },
        { key: 'min_confidence', id: 'tax-min-confidence' },
        { key: 'snn_relatedness_weight', id: 'tax-snn-weight' }
      ]
    },
    feedback: {
      path: '/api/config/activation-feedback', form: 'feedback-form', reload: 'feedback-reload', errorId: 'feedback-error', noteId: 'feedback-note', label: 'SNN 反馈学习配置',
      fields: [
        { key: 'enabled', id: 'feedback-enabled', type: 'checkbox' },
        { key: 'window_days', id: 'feedback-window-days', int: true },
        { key: 'initial_weight', id: 'feedback-initial-weight' },
        { key: 'cap', id: 'feedback-cap' },
        { key: 'delta_pos', id: 'feedback-delta-pos' },
        { key: 'neg_coeff', id: 'feedback-neg-coeff' },
        { key: 'delta_neg', id: 'feedback-delta-neg' },
        { key: 'min_adopted_per_search', id: 'feedback-min-adopted', int: true },
        { key: 'max_adopted_per_search', id: 'feedback-max-adopted', int: true },
        { key: 'session_dedupe_days', id: 'feedback-session-dedupe', int: true }
      ]
    },
    experiment: {
      path: '/api/config/experiment', form: 'experiment-form', reload: 'experiment-reload', errorId: 'experiment-error', noteId: 'experiment-note', label: '在线实验配置',
      fields: [
        { key: 'id', id: 'experiment-id', type: 'text' },
        { key: 'enabled', id: 'experiment-enabled', type: 'checkbox' },
        { key: 'scope_type', id: 'experiment-scope-type', type: 'select' },
        { key: 'scope_id', id: 'experiment-scope-id', type: 'text' },
        { key: 'salt', id: 'experiment-salt', type: 'text' },
        { key: 'start_at', id: 'experiment-start-at', type: 'text' },
        { key: 'end_at', id: 'experiment-end-at', type: 'text' },
        { key: 'ratio', id: 'experiment-ratio' }
      ]
    },
    update: {
      path: '/api/config/update-check', form: 'update-form', reload: 'update-reload', errorId: 'update-error', noteId: 'update-note', label: '更新检查配置',
      fields: [
        { key: 'enabled', id: 'update-enabled', type: 'checkbox' },
        { key: 'interval_minutes', id: 'update-interval', int: true },
        { key: 'release_api_url', id: 'update-api-url', type: 'text' },
        { key: 'token', id: 'update-token', type: 'text' }
      ]
    },
    ops: {
      path: '/api/config/operations', form: 'ops-form', reload: 'ops-reload', errorId: 'ops-error', noteId: 'ops-note', label: '运维配置',
      fields: [
        { key: 'backup_interval_hours', id: 'ops-backup-interval', int: true },
        { key: 'backup_keep', id: 'ops-backup-keep', int: true },
        { key: 'backup_max_total_mb', id: 'ops-backup-max-total', int: true, default: 0, zeroOrRange: [64, 102400] },
        { key: 'log_retention_days', id: 'ops-log-retention', int: true },
        { key: 'audit_retention_days', id: 'ops-audit-retention', int: true },
        { key: 'alert_eval_seconds', id: 'ops-alert-eval', int: true },
        { key: 'alert_webhook_url', id: 'ops-alert-webhook', type: 'text' },
        { key: 'scheduler_retention_days', id: 'ops-scheduler-retention', int: true, default: 7, min: 1, max: 365 },
        { key: 'scheduler_run_history_enabled', id: 'ops-scheduler-run-history', type: 'checkbox', default: true },
        { key: 'scheduler_run_retention_days', id: 'ops-scheduler-run-retention', int: true, default: 7, min: 1, max: 365 },
        { key: 'vector_maintenance_interval_hours', id: 'ops-vector-maint-interval', int: true, default: 1, min: 1, max: 168 },
        { key: 'vector_version_retention_hours', id: 'ops-vector-version-retention', int: true, default: 1, min: 1, max: 720 },
        { key: 'vector_maintenance_wait_seconds', id: 'ops-vector-maint-wait', int: true, default: 30, min: 5, max: 600 }
      ]
    },
    archive: {
      path: '/api/config/archive', form: 'archive-form', reload: 'archive-reload', errorId: 'archive-error', noteId: 'archive-note', label: '归档配置',
      fields: [
        { key: 'backend', id: 'archive-backend', type: 'select' },
        { key: 'oss_endpoint', id: 'archive-oss-endpoint', type: 'text' },
        { key: 'oss_bucket', id: 'archive-oss-bucket', type: 'text' },
        { key: 'oss_region', id: 'archive-oss-region', type: 'text' },
        { key: 'oss_prefix', id: 'archive-oss-prefix', type: 'text' },
        { key: 'oss_access_key_id', id: 'archive-oss-access-key-id', type: 'text' },
        { key: 'oss_access_key_secret', id: 'archive-oss-access-key-secret', type: 'text' }
      ]
    }
  };
  var WIKI_RISK_DEFAULT_CATEGORIES = ['合同', '金额', '客户承诺', '安全操作', '权限', '隐私'];

  var state = {
    me: null,
    tab: null,
    loaded: Object.create(null),
    tabLoading: Object.create(null),
    loading: Object.create(null),
    sources: [],
    keys: [],
    roleBindings: [],
    aclPolicies: null,
    aclLoaded: false,
    aclError: '',
    aclPromise: null,
    knowledge: [],
    selectedKnowledgeId: null,
    knowledgeDetailRequest: 0,
    contentNodes: [],
    contentQuery: '',
    selectedContentNodeId: null,
    contentViewCommit: null,
    contentDetail: null,
    contentDetailRequest: 0,
    jobs: new Map(),
    reindexing: new Set(),
    audit: [],
    auditLimit: 100,
    mvp: null,
    mvpRaw: null,
    activation: null,
    modelConfig: null,
    storageConfig: null,
    reviewTickets: [],
    reviewStatus: 'open',
    selectedTicketId: null,
    reviewDetailRequest: 0,
    reviewDetail: null,
    monitor: null,
    monitorError: '',
    monitorTimer: null,
    systemStatus: null,
    systemStatusError: '',
    systemStatusTimer: null,
    systemStatusLoading: false,
    systemStatusRequest: 0,
    adapters: null,
    adaptersError: '',
    adaptersRequest: 0
  };

  var authEpoch = 0;

  // ===========================================================================
  // 基础工具（所有动态文本统一走 DOM 文本节点）
  // ===========================================================================
  function $(id) { return document.getElementById(id); }

  function isObj(v) { return v !== null && typeof v === 'object' && !Array.isArray(v); }

  function pick(obj) {
    if (!isObj(obj)) return undefined;
    for (var i = 1; i < arguments.length; i++) {
      var v = obj[arguments[i]];
      if (v !== undefined && v !== null && v !== '') return v;
    }
    return undefined;
  }

  function s(v) {
    if (v === undefined || v === null) return '';
    if (typeof v === 'string') return v;
    if (typeof v === 'number' || typeof v === 'boolean') return String(v);
    try { return JSON.stringify(v); } catch (e) { return String(v); }
  }

  function asArray(v) {
    if (Array.isArray(v)) return v;
    if (v === undefined || v === null || v === '') return [];
    if (typeof v === 'string') {
      var t = v.trim();
      if (!t) return [];
      if (t.charAt(0) === '[') {
        try { var parsed = JSON.parse(t); if (Array.isArray(parsed)) return parsed; } catch (e) { /* 非 JSON，按逗号分隔 */ }
      }
      return t.split(',').map(function (x) { return x.trim(); }).filter(Boolean);
    }
    return [v];
  }

  function appendChild(node, child) {
    if (child === undefined || child === null || child === false || child === '') return;
    if (Array.isArray(child)) {
      child.forEach(function (c) { appendChild(node, c); });
      return;
    }
    if (child instanceof Node) node.appendChild(child);
    else node.appendChild(document.createTextNode(String(child)));
  }

  // el('tag', attrs, child1, child2, ...) —— 属性经 setAttribute 设置，子节点一律为文本节点或 DOM 节点。
  // 不接受 innerHTML / style / href / src 属性；外链仅由 safeLink 构造。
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
        if (key === 'style' || key === 'href' || key === 'src') return;
        node.setAttribute(key, value === true ? '' : String(value));
      });
    }
    for (var i = 2; i < arguments.length; i++) appendChild(node, arguments[i]);
    return node;
  }

  function safeLink(url, label) {
    var raw = s(url).trim();
    if (!raw) return el('span', null, label || '—');
    var parsed = null;
    try { parsed = new URL(raw, window.location.href); } catch (e) { parsed = null; }
    if (!parsed || (parsed.protocol !== 'http:' && parsed.protocol !== 'https:')) {
      return el('span', { class: 'url-text' }, label || raw);
    }
    var a = el('a', { class: 'text-link', target: '_blank', rel: 'noopener noreferrer' }, label || parsed.href);
    a.href = parsed.href;
    return a;
  }

  function badge(text, tone, title) {
    var b = el('span', { class: 'badge badge-' + (tone || 'neutral') }, text);
    if (title) b.setAttribute('title', title);
    return b;
  }

  function statusBadge(raw) {
    var rawText = s(raw).trim();
    if (!rawText) return el('span', { class: 'muted' }, '—');
    var key = rawText.toLowerCase();
    return badge(STATUS_LABEL[key] || rawText, STATUS_TONE[key] || 'neutral', rawText);
  }

  function formatTime(value) {
    if (value === undefined || value === null || value === '') return '—';
    var date;
    if (typeof value === 'number') date = new Date(value < 100000000000 ? value * 1000 : value);
    else date = new Date(String(value));
    if (isNaN(date.getTime())) return s(value);
    try {
      return date.toLocaleString('zh-CN', {
        year: 'numeric', month: '2-digit', day: '2-digit',
        hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false
      });
    } catch (e) { return date.toISOString(); }
  }

  function formatBytes(n) {
    var v = Number(n);
    if (!isFinite(v) || v < 0) return '';
    if (v < 1024) return v + ' B';
    if (v < 1024 * 1024) return (v / 1024).toFixed(1) + ' KB';
    if (v < 1024 * 1024 * 1024) return (v / (1024 * 1024)).toFixed(1) + ' MB';
    return (v / (1024 * 1024 * 1024)).toFixed(2) + ' GB';
  }

  function formatConfidence(v) {
    if (v === undefined || v === null || v === '') return '—';
    var n = Number(v);
    if (!isFinite(n)) return s(v);
    var pct = n <= 1 ? n * 100 : n;
    return (Math.round(pct * 10) / 10) + '%';
  }

  function shortId(id) {
    var t = s(id);
    return t.length > 14 ? t.slice(0, 10) + '…' : t;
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

  function hasOwn(obj, key) { return Object.prototype.hasOwnProperty.call(obj, key); }

  // ---------- 表单辅助 ----------
  function showFormError(id, message) {
    var node = $(id);
    if (!node) return;
    if (message) { node.textContent = message; node.hidden = false; }
    else { node.textContent = ''; node.hidden = true; }
  }

  function focusInvalid(node) {
    if (node && typeof node.focus === 'function') { try { node.focus(); } catch (e) { /* ignore */ } }
  }

  function clearInvalid(root) {
    if (!root || !root.querySelectorAll) return;
    Array.prototype.forEach.call(root.querySelectorAll('[aria-invalid="true"]'), function (n) { n.removeAttribute('aria-invalid'); });
  }

  function failForm(errorId, message, field) {
    showFormError(errorId, message);
    if (field) {
      field.setAttribute('aria-invalid', 'true');
      focusInvalid(field);
    }
  }

  function setButtonBusy(btn, busy, busyText, idleText) {
    if (!btn) return;
    if (busy) {
      if (!btn.dataset.idleText) btn.dataset.idleText = btn.textContent;
      btn.disabled = true;
      btn.setAttribute('aria-busy', 'true');
      var sp = el('span', { class: 'spinner spinner-sm', 'aria-hidden': 'true' });
      btn.replaceChildren(sp, document.createTextNode(busyText || '处理中…'));
    } else {
      btn.disabled = false;
      btn.removeAttribute('aria-busy');
      btn.textContent = idleText || btn.dataset.idleText || btn.textContent;
    }
  }

  // ---------- 状态占位 ----------
  function loadingBox(message) {
    return el('div', { class: 'state-box state-loading', role: 'status' },
      el('span', { class: 'spinner', 'aria-hidden': 'true' }),
      el('span', null, message));
  }

  function emptyBox(message, hint) {
    return el('div', { class: 'state-box state-empty' },
      el('p', null, message),
      hint ? el('p', { class: 'small' }, hint) : null);
  }

  function errorBox(message, retry) {
    var box = el('div', { class: 'state-box state-error', role: 'alert' },
      el('p', null, message || '加载失败'));
    if (retry) {
      var btn = el('button', { class: 'btn btn-secondary btn-sm', type: 'button' }, '重试');
      btn.addEventListener('click', retry);
      box.appendChild(btn);
    }
    return box;
  }

  function renderLoading(container, message) {
    if (!container) return;
    container.setAttribute('aria-busy', 'true');
    container.replaceChildren(loadingBox(message));
  }

  function renderLoadError(container, message, retry) {
    if (!container) return;
    container.setAttribute('aria-busy', 'false');
    container.replaceChildren(errorBox(message, retry));
  }

  // ---------- 表格 ----------
  function cell(label) {
    var body = el('div', { class: 'cell-body' });
    for (var i = 1; i < arguments.length; i++) appendChild(body, arguments[i]);
    if (!body.firstChild) appendChild(body, '—');
    return el('td', { 'data-label': label }, body);
  }

  function buildTable(columns, rows) {
    var headCells = columns.map(function (label) { return el('th', { scope: 'col' }, label); });
    var tbody = el('tbody');
    rows.forEach(function (row) {
      var plain = Array.isArray(row);
      var cells = plain ? row : row.cells;
      var trAttrs = {};
      if (!plain && row.className) trAttrs.class = row.className;
      var tr = el('tr', trAttrs);
      (cells || []).forEach(function (c) { if (c) tr.appendChild(c); });
      tbody.appendChild(tr);
    });
    var table = el('table', { class: 'table responsive-table' },
      el('thead', null, el('tr', null, headCells)),
      tbody);
    return el('div', { class: 'table-wrap table-wrap-cards' }, table);
  }

  // ---------- Toast ----------
  function toast(message, kind, timeout) {
    var container = $('toasts');
    if (!container) return;
    var tone = kind || 'info';
    var text = s(message) || '操作完成';
    var close = el('button', { class: 'toast-close', type: 'button', 'aria-label': '关闭通知' }, '×');
    var node = el('div', { class: 'toast toast-' + tone, role: tone === 'error' ? 'alert' : 'status' },
      el('span', { class: 'toast-text' }, text),
      close);
    var timer = null;
    function remove() {
      if (timer) clearTimeout(timer);
      if (node.parentNode) node.parentNode.removeChild(node);
    }
    close.addEventListener('click', remove);
    while (container.children.length >= 4) container.removeChild(container.firstElementChild);
    container.appendChild(node);
    timer = setTimeout(remove, typeof timeout === 'number' ? timeout : (tone === 'error' ? 7000 : 4500));
  }

  // ===========================================================================
  // API 封装
  // ===========================================================================
  function ApiError(message, status, code, details) {
    this.name = 'ApiError';
    this.message = message || '请求失败';
    this.status = status || 0;
    this.code = code || '';
    this.details = details === undefined ? null : details;
  }
  ApiError.prototype = Object.create(Error.prototype);
  ApiError.prototype.constructor = ApiError;

  function extractError(data, status) {
    var message = '';
    var code = '';
    var details = null;
    if (isObj(data)) {
      var err = data.error;
      if (isObj(err)) {
        message = s(err.message);
        code = s(err.code);
        if (err.details !== undefined && err.details !== null) details = err.details;
      } else if (typeof err === 'string') {
        message = err;
      }
      if (!message) message = s(data.message) || s(data.detail) || '';
      if (!code) code = s(data.code);
      if (details === null && data.details !== undefined && data.details !== null) details = data.details;
    } else if (typeof data === 'string') {
      message = data.trim();
    }
    if (message.length > 600) message = message.slice(0, 600) + '…';
    if (!message) message = '请求失败（HTTP ' + status + '）';
    return { message: message, code: code, details: details };
  }

  async function api(path, options) {
    var opts = options || {};
    var init = { method: opts.method || 'GET', credentials: 'include', headers: { Accept: 'application/json' } };
    if (opts.json !== undefined) {
      init.headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(opts.json);
    } else if (opts.formData !== undefined) {
      init.body = opts.formData;
    }
    var resp;
    try {
      resp = await fetch(path, init);
    } catch (e) {
      throw new ApiError('无法连接服务端，请确认 SEAN 服务正在运行后重试。', 0, 'NETWORK', null);
    }
    var raw = '';
    try { raw = await resp.text(); } catch (e) { raw = ''; }
    var data = null;
    if (raw) {
      try { data = JSON.parse(raw); } catch (e) { data = raw; }
    }
    if (!resp.ok) {
      var info = extractError(data, resp.status);
      var error = new ApiError(info.message, resp.status, info.code, info.details);
      if (resp.status === 401 && !opts.allow401) handleUnauthorized();
      throw error;
    }
    return data;
  }

  // 每个标签页的加载器（在启动时由 LOADERS 引用；函数声明已提升）
  function tabFromHash() {
    var h = String(window.location.hash || '').replace(/^#/, '');
    return TABS.indexOf(h) === -1 ? 'monitor' : h;
  }

  function activateTab(tab, opts) {
    var options = opts || {};
    if (TABS.indexOf(tab) === -1) tab = 'monitor';
    var previous = state.tab;
    state.tab = tab;
    Array.prototype.forEach.call(document.querySelectorAll('.nav-link'), function (link) {
      var active = link.getAttribute('data-tab') === tab;
      link.classList.toggle('is-active', active);
      if (active) link.setAttribute('aria-current', 'page'); else link.removeAttribute('aria-current');
    });
    Array.prototype.forEach.call(document.querySelectorAll('[data-panel]'), function (panel) {
      panel.hidden = panel.getAttribute('data-panel') !== tab;
    });
    if (options.updateHash !== false && window.location.hash !== '#' + tab) {
      history.replaceState(null, '', '#' + tab);
    }
    if (options.scroll !== false && previous !== tab) window.scrollTo(0, 0);
    ensureTabLoaded(tab);
    // 再次进入运行监控时静默刷新一次（首次进入由 LOADERS 加载）。
    if (tab === 'monitor' && previous !== tab && state.loaded.monitor) loadMonitor({ silent: true });
    // 再次进入 Agent 适配器页时刷新适配器状态（首次进入由 LOADERS 加载）。
    if (tab === 'adapters' && previous !== tab && state.loaded.adapters) loadAdapters();
    syncMonitorAutoRefresh();
    if (state.me !== null) refreshSystemStatus();
  }

  function ensureTabLoaded(tab) {
    if (state.loaded[tab] || state.tabLoading[tab]) return;
    var loader = LOADERS[tab];
    if (!loader) return;
    state.tabLoading[tab] = true;
    Promise.resolve().then(loader).catch(function (err) {
      if (err && err.status === 401) return;
      if (window.console && console.error) console.error('[SEAN] load tab failed:', tab, err);
    }).then(function () { state.tabLoading[tab] = false; });
  }

  // ===========================================================================
  // 会话：登录 / 登出 / 过期处理
  // ===========================================================================
  function hideOneTimeKey() {
    var box = $('key-created');
    var input = $('key-created-value');
    if (input) input.value = '';
    if ($('key-created-meta')) $('key-created-meta').textContent = '';
    if (box) box.hidden = true;
  }

  function stopAllPollers() {
    state.jobs.forEach(function (job) {
      if (job.timer) { clearTimeout(job.timer); job.timer = null; }
    });
    state.jobs.clear();
  }

  function resetAuthenticatedState() {
    authEpoch += 1;
    stopAllPollers();
    stopMonitorAutoRefresh();
    stopSystemStatusPolling();
    hideSystemStatusBanner();
    state.loaded = Object.create(null);
    state.tabLoading = Object.create(null);
    state.loading = Object.create(null);
    state.sources = [];
    state.keys = [];
    state.roleBindings = [];
    state.knowledge = [];
    state.audit = [];
    state.selectedKnowledgeId = null;
    state.knowledgeDetailRequest += 1;
    state.contentNodes = [];
    state.contentQuery = '';
    state.selectedContentNodeId = null;
    state.contentViewCommit = null;
    state.contentDetail = null;
    state.contentDetailRequest += 1;
    state.reviewTickets = [];
    state.reviewStatus = 'open';
    state.selectedTicketId = null;
    state.reviewDetailRequest += 1;
    state.reviewDetail = null;
    state.aclPolicies = null;
    state.aclLoaded = false;
    state.aclError = '';
    state.aclPromise = null;
    state.reindexing.clear();
    state.mvp = null;
    state.mvpRaw = null;
    state.activation = null;
    state.modelConfig = null;
    state.storageConfig = null;
    state.monitor = null;
    state.monitorError = '';
    state.systemStatus = null;
    state.systemStatusError = '';
    state.systemStatusLoading = false;
    state.systemStatusRequest += 1;
    state.adapters = null;
    state.adaptersError = '';
    state.adaptersRequest += 1;

    var adapterKeyInput = $('adapter-api-key');
    if (adapterKeyInput) adapterKeyInput.value = '';
    if ($('adapters-root')) $('adapters-root').replaceChildren(el('p', { class: 'muted small' }, '正在加载适配器状态…'));

    hideOneTimeKey();

    ['sources-list', 'keys-list', 'rb-list', 'acls-list', 'knowledge-list', 'knowledge-detail', 'content-list', 'content-detail', 'review-list', 'review-detail', 'audit-list', 'toasts'].forEach(function (id) {
      var node = $(id);
      if (node) node.replaceChildren();
    });
    var jobsBox = $('import-jobs');
    if (jobsBox) jobsBox.replaceChildren(el('p', { class: 'empty' }, '本次会话尚无导入任务。提交导入后，此处显示任务进度。'));
    if ($('jobs-clear')) $('jobs-clear').hidden = true;
    if ($('knowledge-detail-close')) $('knowledge-detail-close').hidden = true;
    if ($('knowledge-detail')) $('knowledge-detail').appendChild(el('p', { class: 'empty' }, '从左侧列表选择知识条目，查看摘要、分块与原始证据。'));
    if ($('content-detail')) $('content-detail').appendChild(el('p', { class: 'empty' }, '从左侧选择 LLM-Wiki 节点，查看正文、版本历史与关联知识。'));
    if ($('content-count')) $('content-count').textContent = '';
    if ($('content-search')) $('content-search').value = '';
    if ($('review-detail-close')) $('review-detail-close').hidden = true;
    if ($('review-detail')) $('review-detail').appendChild(el('p', { class: 'empty' }, '从左侧选择工单，查看候选知识与证据并做出通过 / 拒绝决定。'));
    if ($('monitor-root')) $('monitor-root').replaceChildren(loadingBox('正在加载运行监控…'));
    if ($('monitor-updated')) { $('monitor-updated').textContent = ''; $('monitor-updated').classList.remove('is-error'); }

    ['import-form', 'key-form', 'acl-form', 'knowledge-form'].forEach(function (id) {
      var form = $(id);
      if (form) form.reset();
    });
    clearInvalid(document);
    ['import-error', 'key-error', 'acl-error', 'knowledge-error', 'mvp-error', 'activation-error', 'model-error', 'storage-error', 'login-error'].forEach(function (id) {
      showFormError(id, '');
    });
    ['mvp-note', 'activation-note', 'model-note', 'storage-note', 'import-note'].forEach(function (id) {
      var n = $(id);
      if (n) n.textContent = '';
    });

    fillAclSelect($('import-acl'));
    fillAclSelect($('key-acl'));

    ['mvp-seed', 'mvp-version', 'mvp-search-vector', 'mvp-search-bm25', 'mvp-search-activation', 'mvp-confidence', 'mvp-circuit', 'mvp-observation', 'mvp-merge-window', 'mvp-budget', 'mvp-breaker-threshold', 'mvp-breaker-window', 'mvp-breaker-cooldown'].forEach(function (id) {
      var n = $(id);
      if (n) n.value = '';
    });
    if ($('mvp-raw')) $('mvp-raw').textContent = '—';

    if ($('act-scope-type')) $('act-scope-type').value = 'global';
    if ($('act-scope-id')) $('act-scope-id').value = '';
    if ($('act-enabled')) $('act-enabled').checked = true;
    if ($('act-guard')) $('act-guard').checked = true;
    if ($('act-trace-enabled')) $('act-trace-enabled').checked = false;
    if ($('act-alpha')) $('act-alpha').value = '0.6';
    if ($('act-max-hops')) $('act-max-hops').value = '4';
    if ($('act-threshold')) $('act-threshold').value = '0.35';
    var reach0 = $('act-reachability');
    if (reach0) { reach0.textContent = ''; reach0.hidden = true; }
    if ($('act-edge-scale')) $('act-edge-scale').value = '0.4';
    resetModelConfigForm();
    resetStorageConfigForm();
    syncScopeIdState();
    if (window.SeanConfigUI && typeof window.SeanConfigUI.reset === 'function') {
      window.SeanConfigUI.reset();
    }
    if ($('review-status')) $('review-status').value = 'open';

    ['monitor-refresh', 'sources-refresh', 'keys-refresh', 'acls-refresh', 'knowledge-refresh', 'content-refresh', 'review-refresh', 'audit-refresh',
      'import-submit', 'key-submit', 'acl-submit', 'knowledge-submit',
      'mvp-submit', 'activation-submit', 'mvp-reload', 'activation-reload', 'model-submit', 'model-reload', 'storage-submit', 'storage-reload', 'logout-btn', 'login-submit'].forEach(function (id) {
      var b = $(id);
      if (b) setButtonBusy(b, false);
    });
  }

  function showLoginView(message) {
    hideSystemStatusBanner();
    $('boot').hidden = true;
    $('app-view').hidden = true;
    $('login-view').hidden = false;
    $('login-key').value = '';
    showFormError('login-error', message || '');
    window.setTimeout(function () {
      var input = $('login-key');
      if (input && !$('login-view').hidden) { try { input.focus(); } catch (e) { /* ignore */ } }
    }, 40);
  }

  function handleUnauthorized() {
    if (state.me === null) return;
    state.me = null;
    resetAuthenticatedState();
    showLoginView('会话已过期或尚未登录，请重新登录。');
  }

  function enterApp() {
    $('boot').hidden = true;
    $('login-view').hidden = true;
    $('app-view').hidden = false;
    var role = s(state.me && state.me.role) || 'admin';
    var name = s(state.me && state.me.name);
    $('session-role').textContent = role;
    $('session-label').textContent = name ? '管理员会话 · ' + name : '管理员会话';
    var initial = tabFromHash();
    if (window.location.hash !== '#' + initial) history.replaceState(null, '', '#' + initial);
    state.tab = null;
    activateTab(initial, { updateHash: false, scroll: false });
    window.scrollTo(0, 0);
    startSystemStatusPolling();
    refreshSystemStatus();
  }

  async function checkSession() {
    try {
      var me = await api('/api/admin/me', { allow401: true });
      if (me && me.authenticated !== false) {
        state.me = me;
        enterApp();
      } else {
        showLoginView('');
      }
    } catch (err) {
      if (err && (err.status === 401 || err.status === 403)) showLoginView('');
      else showLoginView('无法连接到服务端或登录状态检查失败：' + ((err && err.message) || '未知错误'));
    } finally {
      $('boot').hidden = true;
    }
  }

  async function onLoginSubmit(ev) {
    ev.preventDefault();
    var btn = $('login-submit');
    if (btn.disabled) return;
    clearInvalid($('login-form'));
    showFormError('login-error', '');
    var key = $('login-key').value.trim();
    if (!key) {
      failForm('login-error', '请输入管理员 API Key。', $('login-key'));
      return;
    }
    setButtonBusy(btn, true, '登录中…', '登录');
    try {
      await api('/api/admin/session', { method: 'POST', json: { api_key: key }, allow401: true });
      $('login-key').value = '';
      var me = null;
      try {
        me = await api('/api/admin/me', { allow401: true });
      } catch (err2) {
        if (err2 && err2.status === 401) me = null;
        else throw err2;
      }
      if (!me || me.authenticated === false) {
        showFormError('login-error', '登录响应成功，但会话未生效：无法通过 /api/admin/me 校验登录状态。');
        return;
      }
      state.me = me;
      resetAuthenticatedState();
      enterApp();
      toast('登录成功。', 'success');
    } catch (err) {
      $('login-key').value = '';
      var message = (err && err.message) || '登录失败，请稍后重试。';
      if (err && err.status === 401) message = 'API Key 无效、已吊销或已过期，请检查后重试。';
      else if (err && err.status === 403) message = '该 API Key 不是管理员角色，无法登录管理面板。';
      else if (err && err.status === 0) message = (err && err.message) || '无法连接服务端，请确认 SEAN 服务正在运行。';
      showFormError('login-error', message);
      $('login-key').setAttribute('aria-invalid', 'true');
      focusInvalid($('login-key'));
    } finally {
      setButtonBusy(btn, false, '', '登录');
    }
  }

  async function onLogout() {
    if (!window.confirm('确定退出登录吗？')) return;
    var btn = $('logout-btn');
    setButtonBusy(btn, true, '退出中…', '退出登录');
    try {
      await api('/api/admin/session', { method: 'DELETE', allow401: true });
    } catch (err) {
      if (err && err.status !== 401) toast('退出请求未得到确认：' + ((err && err.message) || '网络错误'), 'warn');
    }
    state.me = null;
    resetAuthenticatedState();
    showLoginView('');
    setButtonBusy(btn, false, '', '退出登录');
    toast('已退出登录。', 'info');
  }

  // ===========================================================================
  // ACL 策略（资料导入与 API Key 表单共享）
  // ===========================================================================
  function policyIdOf(item) {
    if (!isObj(item)) return '';
    var v = pick(item, 'id', 'acl_policy_id', 'policy_id');
    return v === undefined ? '' : String(v);
  }

  function policyNameOf(item) {
    if (!isObj(item)) return '';
    return s(pick(item, 'name', 'policy_name', 'title'));
  }

  function policyLabel(id) {
    var key = s(id);
    if (!key) return '—';
    var list = state.aclPolicies || [];
    for (var i = 0; i < list.length; i++) {
      if (policyIdOf(list[i]) === key) {
        var name = policyNameOf(list[i]);
        return name ? name + '（#' + key + '）' : '#' + key;
      }
    }
    return '#' + key;
  }

  function fillAclSelect(select) {
    if (!select) return;
    var previous = select.value;
    select.replaceChildren();
    var list = state.aclPolicies || [];
    var placeholder;
    if (state.aclError) placeholder = '— ACL 策略加载失败，请到「权限策略」页重试 —';
    else if (state.aclLoaded) placeholder = list.length ? '请选择 ACL 策略…' : '— 暂无 ACL 策略，请先在「权限策略」页创建 —';
    else placeholder = '正在加载 ACL 策略…';
    select.appendChild(el('option', { value: '' }, placeholder));
    list.forEach(function (item) {
      var id = policyIdOf(item);
      if (!id) return;
      var name = policyNameOf(item) || '（未命名策略）';
      select.appendChild(el('option', { value: id }, '#' + id + ' · ' + name));
    });
    var hasPrevious = false;
    Array.prototype.forEach.call(select.options, function (o) { if (o.value === previous) hasPrevious = true; });
    select.value = hasPrevious && previous !== '' ? previous : '';
    select.disabled = !list.length;
  }

  async function fetchAclPolicies() {
    var data = await api('/api/admin/acl-policies');
    var items = [];
    if (Array.isArray(data)) items = data;
    else if (isObj(data)) items = asArray(pick(data, 'items', 'policies', 'acl_policies', 'data', 'results'));
    state.aclPolicies = items;
    state.aclLoaded = true;
    state.aclError = '';
    fillAclSelect($('import-acl'));
    fillAclSelect($('key-acl'));
    renderAcls();
    return items;
  }

  async function ensureAclOptions() {
    if (state.aclLoaded) return state.aclPolicies || [];
    if (state.aclPromise) return state.aclPromise;
    var p = (async function () {
      try {
        return await fetchAclPolicies();
      } catch (err) {
        state.aclError = (err && err.message) || 'ACL 策略加载失败';
        state.aclPolicies = null;
        fillAclSelect($('import-acl'));
        fillAclSelect($('key-acl'));
        throw err;
      } finally {
        state.aclPromise = null;
      }
    })();
    state.aclPromise = p;
    return p;
  }

  function renderAcls() {
    var container = $('acls-list');
    if (!container) return;
    var items = (state.aclPolicies || []).slice();
    var count = $('acls-count');
    if (count) count.textContent = items.length ? '共 ' + items.length + ' 个策略' : '';
    container.setAttribute('aria-busy', 'false');
    if (!items.length) {
      container.replaceChildren(emptyBox('还没有 ACL 策略。', '使用上方表单创建第一个策略，随后即可在资料导入与 API Key 中引用。'));
      return;
    }
    var rows = items.map(function (item) {
      var id = policyIdOf(item);
      return [
        cell('策略 ID', el('span', { class: 'mono' }, '#' + (id || '—'))),
        cell('策略名称', el('div', { class: 'cell-main' }, policyNameOf(item) || '（未命名策略）')),
        cell('描述', el('div', { class: 'cell-pre' }, s(pick(item, 'description', 'desc')) || '—')),
        cell('创建时间', formatTime(pick(item, 'created_at', 'createdAt')))
      ];
    });
    container.replaceChildren(buildTable(['策略 ID', '策略名称', '描述', '创建时间'], rows));
  }

  async function loadAcls() {
    if (state.loading.acls) return;
    state.loading.acls = true;
    var epoch = authEpoch;
    var btn = $('acls-refresh');
    setButtonBusy(btn, true, '刷新中…', '刷新列表');
    if (!state.aclLoaded) renderLoading($('acls-list'), '正在加载 ACL 策略…');
    try {
      await fetchAclPolicies();
      if (epoch !== authEpoch) return;
      state.loaded.acls = true;
      renderAcls();
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return;
      renderLoadError($('acls-list'), (err && err.message) || 'ACL 策略加载失败', loadAcls);
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '刷新列表');
      state.loading.acls = false;
    }
  }

  async function onAclCreate(ev) {
    ev.preventDefault();
    var form = $('acl-form');
    clearInvalid(form);
    showFormError('acl-error', '');
    var name = $('acl-name').value.trim();
    var description = $('acl-description').value.trim();
    if (!name) { failForm('acl-error', '请填写 ACL 策略名称。', $('acl-name')); return; }
    var epoch = authEpoch;
    setButtonBusy($('acl-submit'), true, '创建中…', '创建 ACL 策略');
    try {
      await api('/api/admin/acl-policies', { method: 'POST', json: { name: name, description: description } });
      if (epoch !== authEpoch) return;
      toast('ACL 策略「' + name + '」已创建。', 'success');
      $('acl-name').value = '';
      $('acl-description').value = '';
      state.aclLoaded = false;
      state.aclError = '';
      state.aclPolicies = null;
      await loadAcls();
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) showFormError('acl-error', '创建失败：' + ((err && err.message) || '未知错误'));
    } finally {
      if (epoch === authEpoch) setButtonBusy($('acl-submit'), false, '', '创建 ACL 策略');
    }
  }

  // ===========================================================================
  // 资料导入与导入任务
  // ===========================================================================
  function sourceIdOf(item) {
    if (!isObj(item)) return '';
    var v = pick(item, 'id', 'source_document_id', 'source_id', 'document_id', 'doc_id', 'source_doc_id');
    return v === undefined ? '' : String(v);
  }

  function sourceUrlOf(item) {
    if (!isObj(item)) return '';
    return s(pick(item, 'source_url', 'url', 'origin_url', 'uri'));
  }

  function sourceNameOf(item) {
    if (!isObj(item)) return '（未命名资料）';
    return s(pick(item, 'original_filename', 'filename', 'file_name', 'title', 'name', 'source_url', 'url')) || '（未命名资料）';
  }

  function sourceJobInfo(item) {
    if (!isObj(item)) return { jobStatus: '', docStatus: '', error: '', jobId: '' };
    var nested = pick(item, 'latest_job', 'import_job', 'latest_import_job', 'job');
    var nestedObj = isObj(nested) ? nested : null;
    var own = s(item.status).trim();
    var ownKey = own.toLowerCase();
    var flatJob = s(pick(item, 'job_status', 'import_status', 'latest_job_status', 'latest_import_status', 'import_state')).trim();
    var nestedStatus = nestedObj ? s(pick(nestedObj, 'status', 'job_status', 'state')).trim() : '';
    var jobStatus = nestedStatus || flatJob;
    if (!jobStatus && JOB_STATUSES[ownKey]) jobStatus = own;
    var nestedDoc = nestedObj ? s(pick(nestedObj, 'document_status', 'doc_status')).trim() : '';
    var docStatus = s(pick(item, 'document_status', 'doc_status')).trim() || nestedDoc;
    if (!docStatus && own && !JOB_STATUSES[ownKey]) docStatus = own;
    var error = s(pick(item, 'error_message', 'errorMessage', 'last_error', 'error')).trim();
    if (!error && nestedObj) error = s(pick(nestedObj, 'error_message', 'errorMessage', 'error')).trim();
    var jobId = '';
    if (nestedObj) jobId = s(pick(nestedObj, 'id', 'job_id')).trim();
    if (!jobId && typeof nested === 'string') jobId = nested.trim();
    if (!jobId) jobId = s(pick(item, 'latest_job_id', 'job_id', 'import_job_id')).trim();
    return { jobStatus: jobStatus, docStatus: docStatus, error: error, jobId: jobId };
  }

  function renderSources() {
    var container = $('sources-list');
    if (!container) return;
    var items = state.sources || [];
    var count = $('sources-count');
    if (count) count.textContent = items.length ? '共 ' + items.length + ' 条资料' : '';
    container.setAttribute('aria-busy', 'false');
    if (!items.length) {
      container.replaceChildren(emptyBox('还没有资料。', '在上方选择文件或填写来源 URL，创建第一个导入任务。'));
      return;
    }
    var rows = items.map(function (item) {
      var id = sourceIdOf(item);
      var name = sourceNameOf(item);
      var url = sourceUrlOf(item);
      var info = sourceJobInfo(item);

      // 资料名 / 链接 / 元信息
      var nameWrap = el('div', { class: 'cell-body' });
      if (url && url === name) {
        nameWrap.appendChild(safeLink(url, url));
      } else {
        nameWrap.appendChild(el('div', { class: 'cell-main' }, name));
        if (url) nameWrap.appendChild(safeLink(url, url));
      }
      var metaBits = [];
      if (id) metaBits.push('#' + id);
      var stype = s(pick(item, 'source_type', 'type'));
      if (stype) metaBits.push(stype);
      var size = formatBytes(pick(item, 'size_bytes', 'size', 'bytes'));
      if (size) metaBits.push(size);
      if (metaBits.length) nameWrap.appendChild(el('div', { class: 'cell-sub' }, metaBits.join(' · ')));

      // 项目 / 知识域
      var project = s(pick(item, 'project_id', 'project'));
      var domain = s(pick(item, 'knowledge_domain', 'domain'));
      var scopeWrap = el('div', { class: 'cell-body' },
        el('div', { class: 'cell-main' }, project || '—'),
        el('div', { class: 'cell-sub' }, domain ? '知识域：' + domain : '知识域：—'));

      // 状态（资料状态；若服务端附带任务状态也会显示）
      var statusWrap = el('div', { class: 'cell-body' });
      var badges = el('div', { class: 'badge-row' });
      if (info.jobStatus) badges.appendChild(statusBadge(info.jobStatus));
      if (info.docStatus) badges.appendChild(statusBadge(info.docStatus));
      if (!badges.firstChild) badges.appendChild(el('span', { class: 'muted' }, '—'));
      statusWrap.appendChild(badges);
      if (info.error) statusWrap.appendChild(el('div', { class: 'cell-sub cell-error' }, info.error));
      if (info.jobId && !TERMINAL_JOB[s(info.jobStatus).toLowerCase()]) {
        statusWrap.appendChild(el('div', { class: 'cell-sub' }, '任务 ' + shortId(info.jobId)));
      }

      // 操作：重新索引
      var actionWrap = el('div', { class: 'cell-body' });
      var actions = el('div', { class: 'actions' });
      var reindexed = state.reindexing.has(id);
      var reindexBtn = el('button', { class: 'btn btn-secondary btn-sm', type: 'button' }, reindexed ? '提交中…' : '重新索引');
      if (!id || reindexed) reindexBtn.disabled = true;
      if (id) reindexBtn.addEventListener('click', function () { reindexSource(item); });
      actions.appendChild(reindexBtn);
      actionWrap.appendChild(actions);
      if (!id) actionWrap.appendChild(el('div', { class: 'cell-sub' }, '缺少资料 ID，无法操作'));

      return [
        el('td', { 'data-label': '资料' }, nameWrap),
        el('td', { 'data-label': '项目 / 知识域' }, scopeWrap),
        cell('ACL 策略', policyLabel(pick(item, 'acl_policy_id', 'acl'))),
        el('td', { 'data-label': '状态' }, statusWrap),
        cell('更新时间', formatTime(pick(item, 'updated_at', 'updatedAt', 'created_at', 'createdAt'))),
        el('td', { 'data-label': '操作' }, actionWrap)
      ];
    });
    container.replaceChildren(buildTable(['资料', '项目 / 知识域', 'ACL 策略', '状态', '更新时间', '操作'], rows));
  }

  async function loadSources() {
    if (state.loading.sources) return;
    state.loading.sources = true;
    var epoch = authEpoch;
    var btn = $('sources-refresh');
    setButtonBusy(btn, true, '刷新中…', '刷新列表');
    if (!state.loaded.sources) renderLoading($('sources-list'), '正在加载资料列表…');
    var aclReady = ensureAclOptions().catch(function () { return null; });
    try {
      var data = await api('/api/sources');
      if (epoch !== authEpoch) return;
      var items = [];
      if (Array.isArray(data)) items = data;
      else if (isObj(data)) items = asArray(pick(data, 'items', 'sources', 'data', 'results'));
      state.sources = items;
      state.loaded.sources = true;
      renderSources();
      await aclReady;
      if (epoch === authEpoch) { fillAclSelect($('import-acl')); renderSources(); }
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return;
      renderLoadError($('sources-list'), (err && err.message) || '资料列表加载失败', loadSources);
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '刷新列表');
      state.loading.sources = false;
    }
  }

  // ---------- 导入任务：响应解析 / 轮询 ----------
  function sourceLabelFrom(v) {
    if (!isObj(v)) return '';
    return s(pick(v, 'original_filename', 'filename', 'file_name', 'title', 'name', 'source_url'));
  }

  // 兼容 {job_id, items:[{source,job}]}、{job_id, job}、{jobs:[...]}、[{job}] 等形态。
  function extractJobsFromResponse(res, fallbackLabel) {
    var out = [];
    var seen = Object.create(null);
    function addId(id, label) {
      var key = s(id).trim();
      if (!key || seen[key]) return;
      seen[key] = true;
      out.push({ id: key, label: label || fallbackLabel || '' });
    }
    function addJob(j, label) {
      if (!isObj(j)) {
        if (typeof j === 'string' || typeof j === 'number') addId(j, label);
        return;
      }
      addId(pick(j, 'job_id', 'jobId', 'import_job_id', 'id'), label || sourceLabelFrom(j));
    }
    function addEntry(entry) {
      if (!isObj(entry)) { addJob(entry, ''); return; }
      if (isObj(entry.job)) { addJob(entry.job, sourceLabelFrom(entry.source) || sourceLabelFrom(entry)); return; }
      addJob(entry, sourceLabelFrom(entry));
    }
    if (Array.isArray(res)) { res.forEach(addEntry); return out; }
    if (isObj(res)) {
      if (Array.isArray(res.jobs)) res.jobs.forEach(addEntry);
      if (Array.isArray(res.items)) res.items.forEach(addEntry);
      if (Array.isArray(res.import_jobs)) res.import_jobs.forEach(addEntry);
      if (isObj(res.job)) addJob(res.job, sourceLabelFrom(res.source));
      if (isObj(res.import_job)) addJob(res.import_job, '');
      if (res.job_id !== undefined && res.job_id !== null && res.job_id !== '') addId(res.job_id, fallbackLabel);
      else if (res.jobId !== undefined && res.jobId !== null && res.jobId !== '') addId(res.jobId, fallbackLabel);
      else if (res.id !== undefined && res.status !== undefined) addJob(res, '');
    }
    return out;
  }

  function unwrapJob(data) {
    if (isObj(data)) {
      if (isObj(data.job)) return data.job;
      if (isObj(data.import_job)) return data.import_job;
      if (isObj(data.item)) return data.item;
      if (isObj(data.data)) return data.data;
      return data;
    }
    return data;
  }

  function renderJobs() {
    var box = $('import-jobs');
    if (!box) return;
    var jobs = Array.from(state.jobs.values()).sort(function (a, b) { return a.createdAt - b.createdAt; });
    var clearBtn = $('jobs-clear');
    if (clearBtn) clearBtn.hidden = !jobs.some(function (j) { return j.done; });
    if (!jobs.length) {
      box.replaceChildren(el('p', { class: 'empty' }, '本次会话尚无导入任务。提交导入后，此处显示任务进度。'));
      return;
    }
    var cards = jobs.map(function (job) {
      var done = job.done;
      var tone = 'info';
      if (done) tone = job.status === 'ready' ? 'ok' : 'danger';
      else if (job.fetchFailed) tone = 'warn';
      var head = el('div', { class: 'job-head' },
        el('span', { class: 'job-id', title: job.id }, '任务 ' + job.id),
        job.label ? el('span', { class: 'job-label', title: job.label }, job.label) : null,
        badge(job.status ? (STATUS_LABEL[job.status] || job.status) : '查询中', tone, job.status || ''));
      var card = el('article', { class: 'job-card' + (done ? ' is-done' : '') }, head);
      if (job.error) card.appendChild(el('p', { class: 'job-error' }, job.error));
      var foot = el('div', { class: 'job-foot' },
        el('span', { class: 'muted small' }, done ? '更新于 ' + formatTime(job.updatedAt) : '第 ' + job.attempts + ' 次查询 · ' + formatTime(job.updatedAt)));
      if (!done) {
        foot.appendChild(el('span', { class: 'job-progress' },
          el('span', { class: 'spinner spinner-sm', 'aria-hidden': 'true' }), '轮询中'));
      }
      card.appendChild(foot);
      return card;
    });
    box.replaceChildren.apply(box, cards);
  }

  async function pollJob(key, epoch) {
    var job = state.jobs.get(key);
    if (!job || job.done || epoch !== authEpoch) return;
    job.attempts += 1;
    try {
      var data = await api('/api/sources/imports/' + encodeURIComponent(key));
      if (epoch !== authEpoch || state.jobs.get(key) !== job || job.done) return;
      var j = unwrapJob(data);
      if (isObj(j)) {
        var st = s(pick(j, 'status', 'job_status', 'state')).trim().toLowerCase();
        if (st) job.status = st;
        job.error = s(pick(j, 'error_message', 'errorMessage', 'error')).trim();
        var attempt = pick(j, 'attempt', 'attempts');
        if (attempt !== undefined) job.attempt = attempt;
        job.updatedAt = Date.now();
        job.fetchFailed = false;
      } else if (typeof data === 'string' && JOB_STATUSES[data.trim().toLowerCase()]) {
        job.status = data.trim().toLowerCase();
        job.updatedAt = Date.now();
        job.fetchFailed = false;
      }
      if (TERMINAL_JOB[job.status]) job.done = true;
    } catch (err) {
      if (epoch !== authEpoch) return;
      if (err && err.status === 401) return;
      job.fetchFailed = true;
      job.error = '查询任务状态失败：' + ((err && err.message) || '未知错误');
      job.updatedAt = Date.now();
    }
    if (epoch !== authEpoch) return;
    if (job.done) {
      renderJobs();
      if (job.status === 'ready') {
        toast('导入任务已完成：' + (job.label || shortId(job.id)), 'success');
        loadSources();
      } else {
        var reason = job.error && !job.fetchFailed ? '（' + job.error + '）' : '';
        toast('导入任务失败：' + (job.label || shortId(job.id)) + reason, 'error');
      }
      return;
    }
    if (job.attempts >= MAX_POLL_ATTEMPTS) {
      job.done = true;
      job.error = '轮询次数已达上限，已停止自动刷新；请稍后手动刷新资料列表。';
      renderJobs();
      return;
    }
    renderJobs();
    job.timer = setTimeout(function () {
      job.timer = null;
      pollJob(key, epoch);
    }, POLL_INTERVAL_MS);
  }

  function startJobPolling(jobId, label) {
    var key = s(jobId).trim();
    if (!key) return;
    var job = state.jobs.get(key);
    if (job) {
      if (job.timer) { clearTimeout(job.timer); job.timer = null; }
      job.done = false;
      if (!job.status || TERMINAL_JOB[job.status]) job.status = 'queued';
      job.error = '';
      job.fetchFailed = false;
      job.attempts = 0;
      job.updatedAt = Date.now();
      if (label) job.label = label;
    } else {
      job = {
        id: key, label: label || '', status: 'queued', error: '', attempts: 0,
        done: false, fetchFailed: false, createdAt: Date.now(), updatedAt: Date.now(), timer: null
      };
      state.jobs.set(key, job);
    }
    renderJobs();
    pollJob(key, authEpoch);
  }

  function clearFinishedJobs() {
    state.jobs.forEach(function (job, key) {
      if (job.done) {
        if (job.timer) { clearTimeout(job.timer); job.timer = null; }
        state.jobs.delete(key);
      }
    });
    renderJobs();
  }

  async function onImportSubmit(ev) {
    ev.preventDefault();
    var form = $('import-form');
    clearInvalid(form);
    showFormError('import-error', '');
    var files = Array.prototype.slice.call($('import-files').files || []);
    var url = $('import-url').value.trim();
    var project = $('import-project').value.trim();
    var domain = $('import-domain').value.trim();
    var aclRaw = $('import-acl').value;

    if (!files.length && !url) {
      failForm('import-error', '请至少选择一个文件，或填写来源 URL。', $('import-files'));
      return;
    }
    if (url) {
      var okUrl = false;
      try {
        var parsedUrl = new URL(url);
        okUrl = parsedUrl.protocol === 'http:' || parsedUrl.protocol === 'https:';
      } catch (e) { okUrl = false; }
      if (!okUrl) { failForm('import-error', '来源 URL 需为有效的 http(s) 地址。', $('import-url')); return; }
    }
    if (files.length > 20) { failForm('import-error', '单次最多上传 20 个文件。', $('import-files')); return; }
    for (var i = 0; i < files.length; i++) {
      if (files[i].size > 100 * 1024 * 1024) {
        failForm('import-error', '文件「' + files[i].name + '」超过 100 MiB 上限。', $('import-files'));
        return;
      }
    }
    if (!project) { failForm('import-error', '请填写项目 ID。', $('import-project')); return; }
    if (!domain) { failForm('import-error', '请填写知识域。', $('import-domain')); return; }
    if (!aclRaw) {
      var aclMsg = state.aclLoaded && state.aclPolicies && state.aclPolicies.length
        ? '请选择 ACL 策略。'
        : '暂无可用 ACL 策略，请先到「权限策略」页创建并刷新。';
      failForm('import-error', aclMsg, $('import-acl'));
      return;
    }

    var fd = new FormData();
    if (files.length) {
      files.forEach(function (f) { fd.append('files', f, f.name); });
    }
    if (url) fd.append('source_url', url);
    fd.append('project_id', project);
    fd.append('knowledge_domain', domain);
    fd.append('acl_policy_id', aclRaw);

    var epoch = authEpoch;
    var btn = $('import-submit');
    var note = $('import-note');
    setButtonBusy(btn, true, '上传中…', '上传并开始导入');
    if (note) note.textContent = files.length ? '正在上传 ' + files.length + ' 个文件…' : '正在提交导入任务…';
    try {
      var res = await api('/api/sources/import', { method: 'POST', formData: fd });
      if (epoch !== authEpoch) return;
      var fallback = files.length ? files.map(function (f) { return f.name; }).join('、') : url;
      var jobs = extractJobsFromResponse(res, fallback);
      if (jobs.length) {
        jobs.forEach(function (j) { startJobPolling(j.id, j.label); });
        toast('导入任务已提交，正在轮询任务状态。', 'success');
      } else {
        toast('导入请求已提交，但响应未包含 job_id；请刷新资料列表查看处理状态。', 'warn');
      }
      $('import-files').value = '';
      $('import-url').value = '';
      await loadSources();
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) showFormError('import-error', '导入失败：' + ((err && err.message) || '未知错误'));
    } finally {
      if (epoch === authEpoch) {
        setButtonBusy(btn, false, '', '上传并开始导入');
        if (note) note.textContent = '';
      }
    }
  }

  async function reindexSource(item) {
    var id = sourceIdOf(item);
    if (!id || state.reindexing.has(id)) return;
    var epoch = authEpoch;
    state.reindexing.add(id);
    renderSources();
    try {
      var res = await api('/api/sources/' + encodeURIComponent(id) + '/reindex', { method: 'POST', json: {} });
      if (epoch !== authEpoch) return;
      var jobs = extractJobsFromResponse(res, sourceNameOf(item));
      if (jobs.length) {
        jobs.forEach(function (j) { startJobPolling(j.id, j.label || sourceNameOf(item)); });
        toast('已提交重新索引，正在跟踪任务进度。', 'success');
      } else {
        toast('已提交重新索引请求。', 'success');
      }
      await loadSources();
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) toast('重新索引失败：' + ((err && err.message) || '未知错误'), 'error');
    } finally {
      state.reindexing.delete(id);
      if (epoch === authEpoch) renderSources();
    }
  }

  // ===========================================================================
  // API Key
  // ===========================================================================
  function keyIdOf(item) {
    if (!isObj(item)) return '';
    var v = pick(item, 'id', 'api_key_id', 'key_id');
    return v === undefined ? '' : String(v);
  }

  function keySecretFrom(res) {
    function fromObject(obj) {
      if (!isObj(obj)) return '';
      var direct = pick(obj, 'api_key', 'apiKey', 'plaintext', 'plain_text', 'raw_key', 'rawKey', 'secret', 'key');
      if (typeof direct === 'string' && direct.trim()) return direct.trim();
      if (isObj(direct)) {
        var inner = pick(direct, 'plaintext', 'api_key', 'key', 'value', 'secret');
        if (typeof inner === 'string' && inner.trim()) return inner.trim();
      }
      return '';
    }
    if (isObj(res)) {
      var containers = [res, res.item, res.key_info, res.api_key_info, res.key, res.result, res.data];
      for (var i = 0; i < containers.length; i++) {
        var got = fromObject(containers[i]);
        if (got) return got;
      }
    }
    if (typeof res === 'string') {
      var t = res.trim();
      if (t && t.length <= 512 && !/\s/.test(t)) return t;
    }
    return '';
  }

  function showOneTimeKey(secret, name) {
    var box = $('key-created');
    var input = $('key-created-value');
    var meta = $('key-created-meta');
    if (!box || !input) return;
    if (secret) {
      input.value = secret;
      input.hidden = false;
      if ($('key-copy-btn')) $('key-copy-btn').hidden = false;
      if (meta) meta.textContent = name ? '已创建：' + name : '';
    } else {
      input.value = '';
      input.hidden = true;
      if ($('key-copy-btn')) $('key-copy-btn').hidden = true;
      if (meta) meta.textContent = '服务端响应中没有找到 API Key 明文（api_key）字段。请确认创建请求是否成功，或检查服务端实现。';
    }
    box.hidden = false;
  }

  async function copyText(text) {
    if (!text) return false;
    try {
      if (navigator.clipboard && typeof navigator.clipboard.writeText === 'function') {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch (e) { /* 使用下方回退 */ }
    try {
      var input = $('key-created-value');
      if (!input) return false;
      input.focus();
      input.select();
      return !!document.execCommand('copy');
    } catch (e) { return false; }
  }

  async function onCopyKey() {
    var input = $('key-created-value');
    var value = input ? input.value : '';
    if (!value) { toast('没有可复制的明文。', 'warn'); return; }
    var ok = await copyText(value);
    if (ok) toast('已复制到剪贴板。', 'success');
    else {
      if (input) { input.focus(); input.select(); }
      toast('复制失败，请手动选中并复制。', 'warn');
    }
  }

  function renderKeys() {
    var container = $('keys-list');
    if (!container) return;
    var items = state.keys || [];
    var count = $('keys-count');
    if (count) count.textContent = items.length ? '共 ' + items.length + ' 个 Key' : '';
    container.setAttribute('aria-busy', 'false');
    if (!items.length) {
      container.replaceChildren(emptyBox('还没有 API Key。', '使用上方表单创建一个，明文只会显示一次。'));
      return;
    }
    var rows = items.map(function (item) {
      var id = keyIdOf(item);
      var name = s(pick(item, 'name', 'title', 'display_name')) || '（未命名 Key）';
      var owner = s(pick(item, 'owner', 'owner_name', 'team'));
      var role = s(pick(item, 'role', 'role_name'));
      var scopes = asArray(pick(item, 'scopes', 'scope'));
      var status = s(pick(item, 'status', 'state')) || 'active';
      var statusKey = status.toLowerCase();
      var expiresAt = pick(item, 'expires_at', 'expiresAt');
      var lastUsed = pick(item, 'last_used_at', 'lastUsedAt');

      var nameWrap = el('div', { class: 'cell-body' },
        el('div', { class: 'cell-main' }, name),
        el('div', { class: 'cell-sub mono' }, '#' + (id || '—')));

      var roleWrap = el('div', { class: 'cell-body' },
        el('div', { class: 'cell-main' }, role || '—'),
        el('div', { class: 'cell-sub' }, owner ? '归属：' + owner : '归属：—'));

      var scopeWrap = el('div', { class: 'cell-body' });
      if (scopes.length) {
        var chips = el('div', { class: 'chip-row' });
        scopes.forEach(function (sc) { chips.appendChild(el('span', { class: 'chip' }, s(sc))); });
        scopeWrap.appendChild(chips);
      } else {
        scopeWrap.appendChild(el('span', { class: 'muted small' }, '角色默认'));
      }

      var stateWrap = el('div', { class: 'cell-body' });
      stateWrap.appendChild(el('div', { class: 'badge-row' }, statusBadge(status)));
      if (expiresAt) stateWrap.appendChild(el('div', { class: 'cell-sub' }, '过期：' + formatTime(expiresAt)));

      var actionWrap = el('div', { class: 'cell-body' });
      var actions = el('div', { class: 'actions' });
      var inactive = statusKey === 'revoked' || statusKey === 'expired';
      var revokeBtn = el('button', { class: 'btn btn-danger-ghost btn-sm', type: 'button' }, inactive ? '已失效' : '吊销');
      if (!id || inactive) revokeBtn.disabled = true;
      if (!id) revokeBtn.setAttribute('title', '缺少 Key ID，无法吊销');
      revokeBtn.addEventListener('click', function () { revokeKey(item); });
      actions.appendChild(revokeBtn);
      actionWrap.appendChild(actions);

      return [
        el('td', { 'data-label': '名称' }, nameWrap),
        el('td', { 'data-label': '角色 / 归属' }, roleWrap),
        cell('ACL 策略', policyLabel(pick(item, 'acl_policy_id', 'acl'))),
        el('td', { 'data-label': 'Scopes' }, scopeWrap),
        el('td', { 'data-label': '状态' }, stateWrap),
        cell('最近使用', lastUsed ? formatTime(lastUsed) : '从未使用'),
        cell('创建时间', formatTime(pick(item, 'created_at', 'createdAt'))),
        el('td', { 'data-label': '操作' }, actionWrap)
      ];
    });
    container.replaceChildren(buildTable(['名称', '角色 / 归属', 'ACL 策略', 'Scopes', '状态', '最近使用', '创建时间', '操作'], rows));
  }

  async function loadKeys() {
    if (state.loading.keys) return;
    state.loading.keys = true;
    var epoch = authEpoch;
    var btn = $('keys-refresh');
    setButtonBusy(btn, true, '刷新中…', '刷新列表');
    if (!state.loaded.keys) renderLoading($('keys-list'), '正在加载 API Key 列表…');
    var aclReady = ensureAclOptions().catch(function () { return null; });
    try {
      var data = await api('/api/admin/api-keys');
      if (epoch !== authEpoch) return;
      var items = [];
      if (Array.isArray(data)) items = data;
      else if (isObj(data)) items = asArray(pick(data, 'items', 'api_keys', 'keys', 'data', 'results'));
      state.keys = items;
      state.loaded.keys = true;
      renderKeys();
      await aclReady;
      if (epoch === authEpoch) {
        renderKeys();
        loadRoleBindings();
      }
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return;
      renderLoadError($('keys-list'), (err && err.message) || 'API Key 列表加载失败', loadKeys);
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '刷新列表');
      state.loading.keys = false;
    }
  }

  async function onKeyCreate(ev) {
    ev.preventDefault();
    var form = $('key-form');
    clearInvalid(form);
    showFormError('key-error', '');
    var name = $('key-name').value.trim();
    var owner = $('key-owner').value.trim();
    var role = $('key-role').value;
    var aclRaw = $('key-acl').value;
    if (!name) { failForm('key-error', '请填写 API Key 名称。', $('key-name')); return; }
    if (!role) { failForm('key-error', '请选择角色。', $('key-role')); return; }
    if (!aclRaw) {
      var aclMsg = state.aclLoaded && state.aclPolicies && state.aclPolicies.length
        ? '请选择 ACL 策略。'
        : '暂无可用 ACL 策略。请先到「权限策略」页创建策略，再回来刷新。';
      failForm('key-error', aclMsg, $('key-acl'));
      return;
    }
    var scopes = Array.prototype.slice.call(document.querySelectorAll('#key-scopes input[type="checkbox"]:checked')).map(function (c) { return c.value; });
    // ID 都是不透明字符串：acl_policy_id 原样发送，不做 Number 转换。
    var payload = { name: name, owner: owner, role: role, acl_policy_id: aclRaw, scopes: scopes };
    var epoch = authEpoch;
    setButtonBusy($('key-submit'), true, '创建中…', '创建 API Key');
    try {
      var res = await api('/api/admin/api-keys', { method: 'POST', json: payload });
      if (epoch !== authEpoch) return;
      var secret = keySecretFrom(res);
      showOneTimeKey(secret, name);
      if (secret) toast('API Key 已创建。明文只显示一次，请立即保存。', 'success');
      else toast('API Key 已创建，但响应未包含明文；请检查服务端返回。', 'warn');
      $('key-name').value = '';
      $('key-owner').value = '';
      Array.prototype.forEach.call(document.querySelectorAll('#key-scopes input[type="checkbox"]'), function (c) { c.checked = false; });
      await loadKeys();
      var box = $('key-created');
      if (box && !box.hidden) {
        try { box.scrollIntoView({ behavior: 'smooth', block: 'center' }); } catch (e) { box.scrollIntoView(); }
      }
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) showFormError('key-error', '创建失败：' + ((err && err.message) || '未知错误'));
    } finally {
      if (epoch === authEpoch) setButtonBusy($('key-submit'), false, '', '创建 API Key');
    }
  }

  // ---------------------------------------------------------------------------
  // 动态角色绑定（role_binding）：与 api_key 的基础 role/ACL 叠加，保存即时生效
  // ---------------------------------------------------------------------------
  function fillRoleBindingSelectors() {
    var keySel = $('rb-key');
    if (keySel) {
      var prevKey = keySel.value;
      keySel.replaceChildren();
      var list = state.keys || [];
      keySel.appendChild(el('option', { value: '' }, list.length ? '请选择 API Key…' : '— 暂无 API Key，请先创建 —'));
      list.forEach(function (item) {
        var id = keyIdOf(item);
        if (!id) return;
        var name = s(pick(item, 'name', 'title', 'display_name')) || '（未命名 Key）';
        keySel.appendChild(el('option', { value: id }, name + '（#' + id + '）'));
      });
      keySel.disabled = !list.length;
      var hasPrev = false;
      Array.prototype.forEach.call(keySel.options, function (o) { if (o.value === prevKey) hasPrev = true; });
      if (hasPrev && prevKey !== '') keySel.value = prevKey;
    }
    var aclSel = $('rb-acl');
    if (aclSel) {
      var prevAcl = aclSel.value;
      aclSel.replaceChildren();
      aclSel.appendChild(el('option', { value: '' }, '全局（所有 ACL）'));
      var acls = state.aclPolicies || [];
      acls.forEach(function (item) {
        var id = policyIdOf(item);
        if (!id) return;
        var name = policyNameOf(item) || '（未命名策略）';
        aclSel.appendChild(el('option', { value: id }, '#' + id + ' · ' + name));
      });
      var hasAcl = false;
      Array.prototype.forEach.call(aclSel.options, function (o) { if (o.value === prevAcl) hasAcl = true; });
      aclSel.value = hasAcl ? prevAcl : '';
    }
  }

  function renderRoleBindings() {
    var container = $('rb-list');
    if (!container) return;
    var items = state.roleBindings || [];
    if (!items.length) {
      container.replaceChildren(emptyBox('还没有动态角色绑定。', '基础角色与 ACL 已由 API Key 提供；需要额外域内角色时可在上方添加绑定。'));
      return;
    }
    var rows = items.map(function (b) {
      var acl = s(pick(b, 'acl_policy_id', 'acl'));
      var actions = el('div', { class: 'actions' });
      var del = el('button', { class: 'btn btn-danger-ghost btn-sm', type: 'button' }, '删除');
      del.addEventListener('click', function () { deleteRoleBinding(b); });
      actions.appendChild(del);
      return [
        cell('主体', s(pick(b, 'subject'))),
        cell('角色', s(pick(b, 'role'))),
        cell('ACL 作用域', acl ? policyLabel(acl) : '全局（所有 ACL）'),
        el('td', { 'data-label': '操作' }, actions)
      ];
    });
    container.replaceChildren(buildTable(['主体', '角色', 'ACL 作用域', '操作'], rows));
  }

  async function loadRoleBindings() {
    if (!$('rb-form')) return;
    var epoch = authEpoch;
    try {
      await ensureAclOptions().catch(function () { return null; });
      if (epoch !== authEpoch) return;
      fillRoleBindingSelectors();
      if (!state.roleBindings || !state.roleBindings.length) renderLoading($('rb-list'), '正在加载角色绑定…');
      var data = await api('/api/admin/role-bindings');
      if (epoch !== authEpoch) return;
      state.roleBindings = isObj(data) && Array.isArray(data.items) ? data.items : [];
      renderRoleBindings();
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return;
      renderLoadError($('rb-list'), (err && err.message) || '角色绑定加载失败', loadRoleBindings);
    }
  }

  async function onRoleBindingSubmit(ev) {
    ev.preventDefault();
    showFormError('rb-error', '');
    var keySel = $('rb-key');
    var key = keySel ? keySel.value : '';
    var role = $('rb-role') ? $('rb-role').value : '';
    var acl = $('rb-acl') ? $('rb-acl').value : '';
    if (!key) { failForm('rb-error', '请选择 API Key。', keySel); return; }
    if (!role) { failForm('rb-error', '请选择角色。', $('rb-role')); return; }
    var btn = $('rb-submit');
    var epoch = authEpoch;
    setButtonBusy(btn, true, '保存中…', '添加 / 更新角色绑定');
    try {
      await api('/api/admin/role-bindings', { method: 'POST', json: { api_key_id: key, role: role, acl_policy_id: acl } });
      if (epoch !== authEpoch) return;
      if ($('rb-note')) $('rb-note').textContent = '已保存并即时生效';
      toast('角色绑定已保存。', 'success');
      await loadRoleBindings();
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) showFormError('rb-error', '保存失败：' + ((err && err.message) || '未知错误'));
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '添加 / 更新角色绑定');
    }
  }

  async function deleteRoleBinding(b) {
    var id = s(pick(b, 'id'));
    if (!id) return;
    var subject = s(pick(b, 'subject'));
    var role = s(pick(b, 'role'));
    if (!window.confirm('删除角色绑定 ' + subject + ' → ' + role + '？该主体相关会话将被吊销，权限即时收回。')) return;
    try {
      await api('/api/admin/role-bindings/' + encodeURIComponent(id), { method: 'DELETE' });
      toast('角色绑定已删除。', 'success');
      await loadRoleBindings();
    } catch (err) {
      if (err && err.status !== 401) showFormError('rb-error', '删除失败：' + ((err && err.message) || '未知错误'));
    }
  }

  async function revokeKey(item) {
    var id = keyIdOf(item);
    if (!id) return;
    var name = s(pick(item, 'name', 'title')) || '#' + id;
    if (!window.confirm('确定吊销 API Key「' + name + '」吗？\n\n吊销后使用该 Key 的客户端及已建立的 Web 会话将立即失效，且不可恢复。')) return;
    var epoch = authEpoch;
    try {
      await api('/api/admin/api-keys/' + encodeURIComponent(id) + '/revoke', { method: 'POST', json: {} });
      if (epoch !== authEpoch) return;
      toast('API Key「' + name + '」已吊销。', 'success');
      await loadKeys();
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) toast('吊销失败：' + ((err && err.message) || '未知错误'), 'error');
    }
  }

  // ===========================================================================
  // 知识
  // ===========================================================================
  function knowledgeIdOf(item) {
    if (!isObj(item)) return '';
    var v = pick(item, 'id', 'knowledge_id');
    return v === undefined ? '' : String(v);
  }

  function knowledgeTitleOf(item) {
    return s(pick(item, 'title', 'name')) || '（无标题知识）';
  }

  function renderKnowledge() {
    var container = $('knowledge-list');
    if (!container) return;
    var items = state.knowledge || [];
    var count = $('knowledge-count');
    if (count) count.textContent = items.length ? '显示 ' + items.length + ' 条（上限 50）' : '';
    container.setAttribute('aria-busy', 'false');
    if (!items.length) {
      container.replaceChildren(emptyBox('还没有知识条目。', '可使用上方表单提交人工候选，或通过资料导入生成知识。'));
      return;
    }
    var rows = items.map(function (item) {
      var id = knowledgeIdOf(item);
      var title = knowledgeTitleOf(item);
      var selected = state.selectedKnowledgeId !== null && String(state.selectedKnowledgeId) === id;
      var titleBtn = el('button', { class: 'link-btn title-btn', type: 'button' }, title);
      if (id) titleBtn.addEventListener('click', function () { openKnowledge(id); });
      else titleBtn.disabled = true;
      var nodeId = s(pick(item, 'node_id'));
      var titleWrap = el('div', { class: 'cell-body' },
        titleBtn,
        el('div', { class: 'cell-sub mono' }, '#' + (id || '—') + (nodeId && nodeId !== id ? ' · ' + nodeId : '')));

      var project = s(pick(item, 'project_id', 'project'));
      var domain = s(pick(item, 'knowledge_domain', 'domain'));
      var scopeWrap = el('div', { class: 'cell-body' },
        el('div', { class: 'cell-main' }, project || '—'),
        el('div', { class: 'cell-sub' }, domain ? '知识域：' + domain : '知识域：—'));

      var src = s(pick(item, 'source_type', 'source'));
      var sourceWrap = el('div', { class: 'cell-body' });
      sourceWrap.appendChild(el('div', { class: 'badge-row' }, src ? badge(src, 'neutral') : el('span', { class: 'muted' }, '—')));
      var confRaw = pick(item, 'confidence', 'confidence_score');
      if (confRaw !== undefined) sourceWrap.appendChild(el('div', { class: 'cell-sub' }, '置信度 ' + formatConfidence(confRaw)));

      var statusWrap = el('div', { class: 'cell-body' }, el('div', { class: 'badge-row' }, statusBadge(pick(item, 'status', 'state'))));

      var viewBtn = el('button', { class: 'btn btn-secondary btn-sm', type: 'button' }, '查看详情');
      if (!id) viewBtn.disabled = true;
      viewBtn.addEventListener('click', function () { openKnowledge(id); });
      var actionWrap = el('div', { class: 'cell-body' }, el('div', { class: 'actions' }, viewBtn));

      return {
        className: selected ? 'is-selected' : '',
        cells: [
          el('td', { 'data-label': '标题' }, titleWrap),
          el('td', { 'data-label': '项目 / 知识域' }, scopeWrap),
          el('td', { 'data-label': '来源 / 置信度' }, sourceWrap),
          el('td', { 'data-label': '状态' }, statusWrap),
          cell('更新时间', formatTime(pick(item, 'updated_at', 'updatedAt', 'created_at', 'createdAt'))),
          el('td', { 'data-label': '操作' }, actionWrap)
        ]
      };
    });
    container.replaceChildren(buildTable(['标题', '项目 / 知识域', '来源 / 置信度', '状态', '更新时间', '操作'], rows));
  }

  async function loadKnowledge() {
    if (state.loading.knowledge) return;
    state.loading.knowledge = true;
    var epoch = authEpoch;
    var btn = $('knowledge-refresh');
    setButtonBusy(btn, true, '刷新中…', '刷新列表');
    if (!state.loaded.knowledge) renderLoading($('knowledge-list'), '正在加载知识列表…');
    try {
      var inc = $('knowledge-include-expired') && $('knowledge-include-expired').checked;
      var data = await api('/api/knowledge?limit=50&include_expired=' + (inc ? 'true' : 'false'));
      if (epoch !== authEpoch) return;
      var items = [];
      if (Array.isArray(data)) items = data;
      else if (isObj(data)) items = asArray(pick(data, 'items', 'knowledge', 'data', 'results'));
      state.knowledge = items;
      state.loaded.knowledge = true;
      renderKnowledge();
      if (state.selectedKnowledgeId !== null && !items.some(function (it) { return knowledgeIdOf(it) === state.selectedKnowledgeId; })) {
        closeKnowledgeDetail();
      }
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return;
      renderLoadError($('knowledge-list'), (err && err.message) || '知识列表加载失败', loadKnowledge);
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '刷新列表');
      state.loading.knowledge = false;
    }
  }

  function unwrapKnowledgeDetail(data, fallbackId) {
    var knowledge = null;
    var chunks = [];
    var evidence = [];
    if (isObj(data)) {
      if (isObj(data.knowledge)) knowledge = data.knowledge;
      else if (isObj(data.item)) knowledge = data.item;
      else if (isObj(data.data) && isObj(data.data.knowledge)) knowledge = data.data.knowledge;
      else knowledge = data;
      var cRaw = pick(data, 'chunks', 'knowledge_chunks');
      chunks = Array.isArray(cRaw) ? cRaw : asArray(cRaw);
      var eRaw = pick(data, 'evidence', 'evidences', 'evidence_refs');
      evidence = Array.isArray(eRaw) ? eRaw : asArray(eRaw);
      if (isObj(data.data)) {
        if (!chunks.length) { var c2 = pick(data.data, 'chunks', 'knowledge_chunks'); chunks = Array.isArray(c2) ? c2 : asArray(c2); }
        if (!evidence.length) { var e2 = pick(data.data, 'evidence', 'evidences', 'evidence_refs'); evidence = Array.isArray(e2) ? e2 : asArray(e2); }
      }
      if (isObj(knowledge)) {
        if (!chunks.length) { var c3 = pick(knowledge, 'chunks', 'knowledge_chunks'); if (Array.isArray(c3)) chunks = c3; }
        if (!evidence.length) { var e3 = pick(knowledge, 'evidence', 'evidences', 'evidence_refs'); if (Array.isArray(e3)) evidence = e3; }
      }
    }
    if (!isObj(knowledge)) knowledge = { id: fallbackId };
    return { knowledge: knowledge, chunks: chunks, evidence: evidence };
  }

  function appendKnowledgeBody(wrap, k, chunks, evidence) {
    var summary = s(pick(k, 'summary', 'description'));
    wrap.appendChild(el('div', { class: 'summary-block' + (summary ? '' : ' is-empty') }, summary || '（无摘要）'));

    var chunkSection = el('section', { class: 'subsection' });
    chunkSection.appendChild(el('h3', null, '分块', el('span', { class: 'count-pill' }, String(chunks.length))));
    if (!chunks.length) {
      chunkSection.appendChild(el('p', { class: 'empty' }, '暂无分块。'));
    } else {
      chunks.forEach(function (c, i) {
        if (!isObj(c)) {
          chunkSection.appendChild(el('div', { class: 'chunk' }, el('div', { class: 'chunk-text' }, s(c))));
          return;
        }
        var cmeta = el('div', { class: 'chunk-meta' });
        var cidx = pick(c, 'chunk_index', 'index');
        cmeta.appendChild(el('span', null, '#' + (cidx !== undefined ? s(cidx) : String(i))));
        if (pick(c, 'id') !== undefined) cmeta.appendChild(el('span', null, 'id ' + s(pick(c, 'id'))));
        if (pick(c, 'page_no', 'page') !== undefined) cmeta.appendChild(el('span', null, '第 ' + s(pick(c, 'page_no', 'page')) + ' 页'));
        if (pick(c, 'source_doc_id') !== undefined) cmeta.appendChild(el('span', null, '来源资料 #' + s(pick(c, 'source_doc_id'))));
        chunkSection.appendChild(el('div', { class: 'chunk' }, cmeta,
          el('div', { class: 'chunk-text' }, s(pick(c, 'content', 'text', 'chunk_text')) || '（空分块）')));
      });
    }
    wrap.appendChild(chunkSection);

    var evSection = el('section', { class: 'subsection' });
    evSection.appendChild(el('h3', null, '证据', el('span', { class: 'count-pill' }, String(evidence.length))));
    if (!evidence.length) {
      evSection.appendChild(el('p', { class: 'empty' }, '暂无证据引用。'));
    } else {
      evidence.forEach(function (e) {
        if (!isObj(e)) {
          evSection.appendChild(el('div', { class: 'evidence' }, el('p', { class: 'evidence-quote' }, s(e))));
          return;
        }
        var emeta = el('div', { class: 'evidence-meta' });
        if (pick(e, 'evidence_type', 'type')) emeta.appendChild(el('span', null, '类型：' + s(pick(e, 'evidence_type', 'type'))));
        if (pick(e, 'ref_path', 'ref')) emeta.appendChild(el('span', null, '引用：' + s(pick(e, 'ref_path', 'ref'))));
        if (pick(e, 'page_no', 'page') !== undefined) emeta.appendChild(el('span', null, '第 ' + s(pick(e, 'page_no', 'page')) + ' 页'));
        if (pick(e, 'id') !== undefined) emeta.appendChild(el('span', null, 'id ' + s(pick(e, 'id'))));
        var quote = s(pick(e, 'quote', 'excerpt', 'text'));
        var ev = el('div', { class: 'evidence' }, emeta);
        if (quote) ev.appendChild(el('p', { class: 'evidence-quote' }, quote));
        evSection.appendChild(ev);
      });
    }
    wrap.appendChild(evSection);
  }

  function buildKnowledgeVersionSection(k, kId, versions) {
    var section = el('section', { class: 'subsection', id: 'knowledge-versions' });
    section.appendChild(el('h3', null, '版本历史与回滚', el('span', { class: 'count-pill' }, String(versions.length))));
    var currentVersion = Number(pick(k, 'version') || 0);
    if (!versions.length) {
      section.appendChild(el('p', { class: 'empty' }, '暂无版本历史记录。'));
      return section;
    }
    var sorted = versions.slice().sort(function (a, b) { return Number(pick(b, 'version') || 0) - Number(pick(a, 'version') || 0); });
    var rows = sorted.map(function (v) {
      var verNo = Number(pick(v, 'version') || 0);
      var actionWrap = el('div', { class: 'actions' });
      if (verNo > 0 && verNo < currentVersion) {
        var btn = el('button', { class: 'btn btn-secondary btn-sm', type: 'button' }, '回滚到此版本');
        btn.addEventListener('click', function () {
          if (typeof window.confirm === 'function' && !window.confirm('确认将知识回滚到 v' + verNo + '？当前版本及之后的版本记录将被截断，索引/Wiki 同步更新，并写审计。')) return;
          btn.disabled = true;
          api('/api/admin/knowledge/' + encodeURIComponent(kId) + '/rollback', { method: 'POST', json: { version: verNo } })
            .then(function () { toast('已回滚到 v' + verNo + '。', 'success'); openKnowledge(kId); loadKnowledge(); })
            .catch(function (e) { btn.disabled = false; toast('回滚失败：' + ((e && e.message) || '未知错误'), 'error'); });
        });
        actionWrap.appendChild(btn);
      } else if (verNo === currentVersion) {
        actionWrap.appendChild(badge('当前版本', 'info'));
      } else {
        actionWrap.appendChild(el('span', { class: 'muted' }, '—'));
      }
      return { cells: [
        cell('版本', el('strong', null, 'v' + verNo)),
        cell('状态', statusBadge(pick(v, 'status'))),
        cell('标题', s(pick(v, 'title')) || '—'),
        cell('创建时间', formatTime(pick(v, 'created_at'))),
        el('td', { 'data-label': '操作' }, actionWrap)
      ] };
    });
    section.appendChild(buildTable(['版本', '状态', '标题', '创建时间', '操作'], rows));
    section.appendChild(el('p', { class: 'field-hint' }, '回滚恢复目标版本的标题/摘要/状态与分块快照；当前项目、知识域、有效期、置信度保持现值（版本表未记录这些字段）。回滚会截断目标版本之后的版本链，并写 knowledge_version_rollback 审计。'));
    return section;
  }

  function buildKnowledgeRecheckSection(k, kId) {
    var section = el('section', { class: 'subsection', id: 'knowledge-conflict-recheck' });
    section.appendChild(el('h3', null, '冲突重检（R-03）'));
    var hint = el('p', { class: 'field-hint' }, '重跑冲突检测；若发现未决冲突，候选会降为 provisional 并移出检索索引。');
    var btn = el('button', { class: 'btn btn-secondary btn-sm', type: 'button' }, '重新检测冲突');
    var note = el('span', { class: 'field-hint' });
    btn.addEventListener('click', function () {
      btn.disabled = true;
      api('/api/admin/knowledge/' + encodeURIComponent(kId) + '/conflict/recheck', { method: 'POST', json: {} })
        .then(function (res) {
          var open = Number(pick(res, 'open_conflicts', 'open', 'conflicts') || 0);
          note.textContent = '重检完成：未决冲突 ' + open + ' 个。';
          toast('冲突重检完成（未决 ' + open + ' 个）。', open > 0 ? 'warn' : 'success');
          openKnowledge(kId); loadKnowledge();
        })
        .catch(function (e) { btn.disabled = false; toast('冲突重检失败：' + ((e && e.message) || '未知错误'), 'error'); });
    });
    section.appendChild(hint);
    section.appendChild(el('div', { class: 'form-actions' }, btn, note));
    return section;
  }

  function renderKnowledgeDetail(id, data, versions) {
    var container = $('knowledge-detail');
    if (!container) return;
    var parsed = unwrapKnowledgeDetail(data, id);
    var k = parsed.knowledge;
    var chunks = parsed.chunks;
    var evidence = parsed.evidence;
    var wrap = el('div', { class: 'detail-body' });

    wrap.appendChild(el('div', { class: 'detail-head' }, el('h3', { class: 'detail-title' }, knowledgeTitleOf(k))));

    var badges = el('div', { class: 'badge-row' });
    var kStatus = pick(k, 'status', 'state');
    if (kStatus) badges.appendChild(statusBadge(kStatus));
    var kSource = pick(k, 'source_type');
    if (kSource) badges.appendChild(badge(s(kSource), 'neutral'));
    var kId = pick(k, 'id', 'knowledge_id');
    if (kId !== undefined) badges.appendChild(el('span', { class: 'chip' }, '#' + s(kId)));
    wrap.appendChild(badges);

    var meta = el('div', { class: 'meta-grid' });
    function metaItem(label, value) {
      var textVal = value === undefined || value === null || value === '' ? '—' : value;
      meta.appendChild(el('div', { class: 'meta-item' },
        el('span', { class: 'meta-label' }, label),
        el('div', { class: 'meta-value' }, textVal)));
    }
    metaItem('项目', s(pick(k, 'project_id', 'project')) || '—');
    metaItem('知识域', s(pick(k, 'knowledge_domain', 'domain')) || '—');
    metaItem('置信度', formatConfidence(pick(k, 'confidence', 'confidence_score')));
    metaItem('ACL 策略', policyLabel(pick(k, 'acl_policy_id', 'acl')));
    metaItem('节点 ID', s(pick(k, 'node_id')) || '—');
    metaItem('版本', pick(k, 'version') !== undefined ? 'v' + s(pick(k, 'version')) : '—');
    metaItem('创建时间', formatTime(pick(k, 'created_at', 'createdAt')));
    metaItem('更新时间', formatTime(pick(k, 'updated_at', 'updatedAt')));
    if (pick(k, 'authority_level') !== undefined && pick(k, 'authority_level') !== null) {
      var authText = s(pick(k, 'authority_level'));
      if (pick(k, 'authority_reason')) authText += ' · ' + s(pick(k, 'authority_reason'));
      metaItem('权威等级', authText || '0');
    }
    if (pick(k, 'conflict_state')) metaItem('冲突状态', s(pick(k, 'conflict_state')));
    if (pick(k, 'superseded_by')) metaItem('被取代于', s(pick(k, 'superseded_by')));
    if (pick(k, 'claim_key')) metaItem('结构化事实', s(pick(k, 'claim_key')) + ' = ' + (s(pick(k, 'claim_value')) || '—'));
    wrap.appendChild(meta);

    appendKnowledgeBody(wrap, k, chunks, evidence);
    if (Array.isArray(versions)) wrap.appendChild(buildKnowledgeVersionSection(k, kId, versions));
    wrap.appendChild(buildKnowledgeRecheckSection(k, kId));

    var raw = el('details', { class: 'raw-details' });
    raw.appendChild(el('summary', null, '查看原始 JSON 响应'));
    raw.appendChild(el('pre', { class: 'code-block' }, prettyJson(data)));
    wrap.appendChild(raw);

    container.replaceChildren(wrap);
  }

  function wikiBodyOf(raw) {
    var lines = String(raw || '').split('\n');
    if (lines.length && /^#\s+/.test(lines[0])) lines.shift();
    while (lines.length && lines[0].trim() === '') lines.shift();
    return lines.join('\n');
  }

  function buildKnowledgeEditSection(k, kId, onDone) {
    var section = el('section', { class: 'subsection' });
    section.appendChild(el('h3', null, '人工编辑 / 删除（Web UI）'));
    var actions = el('div', { class: 'form-actions' });
    var toggle = el('button', { class: 'btn btn-secondary btn-sm', type: 'button' }, '编辑');
    var del = el('button', { class: 'btn btn-danger btn-sm', type: 'button' }, '删除');
    actions.appendChild(toggle); actions.appendChild(del);
    section.appendChild(actions);
    var edit = el('div', { hidden: true });
    var title = el('input', { type: 'text', placeholder: '标题' }); title.value = s(pick(k, 'title')) || '';
    var summary = el('textarea', { rows: '4', placeholder: '摘要' }); summary.value = s(pick(k, 'summary')) || '';
    var project = el('input', { type: 'text', placeholder: '项目 ID' }); project.value = s(pick(k, 'project_id', 'project')) || '';
    var domain = el('input', { type: 'text', placeholder: '知识域' }); domain.value = s(pick(k, 'knowledge_domain', 'domain')) || '';
    var validTo = el('input', { type: 'text', placeholder: '有效期 RFC3339（留空=不变）' }); validTo.value = s(pick(k, 'valid_to')) || '';
    var err = el('p', { class: 'form-error', role: 'alert', hidden: true });
    var save = el('button', { class: 'btn btn-primary btn-sm', type: 'button' }, '保存');
    [title, summary, project, domain, validTo].forEach(function (f) { edit.appendChild(el('div', { class: 'field' }, f)); });
    edit.appendChild(err);
    edit.appendChild(save);
    section.appendChild(edit);
    toggle.addEventListener('click', function () { edit.hidden = !edit.hidden; });
    save.addEventListener('click', function () {
      var payload = { title: title.value, summary: summary.value, project_id: project.value, knowledge_domain: domain.value };
      if (validTo.value.trim()) payload.valid_to = validTo.value.trim();
      api('/api/admin/knowledge/' + encodeURIComponent(kId), { method: 'PATCH', json: payload })
        .then(function () { toast('已保存知识编辑（新版本）。', 'success'); if (onDone) onDone(); })
        .catch(function (e) { err.textContent = '保存失败：' + ((e && e.message) || '未知错误'); err.hidden = false; });
    });
    del.addEventListener('click', function () {
      if (typeof window.confirm === 'function' && !window.confirm('确认删除该知识（连同索引与 Wiki 关联，历史审计保留）？')) return;
      api('/api/admin/knowledge/' + encodeURIComponent(kId), { method: 'DELETE' })
        .then(function () { toast('已删除知识。', 'success'); closeKnowledgeDetail(); return loadKnowledge(); })
        .catch(function (e) { toast('删除失败：' + ((e && e.message) || '未知错误'), 'error'); });
    });
    return section;
  }

  function buildWikiEditSection(data, nodeId, onDone) {
    var section = el('section', { class: 'subsection' });
    section.appendChild(el('h3', null, '人工编辑 Wiki（新提交，保留历史）'));
    var edit = el('div');
    var title = el('input', { type: 'text', placeholder: '标题' }); title.value = s(pick(data, 'title')) || '';
    var summary = el('textarea', { rows: '5', placeholder: '摘要 / 正文' }); summary.value = wikiBodyOf(pick(data, 'content'));
    var err = el('p', { class: 'form-error', role: 'alert', hidden: true });
    var save = el('button', { class: 'btn btn-primary btn-sm', type: 'button' }, '保存为新版本');
    edit.appendChild(el('div', { class: 'field' }, title));
    edit.appendChild(el('div', { class: 'field' }, summary));
    edit.appendChild(err);
    edit.appendChild(save);
    section.appendChild(edit);
    save.addEventListener('click', function () {
      api('/api/admin/wiki/' + encodeURIComponent(nodeId) + '/edit', { method: 'POST', json: { title: title.value, summary: summary.value } })
        .then(function () { toast('已写入新的 Wiki 版本。', 'success'); if (onDone) onDone(); })
        .catch(function (e) { err.textContent = '保存失败：' + ((e && e.message) || '未知错误'); err.hidden = false; });
    });
    return section;
  }

  async function openKnowledge(id) {
    if (!id) return;
    var key = String(id);
    var epoch = authEpoch;
    state.selectedKnowledgeId = key;
    state.knowledgeDetailRequest += 1;
    var requestNo = state.knowledgeDetailRequest;
    renderKnowledge();
    var wrap = $('knowledge-detail');
    if ($('knowledge-detail-close')) $('knowledge-detail-close').hidden = false;
    if (wrap) wrap.replaceChildren(loadingBox('正在加载知识详情…'));
    var card = $('knowledge-detail-card');
    if (card && typeof card.scrollIntoView === 'function') {
      var stacked = window.matchMedia && window.matchMedia('(max-width: 1220px)').matches;
      try { card.scrollIntoView({ behavior: 'smooth', block: stacked ? 'start' : 'nearest' }); }
      catch (e) { card.scrollIntoView(); }
    }
    try {
      var data = await api('/api/knowledge/' + encodeURIComponent(key));
      if (epoch !== authEpoch || requestNo !== state.knowledgeDetailRequest) return;
      var versions = null;
      try {
        var vd = await api('/api/admin/knowledge/' + encodeURIComponent(key) + '/versions');
        var rawVersions = Array.isArray(vd) ? vd : asArray(pick(vd, 'items', 'versions', 'data'));
        if (Array.isArray(rawVersions)) versions = rawVersions;
      } catch (verr) {
        if (verr && verr.status === 401) return;
      }
      if (epoch !== authEpoch || requestNo !== state.knowledgeDetailRequest) return;
      renderKnowledgeDetail(key, data, versions);
    } catch (err) {
      if (epoch !== authEpoch || requestNo !== state.knowledgeDetailRequest) return;
      if (err && err.status === 401) return;
      if (wrap) wrap.replaceChildren(errorBox('加载知识详情失败：' + ((err && err.message) || '未知错误'), function () { openKnowledge(key); }));
    }
  }

  function closeKnowledgeDetail() {
    state.selectedKnowledgeId = null;
    state.knowledgeDetailRequest += 1;
    var kd = $('knowledge-detail');
    if (kd) kd.replaceChildren(el('p', { class: 'empty' }, '从左侧列表选择知识条目，查看摘要、分块与原始证据。'));
    if ($('knowledge-detail-close')) $('knowledge-detail-close').hidden = true;
    renderKnowledge();
  }

  async function onKnowledgeCreate(ev) {
    ev.preventDefault();
    var form = $('knowledge-form');
    clearInvalid(form);
    showFormError('knowledge-error', '');
    var title = $('knowledge-title-input').value.trim();
    var summary = $('knowledge-summary').value.trim();
    var project = $('knowledge-project').value.trim();
    var domain = $('knowledge-domain').value.trim();
    var sourceType = $('knowledge-source-type').value || 'manual';
    var claimKey = $('knowledge-claim-key') ? $('knowledge-claim-key').value.trim() : '';
    var claimValue = $('knowledge-claim-value') ? $('knowledge-claim-value').value.trim() : '';
    if (!title) { failForm('knowledge-error', '请填写知识标题。', $('knowledge-title-input')); return; }
    if (!summary) { failForm('knowledge-error', '请填写摘要，用于说明该知识的结论与依据。', $('knowledge-summary')); return; }
    var payload = { title: title, summary: summary, project_id: project, knowledge_domain: domain, source_type: sourceType };
    if (claimKey) { payload.claim_key = claimKey; payload.claim_value = claimValue; }
    var epoch = authEpoch;
    setButtonBusy($('knowledge-submit'), true, '提交中…', '提交候选');
    try {
      var res = await api('/api/knowledge', { method: 'POST', json: payload });
      if (epoch !== authEpoch) return;
      toast('知识候选已提交，将进入复核与质量门流程。', 'success');
      $('knowledge-title-input').value = '';
      $('knowledge-summary').value = '';
      if ($('knowledge-claim-key')) $('knowledge-claim-key').value = '';
      if ($('knowledge-claim-value')) $('knowledge-claim-value').value = '';
      var newId = '';
      if (isObj(res)) {
        newId = s(pick(res, 'id', 'knowledge_id'));
        if (!newId && isObj(res.knowledge)) newId = s(pick(res.knowledge, 'id', 'knowledge_id'));
        if (!newId && isObj(res.item)) newId = s(pick(res.item, 'id', 'knowledge_id'));
      }
      await loadKnowledge();
      if (newId && epoch === authEpoch) openKnowledge(newId);
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) showFormError('knowledge-error', '提交失败：' + ((err && err.message) || '未知错误'));
    } finally {
      if (epoch === authEpoch) setButtonBusy($('knowledge-submit'), false, '', '提交候选');
    }
  }
  // ===========================================================================
  // 内容（LLM-Wiki 节点、版本与关联知识）
  // ===========================================================================
  function contentNodeIdOf(item) {
    if (!isObj(item)) return '';
    var v = pick(item, 'node_id', 'nodeId', 'id');
    return v === undefined ? '' : String(v);
  }

  function contentNodeTitleOf(item) {
    if (!isObj(item)) return '（未命名节点）';
    return s(pick(item, 'title')) || s(pick(item, 'node_id')) || '（未命名节点）';
  }

  function contentShortHash(hash) {
    var t = s(hash);
    return t.length > 10 ? t.slice(0, 10) : t;
  }

  function contentIsHistorical(data) {
    if (!isObj(data)) return false;
    if (data.is_current === false) return true;
    if (data.is_current === true) return false;
    var view = s(data.view_commit);
    var tip = s(data.commit_hash);
    return !!(view && tip && view !== tip);
  }

  function contentFilteredNodes() {
    var q = s(state.contentQuery).trim().toLowerCase();
    var nodes = state.contentNodes || [];
    if (!q) return nodes;
    return nodes.filter(function (item) {
      var hay = [pick(item, 'title'), pick(item, 'project_id'), pick(item, 'knowledge_domain'), pick(item, 'excerpt'), pick(item, 'node_id')]
        .map(function (x) { return s(x).toLowerCase(); }).join('\n');
      return hay.indexOf(q) !== -1;
    });
  }

  function renderContentList() {
    var container = $('content-list');
    if (!container) return;
    var all = state.contentNodes || [];
    var filtered = contentFilteredNodes();
    var query = s(state.contentQuery).trim();
    var count = $('content-count');
    if (count) count.textContent = !all.length ? '共 0 个节点' : (query ? '筛选 ' + filtered.length + ' / ' + all.length + ' 个节点' : '共 ' + all.length + ' 个节点');
    container.setAttribute('aria-busy', 'false');
    if (!all.length) {
      container.replaceChildren(emptyBox('当前 LLM-Wiki 暂无可显示内容。', '只有通过质量门并自动发布的正式知识会写入 LLM-Wiki。'));
      return;
    }
    if (!filtered.length) {
      container.replaceChildren(emptyBox('没有匹配「' + query + '」的节点。', '调整关键词，或清空搜索框查看全部节点。'));
      return;
    }
    var list = el('ul', { class: 'content-items' });
    filtered.forEach(function (item) {
      var id = contentNodeIdOf(item);
      var selected = state.selectedContentNodeId !== null && state.selectedContentNodeId === id;
      var title = contentNodeTitleOf(item);
      var v = pick(item, 'version');
      var status = pick(item, 'status');
      var project = s(pick(item, 'project_id'));
      var domain = s(pick(item, 'knowledge_domain'));
      var excerpt = s(pick(item, 'excerpt'));
      var top = el('span', { class: 'content-item-top' },
        el('span', { class: 'content-item-title' }, title),
        el('span', { class: 'content-item-badges' },
          v !== undefined ? badge('v' + s(v), 'neutral') : null,
          status ? statusBadge(status) : null));
      var metaBits = [];
      metaBits.push(project ? '项目 ' + project : '项目 —');
      metaBits.push(domain ? '知识域 ' + domain : '知识域 —');
      var footBits = ['更新于 ' + formatTime(pick(item, 'updated_at', 'updatedAt'))];
      if (pick(item, 'version_count') !== undefined) footBits.push(s(pick(item, 'version_count')) + ' 个版本');
      var btn = el('button', { class: 'content-item' + (selected ? ' is-selected' : ''), type: 'button' },
        top,
        el('span', { class: 'content-item-meta' }, metaBits.join(' · ')),
        el('span', { class: 'content-item-excerpt' }, excerpt || '（暂无摘要）'),
        el('span', { class: 'content-item-foot' }, footBits.join(' · ')));
      if (selected) btn.setAttribute('aria-current', 'true');
      btn.addEventListener('click', function () { openContent(id, null); });
      list.appendChild(el('li', { class: 'content-item-li' }, btn));
    });
    container.replaceChildren(list);
  }

  function renderContentEmptyDetail() {
    var wrap = $('content-detail');
    if (!wrap) return;
    wrap.replaceChildren(emptyBox('当前 LLM-Wiki 暂无可显示内容。', '只有通过质量门并自动发布的正式知识会写入 LLM-Wiki。'));
  }

  function onContentSearchInput() {
    var input = $('content-search');
    state.contentQuery = input ? String(input.value || '') : '';
    renderContentList();
  }

  // 轻量 Markdown 块级渲染：全部通过 DOM 节点 + textContent / createTextNode，绝不使用 innerHTML。
  // 支持 #/##/### 标题、段落、无序/有序列表、围栏代码块、引用、分隔线，以及 **粗体** 与行内 code。
  function appendWikiInline(parent, text) {
    var raw = s(text);
    var pattern = /(\x60[^\x60\n]+\x60|\*\*[^*\n]+\*\*)/g;
    var last = 0;
    var m = pattern.exec(raw);
    while (m) {
      if (m.index > last) parent.appendChild(document.createTextNode(raw.slice(last, m.index)));
      var token = m[0];
      if (token.charAt(0) === '\x60') parent.appendChild(el('code', null, token.slice(1, -1)));
      else parent.appendChild(el('strong', null, token.slice(2, -2)));
      last = m.index + token.length;
      m = pattern.exec(raw);
    }
    if (last < raw.length) parent.appendChild(document.createTextNode(raw.slice(last)));
  }

  function renderWikiMarkdown(source) {
    var text = s(source).replace(/\r\n?/g, '\n');
    var wrap = el('div', { class: 'wiki-body' });
    if (!text.trim()) {
      wrap.appendChild(el('p', { class: 'empty' }, '（正文为空）'));
      return wrap;
    }
    var lines = text.split('\n');
    var i = 0;
    var para = [];
    function flushPara() {
      if (!para.length) return;
      var p = el('p', { class: 'wiki-p' });
      appendWikiInline(p, para.join('\n'));
      wrap.appendChild(p);
      para = [];
    }
    while (i < lines.length) {
      var line = lines[i];
      var fence = /^\s*\x60\x60\x60(.*)$/.exec(line);
      if (fence) {
        flushPara();
        var lang = fence[1].trim();
        var codeLines = [];
        i += 1;
        while (i < lines.length && !/^\s*\x60\x60\x60\s*$/.test(lines[i])) { codeLines.push(lines[i]); i += 1; }
        if (i < lines.length) i += 1;
        var codeBlock = el('div', { class: 'wiki-code-block' });
        if (lang) codeBlock.appendChild(el('div', { class: 'wiki-code-lang' }, lang));
        codeBlock.appendChild(el('pre', { class: 'code-block wiki-code' }, codeLines.join('\n')));
        wrap.appendChild(codeBlock);
        continue;
      }
      if (!line.trim()) { flushPara(); i += 1; continue; }
      var heading = /^\s{0,3}(#{1,3})\s+(.*?)\s*#*\s*$/.exec(line);
      if (heading) {
        flushPara();
        var level = heading[1].length;
        var h = el(level === 1 ? 'h1' : (level === 2 ? 'h2' : 'h3'), { class: 'wiki-h wiki-h' + level });
        appendWikiInline(h, heading[2]);
        wrap.appendChild(h);
        i += 1;
        continue;
      }
      if (/^\s*[-*+]\s+/.test(line)) {
        flushPara();
        var ul = el('ul', { class: 'wiki-list' });
        while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) {
          var li = el('li');
          appendWikiInline(li, lines[i].replace(/^\s*[-*+]\s+/, ''));
          ul.appendChild(li);
          i += 1;
        }
        wrap.appendChild(ul);
        continue;
      }
      if (/^\s*\d+[.)]\s+/.test(line)) {
        flushPara();
        var ol = el('ol', { class: 'wiki-list' });
        while (i < lines.length && /^\s*\d+[.)]\s+/.test(lines[i])) {
          var oli = el('li');
          appendWikiInline(oli, lines[i].replace(/^\s*\d+[.)]\s+/, ''));
          ol.appendChild(oli);
          i += 1;
        }
        wrap.appendChild(ol);
        continue;
      }
      if (/^\s{0,3}([-*_])(?:\s*\1){2,}\s*$/.test(line)) {
        flushPara();
        wrap.appendChild(el('hr', { class: 'wiki-hr' }));
        i += 1;
        continue;
      }
      if (/^\s*>\s?/.test(line)) {
        flushPara();
        var qLines = [];
        while (i < lines.length && /^\s*>\s?/.test(lines[i])) { qLines.push(lines[i].replace(/^\s*>\s?/, '')); i += 1; }
        var bq = el('blockquote', { class: 'wiki-quote' });
        appendWikiInline(bq, qLines.join('\n'));
        wrap.appendChild(bq);
        continue;
      }
      para.push(line);
      i += 1;
    }
    flushPara();
    return wrap;
  }

  function renderContentDetail(data) {
    var container = $('content-detail');
    if (!container) return;
    var wrap = el('div', { class: 'detail-body content-detail-body' });
    var isHistorical = contentIsHistorical(data);
    var knowledge = isObj(data.knowledge) ? data.knowledge : null;
    var chunks = Array.isArray(data.chunks) ? data.chunks : [];
    var evidence = Array.isArray(data.evidence) ? data.evidence : [];
    var versions = Array.isArray(data.versions) ? data.versions : [];
    var nodeId = s(pick(data, 'node_id')) || s(state.selectedContentNodeId) || '';
    var title = s(pick(data, 'title')) || (knowledge ? knowledgeTitleOf(knowledge) : '') || nodeId || '（未命名节点）';
    var viewVersion = pick(data, 'version');
    if (viewVersion === undefined) {
      for (var vi = 0; vi < versions.length; vi++) {
        if (isObj(versions[vi]) && versions[vi].is_viewed === true) { viewVersion = pick(versions[vi], 'version'); break; }
      }
    }
    var currentVersion = pick(data, 'current_version');
    if (currentVersion === undefined) {
      for (var ci = 0; ci < versions.length; ci++) {
        if (isObj(versions[ci]) && versions[ci].is_current === true) { currentVersion = pick(versions[ci], 'version'); break; }
      }
    }
    var viewStatus = pick(data, 'status', 'current_status');
    var confidence = pick(data, 'confidence');
    if (confidence === undefined && knowledge) confidence = pick(knowledge, 'confidence');
    var project = s(pick(data, 'project_id')) || (knowledge ? s(pick(knowledge, 'project_id')) : '');
    var domain = s(pick(data, 'knowledge_domain')) || (knowledge ? s(pick(knowledge, 'knowledge_domain')) : '');
    var tipHash = s(pick(data, 'commit_hash'));
    var tipShort = contentShortHash(tipHash);

    wrap.appendChild(el('div', { class: 'detail-head' }, el('h3', { class: 'detail-title' }, title)));

    var badges = el('div', { class: 'badge-row content-detail-badges' });
    if (viewStatus) badges.appendChild(statusBadge(viewStatus));
    if (viewVersion !== undefined) badges.appendChild(badge('v' + s(viewVersion), 'primary'));
    if (isHistorical) badges.appendChild(badge('历史版本', 'warn'));
    var sourceType = s(pick(data, 'source_type')) || (knowledge ? s(pick(knowledge, 'source_type')) : '');
    if (sourceType) badges.appendChild(badge(sourceType, 'neutral'));
    wrap.appendChild(badges);

    if (!isHistorical && versions.length >= 2) {
      var actions = el('div', { style: 'margin: 6px 0 2px;' });
      var rb = el('button', { class: 'btn btn-danger btn-sm', type: 'button' }, '回滚到上一版');
      rb.addEventListener('click', function () {
        if (!window.confirm('确认将该 LLM-Wiki 节点回滚到上一个版本？关联知识将回到 provisional 并退出检索。')) return;
        rb.disabled = true;
        api('/api/admin/wiki/' + encodeURIComponent(nodeId) + '/rollback', { method: 'POST', json: { commit_hash: '' } })
          .then(function () { toast('已回滚到上一版。', 'success'); openContent(nodeId, null); })
          .catch(function (err) { toast('回滚失败：' + ((err && err.message) || '未知错误'), 'error'); rb.disabled = false; });
      });
      actions.appendChild(rb);
      wrap.appendChild(actions);
    }

    if (isHistorical) {
      var viewCommit = s(pick(data, 'view_commit')) || s(state.contentViewCommit) || '';
      var viewShort = contentShortHash(viewCommit);
      var viewVerText = viewVersion !== undefined ? ' v' + s(viewVersion) : '';
      var curVerText = currentVersion !== undefined ? 'v' + s(currentVersion) : '—';
      var banner = el('div', { class: 'wiki-history-bar', role: 'status' },
        el('span', { class: 'wiki-history-text' }, '正在查看历史版本' + viewVerText + '（' + (viewShort || '—') + '），当前版本为 ' + curVerText));
      var backBtn = el('button', { class: 'btn btn-secondary btn-sm', type: 'button' }, '回到当前版本');
      backBtn.addEventListener('click', function () { openContent(nodeId, null); });
      banner.appendChild(backBtn);
      wrap.appendChild(banner);
    }

    var meta = el('div', { class: 'meta-grid' });
    function metaItem(label, value) {
      var textVal = value === undefined || value === null || value === '' ? '—' : value;
      meta.appendChild(el('div', { class: 'meta-item' },
        el('span', { class: 'meta-label' }, label),
        el('div', { class: 'meta-value' }, textVal)));
    }
    metaItem('项目', project || '—');
    metaItem('知识域', domain || '—');
    metaItem('版本', viewVersion !== undefined ? 'v' + s(viewVersion) : '—');
    metaItem('置信度', formatConfidence(confidence));
    metaItem('节点 ID', el('span', { class: 'mono' }, nodeId || '—'));
    if (tipShort) {
      var tipNode = el('span', { class: 'mono' }, tipShort);
      if (tipHash) tipNode.setAttribute('title', tipHash);
      metaItem('当前提交', tipNode);
    } else {
      metaItem('当前提交', '—');
    }
    metaItem('更新时间', formatTime(pick(data, 'updated_at', 'updatedAt')));
    wrap.appendChild(meta);

    // Wiki 正文（按所选版本）
    var bodySection = el('section', { class: 'subsection wiki-body-section' });
    bodySection.appendChild(el('h3', null, 'Wiki 正文'));
    var rawMarkdown = s(pick(data, 'content'));
    bodySection.appendChild(renderWikiMarkdown(rawMarkdown));
    var rawDetails = el('details', { class: 'raw-details wiki-raw' });
    rawDetails.appendChild(el('summary', null, '查看原始 Markdown'));
    rawDetails.appendChild(el('pre', { class: 'code-block wiki-raw-md' }, rawMarkdown || '（空）'));
    bodySection.appendChild(rawDetails);
    wrap.appendChild(bodySection);

    // 版本历史
    var historySection = el('section', { class: 'subsection wiki-versions-section' });
    historySection.appendChild(el('h3', null, '版本历史', el('span', { class: 'count-pill' }, String(versions.length))));
    if (!versions.length) {
      historySection.appendChild(el('p', { class: 'empty' }, '暂无版本记录。'));
    } else {
      var vlist = el('ul', { class: 'wiki-versions' });
      versions.forEach(function (ver) {
        if (!isObj(ver)) return;
        var commit = s(pick(ver, 'commit_hash'));
        var short = s(pick(ver, 'commit_short')) || contentShortHash(commit);
        var verNo = pick(ver, 'version');
        if (verNo === undefined && isObj(ver.meta)) verNo = pick(ver.meta, 'version');
        var verStatus = pick(ver, 'status');
        if (verStatus === undefined && isObj(ver.meta)) verStatus = pick(ver.meta, 'status');
        var isCurrent = ver.is_current === true;
        var isViewed = ver.is_viewed === true;
        var vMain = el('span', { class: 'wiki-version-main' },
          el('span', { class: 'wiki-version-title' }, verNo !== undefined ? 'v' + s(verNo) : 'v?'),
          el('code', { class: 'wiki-version-hash' }, short || '—'),
          verStatus ? statusBadge(verStatus) : null,
          isCurrent ? badge('当前', 'ok') : null,
          isViewed ? badge('正在查看', 'primary') : null);
        var vBtn = el('button', { class: 'wiki-version' + (isViewed ? ' is-viewed' : ''), type: 'button' }, vMain,
          el('span', { class: 'wiki-version-time muted small' }, formatTime(pick(ver, 'timestamp', 'created_at'))));
        if (isViewed) vBtn.setAttribute('aria-current', 'true');
        if (commit) vBtn.addEventListener('click', function () { openContent(nodeId, commit); });
        else vBtn.disabled = true;
        vlist.appendChild(el('li', null, vBtn));
      });
      historySection.appendChild(vlist);
    }
    wrap.appendChild(historySection);

    // 关联知识详情
    var relSection = el('section', { class: 'subsection wiki-knowledge-section' });
    relSection.appendChild(el('h3', null, '关联知识详情'));
    if (knowledge) {
      var kid = knowledgeIdOf(knowledge) || s(pick(data, 'knowledge_id'));
      var relHead = el('div', { class: 'wiki-related-head' },
        el('span', { class: 'muted small' }, '关联知识：' + (kid ? '#' + kid : '—')));
      var openBtn = el('button', { class: 'btn btn-secondary btn-sm', type: 'button' }, '在「知识」页查看');
      if (kid) openBtn.addEventListener('click', function () { openContentKnowledge(kid); });
      else openBtn.disabled = true;
      relHead.appendChild(openBtn);
      relSection.appendChild(relHead);
      appendKnowledgeBody(relSection, knowledge, chunks, evidence);
    } else {
      relSection.appendChild(el('p', { class: 'empty' }, '该 LLM-Wiki 节点暂无关联的知识条目（可能已被删除，或仅有 Wiki 历史内容）。'));
    }
    wrap.appendChild(relSection);

    if (!isHistorical) {
      wrap.appendChild(buildWikiEditSection(data, nodeId, function () { openContent(nodeId, null, { noFallback: true }); }));
    }

    var jsonDetails = el('details', { class: 'raw-details' });
    jsonDetails.appendChild(el('summary', null, '查看原始 JSON 响应'));
    jsonDetails.appendChild(el('pre', { class: 'code-block' }, prettyJson(data)));
    wrap.appendChild(jsonDetails);

    container.replaceChildren(wrap);
  }

  function openContentKnowledge(kid) {
    if (!kid) return;
    activateTab('knowledge');
    openKnowledge(kid);
  }

  async function openContent(nodeId, commit, opts) {
    if (!nodeId) return;
    var key = String(nodeId);
    var epoch = authEpoch;
    var options = opts || {};
    var viewCommit = commit ? String(commit) : '';
    state.selectedContentNodeId = key;
    state.contentViewCommit = viewCommit || null;
    state.contentDetailRequest += 1;
    var requestNo = state.contentDetailRequest;
    renderContentList();
    var wrap = $('content-detail');
    if (wrap) wrap.replaceChildren(loadingBox(viewCommit ? '正在加载历史版本…' : '正在加载 LLM-Wiki 正文…'));
    var path = '/api/admin/wiki/' + encodeURIComponent(key) + (viewCommit ? '?commit=' + encodeURIComponent(viewCommit) : '');
    try {
      var data = await api(path);
      if (epoch !== authEpoch || requestNo !== state.contentDetailRequest) return;
      if (!isObj(data)) throw new ApiError('LLM-Wiki 详情响应格式无法识别。', 0, 'BAD_RESPONSE', null);
      state.contentDetail = data;
      state.contentViewCommit = contentIsHistorical(data) ? (s(pick(data, 'view_commit')) || viewCommit || null) : null;
      renderContentDetail(data);
    } catch (err) {
      if (epoch !== authEpoch || requestNo !== state.contentDetailRequest) return;
      if (err && err.status === 401) return;
      if (viewCommit && err && (err.status === 400 || err.status === 404) && !options.noFallback) {
        toast('该历史版本已不可用，已回到当前版本。', 'warn');
        return openContent(key, null, { noFallback: true });
      }
      if (wrap) wrap.replaceChildren(errorBox('加载 LLM-Wiki 详情失败：' + ((err && err.message) || '未知错误'), function () { openContent(key, viewCommit || null); }));
    }
  }

  async function loadContent() {
    if (state.loading.content) return;
    state.loading.content = true;
    var epoch = authEpoch;
    var btn = $('content-refresh');
    setButtonBusy(btn, true, '刷新中…', '刷新列表');
    if (!state.loaded.content) renderLoading($('content-list'), '正在加载 LLM-Wiki 节点…');
    try {
      var data = await api('/api/admin/wiki');
      if (epoch !== authEpoch) return;
      var items = [];
      if (Array.isArray(data)) items = data;
      else if (isObj(data)) items = asArray(pick(data, 'items', 'nodes', 'data', 'results'));
      state.contentNodes = items;
      state.loaded.content = true;
      var count = $('content-count');
      if (count && isObj(data) && data.generated_at) count.setAttribute('title', '列表生成于 ' + formatTime(data.generated_at));
      if (!items.length) {
        state.selectedContentNodeId = null;
        state.contentViewCommit = null;
        state.contentDetail = null;
        state.contentDetailRequest += 1;
        renderContentList();
        renderContentEmptyDetail();
        return;
      }
      var keepId = state.selectedContentNodeId;
      var keep = keepId !== null && items.some(function (it) { return contentNodeIdOf(it) === keepId; });
      if (!keep) {
        state.selectedContentNodeId = contentNodeIdOf(items[0]);
        state.contentViewCommit = null;
      }
      renderContentList();
      await openContent(state.selectedContentNodeId, state.contentViewCommit);
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return;
      renderLoadError($('content-list'), (err && err.message) || 'LLM-Wiki 列表加载失败', loadContent);
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '刷新列表');
      state.loading.content = false;
    }
  }

  // ===========================================================================
  // 知识复核
  // ===========================================================================
  function ticketIdOf(item) {
    if (!isObj(item)) return '';
    var v = pick(item, 'id', 'ticket_id');
    return v === undefined ? '' : String(v);
  }

  function ticketKnowledgeIdOf(item) {
    if (!isObj(item)) return '';
    var v = pick(item, 'knowledge_id', 'knowledgeId');
    return v === undefined ? '' : String(v);
  }

  function ticketStatusOf(item) {
    if (!isObj(item)) return '';
    return s(pick(item, 'status', 'state')).trim().toLowerCase();
  }

  function ticketDecidable(item) {
    if (!isObj(item)) return false;
    var st = ticketStatusOf(item);
    return st !== 'approved' && st !== 'rejected' && st !== 'closed' && st !== 'decided' && st !== 'dismissed';
  }

  function renderReview() {
    var container = $('review-list');
    if (!container) return;
    var items = state.reviewTickets || [];
    var count = $('review-count');
    var isOpen = state.reviewStatus === 'open';
    if (count) count.textContent = items.length ? '共 ' + items.length + ' 个工单' : '';
    container.setAttribute('aria-busy', 'false');
    if (!items.length) {
      container.replaceChildren(emptyBox(
        isOpen ? '没有待处理的复核工单。' : '没有复核工单。',
        isOpen ? '当前没有待决策的知识候选，可切换到「全部」查看历史工单。' : '切换到「待处理」查看尚未决策的工单。'));
      return;
    }
    var rows = items.map(function (item) {
      var id = ticketIdOf(item);
      var kid = ticketKnowledgeIdOf(item);
      var reason = s(pick(item, 'reason', 'message', 'description'));
      var kind = s(pick(item, 'kind', 'type'));
      var status = s(pick(item, 'status', 'state'));
      var selected = state.selectedTicketId !== null && String(state.selectedTicketId) === id;

      var kidBtn = el('button', { class: 'link-btn title-btn', type: 'button' }, '#' + (kid || '—'));
      if (id) kidBtn.addEventListener('click', function () { openReviewTicket(id); });
      else kidBtn.disabled = true;
      var kidWrap = el('div', { class: 'cell-body' },
        kidBtn,
        el('div', { class: 'cell-sub mono' }, '工单 ' + (id ? shortId(id) : '—')));

      var reasonWrap = el('div', { class: 'cell-body' },
        el('div', { class: 'cell-main' }, reason || '（无复核原因）'));
      if (kind) reasonWrap.appendChild(el('div', { class: 'cell-sub' }, '类型：' + kind));

      var statusWrap = el('div', { class: 'cell-body' }, el('div', { class: 'badge-row' }, statusBadge(status)));

      var viewBtn = el('button', { class: 'btn btn-secondary btn-sm', type: 'button' }, '查看详情');
      if (!id) viewBtn.disabled = true;
      viewBtn.addEventListener('click', function () { openReviewTicket(id); });
      var actionWrap = el('div', { class: 'cell-body' }, el('div', { class: 'actions' }, viewBtn));

      return {
        className: selected ? 'is-selected' : '',
        cells: [
          el('td', { 'data-label': '知识' }, kidWrap),
          el('td', { 'data-label': '复核原因' }, reasonWrap),
          el('td', { 'data-label': '状态' }, statusWrap),
          cell('创建时间', formatTime(pick(item, 'created_at', 'createdAt'))),
          el('td', { 'data-label': '操作' }, actionWrap)
        ]
      };
    });
    container.replaceChildren(buildTable(['知识', '复核原因', '状态', '创建时间', '操作'], rows));
  }

  async function loadReview() {
    if (state.loading.review) return;
    state.loading.review = true;
    var epoch = authEpoch;
    var btn = $('review-refresh');
    setButtonBusy(btn, true, '刷新中…', '刷新列表');
    var status = state.reviewStatus || 'open';
    if (!state.loaded.review) renderLoading($('review-list'), '正在加载复核工单…');
    try {
      var data = await api('/api/review/tickets?status=' + encodeURIComponent(status) + '&limit=100');
      if (epoch !== authEpoch) return;
      var items = [];
      if (Array.isArray(data)) items = data;
      else if (isObj(data)) items = asArray(pick(data, 'items', 'tickets', 'data', 'results'));
      state.reviewTickets = items;
      state.loaded.review = true;
      renderReview();
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return;
      renderLoadError($('review-list'), (err && err.message) || '复核工单加载失败', loadReview);
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '刷新列表');
      state.loading.review = false;
    }
  }

  function renderReviewDetail(id, ticket, knowledge, chunks, evidence) {
    var container = $('review-detail');
    if (!container) return;
    var wrap = el('div', { class: 'detail-body' });

    wrap.appendChild(el('div', { class: 'detail-head' },
      el('h3', { class: 'detail-title' }, '工单 ' + (id ? shortId(id) : '—'))));

    var kid = ticket ? ticketKnowledgeIdOf(ticket) : '';
    var badges = el('div', { class: 'badge-row' });
    if (ticket) badges.appendChild(statusBadge(pick(ticket, 'status', 'state')));
    if (ticket) {
      var kind = s(pick(ticket, 'kind', 'type'));
      if (kind) badges.appendChild(badge(kind, 'neutral'));
    }
    if (kid) badges.appendChild(el('span', { class: 'chip' }, '知识 #' + kid));
    wrap.appendChild(badges);

    var meta = el('div', { class: 'meta-grid' });
    function metaItem(label, value) {
      var textVal = value === undefined || value === null || value === '' ? '—' : value;
      meta.appendChild(el('div', { class: 'meta-item' },
        el('span', { class: 'meta-label' }, label),
        el('div', { class: 'meta-value' }, textVal)));
    }
    metaItem('知识 ID', kid || '—');
    metaItem('创建者', s(pick(ticket, 'created_by', 'creator')) || '—');
    metaItem('创建时间', formatTime(pick(ticket, 'created_at', 'createdAt')));
    metaItem('决策时间', formatTime(pick(ticket, 'decided_at', 'decidedAt')));
    metaItem('决策者', s(pick(ticket, 'decided_by', 'decider')) || '—');
    wrap.appendChild(meta);

    var reason = s(pick(ticket, 'reason', 'message', 'description'));
    var reasonSection = el('section', { class: 'subsection' });
    reasonSection.appendChild(el('h3', null, '复核原因'));
    reasonSection.appendChild(el('div', { class: 'summary-block' + (reason ? '' : ' is-empty') }, reason || '（无复核原因）'));
    wrap.appendChild(reasonSection);

    var note = s(pick(ticket, 'note'));
    if (note) {
      var noteSection = el('section', { class: 'subsection' });
      noteSection.appendChild(el('h3', null, '决策备注'));
      noteSection.appendChild(el('div', { class: 'summary-block' }, note));
      wrap.appendChild(noteSection);
    }

    var candSection = el('section', { class: 'subsection' });
    candSection.appendChild(el('h3', null, '候选知识'));
    if (knowledge) {
      appendKnowledgeBody(candSection, knowledge, chunks, evidence);
    } else {
      candSection.appendChild(el('p', { class: 'empty' }, kid ? '无法加载候选知识（可能已被删除或不可见）。' : '该工单缺少 knowledge_id，无法加载候选知识。'));
    }
    wrap.appendChild(candSection);

    if (ticketDecidable(ticket)) {
      var form = el('form', { class: 'form review-decision-form' });
      form.setAttribute('novalidate', '');
      var field = el('div', { class: 'field' });
      field.appendChild(el('label', { class: 'field-label', for: 'review-note' }, '决策备注（可选）'));
      field.appendChild(el('textarea', { id: 'review-note', rows: '2', placeholder: '可选：记录通过 / 拒绝的理由，将随决策写入工单。' }));
      field.appendChild(el('span', { class: 'field-hint' }, '决策备注为可选；会随决策写入工单并记录到审计日志。'));
      form.appendChild(field);
      var actions = el('div', { class: 'form-actions' });
      var approveBtn = el('button', { class: 'btn btn-primary', type: 'button', id: 'review-approve' }, '通过');
      var rejectBtn = el('button', { class: 'btn btn-danger-ghost', type: 'button', id: 'review-reject' }, '拒绝');
      approveBtn.addEventListener('click', function () { decideReview('approve'); });
      rejectBtn.addEventListener('click', function () { decideReview('reject'); });
      actions.appendChild(approveBtn);
      actions.appendChild(rejectBtn);
      form.appendChild(actions);
      wrap.appendChild(el('section', { class: 'subsection' },
        el('h3', null, '决策'),
        form));
    }

    container.replaceChildren(wrap);
  }

  async function openReviewTicket(id) {
    if (!id) return;
    var key = String(id);
    var epoch = authEpoch;
    state.selectedTicketId = key;
    state.reviewDetailRequest += 1;
    var requestNo = state.reviewDetailRequest;
    var ticket = (state.reviewTickets || []).filter(function (x) { return ticketIdOf(x) === key; })[0] || null;
    renderReview();
    var wrap = $('review-detail');
    if ($('review-detail-close')) $('review-detail-close').hidden = false;
    if (wrap) wrap.replaceChildren(loadingBox('正在加载工单与候选知识…'));
    var card = $('review-detail-card');
    if (card && typeof card.scrollIntoView === 'function') {
      var stacked = window.matchMedia && window.matchMedia('(max-width: 1220px)').matches;
      try { card.scrollIntoView({ behavior: 'smooth', block: stacked ? 'start' : 'nearest' }); }
      catch (e) { card.scrollIntoView(); }
    }
    try {
      var kid = ticket ? ticketKnowledgeIdOf(ticket) : '';
      var knowledge = null;
      var chunks = [];
      var evidence = [];
      if (kid) {
        var kdata = await api('/api/knowledge/' + encodeURIComponent(kid));
        if (epoch !== authEpoch || requestNo !== state.reviewDetailRequest) return;
        var parsed = unwrapKnowledgeDetail(kdata, kid);
        knowledge = parsed.knowledge;
        chunks = parsed.chunks;
        evidence = parsed.evidence;
      }
      if (epoch !== authEpoch || requestNo !== state.reviewDetailRequest) return;
      state.reviewDetail = { id: key, ticket: ticket, knowledge: knowledge, chunks: chunks, evidence: evidence };
      renderReviewDetail(key, ticket, knowledge, chunks, evidence);
    } catch (err) {
      if (epoch !== authEpoch || requestNo !== state.reviewDetailRequest) return;
      if (err && err.status === 401) return;
      if (wrap) wrap.replaceChildren(errorBox('加载工单详情失败：' + ((err && err.message) || '未知错误'), function () { openReviewTicket(key); }));
    }
  }

  function closeReviewDetail() {
    state.selectedTicketId = null;
    state.reviewDetailRequest += 1;
    state.reviewDetail = null;
    var rd = $('review-detail');
    if (rd) rd.replaceChildren(el('p', { class: 'empty' }, '从左侧选择工单，查看候选知识与证据并做出通过 / 拒绝决定。'));
    if ($('review-detail-close')) $('review-detail-close').hidden = true;
    renderReview();
  }

  function onReviewStatusChange() {
    var sel = $('review-status');
    var v = sel ? sel.value : 'open';
    state.reviewStatus = v === 'all' ? 'all' : 'open';
    state.loaded.review = false;
    state.selectedTicketId = null;
    state.reviewDetailRequest += 1;
    state.reviewDetail = null;
    var rd = $('review-detail');
    if (rd) rd.replaceChildren(el('p', { class: 'empty' }, '从左侧选择工单，查看候选知识与证据并做出通过 / 拒绝决定。'));
    if ($('review-detail-close')) $('review-detail-close').hidden = true;
    loadReview();
  }

  async function decideReview(decision) {
    var id = state.selectedTicketId;
    if (!id) return;
    var detail = state.reviewDetail;
    if (!detail || String(detail.id) !== String(id)) return;
    var noteInput = $('review-note');
    var note = noteInput ? noteInput.value.trim() : '';
    var epoch = authEpoch;
    var approveBtn = $('review-approve');
    var rejectBtn = $('review-reject');
    setButtonBusy(approveBtn, true, '处理中…', '通过');
    if (rejectBtn) rejectBtn.disabled = true;
    try {
      await api('/api/review/tickets/' + encodeURIComponent(id) + '/' + decision, { method: 'POST', json: { note: note } });
      if (epoch !== authEpoch) return;
      toast('工单已' + (decision === 'approve' ? '通过' : '拒绝') + '。', 'success');
      if (detail.ticket) {
        detail.ticket.status = decision === 'approve' ? 'approved' : 'rejected';
        if (note) detail.ticket.note = note;
        detail.ticket.decided_at = new Date().toISOString();
      }
      await loadReview();
      if (epoch === authEpoch && state.selectedTicketId === String(id)) {
        renderReviewDetail(detail.id, detail.ticket, detail.knowledge, detail.chunks, detail.evidence);
      }
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) toast('决策提交失败：' + ((err && err.message) || '未知错误'), 'error');
    } finally {
      if (epoch === authEpoch) {
        setButtonBusy(approveBtn, false, '', '通过');
        if (rejectBtn) rejectBtn.disabled = false;
      }
    }
  }


  // ===========================================================================
  // 配置：MVP 参数
  // ===========================================================================
  // 管理台布局改版：通知配置页状态机完成加载 / 保存（未加载新模块时静默忽略）。
  function notifyConfigState(kind, formId) {
    try {
      if (window.SeanConfigUI && typeof window.SeanConfigUI[kind] === 'function') {
        window.SeanConfigUI[kind](formId);
      }
    } catch (e) { /* 配置页增强不应影响现有保存流程 */ }
  }

  function hasMvpKeys(obj) {
    if (!isObj(obj)) return false;
    for (var i = 0; i < MVP_FIELDS.length; i++) {
      if (hasOwn(obj, MVP_FIELDS[i].key)) return true;
    }
    return false;
  }

  function unwrapMvp(data) {
    if (Array.isArray(data)) data = data[0];
    if (!isObj(data)) return null;
    if (hasMvpKeys(data)) return data;
    var candidates = [data.config, data.mvp, data.mvp_config, data.mvpConfig, data.item, data.data, data.result];
    for (var i = 0; i < candidates.length; i++) {
      if (hasMvpKeys(candidates[i])) return candidates[i];
      if (isObj(candidates[i])) {
        var nested = [candidates[i].config, candidates[i].mvp, candidates[i].item];
        for (var j = 0; j < nested.length; j++) if (hasMvpKeys(nested[j])) return nested[j];
      }
    }
    return data;
  }

  function populateMvp(cfg) {
    MVP_FIELDS.forEach(function (f) {
      var input = $(f.id);
      if (!input) return;
      var v = isObj(cfg) ? cfg[f.key] : undefined;
      if (f.type === 'checkbox') { input.checked = !!v; return; }
      if (f.type === 'json') { input.value = (v === undefined || v === null) ? '{}' : prettyJson(v); return; }
      input.value = (v === undefined || v === null) ? '' : String(v);
    });
    var pre = $('mvp-raw');
    if (pre) pre.textContent = state.mvpRaw === null || state.mvpRaw === undefined ? prettyJson(cfg) : prettyJson(state.mvpRaw);
  }

  async function loadMvpConfig() {
    if (state.loading.mvp) return false;
    state.loading.mvp = true;
    var epoch = authEpoch;
    var btn = $('mvp-reload');
    setButtonBusy(btn, true, '读取中…', '重新读取');
    showFormError('mvp-error', '');
    try {
      var data = await api('/api/config/mvp');
      if (epoch !== authEpoch) return false;
      var cfg = unwrapMvp(data);
      state.mvpRaw = data;
      state.mvp = cfg;
      populateMvp(cfg);
      var known = hasMvpKeys(cfg);
      if ($('mvp-note')) $('mvp-note').textContent = known ? '' : '响应中未识别到 MVP 配置字段，请检查服务端 /api/config/mvp 返回。';
      state.loaded.mvp = known;
      if (known) notifyConfigState('markLoaded', 'mvp-form');
      return known;
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return false;
      showFormError('mvp-error', '读取 MVP 配置失败：' + ((err && err.message) || '未知错误'));
      return false;
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '重新读取');
      state.loading.mvp = false;
    }
  }

  async function onMvpSubmit(ev) {
    ev.preventDefault();
    var form = $('mvp-form');
    clearInvalid(form);
    showFormError('mvp-error', '');
    var values = {};
    var unknown = {};
    if (isObj(state.mvp)) {
      Object.keys(state.mvp).forEach(function (k) {
        var isKnown = MVP_FIELDS.some(function (f) { return f.key === k; });
        if (!isKnown) unknown[k] = state.mvp[k];
      });
    }
    for (var i = 0; i < MVP_FIELDS.length; i++) {
      var f = MVP_FIELDS[i];
      var input = $(f.id);
      if (!input) continue;
      if (f.type === 'checkbox') { values[f.key] = !!input.checked; continue; }
      if (f.type === 'json') {
        var rawJson = input.value.trim();
        if (rawJson === '') rawJson = '{}';
        var parsed;
        try {
          parsed = JSON.parse(rawJson);
        } catch (e) {
          failForm('mvp-error', '参数 ' + f.key + ' 不是有效的 JSON。', input);
          return;
        }
        if (!isObj(parsed) || Array.isArray(parsed)) {
          failForm('mvp-error', '参数 ' + f.key + ' 必须是 JSON 对象（例如 {"proj": 10}）。', input);
          return;
        }
        var cleaned = {};
        var badScope = '';
        Object.keys(parsed).forEach(function (k) {
          var n = Number(parsed[k]);
          if (!k || k !== k.trim() || !isFinite(n) || !Number.isInteger(n) || n < 0) {
            if (!badScope) badScope = k || '(空)';
            return;
          }
          cleaned[k] = n;
        });
        if (badScope) {
          failForm('mvp-error', '参数 ' + f.key + ' 中的 ' + badScope + ' 需为非负整数，且 key 不能为空或带首尾空格。', input);
          return;
        }
        values[f.key] = cleaned;
        continue;
      }
      var raw = input.value.trim();
      if (raw === '') continue;
      var num = Number(raw);
      if (!isFinite(num)) { failForm('mvp-error', '参数 ' + f.key + ' 不是有效数字。', input); return; }
      if (f.int && !Number.isInteger(num)) { failForm('mvp-error', '参数 ' + f.key + ' 必须是整数。', input); return; }
      values[f.key] = num;
    }
    var problems = [];
    [['search_vector_weight', 'mvp-search-vector'], ['search_bm25_weight', 'mvp-search-bm25'], ['search_activation_weight', 'mvp-search-activation']].forEach(function (pair) {
      if (values[pair[0]] !== undefined && values[pair[0]] < 0) problems.push({ id: pair[1], msg: '检索权重不能为负数。' });
    });
    if (values.search_vector_weight !== undefined && values.search_bm25_weight !== undefined && values.search_activation_weight !== undefined) {
      var sum = values.search_vector_weight + values.search_bm25_weight + values.search_activation_weight;
      if (sum < 0.99 || sum > 1.01) problems.push({ id: 'mvp-search-vector', msg: '三项检索权重之和应为 1（当前 ' + (Math.round(sum * 1000) / 1000) + '）。' });
    }
    if (values.confidence_publish_threshold !== undefined && !(values.confidence_publish_threshold > 0 && values.confidence_publish_threshold <= 1)) {
      problems.push({ id: 'mvp-confidence', msg: '发布置信度阈值需在 (0, 1] 范围内。' });
    }
    if (values.circuit_breaker_failure_rate !== undefined && !(values.circuit_breaker_failure_rate > 0 && values.circuit_breaker_failure_rate <= 1)) {
      problems.push({ id: 'mvp-circuit', msg: '熔断失败率需在 (0, 1] 范围内。' });
    }
    if (values.auto_publish_breaker_threshold !== undefined && (values.auto_publish_breaker_threshold < 1 || values.auto_publish_breaker_threshold > 100)) {
      problems.push({ id: 'mvp-breaker-threshold', msg: '会话断路器坏事件阈值需在 [1, 100] 范围内。' });
    }
    if (values.auto_publish_breaker_window_minutes !== undefined && (values.auto_publish_breaker_window_minutes < 1 || values.auto_publish_breaker_window_minutes > 1440)) {
      problems.push({ id: 'mvp-breaker-window', msg: '会话断路器统计窗口需在 [1, 1440] 分钟内。' });
    }
    if (values.auto_publish_breaker_cooldown_minutes !== undefined && (values.auto_publish_breaker_cooldown_minutes < 1 || values.auto_publish_breaker_cooldown_minutes > 1440)) {
      problems.push({ id: 'mvp-breaker-cooldown', msg: '会话断路器冷却时间需在 [1, 1440] 分钟内。' });
    }
    if (values.reusable_min_confidence !== undefined && (values.reusable_min_confidence < 0 || values.reusable_min_confidence > 1)) {
      problems.push({ id: 'mvp-reusable-min', msg: '可复用性最低置信度需在 [0, 1] 范围内。' });
    }
    if (values.wiki_hint_limit !== undefined && (values.wiki_hint_limit < 0 || values.wiki_hint_limit > 50)) {
      problems.push({ id: 'mvp-wiki-hint-limit', msg: 'Wiki-Hint 条数上限需在 [0, 50] 范围内。' });
    }
    if (values.wiki_hint_summary_chars !== undefined && (values.wiki_hint_summary_chars < 0 || values.wiki_hint_summary_chars > 1000)) {
      problems.push({ id: 'mvp-wiki-hint-chars', msg: 'Wiki-Hint 摘要字数需在 [0, 1000] 范围内。' });
    }
    [['observation_window_hours', 'mvp-observation'], ['merge_window_seconds', 'mvp-merge-window'], ['daily_distill_limit', 'mvp-budget'], ['daily_token_limit', 'mvp-token-budget'], ['daily_llm_call_limit', 'mvp-llm-call-limit'], ['llm_cache_ttl_seconds', 'mvp-llm-cache-ttl'], ['hybrid_default_valid_days', 'mvp-hybrid-valid-days']].forEach(function (pair) {
      if (values[pair[0]] !== undefined && values[pair[0]] < 0) problems.push({ id: pair[1], msg: '时间窗口与每日预算不能为负数。' });
    });
    if (values.llm_cache_ttl_seconds !== undefined && (values.llm_cache_ttl_seconds < 0 || values.llm_cache_ttl_seconds > 86400)) {
      problems.push({ id: 'mvp-llm-cache-ttl', msg: 'LLM 响应缓存 TTL 需在 [0, 86400] 秒内。' });
    }
    [['project_daily_distill_limits', 'mvp-project-limits'], ['domain_daily_distill_limits', 'mvp-domain-limits'], ['project_daily_token_limits', 'mvp-project-token-limits'], ['domain_daily_token_limits', 'mvp-domain-token-limits']].forEach(function (pair) {
      var m = values[pair[0]];
      if (m && typeof m === 'object') {
        Object.keys(m).forEach(function (k) {
          if (typeof m[k] !== 'number' || m[k] < 0 || Math.floor(m[k]) !== m[k]) {
            problems.push({ id: pair[1], msg: '限额 JSON 的值必须为非负整数（' + k + '）。' });
          }
        });
      }
    });
    if (values.seed !== undefined && values.seed < 0) problems.push({ id: 'mvp-seed', msg: 'Seed 必须为非负整数。' });
    if (problems.length) {
      var p = problems[0];
      failForm('mvp-error', p.msg, p.id ? $(p.id) : null);
      return;
    }
    var payload = {};
    Object.keys(unknown).forEach(function (k) { payload[k] = unknown[k]; });
    Object.keys(values).forEach(function (k) { payload[k] = values[k]; });
    var epoch = authEpoch;
    setButtonBusy($('mvp-submit'), true, '保存中…', '保存 MVP 参数');
    try {
      var res = await api('/api/config/mvp', { method: 'POST', json: payload });
      if (epoch !== authEpoch) return;
      toast('MVP 参数已保存。', 'success');
      var cfg = unwrapMvp(res);
      if (hasMvpKeys(cfg)) {
        state.mvp = cfg;
        state.mvpRaw = res;
        populateMvp(cfg);
        if ($('mvp-note')) $('mvp-note').textContent = (cfg.version !== undefined ? '已保存 · 版本 v' + s(cfg.version) : '已保存');
        notifyConfigState('markSaved', 'mvp-form');
      }
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) showFormError('mvp-error', '保存失败：' + ((err && err.message) || '未知错误'));
    } finally {
      if (epoch === authEpoch) setButtonBusy($('mvp-submit'), false, '', '保存 MVP 参数');
    }
  }

  // ===========================================================================
  // 配置：激活层参数
  // ===========================================================================
  function syncScopeIdState() {
    var typeSel = $('act-scope-type');
    var idInput = $('act-scope-id');
    if (!typeSel || !idInput) return;
    var isGlobal = typeSel.value === 'global';
    idInput.disabled = isGlobal;
    idInput.placeholder = isGlobal ? 'global 无需填写' : '例如 project-alpha';
    if (isGlobal) idInput.value = '';
  }

  function activationScopeQuery() {
    var typeSel = $('act-scope-type');
    var idInput = $('act-scope-id');
    var type = typeSel ? typeSel.value : 'global';
    var id = idInput ? idInput.value.trim() : '';
    if (type === 'global' || !id) return '';
    return '?scope_type=' + encodeURIComponent(type) + '&scope_id=' + encodeURIComponent(id);
  }

  function unwrapActivation(data) {
    if (Array.isArray(data)) return null;
    if (!isObj(data)) return null;
    if (isObj(data.config)) return data.config;
    if (isObj(data.activation)) return data.activation;
    if (isObj(data.activation_config)) return data.activation_config;
    if (isObj(data.item)) return data.item;
    return data;
  }

  function activationValuesFrom(cfg) {
    if (!isObj(cfg)) return null;
    var src = isObj(cfg.params) ? Object.assign({}, cfg.params, cfg) : cfg;
    var out = {};
    var scopeType = pick(src, 'scope_type', 'scope');
    if (scopeType !== undefined) out.scope_type = s(scopeType);
    var scopeId = pick(src, 'scope_id', 'scope_key');
    if (scopeId !== undefined) out.scope_id = s(scopeId);
    if (src.enabled !== undefined) out.enabled = !!src.enabled;
    if (src.trace_enabled !== undefined) out.trace_enabled = !!src.trace_enabled;
    var aliases = {
      alpha: ['alpha'],
      max_hops: ['max_hops', 'n'],
      activation_threshold: ['activation_threshold', 'threshold', 'tau_a'],
      edge_weight_scale: ['edge_weight_scale', 'edge_scale', 'c'],
      self_reinforcement_guard: ['self_reinforcement_guard', 'guard']
    };
    Object.keys(aliases).forEach(function (key) {
      for (var i = 0; i < aliases[key].length; i++) {
        var v = src[aliases[key][i]];
        if (v !== undefined && v !== null && v !== '') { out[key] = v; break; }
      }
    });
    if (src.single_hop_reachable !== undefined) out.single_hop_reachable = !!src.single_hop_reachable;
    if (src.reachability_warning !== undefined) out.reachability_warning = s(src.reachability_warning);
    return out;
  }

  function populateActivation(vals) {
    var v = vals || {};
    var typeSel = $('act-scope-type');
    if (typeSel && v.scope_type !== undefined && ['global', 'project', 'knowledge_domain', 'api_key'].indexOf(String(v.scope_type)) !== -1) {
      typeSel.value = String(v.scope_type);
    }
    var type = typeSel ? typeSel.value : 'global';
    if ($('act-scope-id')) $('act-scope-id').value = (type !== 'global' && v.scope_id !== undefined) ? String(v.scope_id) : '';
    if ($('act-enabled')) $('act-enabled').checked = v.enabled !== undefined ? !!v.enabled : true;
    if ($('act-guard')) $('act-guard').checked = v.self_reinforcement_guard !== undefined ? !!v.self_reinforcement_guard : true;
    if ($('act-trace-enabled')) $('act-trace-enabled').checked = v.trace_enabled !== undefined ? !!v.trace_enabled : false;
    if ($('act-alpha')) $('act-alpha').value = v.alpha !== undefined ? String(v.alpha) : '0.6';
    if ($('act-max-hops')) $('act-max-hops').value = v.max_hops !== undefined ? String(v.max_hops) : '4';
    if ($('act-threshold')) $('act-threshold').value = v.activation_threshold !== undefined ? String(v.activation_threshold) : '0.35';
    if ($('act-edge-scale')) $('act-edge-scale').value = v.edge_weight_scale !== undefined ? String(v.edge_weight_scale) : '0.4';
    var reach = $('act-reachability');
    if (reach) {
      if (v.reachability_warning) {
        reach.textContent = '⚠ ' + v.reachability_warning;
        reach.hidden = false;
      } else if (v.single_hop_reachable === true) {
        reach.textContent = '✓ 单跳可达：单条显式 0.8 边可点亮邻居。';
        reach.hidden = false;
      } else {
        reach.textContent = '';
        reach.hidden = true;
      }
    }
    syncScopeIdState();
  }

  function activationMetaText(cfg) {
    if (!isObj(cfg)) return '';
    var bits = [];
    if (cfg.version !== undefined && cfg.version !== null) bits.push('版本 v' + s(cfg.version));
    if (cfg.updated_at) bits.push('更新于 ' + formatTime(cfg.updated_at));
    if (cfg.updated_by) bits.push('操作者 ' + s(cfg.updated_by));
    return bits.join(' · ');
  }

  async function loadActivationConfig() {
    if (state.loading.activation) return false;
    state.loading.activation = true;
    var epoch = authEpoch;
    var btn = $('activation-reload');
    setButtonBusy(btn, true, '读取中…', '重新读取');
    showFormError('activation-error', '');
    try {
      var data = await api('/api/config/activation' + activationScopeQuery());
      if (epoch !== authEpoch) return false;
      var cfg = unwrapActivation(data);
      var vals = activationValuesFrom(cfg);
      if (!vals || Object.keys(vals).length === 0) {
        if ($('activation-note')) $('activation-note').textContent = '响应中未识别到激活层配置字段，请检查服务端 /api/config/activation 返回。';
        return false;
      }
      populateActivation(vals);
      state.activation = cfg;
      if ($('activation-note')) $('activation-note').textContent = activationMetaText(cfg);
      state.loaded.activation = true;
      notifyConfigState('markLoaded', 'activation-form');
      return true;
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return false;
      showFormError('activation-error', '读取激活层配置失败：' + ((err && err.message) || '未知错误'));
      return false;
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '重新读取');
      state.loading.activation = false;
    }
  }

  async function onActivationReload() {
    var type = $('act-scope-type').value;
    var id = $('act-scope-id').value.trim();
    if (type !== 'global' && !id) {
      failForm('activation-error', '请先填写 scope_id，再读取该 scope 的激活层配置。', $('act-scope-id'));
      return;
    }
    await loadActivationConfig();
  }

  async function onActivationSubmit(ev) {
    ev.preventDefault();
    var form = $('activation-form');
    clearInvalid(form);
    showFormError('activation-error', '');
    var scopeType = $('act-scope-type').value;
    var scopeId = scopeType === 'global' ? '' : $('act-scope-id').value.trim();
    if (scopeType !== 'global' && !scopeId) {
      failForm('activation-error', '请填写 scope_id（' + scopeType + ' 需要具体的 scope 标识）。', $('act-scope-id'));
      return;
    }
    var specs = [
      { key: 'alpha', id: 'act-alpha', min: 0, max: 1, minEx: true, maxEx: false, label: 'alpha（逐跳衰减）' },
      { key: 'max_hops', id: 'act-max-hops', min: 1, max: 6, minEx: false, maxEx: false, label: 'max_hops（最大跳数）', isInt: true },
      { key: 'activation_threshold', id: 'act-threshold', min: 0, max: 1, minEx: true, maxEx: false, label: 'activation_threshold（激活阈值）' },
      { key: 'edge_weight_scale', id: 'act-edge-scale', min: 0, max: 1, minEx: false, maxEx: true, label: 'edge_weight_scale（边权归一化）' }
    ];
    var values = {};
    for (var i = 0; i < specs.length; i++) {
      var spec = specs[i];
      var input = $(spec.id);
      var raw = input.value.trim();
      var num = Number(raw);
      if (raw === '' || !isFinite(num)) { failForm('activation-error', spec.label + ' 必须是有效数字。', input); return; }
      if (spec.isInt && !Number.isInteger(num)) { failForm('activation-error', spec.label + ' 必须是整数。', input); return; }
      if (num < spec.min || (spec.minEx && num === spec.min) || num > spec.max || (spec.maxEx && num === spec.max)) {
        failForm('activation-error', spec.label + ' 需在 ' + (spec.minEx ? '(' : '[') + spec.min + ', ' + spec.max + (spec.maxEx ? ')' : ']') + ' 范围内（当前 ' + num + '）。', input);
        return;
      }
      values[spec.key] = num;
    }
    var payload = {
      scope_type: scopeType,
      scope_id: scopeId,
      enabled: !!$('act-enabled').checked,
      alpha: values.alpha,
      max_hops: values.max_hops,
      activation_threshold: values.activation_threshold,
      edge_weight_scale: values.edge_weight_scale,
      self_reinforcement_guard: !!$('act-guard').checked,
      trace_enabled: !!$('act-trace-enabled').checked
    };
    var epoch = authEpoch;
    setButtonBusy($('activation-submit'), true, '保存中…', '保存激活层参数');
    try {
      var res = await api('/api/config/activation', { method: 'POST', json: payload });
      if (epoch !== authEpoch) return;
      toast('激活层参数已保存。', 'success');
      var cfg = unwrapActivation(res);
      var vals = activationValuesFrom(cfg);
      if (vals && Object.keys(vals).length) {
        populateActivation(vals);
        state.activation = cfg;
        if ($('activation-note')) $('activation-note').textContent = activationMetaText(cfg);
      }
      if ($('activation-note') && activationMetaText(cfg) === '') $('activation-note').textContent = '已保存 · scope ' + scopeType + (scopeId ? ':' + scopeId : '');
      notifyConfigState('markSaved', 'activation-form');
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) showFormError('activation-error', '保存失败：' + ((err && err.message) || '未知错误'));
    } finally {
      if (epoch === authEpoch) setButtonBusy($('activation-submit'), false, '', '保存激活层参数');
    }
  }

  // ===========================================================================
  // 配置：模型配置（Embedding / LLM）
  // ===========================================================================
  function modelProviderLabel(kind, provider) {
    var p = s(provider).trim().toLowerCase();
    if (kind === 'embedding') {
      if (p === 'openai-compatible') return 'OpenAI 兼容';
      if (p === 'hash-fallback') return '哈希回退';
    } else {
      if (p === 'openai-compatible') return 'OpenAI 兼容';
      if (p === 'deterministic') return '确定性';
    }
    return p || '未配置';
  }

  function setModelProviderBadge(id, kind, provider) {
    var node = $(id);
    if (!node) return;
    var p = s(provider).trim().toLowerCase();
    var label = kind === 'embedding' ? 'Embedding' : 'LLM';
    node.className = 'badge badge-' + (p === 'openai-compatible' ? 'info' : 'neutral');
    node.textContent = label + ' · ' + modelProviderLabel(kind, provider);
    node.setAttribute('title', kind === 'embedding' ? 'Embedding 当前生效来源' : 'LLM 当前生效来源');
  }

  function setModelKeyState(prefix, isSet, hint) {
    var keyInput = $('model-' + prefix + '-key');
    var stateEl = $('model-' + prefix + '-key-state');
    var clearEl = $('model-' + prefix + '-key-clear');
    if (keyInput) {
      keyInput.value = '';
      keyInput.placeholder = isSet ? '留空保持当前 Key' : '输入 API Key（可选）';
    }
    if (stateEl) {
      stateEl.textContent = isSet
        ? '已保存 API Key' + (hint ? '（' + hint + '）' : '') + '；页面不回显，留空保持原值，填写新值可替换。'
        : '当前未保存 Key；留空表示不设置 Key（使用无 Key 端点或回退模式）。';
    }
    if (clearEl) {
      clearEl.checked = false;
      clearEl.disabled = !isSet;
      var wrap = clearEl.parentNode;
      if (wrap && wrap.classList && wrap.classList.contains('model-key-clear')) wrap.hidden = !isSet;
    }
  }

  function populateModelConfig(data) {
    var cfg = isObj(data) ? data : {};
    var active = isObj(cfg.active) ? cfg.active : {};
    function setVal(id, v) { var el = $(id); if (el) el.value = v === undefined || v === null ? '' : String(v); }
    setVal('model-embedding-base', cfg.embedding_api_base);
    setVal('model-embedding-model', cfg.embedding_model);
    setVal('model-embedding-dim', cfg.embedding_dim);
    setVal('model-llm-base', cfg.llm_api_base);
    setVal('model-llm-model', cfg.llm_model);
    setModelKeyState('embedding', cfg.embedding_api_key_set === true, s(cfg.embedding_api_key_hint));
    setModelKeyState('llm', cfg.llm_api_key_set === true, s(cfg.llm_api_key_hint));
    setModelProviderBadge('model-embedding-provider', 'embedding', active.embedding_provider);
    setModelProviderBadge('model-llm-provider', 'llm', active.llm_provider);

    var ebase = $('model-active-embedding-base');
    if (ebase) ebase.textContent = s(active.embedding_api_base) || '未配置（哈希回退）';
    var emodel = $('model-active-embedding-model');
    if (emodel) emodel.textContent = s(active.embedding_model) || '未配置（哈希回退）';
    var edim = $('model-active-embedding-dim');
    if (edim) edim.textContent = active.embedding_dim !== undefined && active.embedding_dim !== null ? String(active.embedding_dim) : '—';
    var lbase = $('model-active-llm-base');
    if (lbase) lbase.textContent = s(active.llm_api_base) || '未配置（确定性）';
    var lmodel = $('model-active-llm-model');
    if (lmodel) lmodel.textContent = s(active.llm_model) || '未配置（确定性）';

    var badge = $('model-restart-badge');
    if (badge) badge.hidden = cfg.restart_required !== true;
  }

  function resetModelConfigForm() {
    var form = $('model-form');
    if (form) form.reset();
    ['model-embedding-base', 'model-embedding-model', 'model-embedding-dim', 'model-llm-base', 'model-llm-model', 'model-embedding-key', 'model-llm-key'].forEach(function (id) {
      var n = $(id);
      if (n) n.value = '';
    });
    setModelKeyState('embedding', false, '');
    setModelKeyState('llm', false, '');
    var eb = $('model-embedding-provider');
    if (eb) { eb.className = 'badge badge-neutral'; eb.textContent = 'Embedding：—'; eb.removeAttribute('title'); }
    var lb = $('model-llm-provider');
    if (lb) { lb.className = 'badge badge-neutral'; lb.textContent = 'LLM：—'; lb.removeAttribute('title'); }
    if ($('model-restart-badge')) $('model-restart-badge').hidden = true;
    ['model-active-embedding-base', 'model-active-embedding-model', 'model-active-embedding-dim', 'model-active-llm-base', 'model-active-llm-model'].forEach(function (id) {
      var n = $(id);
      if (n) n.textContent = '—';
    });
  }

  async function loadModelConfig() {
    if (state.loading.models) return false;
    state.loading.models = true;
    var epoch = authEpoch;
    var btn = $('model-reload');
    setButtonBusy(btn, true, '读取中…', '重新读取');
    showFormError('model-error', '');
    try {
      var data = await api('/api/config/models');
      if (epoch !== authEpoch) return false;
      if (!isObj(data)) throw new ApiError('模型配置响应格式无法识别。', 0, 'BAD_RESPONSE', null);
      state.modelConfig = data;
      populateModelConfig(data);
      if ($('model-note')) $('model-note').textContent = '';
      state.loaded.models = true;
      notifyConfigState('markLoaded', 'model-form');
      return true;
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return false;
      showFormError('model-error', '读取模型配置失败：' + ((err && err.message) || '未知错误'));
      return false;
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '重新读取');
      state.loading.models = false;
    }
  }

  function sleepMS(ms) {
    return new Promise(function (resolve) { window.setTimeout(resolve, ms); });
  }

  // Wait for the server's seamless self-restart to finish, then reload the
  // saved config so the "pending restart" badge clears without a manual reload.
  async function waitForAutoRestart(loader, noteId, okText) {
    var epoch = authEpoch;
    var start = Date.now();
    var seenDown = false;
    await sleepMS(400);
    while (Date.now() - start < 60000) {
      if (epoch !== authEpoch) return false;
      var ready = false;
      try {
        var resp = await fetch('/ready', { cache: 'no-store', credentials: 'omit' });
        ready = resp.ok;
      } catch (e) { ready = false; }
      if (!ready) {
        seenDown = true;
        await sleepMS(400);
        continue;
      }
      // With listener handoff /ready may never fail; wait a minimum window so
      // we do not reload the old process's config before the replacement runs.
      if (!seenDown && Date.now() - start < 1500) {
        await sleepMS(300);
        continue;
      }
      var loaded = false;
      try { loaded = await loader(); } catch (e) { loaded = false; }
      var pending = false;
      if (loader === loadModelConfig && state.modelConfig) pending = state.modelConfig.restart_required === true;
      if (loader === loadStorageConfig && state.storageConfig) pending = state.storageConfig.restart_required === true;
      if (loaded && !pending) {
        if ($(noteId)) $(noteId).textContent = okText || '已自动重启并生效';
        toast('服务已自动重启并生效。', 'success');
        return true;
      }
      await sleepMS(400);
    }
    if ($(noteId)) $(noteId).textContent = '已保存；等待自动重启超时，请稍后刷新页面';
    toast('等待服务自动重启超时，请稍后刷新页面。', 'warn');
    return false;
  }

  async function onModelSubmit(ev) {
    ev.preventDefault();
    var form = $('model-form');
    clearInvalid(form);
    showFormError('model-error', '');
    var dimRaw = $('model-embedding-dim').value.trim();
    var dimVal;
    if (dimRaw !== '') {
      var dimNum = Number(dimRaw);
      if (!isFinite(dimNum) || !Number.isInteger(dimNum) || dimNum < 8 || dimNum > 4096) {
        failForm('model-error', '向量维度 embedding_dim 必须是 8–4096 的整数。', $('model-embedding-dim'));
        return;
      }
      dimVal = dimNum;
    }
    var payload = {
      embedding_api_base: $('model-embedding-base').value.trim(),
      embedding_model: $('model-embedding-model').value.trim(),
      llm_api_base: $('model-llm-base').value.trim(),
      llm_model: $('model-llm-model').value.trim(),
      clear_embedding_api_key: !!($('model-embedding-key-clear') && $('model-embedding-key-clear').checked),
      clear_llm_api_key: !!($('model-llm-key-clear') && $('model-llm-key-clear').checked)
    };
    if (dimVal !== undefined) payload.embedding_dim = dimVal;
    var ekey = $('model-embedding-key').value.trim();
    if (ekey) payload.embedding_api_key = ekey;
    var lkey = $('model-llm-key').value.trim();
    if (lkey) payload.llm_api_key = lkey;
    var epoch = authEpoch;
    setButtonBusy($('model-submit'), true, '保存中…', '保存模型配置');
    try {
      var res = await api('/api/config/models', { method: 'POST', json: payload });
      if (epoch !== authEpoch) return;
      var saved = isObj(res) ? res : null;
      if (saved) { state.modelConfig = saved; populateModelConfig(saved); }
      notifyConfigState('markSaved', 'model-form');
      var restart = !!(saved && saved.restart_required === true);
      var auto = restart && saved && saved.auto_restart === true;
      if (auto) {
        if ($('model-note')) $('model-note').textContent = '已保存；服务正在自动重启以生效…';
        toast('模型配置已保存，服务正在自动重启…', 'info');
        waitForAutoRestart(loadModelConfig, 'model-note', '已自动重启并生效');
      } else if ($('model-note')) {
        $('model-note').textContent = restart ? '已保存；重启服务后生效' : '已保存并生效';
        toast(restart ? '模型配置已保存；重启服务后生效。' : '模型配置已保存并生效。', restart ? 'warn' : 'success');
      }
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) showFormError('model-error', '保存失败：' + ((err && err.message) || '未知错误'));
    } finally {
      if (epoch === authEpoch) setButtonBusy($('model-submit'), false, '', '保存模型配置');
    }
  }

  // ===========================================================================
  // 配置：存储配置（业务数据库 / 检索引擎）
  // ===========================================================================
  function storageDbLabel(v) {
    var b = s(v).trim().toLowerCase();
    if (b === 'sqlite') return 'SQLite';
    if (b === 'postgres') return 'PostgreSQL';
    return b || '—';
  }

  function storageSearchLabel(v) {
    var b = s(v).trim().toLowerCase();
    if (b === 'lancedb') return 'LanceDB';
    if (b === 'embedded') return 'Embedded';
    return b || '—';
  }

  function setStorageBadge(id, text, tone) {
    var node = $(id);
    if (!node) return;
    node.className = 'badge badge-' + (tone || 'neutral');
    node.textContent = text;
  }

  function syncStorageBackendFields() {
    var sel = $('storage-db-backend');
    var isPg = !!sel && sel.value === 'postgres';
    if ($('storage-postgres-field')) $('storage-postgres-field').hidden = !isPg;
  }

  function populateStorageConfig(data) {
    var cfg = isObj(data) ? data : {};
    var active = isObj(cfg.active) ? cfg.active : {};
    state.storageConfig = cfg;
    var dbSel = $('storage-db-backend');
    if (dbSel) dbSel.value = s(cfg.db_backend) || 'sqlite';
    var searchSel = $('storage-search-backend');
    if (searchSel) searchSel.value = s(cfg.search_backend) || 'lancedb';
    if ($('storage-sqlite-path')) {
      $('storage-sqlite-path').value = s(cfg.sqlite_path);
      $('storage-sqlite-path').placeholder = s(cfg.sqlite_path) || '绝对路径，例如 D:\\data\\sean.db';
    }
    if ($('storage-lancedb-path')) {
      $('storage-lancedb-path').value = s(cfg.lancedb_path);
      $('storage-lancedb-path').placeholder = s(cfg.lancedb_path) || '绝对路径，例如 D:\\data\\lancedb';
    }
    var dsnInput = $('storage-postgres-dsn');
    if (dsnInput) { dsnInput.value = ''; dsnInput.placeholder = '留空保持当前 DSN'; }
    var dsnSet = cfg.postgres_dsn_set === true;
    var dsnHint = s(cfg.postgres_dsn_hint);
    if ($('storage-postgres-dsn-state')) {
      $('storage-postgres-dsn-state').textContent = dsnSet
        ? '已保存 DSN' + (dsnHint ? '：' + dsnHint : '') + '；页面不回显，留空保持原值，填写新值可替换。'
        : '当前未保存 PostgreSQL DSN；选择 PostgreSQL 时必须填写。';
    }
    var dsnClear = $('storage-postgres-dsn-clear');
    if (dsnClear) {
      dsnClear.checked = false;
      dsnClear.disabled = !dsnSet;
      var dsnWrap = dsnClear.parentNode;
      if (dsnWrap && dsnWrap.classList && dsnWrap.classList.contains('model-key-clear')) dsnWrap.hidden = !dsnSet;
    }
    if ($('storage-data-dir')) $('storage-data-dir').textContent = s(cfg.data_dir) || '—';
    if ($('storage-worker-mode')) $('storage-worker-mode').textContent = s(cfg.worker_mode) || '—';

    setStorageBadge('storage-db-badge', '业务库 ' + storageDbLabel(active.db_backend), active.db_backend === 'postgres' ? 'primary' : 'info');
    setStorageBadge('storage-search-badge', '检索引擎 ' + storageSearchLabel(active.search_backend), active.search_backend === 'embedded' ? 'neutral' : 'info');
    if ($('storage-active-db-backend')) $('storage-active-db-backend').textContent = active.db_backend ? storageDbLabel(active.db_backend) : '—';
    if ($('storage-active-sqlite-path')) $('storage-active-sqlite-path').textContent = s(active.sqlite_path) || '—';
    if ($('storage-active-search-backend')) $('storage-active-search-backend').textContent = active.search_backend ? storageSearchLabel(active.search_backend) : '—';
    if ($('storage-active-lancedb-path')) $('storage-active-lancedb-path').textContent = s(active.lancedb_path) || '—';

    if ($('storage-restart-badge')) $('storage-restart-badge').hidden = cfg.restart_required !== true;
    syncStorageBackendFields();
  }

  function resetStorageConfigForm() {
    var form = $('storage-form');
    if (form) form.reset();
    if ($('storage-db-backend')) $('storage-db-backend').value = 'sqlite';
    if ($('storage-search-backend')) $('storage-search-backend').value = 'lancedb';
    ['storage-sqlite-path', 'storage-lancedb-path', 'storage-postgres-dsn'].forEach(function (id) {
      var n = $(id);
      if (n) n.value = '';
    });
    if ($('storage-postgres-dsn-state')) $('storage-postgres-dsn-state').textContent = '当前未保存 DSN。';
    var dsnClear = $('storage-postgres-dsn-clear');
    if (dsnClear) {
      dsnClear.checked = false;
      dsnClear.disabled = true;
      var w = dsnClear.parentNode;
      if (w && w.classList && w.classList.contains('model-key-clear')) w.hidden = true;
    }
    if ($('storage-postgres-field')) $('storage-postgres-field').hidden = true;
    if ($('storage-data-dir')) $('storage-data-dir').textContent = '—';
    if ($('storage-worker-mode')) $('storage-worker-mode').textContent = '—';
    setStorageBadge('storage-db-badge', '业务库 —', 'neutral');
    setStorageBadge('storage-search-badge', '检索引擎 —', 'neutral');
    ['storage-active-db-backend', 'storage-active-sqlite-path', 'storage-active-search-backend', 'storage-active-lancedb-path'].forEach(function (id) {
      var n = $(id);
      if (n) n.textContent = '—';
    });
    if ($('storage-restart-badge')) $('storage-restart-badge').hidden = true;
  }

  async function loadStorageConfig() {
    if (state.loading.storage) return false;
    state.loading.storage = true;
    var epoch = authEpoch;
    var btn = $('storage-reload');
    setButtonBusy(btn, true, '读取中…', '重新读取');
    showFormError('storage-error', '');
    try {
      var data = await api('/api/config/storage');
      if (epoch !== authEpoch) return false;
      if (!isObj(data)) throw new ApiError('存储配置响应格式无法识别。', 0, 'BAD_RESPONSE', null);
      populateStorageConfig(data);
      if ($('storage-note')) $('storage-note').textContent = '';
      state.loaded.storage = true;
      notifyConfigState('markLoaded', 'storage-form');
      return true;
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return false;
      showFormError('storage-error', '读取存储配置失败：' + ((err && err.message) || '未知错误'));
      return false;
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '重新读取');
      state.loading.storage = false;
    }
  }

  async function onStorageSubmit(ev) {
    ev.preventDefault();
    var form = $('storage-form');
    clearInvalid(form);
    showFormError('storage-error', '');
    var dbBackend = $('storage-db-backend').value;
    var searchBackend = $('storage-search-backend').value;
    var sqlitePath = $('storage-sqlite-path').value.trim();
    var lancedbPath = $('storage-lancedb-path').value.trim();
    var dsn = $('storage-postgres-dsn').value.trim();
    var clearDsn = !!($('storage-postgres-dsn-clear') && $('storage-postgres-dsn-clear').checked);
    if (!sqlitePath) { failForm('storage-error', 'SQLite 文件路径不能为空。', $('storage-sqlite-path')); return; }
    if (!lancedbPath) { failForm('storage-error', 'LanceDB 目录不能为空。', $('storage-lancedb-path')); return; }
    var dsnSet = !!(state.storageConfig && state.storageConfig.postgres_dsn_set === true);
    if (dbBackend === 'postgres' && !dsn && (!dsnSet || clearDsn)) {
      failForm('storage-error', 'PostgreSQL 需要填写 DSN', $('storage-postgres-dsn'));
      return;
    }
    if (dsn && !/^postgres(ql)?:\/\//i.test(dsn)) {
      failForm('storage-error', 'PostgreSQL DSN 必须以 postgres:// 或 postgresql:// 开头。', $('storage-postgres-dsn'));
      return;
    }
    var payload = {
      db_backend: dbBackend,
      sqlite_path: sqlitePath,
      search_backend: searchBackend,
      lancedb_path: lancedbPath,
      clear_postgres_dsn: clearDsn
    };
    if (dsn) payload.postgres_dsn = dsn;
    var epoch = authEpoch;
    setButtonBusy($('storage-submit'), true, '保存中…', '保存存储配置');
    try {
      var res = await api('/api/config/storage', { method: 'POST', json: payload });
      if (epoch !== authEpoch) return;
      if (isObj(res)) populateStorageConfig(res);
      notifyConfigState('markSaved', 'storage-form');
      var restart = !!(isObj(res) && res.restart_required === true);
      var auto = restart && isObj(res) && res.auto_restart === true;
      if (auto) {
        if ($('storage-note')) $('storage-note').textContent = '已保存；服务正在自动重启以生效…';
        toast('存储配置已保存，服务正在自动重启…', 'info');
        waitForAutoRestart(loadStorageConfig, 'storage-note', '已自动重启并生效');
      } else {
        if ($('storage-note')) $('storage-note').textContent = restart ? '已保存；重启服务后生效' : '已保存';
        toast(restart ? '存储配置已保存；重启服务后生效。' : '存储配置已保存。', restart ? 'warn' : 'success');
      }
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) showFormError('storage-error', '保存失败：' + ((err && err.message) || '未知错误'));
    } finally {
      if (epoch === authEpoch) setButtonBusy($('storage-submit'), false, '', '保存存储配置');
    }
  }


  // ===========================================================================
  // 配置：扩展设计（R-03 / R-09 / Taxonomy Replan / R-12 / Wiki-M）
  // ===========================================================================
  function populateDesignGroup(name, cfg) {
    var g = DESIGN_CONFIGS[name];
    var c = isObj(cfg) ? cfg : {};
    g.fields.forEach(function (f) {
      var elx = $(f.id);
      if (!elx) return;
      var v = c[f.key];
      if ((v === undefined || v === null) && f.default !== undefined) v = f.default;
      if (f.type === 'checkbox') {
        elx.checked = !!v;
      } else if (f.type === 'json') {
        elx.value = JSON.stringify(v === undefined || v === null ? [] : v, null, 2);
      } else if (v === undefined || v === null) {
        elx.value = '';
      } else {
        elx.value = String(v);
      }
    });
  }

  async function loadDesignGroup(name) {
    var g = DESIGN_CONFIGS[name];
    var lk = 'design_' + name;
    if (state.loading[lk]) return false;
    state.loading[lk] = true;
    showFormError(g.errorId, '');
    try {
      var data = await api(g.path);
      populateDesignGroup(name, data);
      if ($(g.noteId)) $(g.noteId).textContent = '已读取';
      notifyConfigState('markLoaded', g.form);
      return true;
    } catch (err) {
      if (err && err.status === 401) return false;
      showFormError(g.errorId, '读取' + g.label + '失败：' + ((err && err.message) || '未知错误'));
      return false;
    } finally {
      state.loading[lk] = false;
    }
  }

  function collectDesignGroup(name) {
    var g = DESIGN_CONFIGS[name];
    var payload = {};
    for (var i = 0; i < g.fields.length; i++) {
      var f = g.fields[i];
      var elx = $(f.id);
      if (!elx) continue;
      if (f.type === 'checkbox') {
        payload[f.key] = !!elx.checked;
        continue;
      }
      if (f.type === 'json') {
        var raw = elx.value.trim() || '[]';
        try {
          var parsed = JSON.parse(raw);
          if (!Array.isArray(parsed)) {
            failForm(g.errorId, '参数 ' + f.key + ' 必须是 JSON 数组。', elx);
            return null;
          }
          payload[f.key] = parsed;
        } catch (e) {
          failForm(g.errorId, '参数 ' + f.key + ' 不是合法 JSON：' + ((e && e.message) || '解析失败'), elx);
          return null;
        }
        continue;
      }
      if (f.type === 'select' || f.type === 'text') {
        payload[f.key] = elx.value.trim();
        continue;
      }
      var v = elx.value.trim();
      if (v === '') {
        if (f.nullable) { payload[f.key] = null; continue; }
        failForm(g.errorId, '参数 ' + f.key + ' 不能为空。', elx);
        return null;
      }
      var num = Number(v);
      if (!isFinite(num)) { failForm(g.errorId, '参数 ' + f.key + ' 不是有效数字。', elx); return null; }
      if (f.int && !Number.isInteger(num)) { failForm(g.errorId, '参数 ' + f.key + ' 必须是整数。', elx); return null; }
      if (Array.isArray(f.zeroOrRange) && num !== 0 && (num < f.zeroOrRange[0] || num > f.zeroOrRange[1])) {
        failForm(g.errorId, '参数 ' + f.key + ' 需为 0（不限）或 ' + f.zeroOrRange[0] + '–' + f.zeroOrRange[1] + ' 之间的整数。', elx);
        return null;
      }
      if (typeof f.min === 'number' && num < f.min) {
        failForm(g.errorId, '参数 ' + f.key + ' 不能小于 ' + f.min + '。', elx);
        return null;
      }
      if (typeof f.max === 'number' && num > f.max) {
        failForm(g.errorId, '参数 ' + f.key + ' 不能大于 ' + f.max + '。', elx);
        return null;
      }
      payload[f.key] = num;
    }
    return payload;
  }

  async function onSubmitDesignGroup(name, ev) {
    ev.preventDefault();
    var g = DESIGN_CONFIGS[name];
    showFormError(g.errorId, '');
    var payload = collectDesignGroup(name);
    if (!payload) return;
    var form = $(g.form);
    var btn = form ? form.querySelector('button[type="submit"]') : null;
    var epoch = authEpoch;
    setButtonBusy(btn, true, '保存中…', '保存' + g.label);
    try {
      var res = await api(g.path, { method: 'POST', json: payload });
      if (epoch !== authEpoch) return;
      populateDesignGroup(name, res);
      if ($(g.noteId)) $(g.noteId).textContent = '已保存';
      notifyConfigState('markSaved', g.form);
      toast(g.label + '已保存。', 'success');
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) showFormError(g.errorId, '保存失败：' + ((err && err.message) || '未知错误'));
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '保存' + g.label);
    }
  }

  function wikiCsvList(v) {
    return String(v || '').split(/[,，]/).map(function (x) { return x.trim(); }).filter(function (x) { return x.length > 0; });
  }

  function defaultWikiPlan() {
    return { knowledge_domain: '', enabled: true, interval_minutes: 60, merge_window_seconds: 60, llm_enabled: true,
      risk_policy: { auto_publish: true, high_risk_categories: WIKI_RISK_DEFAULT_CATEGORIES.slice(), keywords: [], regex: '', require_evidence: true, min_confidence: defaultWikiMinConfidence() } };
  }

  // New Wiki plans prefill the confidence gate from the global MVP setting.
  // The server applies the same fallback when a domain has no saved plan;
  // once a plan is saved, its own risk_policy.min_confidence is authoritative.
  function defaultWikiMinConfidence() {
    var v = isObj(state.mvp) ? Number(state.mvp.reusable_min_confidence) : NaN;
    return (isFinite(v) && v >= 0 && v <= 1) ? v : 0.7;
  }

  function fillWikiPlanForm(plan) {
    var pl = isObj(plan) ? plan : defaultWikiPlan();
    var rp = isObj(pl.risk_policy) ? pl.risk_policy : defaultWikiPlan().risk_policy;
    if ($('wiki-plan-domain')) $('wiki-plan-domain').value = s(pl.knowledge_domain);
    if ($('wiki-plan-enabled')) $('wiki-plan-enabled').checked = !!pl.enabled;
    if ($('wiki-plan-llm')) $('wiki-plan-llm').checked = !!pl.llm_enabled;
    if ($('wiki-plan-interval')) $('wiki-plan-interval').value = pl.interval_minutes !== undefined && pl.interval_minutes !== null ? String(pl.interval_minutes) : '60';
    if ($('wiki-plan-window')) $('wiki-plan-window').value = pl.merge_window_seconds !== undefined && pl.merge_window_seconds !== null ? String(pl.merge_window_seconds) : '60';
    if ($('wiki-risk-auto')) $('wiki-risk-auto').checked = !!rp.auto_publish;
    if ($('wiki-risk-evidence')) $('wiki-risk-evidence').checked = !!rp.require_evidence;
    if ($('wiki-risk-min-confidence')) $('wiki-risk-min-confidence').value = rp.min_confidence !== undefined && rp.min_confidence !== null ? String(rp.min_confidence) : String(defaultWikiMinConfidence());
    if ($('wiki-risk-categories')) $('wiki-risk-categories').value = Array.isArray(rp.high_risk_categories) ? rp.high_risk_categories.join(', ') : '';
    if ($('wiki-risk-keywords')) $('wiki-risk-keywords').value = Array.isArray(rp.keywords) ? rp.keywords.join(', ') : '';
    if ($('wiki-risk-regex')) $('wiki-risk-regex').value = s(rp.regex);
  }

  function renderWikiPlans() {
    var plans = Array.isArray(state.wikiPlans) ? state.wikiPlans : [];
    var sel = $('wiki-plan-pick');
    if (sel) {
      var cur = sel.value;
      sel.replaceChildren();
      var blank = document.createElement('option');
      blank.value = '';
      blank.textContent = '— 新建计划 —';
      sel.appendChild(blank);
      plans.forEach(function (p) {
        var o = document.createElement('option');
        o.value = p.knowledge_domain;
        o.textContent = p.knowledge_domain;
        sel.appendChild(o);
      });
      sel.value = plans.some(function (p) { return p.knowledge_domain === cur; }) ? cur : '';
    }
    var pre = $('wiki-plans-raw');
    if (pre) pre.textContent = prettyJson(plans);
  }

  async function loadWikiPlansConfig() {
    if (state.loading.wikiPlans) return false;
    state.loading.wikiPlans = true;
    showFormError('wiki-plan-error', '');
    try {
      var data = await api('/api/config/wiki-plans');
      state.wikiPlans = data && Array.isArray(data.items) ? data.items : [];
      renderWikiPlans();
      var chosen = null;
      var pick = $('wiki-plan-pick');
      if (pick && pick.value) {
        state.wikiPlans.forEach(function (p) { if (p.knowledge_domain === pick.value) chosen = p; });
      }
      fillWikiPlanForm(chosen);
      if ($('wiki-plan-note')) $('wiki-plan-note').textContent = '已读取 ' + state.wikiPlans.length + ' 个计划';
      notifyConfigState('markLoaded', 'wiki-plan-form');
      return true;
    } catch (err) {
      if (err && err.status === 401) return false;
      showFormError('wiki-plan-error', '读取 Wiki 维护计划失败：' + ((err && err.message) || '未知错误'));
      return false;
    } finally {
      state.loading.wikiPlans = false;
    }
  }

  function onWikiPlanPick() {
    var pick = $('wiki-plan-pick');
    var dom = pick ? pick.value : '';
    var plan = null;
    (state.wikiPlans || []).forEach(function (p) { if (p.knowledge_domain === dom) plan = p; });
    fillWikiPlanForm(plan);
    showFormError('wiki-plan-error', '');
    if ($('wiki-plan-note')) $('wiki-plan-note').textContent = plan ? ('已选择 ' + dom) : '新建计划';
  }

  async function onWikiPlanSubmit(ev) {
    ev.preventDefault();
    showFormError('wiki-plan-error', '');
    var domain = $('wiki-plan-domain').value.trim();
    if (!domain) { failForm('wiki-plan-error', 'knowledge_domain 不能为空。', $('wiki-plan-domain')); return; }
    var interval = Number($('wiki-plan-interval').value);
    var windowSec = Number($('wiki-plan-window').value);
    var minConf = Number($('wiki-risk-min-confidence').value);
    if (!isFinite(interval) || !Number.isInteger(interval) || interval < 1 || interval > 10080) { failForm('wiki-plan-error', 'interval_minutes 必须是 1–10080 的整数。', $('wiki-plan-interval')); return; }
    if (!isFinite(windowSec) || !Number.isInteger(windowSec) || windowSec < 30 || windowSec > 120) { failForm('wiki-plan-error', 'merge_window_seconds 必须是 30–120 的整数。', $('wiki-plan-window')); return; }
    if (!isFinite(minConf) || minConf <= 0 || minConf > 1) { failForm('wiki-plan-error', 'min_confidence 需在 (0,1]。', $('wiki-risk-min-confidence')); return; }
    var payload = { knowledge_domain: domain, enabled: !!$('wiki-plan-enabled').checked, interval_minutes: interval, merge_window_seconds: windowSec, llm_enabled: !!$('wiki-plan-llm').checked,
      risk_policy: { auto_publish: !!$('wiki-risk-auto').checked, high_risk_categories: wikiCsvList($('wiki-risk-categories').value), keywords: wikiCsvList($('wiki-risk-keywords').value), regex: $('wiki-risk-regex').value.trim(), require_evidence: !!$('wiki-risk-evidence').checked, min_confidence: minConf } };
    var btn = $('wiki-plan-submit');
    var epoch = authEpoch;
    setButtonBusy(btn, true, '保存中…', '保存该知识域计划');
    try {
      var res = await api('/api/config/wiki-plans', { method: 'POST', json: payload });
      if (epoch !== authEpoch) return;
      state.wikiPlans = res && Array.isArray(res.items) ? res.items : [];
      renderWikiPlans();
      if ($('wiki-plan-pick')) $('wiki-plan-pick').value = domain;
      if ($('wiki-plan-note')) $('wiki-plan-note').textContent = '已保存';
      notifyConfigState('markSaved', 'wiki-plan-form');
      toast('Wiki 维护计划已保存。', 'success');
    } catch (err) {
      if (epoch === authEpoch && err && err.status !== 401) showFormError('wiki-plan-error', '保存失败：' + ((err && err.message) || '未知错误'));
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '保存该知识域计划');
    }
  }

  async function onWikiPlanDelete() {
    var domain = $('wiki-plan-domain').value.trim();
    if (!domain) { failForm('wiki-plan-error', '请先填写或选择要删除的知识域。', $('wiki-plan-domain')); return; }
    if (typeof window.confirm === 'function' && !window.confirm('确认删除知识域 ' + domain + ' 的 Wiki 维护计划？')) return;
    try {
      var res = await api('/api/config/wiki-plans/' + encodeURIComponent(domain), { method: 'DELETE' });
      state.wikiPlans = res && Array.isArray(res.items) ? res.items : [];
      renderWikiPlans();
      fillWikiPlanForm(null);
      if ($('wiki-plan-pick')) $('wiki-plan-pick').value = '';
      notifyConfigState('markSaved', 'wiki-plan-form');
      toast('Wiki 维护计划已删除。', 'success');
    } catch (err) {
      if (err && err.status !== 401) showFormError('wiki-plan-error', '删除失败：' + ((err && err.message) || '未知错误'));
    }
  }

  async function loadDesignConfigs() {
    var results = await Promise.all([loadDesignGroup('gov'), loadDesignGroup('dist'), loadDesignGroup('tax'), loadDesignGroup('feedback'), loadDesignGroup('experiment'), loadDesignGroup('update'), loadDesignGroup('ops'), loadDesignGroup('archive'), loadWikiPlansConfig()]);
    return results.every(function (x) { return x !== false; });
  }


  async function loadConfigTab() {
    // Load MVP first so new-plan defaults (e.g. Wiki-M min confidence) can
    // inherit the current reusable_min_confidence value.
    var mvpOk = await loadMvpConfig();
    var results = await Promise.all([loadActivationConfig(), loadModelConfig(), loadStorageConfig(), loadDesignConfigs()]);
    state.loaded.config = !!(mvpOk && results[0] && results[1] && results[2] && results[3]);
  }

  // ===========================================================================
  // 审计
  // ===========================================================================
  function renderAudit() {
    var container = $('audit-list');
    if (!container) return;
    var items = state.audit || [];
    var count = $('audit-count');
    if (count) count.textContent = items.length ? '显示 ' + items.length + ' 条' + (state.auditLimit ? '（请求上限 ' + state.auditLimit + '）' : '') : '';
    container.setAttribute('aria-busy', 'false');
    if (!items.length) {
      container.replaceChildren(emptyBox('暂无审计记录。', '登录、创建 Key、修改配置、导入资料等操作都会留下审计流水。'));
      return;
    }
    var rows = items.map(function (item) {
      var when = formatTime(pick(item, 'ts', 'time', 'timestamp', 'created_at'));
      var actor = s(pick(item, 'actor', 'actor_name', 'actor_id')) || '—';
      var actorType = s(pick(item, 'actor_type'));
      var actorWrap = el('div', { class: 'cell-body' },
        el('div', { class: 'cell-main' }, actor),
        actorType ? el('div', { class: 'cell-sub' }, actorType) : null);

      var actionWrap = el('div', { class: 'cell-body' }, el('span', { class: 'code-text' }, s(pick(item, 'action', 'event')) || '—'));

      var resourceType = s(pick(item, 'resource_type', 'resource'));
      var resourceId = s(pick(item, 'resource_id', 'resourceId', 'target_id'));
      var resourceWrap = el('div', { class: 'cell-body' },
        el('div', { class: 'cell-main' }, resourceType || '—'),
        resourceId ? el('div', { class: 'cell-sub mono' }, resourceId) : null);

      var decision = s(pick(item, 'decision', 'effect'));
      var decisionWrap = el('div', { class: 'cell-body' });
      if (decision) {
        var dk = decision.toLowerCase();
        var dt = (dk === 'allow' || dk === 'allowed' || dk === 'permit') ? 'ok' : ((dk === 'deny' || dk === 'denied') ? 'danger' : 'neutral');
        decisionWrap.appendChild(badge(decision, dt));
      } else {
        decisionWrap.appendChild(el('span', { class: 'muted' }, '—'));
      }

      var ip = s(pick(item, 'ip', 'remote_ip', 'client_ip'));
      var detail = pick(item, 'detail', 'details', 'meta', 'payload');
      var detailWrap = el('div', { class: 'cell-body' });
      if (detail === undefined || detail === null || detail === '') {
        detailWrap.appendChild(el('span', { class: 'muted' }, '—'));
      } else {
        var detailStr = s(detail).trim();
        var looksJson = isObj(detail) || Array.isArray(detail) || (detailStr && (detailStr.charAt(0) === '{' || detailStr.charAt(0) === '['));
        if (looksJson) {
          var det = el('details', { class: 'audit-details' });
          det.appendChild(el('summary', null, '查看'));
          det.appendChild(el('pre', { class: 'code-block' }, prettyJson(detail)));
          detailWrap.appendChild(det);
        } else {
          detailWrap.appendChild(el('div', { class: 'cell-pre' }, s(detail)));
        }
      }

      return [
        cell('时间', when),
        el('td', { 'data-label': '操作者' }, actorWrap),
        el('td', { 'data-label': '动作' }, actionWrap),
        el('td', { 'data-label': '资源' }, resourceWrap),
        el('td', { 'data-label': '决策' }, decisionWrap),
        cell('IP', ip || '—'),
        el('td', { 'data-label': '详情' }, detailWrap)
      ];
    });
    container.replaceChildren(buildTable(['时间', '操作者', '动作', '资源', '决策', 'IP', '详情'], rows));
  }

  async function loadAudit() {
    if (state.loading.audit) return;
    state.loading.audit = true;
    var epoch = authEpoch;
    var btn = $('audit-refresh');
    setButtonBusy(btn, true, '刷新中…', '刷新列表');
    var limit = parseInt($('audit-limit').value, 10) || 100;
    state.auditLimit = limit;
    if (!state.loaded.audit) renderLoading($('audit-list'), '正在加载审计日志…');
    try {
      var data = await api('/api/audit?limit=' + encodeURIComponent(String(limit)));
      if (epoch !== authEpoch) return;
      var items = [];
      if (Array.isArray(data)) items = data;
      else if (isObj(data)) items = asArray(pick(data, 'items', 'logs', 'audit', 'audit_logs', 'data', 'results'));
      state.audit = items;
      state.loaded.audit = true;
      renderAudit();
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return;
      renderLoadError($('audit-list'), (err && err.message) || '审计日志加载失败', loadAudit);
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '刷新列表');
      state.loading.audit = false;
    }
  }

  // ===========================================================================
  // 全局系统状态横幅（GET /api/admin/system-status）
  // ===========================================================================
  function hasEmbeddingFields(obj) {
    if (!isObj(obj)) return false;
    return hasOwn(obj, 'embedding_status') || hasOwn(obj, 'rebuild_required') ||
      hasOwn(obj, 'current_model') || hasOwn(obj, 'index_model');
  }

  // 兼容 {"index": EmbeddingState}、monitor.system.index 以及直接返回 EmbeddingState 的响应。
  function unwrapEmbeddingState(data) {
    if (!isObj(data)) return null;
    if (isObj(data.index)) return data.index;
    if (isObj(data.system)) {
      if (isObj(data.system.index)) return data.system.index;
      if (hasEmbeddingFields(data.system)) return data.system;
    }
    if (isObj(data.data) && isObj(data.data.index)) return data.data.index;
    if (hasEmbeddingFields(data)) return data;
    return null;
  }

  function normalizeEmbeddingStatus(raw) {
    var k = s(raw).trim().toLowerCase().replace(/-/g, '_');
    if (k === 'ok') return 'ok';
    if (k === 'rebuild_required' || k === 'required') return 'rebuild_required';
    if (k === 'rebuilding') return 'rebuilding';
    if (k === 'failed' || k === 'error') return 'failed';
    return '';
  }

  function embeddingStatusOf(index) {
    if (!isObj(index)) return '';
    var status = normalizeEmbeddingStatus(index.embedding_status !== undefined ? index.embedding_status : index.status);
    // 防御性处理：状态字段缺失或仍为 ok 但 rebuild_required=true 时，仍按待重建处理。
    if (index.rebuild_required === true && (!status || status === 'ok')) status = 'rebuild_required';
    return status;
  }

  function embeddingDimText(dim) {
    if (dim === undefined || dim === null || dim === '') return '—';
    return s(dim) + ' 维';
  }

  function embeddingModelText(model, dim) {
    var m = (model === undefined || model === null || model === '') ? '—' : s(model);
    var d = embeddingDimText(dim);
    if (m === '—' && d === '—') return '—';
    return m + ' · ' + d;
  }

  function embeddingProgressInfo(progress) {
    if (!isObj(progress)) return { hasProgress: false, text: '', pct: null, error: '' };
    var phaseRaw = s(progress.phase).trim();
    var phase = phaseRaw ? (EMBEDDING_PHASE_LABEL[phaseRaw.toLowerCase()] || phaseRaw) : '';
    var doneRaw = progress.done;
    var totalRaw = progress.total;
    var done = (doneRaw === undefined || doneRaw === null || doneRaw === '') ? NaN : Number(doneRaw);
    var total = (totalRaw === undefined || totalRaw === null || totalRaw === '') ? NaN : Number(totalRaw);
    var hasDone = isFinite(done);
    var hasTotal = isFinite(total);
    var pct = (hasDone && hasTotal && total > 0) ? Math.min(100, Math.max(0, (done / total) * 100)) : null;
    var parts = [];
    if (phase) parts.push('阶段 ' + phase);
    if (hasDone && hasTotal) parts.push(monitorCountText(done) + ' / ' + monitorCountText(total));
    else if (hasDone) parts.push('已完成 ' + monitorCountText(done));
    else if (hasTotal) parts.push('总计 ' + monitorCountText(total));
    if (pct !== null) parts.push((Math.round(pct * 10) / 10).toFixed(1) + '%');
    if (progress.started_at !== undefined && progress.started_at !== null && progress.started_at !== '') {
      parts.push('开始于 ' + formatTime(progress.started_at));
    }
    return { hasProgress: parts.length > 0, text: parts.join(' · '), pct: pct, error: s(progress.error).trim() };
  }

  function embeddingDefaultAction(status) {
    if (status === 'rebuild_required' || status === 'failed') {
      return '停服后运行 `sean maintenance index rebuild --reembed`（仅索引损坏或恢复场景可去掉 --reembed），完成后启动 SEAN 等待基线索引完成。';
    }
    if (status === 'rebuilding') return '等待服务启动后的基线索引完成；期间向量/混合检索不可用，请勿中途停服。';
    if (status === 'ok') return '无需操作。';
    return '—';
  }

  function embeddingActionText(index, status) {
    var action = s(pick(index, 'action')).trim();
    return action || embeddingDefaultAction(status);
  }

  function hideSystemStatusBanner() {
    var banner = $('system-status-banner');
    if (!banner) return;
    banner.hidden = true;
    banner.classList.remove('tone-warn', 'tone-info', 'tone-danger');
    ['system-status-badge', 'system-status-summary', 'system-status-models', 'system-status-progress',
      'system-status-error', 'system-status-action', 'system-status-meta'].forEach(function (id) {
      var node = $(id);
      if (!node) return;
      node.textContent = '';
      if (id === 'system-status-error' || id === 'system-status-meta') node.hidden = true;
    });
    var badgeNode = $('system-status-badge');
    if (badgeNode) badgeNode.className = 'badge badge-neutral';
  }

  function renderSystemStatusBanner(data) {
    var banner = $('system-status-banner');
    if (!banner) return;
    var index = unwrapEmbeddingState(data);
    if (!index) { hideSystemStatusBanner(); return; }
    var status = embeddingStatusOf(index);
    if (!status || status === 'ok') { hideSystemStatusBanner(); return; }
    var meta = EMBEDDING_STATUS_META[status] || { label: status, tone: 'neutral', summary: '' };
    banner.classList.remove('tone-warn', 'tone-info', 'tone-danger');
    if (meta.tone !== 'neutral') banner.classList.add('tone-' + meta.tone);
    var badgeNode = $('system-status-badge');
    if (badgeNode) {
      badgeNode.textContent = meta.label;
      badgeNode.className = 'badge badge-' + meta.tone;
    }
    var setText = function (id, text) { var node = $(id); if (node) node.textContent = text; };
    setText('system-status-title', 'Embedding 索引状态');
    setText('system-status-summary', meta.summary);
    setText('system-status-models', '当前：' + embeddingModelText(index.current_model, index.current_dim) +
      ' → 索引：' + embeddingModelText(index.index_model, index.index_dim));
    var progress = embeddingProgressInfo(index.progress);
    setText('system-status-progress', '进度：' + (progress.hasProgress ? progress.text : '—'));
    var errorText = s(pick(index, 'last_error')).trim();
    if (progress.error && errorText.indexOf(progress.error) === -1) {
      errorText = errorText ? errorText + '；' + progress.error : progress.error;
    }
    var errorNode = $('system-status-error');
    if (errorNode) {
      if (errorText) { errorNode.textContent = '错误：' + errorText; errorNode.hidden = false; }
      else { errorNode.textContent = ''; errorNode.hidden = true; }
    }
    setText('system-status-action', '建议操作：' + embeddingActionText(index, status));
    var metaBits = [];
    if (index.schema_version !== undefined && index.schema_version !== null && index.schema_version !== '') {
      metaBits.push('Schema v' + s(index.schema_version));
    }
    if (index.built_at !== undefined && index.built_at !== null && index.built_at !== '') metaBits.push('基线构建 ' + formatTime(index.built_at));
    if (index.last_rebuild_at !== undefined && index.last_rebuild_at !== null && index.last_rebuild_at !== '') {
      metaBits.push('最近重建 ' + formatTime(index.last_rebuild_at));
    }
    if (index.updated_at !== undefined && index.updated_at !== null && index.updated_at !== '') {
      metaBits.push('状态更新 ' + formatTime(index.updated_at));
    }
    var metaNode = $('system-status-meta');
    if (metaNode) {
      if (metaBits.length) { metaNode.textContent = metaBits.join(' · '); metaNode.hidden = false; }
      else { metaNode.textContent = ''; metaNode.hidden = true; }
    }
    banner.hidden = false;
  }

  async function refreshSystemStatus() {
    if (state.me === null || state.systemStatusLoading) return;
    var epoch = authEpoch;
    var req = ++state.systemStatusRequest;
    state.systemStatusLoading = true;
    try {
      var data = await api('/api/admin/system-status');
      if (epoch !== authEpoch || req !== state.systemStatusRequest) return;
      state.systemStatus = unwrapEmbeddingState(data);
      state.systemStatusError = '';
      renderSystemStatusBanner(data);
    } catch (err) {
      if (epoch !== authEpoch || req !== state.systemStatusRequest || (err && err.status === 401)) return;
      state.systemStatusError = (err && err.message) || '系统状态加载失败';
      // /api/admin/system-status 暂不可用时不打扰其他管理端功能，仅隐藏横幅等待下次刷新。
      hideSystemStatusBanner();
    } finally {
      if (req === state.systemStatusRequest) state.systemStatusLoading = false;
    }
  }

  function stopSystemStatusPolling() {
    if (state.systemStatusTimer !== null && state.systemStatusTimer !== undefined) {
      clearInterval(state.systemStatusTimer);
      state.systemStatusTimer = null;
    }
  }

  // 仅登录后启动；页面隐藏时跳过轮询，重新可见时立即刷新一次。
  function startSystemStatusPolling() {
    stopSystemStatusPolling();
    state.systemStatusTimer = window.setInterval(function () {
      if (state.me === null || document.hidden) return;
      refreshSystemStatus();
    }, SYSTEM_STATUS_POLL_MS);
  }

  // ===========================================================================
  // 运行监控（GET /api/admin/monitor）
  // ===========================================================================
  var MONITOR_REFRESH_MS = 15000;
  var MONITOR_STATE_TONE = {
    READY: 'ok', DEGRADED: 'warn', FAILED: 'danger', DRAINING: 'warn', STOPPING: 'warn', STOPPED: 'neutral',
    BOOTING: 'info', VALIDATING: 'info', INITIALIZING: 'info'
  };
  var MONITOR_STATE_DESC = {
    READY: '就绪', DEGRADED: '降级运行', FAILED: '故障', DRAINING: '排空中', STOPPING: '停止中', STOPPED: '已停止',
    BOOTING: '启动中', VALIDATING: '校验中', INITIALIZING: '初始化中'
  };

  function monitorCount(v, fallback) {
    var n = Number(v);
    return isFinite(n) ? Math.max(0, Math.trunc(n)) : (fallback || 0);
  }

  function monitorCountText(v) {
    if (v === undefined || v === null || v === '') return '—';
    var n = Number(v);
    if (!isFinite(n)) return s(v);
    try { return Math.trunc(n).toLocaleString('en-US'); } catch (e) { return String(Math.trunc(n)); }
  }

  function monitorTruncate(text, max) {
    var t = s(text);
    if (t.length <= max) return t;
    return t.slice(0, Math.max(0, max - 1)) + '…';
  }

  function monitorDuration(seconds) {
    var n = Number(seconds);
    if (!isFinite(n) || n < 0) return '—';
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

  function monitorPercent(part, total) {
    if (!(total > 0)) return 0;
    return Math.min(100, Math.max(0, (part / total) * 100));
  }

  function monitorPctText(part, total) {
    if (!(total > 0)) return '—';
    return (Math.round((part / total) * 1000) / 10).toFixed(1) + '%';
  }

  function monitorEntries(map) {
    var list = [];
    if (isObj(map)) {
      Object.keys(map).forEach(function (k) {
        var c = monitorCount(map[k], 0);
        if (c > 0) list.push({ key: k, count: c });
      });
    }
    list.sort(function (a, b) { return b.count - a.count || String(a.key).localeCompare(String(b.key)); });
    return list;
  }

  function monitorMapTotal(map) {
    var total = 0;
    if (isObj(map)) Object.keys(map).forEach(function (k) { total += monitorCount(map[k], 0); });
    return total;
  }

  function monitorStatusLabel(key) {
    var k = s(key);
    if (!k) return '（未设置）';
    return STATUS_LABEL[k.toLowerCase()] || k;
  }

  function monitorStatusSummary(map) {
    var list = monitorEntries(map);
    if (!list.length) return '';
    return list.map(function (e) { return monitorStatusLabel(e.key) + ' ' + monitorCountText(e.count); }).join(' · ');
  }

  function monitorBarTone(key) {
    return STATUS_TONE[s(key).toLowerCase()] || 'primary';
  }

  // ---------- 状态条 ----------
  function monitorFact(label, value) {
    return el('div', { class: 'meta-item' },
      el('span', { class: 'meta-label' }, label),
      el('div', { class: 'meta-value' }, value === undefined || value === null || value === '' ? '—' : value));
  }

  function monitorStripFact(label, value) {
    return el('span', { class: 'monitor-strip-fact' },
      el('span', { class: 'monitor-strip-fact-label' }, label),
      el('span', { class: 'monitor-strip-fact-value' }, value === undefined || value === null || value === '' ? '—' : value));
  }

  function renderMonitorStatus(m) {
    var svc = isObj(m.service) ? m.service : {};
    var stateRaw = s(svc.state).trim();
    var stateKey = stateRaw.toUpperCase();
    var stateTone = MONITOR_STATE_TONE[stateKey] || 'neutral';
    var stateDesc = MONITOR_STATE_DESC[stateKey] || '';
    var stateText = stateRaw || '—';
    if (stateDesc) stateText += ' · ' + stateDesc;

    var uptimeRaw = svc.uptime_seconds;
    if (uptimeRaw === undefined || uptimeRaw === null || uptimeRaw === '') {
      var startedMs = new Date(s(svc.started_at)).getTime();
      if (isFinite(startedMs)) uptimeRaw = Math.max(0, (Date.now() - startedMs) / 1000);
    }
    var uptimeNode = el('span', null, monitorDuration(uptimeRaw));
    if (s(svc.started_at)) uptimeNode.setAttribute('title', '启动于 ' + formatTime(svc.started_at));

    var workerNode;
    if (svc.worker_ok === true) workerNode = badge('正常', 'ok');
    else if (svc.worker_ok === false) workerNode = badge('异常', 'danger');
    else workerNode = badge('未上报', 'neutral', '服务端未返回 worker_ok（可能未启用独立 Worker）');

    var facts = el('div', { class: 'monitor-strip-facts' },
      monitorStripFact('数据库', s(svc.db_backend)),
      monitorStripFact('检索后端', s(svc.search_backend)),
      monitorStripFact('Schema 版本', svc.schema_version !== undefined && svc.schema_version !== null ? 'v' + s(svc.schema_version) : '—'),
      monitorStripFact('Worker', workerNode),
      monitorStripFact('运行时长', uptimeNode),
      monitorStripFact('版本', s(svc.version)));

    var embeddingProvider = s(svc.embedding_provider) || '—';
    var embeddingModel = s(svc.embedding_model) || '—';
    var embeddingDimRaw = svc.embedding_dim;
    var embeddingDim = embeddingDimRaw === undefined || embeddingDimRaw === null || embeddingDimRaw === '' ? '—' : s(embeddingDimRaw) + ' 维';
    var llmProvider = s(svc.llm_provider) || '—';
    var llmModel = s(svc.llm_model) || '—';
    var modelLine = el('div', { class: 'monitor-strip-models' },
      el('span', { class: 'monitor-strip-model' }, 'Embedding ' + embeddingProvider + ' · ' + embeddingModel + ' · ' + embeddingDim),
      el('span', { class: 'monitor-strip-model' }, 'LLM ' + llmProvider + ' · ' + llmModel));

    var card = el('section', { class: 'card monitor-strip', id: 'monitor-status', 'aria-label': '服务状态' },
      el('div', { class: 'monitor-strip-head' },
        el('h2', { class: 'monitor-strip-title' }, '服务状态'),
        badge(stateText, stateTone),
        facts),
      modelLine);
    var reason = s(svc.reason).trim();
    if (reason) card.appendChild(el('p', { class: 'monitor-strip-reason' }, '状态说明：' + reason));
    var workerError = s(svc.worker_error).trim();
    if (workerError) card.appendChild(el('p', { class: 'monitor-worker-error', role: 'alert' }, 'Worker 错误：' + workerError));
    var update = isObj(m.update) ? m.update : {};
    if (update.update_available === true) {
      var updateLine = el('p', { class: 'monitor-strip-reason', role: 'status' },
        '发现新版本 ' + s(update.latest_version) + '（当前 ' + s(update.current_version || svc.version) + '）');
      if (s(update.latest_url)) {
        updateLine.appendChild(document.createTextNode(' · '));
        updateLine.appendChild(safeLink(update.latest_url, '查看 Release'));
      }
      card.appendChild(updateLine);
    } else if (s(update.status) === 'error' && s(update.error)) {
      card.appendChild(el('p', { class: 'field-hint' }, '更新检查失败：' + s(update.error) + (s(update.checked_at) ? '（' + formatTime(update.checked_at) + '）' : '')));
    }
    return card;
  }

  // ---------- 系统状态（Embedding 索引） ----------
  function monitorEmbeddingState(m) {
    if (!isObj(m)) return null;
    if (isObj(m.system)) {
      if (isObj(m.system.index)) return m.system.index;
      if (hasEmbeddingFields(m.system)) return m.system;
    }
    if (isObj(m.index)) return m.index;
    if (hasEmbeddingFields(m)) return m;
    return null;
  }

  function renderMonitorSystem(m) {
    var index = monitorEmbeddingState(m);
    var card = el('section', { class: 'card monitor-detail-card', id: 'monitor-system', 'aria-label': '系统状态' });
    if (!index) {
      card.appendChild(el('div', { class: 'card-head' }, el('h2', null, '系统状态')));
      card.appendChild(emptyBox('暂无系统状态数据。', '服务端未返回 monitor.system.index。'));
      return card;
    }
    var status = embeddingStatusOf(index);
    var meta = EMBEDDING_STATUS_META[status] || { label: status || '未知', tone: 'neutral', summary: '' };
    var statusNode = status ? badge(meta.label, meta.tone, status) : el('span', { class: 'muted' }, '—');
    card.appendChild(el('div', { class: 'card-head' },
      el('h2', null, '系统状态'),
      el('div', { class: 'monitor-card-head-right' },
        statusNode,
        el('span', { class: 'muted small' }, 'Embedding 索引与重建'))));
    if (status === 'ok') {
      card.appendChild(el('p', { class: 'monitor-ok-line' }, '正常：' + (meta.summary || 'Embedding 索引与当前模型/维度一致。')));
    } else if (status) {
      card.appendChild(el('p', { class: 'monitor-status-line' }, meta.summary));
    }
    var progress = embeddingProgressInfo(index.progress);
    var errorText = s(pick(index, 'last_error')).trim();
    if (progress.error && errorText.indexOf(progress.error) === -1) {
      errorText = errorText ? errorText + '；' + progress.error : progress.error;
    }
    card.appendChild(el('div', { class: 'meta-grid' },
      monitorFact('当前模型', s(pick(index, 'current_model')) || '—'),
      monitorFact('当前维度', embeddingDimText(index.current_dim)),
      monitorFact('索引模型', s(pick(index, 'index_model')) || '—'),
      monitorFact('索引维度', embeddingDimText(index.index_dim)),
      monitorFact('Schema', index.schema_version !== undefined && index.schema_version !== null && index.schema_version !== '' ? 'v' + s(index.schema_version) : '—'),
      monitorFact('最近重建', formatTime(index.last_rebuild_at)),
      monitorFact('基线构建', formatTime(index.built_at)),
      monitorFact('状态更新', formatTime(index.updated_at))));
    card.appendChild(el('div', { class: 'monitor-progress-row' },
      el('span', { class: 'monitor-progress-label' }, '进度'),
      progress.hasProgress ? el('span', null, progress.text) : el('span', { class: 'muted' }, '—'),
      progress.pct !== null
        ? el('progress', { class: 'monitor-progress', max: '100', value: progress.pct.toFixed(1), 'aria-label': '重建进度 ' + progress.pct.toFixed(1) + '%' })
        : null));
    if (errorText) card.appendChild(el('p', { class: 'monitor-alert', role: 'alert' }, '最近错误：' + errorText));
    card.appendChild(el('p', { class: 'monitor-action' }, '建议操作：' + embeddingActionText(index, status)));
    return card;
  }

  // ---------- KPI ----------
  function monitorKpiCard(opts) {
    var top = el('div', { class: 'kpi-top' }, el('span', { class: 'kpi-label' }, opts.label));
    if (opts.flag) top.appendChild(el('span', { class: 'kpi-flag kpi-flag-' + (opts.flagTone || 'neutral') }, opts.flag));
    return el('div', { class: 'kpi-card' + (opts.tone ? ' kpi-' + opts.tone : '') },
      top,
      el('div', { class: 'kpi-value' }, opts.value),
      opts.sub ? el('div', { class: 'kpi-sub' }, opts.sub) : null);
  }

  function renderMonitorKpis(m) {
    var metrics = isObj(m.metrics) ? m.metrics : {};
    var knowledge = isObj(m.knowledge) ? m.knowledge : {};
    var review = isObj(m.review) ? m.review : {};
    var observation = isObj(m.observation) ? m.observation : {};
    var sources = isObj(m.sources) ? m.sources : {};
    var scheduler = isObj(m.scheduler) ? m.scheduler : {};
    var apiKeys = isObj(m.api_keys) ? m.api_keys : {};

    var searchTotal = monitorCount(metrics.mcp_search_total, 0);
    var searchErr = monitorCount(metrics.mcp_search_error_total, 0);
    var proposeTotal = monitorCount(metrics.mcp_propose_total, 0);
    var proposeErr = monitorCount(metrics.mcp_propose_error_total, 0);
    var httpTotal = monitorCount(metrics.http_requests_total, 0);
    var errTotal = searchErr + proposeErr;
    var knowledgeTotal = monitorCount(knowledge.total, monitorMapTotal(knowledge.by_status));
    var reviewOpen = monitorCount(review.open, 0);
    var observed = monitorCount(observation.observed, 0);
    var due = monitorCount(observation.due, 0);
    var importTotal = monitorMapTotal(sources.jobs_by_status);
    var docsTotal = monitorCount(sources.documents, 0);
    var importFailed = monitorCount(isObj(sources.jobs_by_status) ? sources.jobs_by_status.failed : 0, 0);
    var schedAvailable = scheduler.available !== false;
    var schedTotal = monitorMapTotal(scheduler.jobs_by_status);
    var keyTotal = monitorMapTotal(apiKeys.by_status);
    var keySummary = monitorStatusSummary(apiKeys.by_status);

    return [
      monitorKpiCard({ label: 'MCP 检索调用', value: monitorCountText(searchTotal), flag: searchErr > 0 ? '错误 ' + monitorCountText(searchErr) : '无错误', flagTone: searchErr > 0 ? 'danger' : 'ok', sub: '错误率 ' + monitorPctText(searchErr, searchTotal) }),
      monitorKpiCard({ label: 'MCP 提案调用', value: monitorCountText(proposeTotal), flag: proposeErr > 0 ? '错误 ' + monitorCountText(proposeErr) : '无错误', flagTone: proposeErr > 0 ? 'danger' : 'ok', sub: '错误率 ' + monitorPctText(proposeErr, proposeTotal) }),
      monitorKpiCard({ label: 'MCP 错误合计', value: monitorCountText(errTotal), flag: errTotal > 0 ? '需关注' : '无错误', flagTone: errTotal > 0 ? 'danger' : 'ok', sub: '检索 ' + monitorCountText(searchErr) + ' · 提案 ' + monitorCountText(proposeErr), tone: errTotal > 0 ? 'warn' : '' }),
      monitorKpiCard({ label: 'HTTP 请求总数', value: monitorCountText(httpTotal), sub: '进程内累计计数器' }),
      monitorKpiCard({ label: '知识总数', value: monitorCountText(knowledgeTotal), sub: '分块 ' + monitorCountText(knowledge.chunks) + ' · 证据 ' + monitorCountText(knowledge.evidence) }),
      monitorKpiCard({ label: '待复核', value: monitorCountText(reviewOpen), flag: reviewOpen > 0 ? '待处理' : '无待办', flagTone: reviewOpen > 0 ? 'warn' : 'ok', sub: '复核工单 open' }),
      monitorKpiCard({ label: '观察期', value: monitorCountText(observed), flag: due > 0 ? '到期 ' + monitorCountText(due) : '', flagTone: 'warn', sub: '已观察 · 到期 ' + monitorCountText(due) }),
      monitorKpiCard({ label: '导入任务', value: monitorCountText(importTotal), flag: importFailed > 0 ? '失败 ' + monitorCountText(importFailed) : '', flagTone: 'danger', sub: '资料 ' + monitorCountText(docsTotal) + ' 份' }),
      monitorKpiCard({ label: '调度队列', value: schedAvailable ? monitorCountText(schedTotal) : '—', sub: schedAvailable ? (schedTotal ? '按状态见下方队列分布' : '暂无调度任务') : '调度任务统计不可用' }),
      monitorKpiCard({ label: 'API Key', value: monitorCountText(keyTotal), sub: keySummary || '暂无 API Key' })
    ];
  }

  // ---------- 纯 CSS 宽度条 ----------
  function monitorBarGroup(title, map, opts) {
    var options = opts || {};
    var entries = monitorEntries(map);
    var total = monitorMapTotal(map);
    var maxRows = options.maxRows || 10;
    var shown = entries;
    var otherCount = 0;
    var otherN = 0;
    if (entries.length > maxRows) {
      shown = entries.slice(0, maxRows - 1);
      for (var i = maxRows - 1; i < entries.length; i++) { otherCount += entries[i].count; otherN += 1; }
    }
    var group = el('div', { class: 'bar-group' });
    if (title) group.appendChild(el('h3', { class: 'bar-group-title' }, title, el('span', { class: 'count-pill' }, monitorCountText(total))));
    if (!entries.length) {
      group.appendChild(el('p', { class: 'empty small' }, options.emptyText || '暂无数据。'));
      return group;
    }
    function addRow(labelText, rawKey, count) {
      var pct = monitorPercent(count, total);
      var pctText = (Math.round(pct * 10) / 10) + '%';
      var label = el('span', { class: 'bar-label' }, labelText);
      if (options.kind === 'status') label.appendChild(el('code', null, s(rawKey)));
      var track = el('div', { class: 'bar-track', role: 'img', 'aria-label': labelText + '：' + monitorCountText(count) + '（' + pctText + '）' });
      var fill = el('div', { class: 'bar-fill tone-' + monitorBarTone(rawKey) });
      fill.style.width = pct.toFixed(1) + '%';
      track.appendChild(fill);
      group.appendChild(el('div', { class: 'bar-row' },
        el('div', { class: 'bar-head' },
          label,
          el('span', { class: 'bar-value' }, el('strong', null, monitorCountText(count)), el('span', { class: 'bar-pct' }, pctText))),
        track));
    }
    shown.forEach(function (e) {
      addRow(options.kind === 'status' ? monitorStatusLabel(e.key) : s(e.key), e.key, e.count);
    });
    if (otherN > 0) addRow('其他（' + otherN + ' 项）', '__other__', otherCount);
    return group;
  }

  function renderMonitorDistributions(m) {
    var knowledge = isObj(m.knowledge) ? m.knowledge : {};
    var sources = isObj(m.sources) ? m.sources : {};
    var scheduler = isObj(m.scheduler) ? m.scheduler : {};

    var knowledgeCard = el('section', { class: 'card', id: 'monitor-knowledge-bars', 'aria-label': '知识资产分布' },
      el('div', { class: 'card-head' },
        el('h2', null, '知识资产分布'),
        el('span', { class: 'muted small' }, '总数 ' + monitorCountText(knowledge.total) + ' · 分块 ' + monitorCountText(knowledge.chunks) + ' · 证据 ' + monitorCountText(knowledge.evidence))),
      monitorBarGroup('按状态', knowledge.by_status, { kind: 'status', emptyText: '暂无知识条目。' }),
      monitorBarGroup('按知识域', knowledge.by_domain, { emptyText: '暂无知识域数据。' }),
      monitorBarGroup('按项目', knowledge.by_project, { emptyText: '暂无项目数据。' }));

    var queueChildren = [
      el('div', { class: 'card-head' },
        el('h2', null, '任务与队列'),
        el('span', { class: 'muted small' }, '资料 ' + monitorCountText(sources.documents) + ' 份')),
      monitorBarGroup('导入任务状态', sources.jobs_by_status, { kind: 'status', emptyText: '暂无导入任务。' })
    ];
    if (scheduler.available === false) {
      queueChildren.push(el('div', { class: 'bar-group' },
        el('h3', { class: 'bar-group-title' }, '调度任务状态'),
        el('p', { class: 'empty small' }, '调度任务统计不可用（scheduler.available = false）。')));
    } else {
      queueChildren.push(monitorBarGroup('调度任务状态', scheduler.jobs_by_status, { kind: 'status', emptyText: '暂无调度任务。' }));
    }
    var queueCard = el('section', { class: 'card', id: 'monitor-queue-bars', 'aria-label': '任务与队列分布' }, queueChildren);

    return [knowledgeCard, queueCard];
  }

  // ---------- SNN 激活层 ----------
  function monitorParam(label, codeText, value) {
    return el('div', { class: 'param-item' },
      el('dt', null, label),
      el('dd', null, value === undefined || value === null || value === '' ? '—' : value, el('code', null, codeText)));
  }

  function renderMonitorActivation(m) {
    var act = isObj(m.activation) ? m.activation : {};
    var enabled = act.enabled;
    var enabledBadge = enabled === true ? badge('已启用', 'ok') : enabled === false ? badge('已停用', 'neutral') : badge('未配置', 'neutral');
    var guardBadge = act.self_reinforcement_guard === true ? badge('自强化保护 开启', 'ok')
      : act.self_reinforcement_guard === false ? badge('自强化保护 关闭', 'warn') : null;
    var link = el('a', { class: 'text-link monitor-card-link' }, '调整参数');
    link.href = '#config';
    var header = el('div', { class: 'card-head' }, el('h2', null, 'SNN 激活层'), link);
    var topline = el('div', { class: 'act-topline' }, enabledBadge, guardBadge, el('span', { class: 'spacer' }), el('span', { class: 'muted small' }, '全局 global 配置'));
    var params = el('dl', { class: 'param-grid' },
      monitorParam('逐跳衰减 α', 'alpha', act.alpha !== undefined && act.alpha !== null ? s(act.alpha) : ''),
      monitorParam('最大跳数', 'max_hops', act.max_hops !== undefined && act.max_hops !== null ? s(act.max_hops) : ''),
      monitorParam('激活阈值 τ_a', 'activation_threshold', act.activation_threshold !== undefined && act.activation_threshold !== null ? s(act.activation_threshold) : ''),
      monitorParam('边权归一化 c', 'edge_weight_scale', act.edge_weight_scale !== undefined && act.edge_weight_scale !== null ? s(act.edge_weight_scale) : ''),
      monitorParam('图节点', 'nodes', act.nodes !== undefined && act.nodes !== null ? monitorCountText(act.nodes) : ''),
      monitorParam('图边', 'edges', act.edges !== undefined && act.edges !== null ? monitorCountText(act.edges) : ''));
    var card = el('section', { class: 'card', id: 'monitor-activation', 'aria-label': 'SNN 激活层' }, header, topline, params);
    var configured = ['enabled', 'alpha', 'max_hops', 'activation_threshold', 'edge_weight_scale', 'self_reinforcement_guard'].some(function (k) { return act[k] !== undefined && act[k] !== null; });
    card.appendChild(el('p', { class: 'monitor-hint' }, configured
      ? '展示全局（global）激活层配置；按项目、知识域或 API Key 的覆盖参数可在「配置」页查看。'
      : '未读取到全局激活层参数配置（可能尚未初始化）；nodes / edges 为当前激活图规模。'));
    return card;
  }

  // ---------- 质量门熔断 / 预算 / 对账 ----------
  function monitorGateStat(label, value) {
    return el('div', { class: 'gate-stat' },
      el('span', { class: 'gate-label' }, label),
      el('span', { class: 'gate-value' }, value));
  }

  function renderMonitorGate(m) {
    var gate = isObj(m.gate) ? m.gate : {};
    var attempts = monitorCount(gate.attempts, 0);
    var failures = monitorCount(gate.failures, 0);
    var open = gate.open === true;
    var thresholdRaw = gate.threshold;
    var thresholdNum = Number(thresholdRaw);
    var hasThreshold = thresholdRaw !== undefined && thresholdRaw !== null && thresholdRaw !== '' && isFinite(thresholdNum);
    var rate = attempts > 0 ? failures / attempts : null;
    var rateText = rate === null ? '—' : (Math.round(rate * 1000) / 10).toFixed(1) + '%';
    var header = el('div', { class: 'card-head' },
      el('h2', null, '质量门熔断'),
      badge(open ? '已打开 · 熔断' : '关闭 · 正常', open ? 'danger' : 'ok'));
    var stats = el('div', { class: 'gate-summary' },
      monitorGateStat('失败 / 尝试', monitorCountText(failures) + ' / ' + monitorCountText(attempts)),
      monitorGateStat('失败率', rateText),
      monitorGateStat('熔断阈值', hasThreshold ? formatConfidence(thresholdRaw) : '—'));
    var ratePct = rate === null ? 0 : Math.min(100, rate * 100);
    var tone = open ? 'danger' : (rate !== null && rate > 0 ? 'warn' : 'ok');
    var track = el('div', { class: 'bar-track', role: 'img', 'aria-label': '质量门失败率 ' + rateText + (hasThreshold ? '；熔断阈值 ' + formatConfidence(thresholdRaw) : '') });
    var fill = el('div', { class: 'bar-fill tone-' + tone });
    fill.style.width = ratePct.toFixed(1) + '%';
    track.appendChild(fill);
    var note = open
      ? '熔断器已打开（熔断中）：自动发布质量门处于保护状态。'
      : '熔断器处于关闭状态（未熔断）。';
    var card = el('section', { class: 'card', id: 'monitor-gate', 'aria-label': '质量门与会话自动发布断路器' },
      header, stats, track, el('p', { class: 'gate-note' }, note));
    var breaker = isObj(m.auto_publish_breaker) ? m.auto_publish_breaker : null;
    if (breaker) {
      var bEnabled = breaker.enabled !== false;
      var bThreshold = monitorCount(breaker.threshold, 0);
      var bWindow = monitorCount(breaker.window_minutes, 0);
      var bCooldown = monitorCount(breaker.cooldown_minutes, 0);
      var bSessions = Array.isArray(breaker.sessions) ? breaker.sessions : [];
      var bOpen = monitorCount(breaker.open_sessions, 0);
      var bTracked = monitorCount(breaker.tracked_sessions, bSessions.length);
      var bOpenIds = [];
      bSessions.forEach(function (row) {
        if (isObj(row) && row.open === true && s(row.session_id)) bOpenIds.push(s(row.session_id));
      });
      card.appendChild(el('div', { class: 'gate-summary' },
        monitorGateStat('会话熔断 · 打开 / 跟踪', monitorCountText(bOpen) + ' / ' + monitorCountText(bTracked)),
        monitorGateStat('会话阈值 / 窗口', monitorCountText(bThreshold) + ' 次 / ' + monitorCountText(bWindow) + ' 分钟'),
        monitorGateStat('会话冷却', monitorCountText(bCooldown) + ' 分钟')));
      var bNote;
      if (!bEnabled) {
        bNote = '会话自动发布断路器已停用：不统计坏事件，也不拦截自动发布。';
      } else if (bOpenIds.length) {
        bNote = '已熔断 session（' + bOpenIds.length + '）：' + monitorTruncate(bOpenIds.join('、'), 160) + '；冷却结束前其自动发布候选会暂存 provisional 并转人工复核。';
      } else {
        bNote = '当前没有 session 处于熔断状态；会话级滑动窗口按 session 隔离。';
      }
      card.appendChild(el('p', { class: 'gate-note' }, bNote));
    }
    return card;
  }

  function monitorScopeBudgetLines(scopeMap, kind) {
    if (!isObj(scopeMap)) return [];
    var lines = [];
    Object.keys(scopeMap).sort().forEach(function (name) {
      var row = isObj(scopeMap[name]) ? scopeMap[name] : {};
      var used = monitorCount(row.used, 0);
      var limit = monitorCount(row.limit, 0);
      lines.push(kind + ' ' + name + '：已用 ' + monitorCountText(used) + ' / ' + (limit > 0 ? monitorCountText(limit) + ' 次' : '不限'));
    });
    return lines;
  }

  function renderMonitorBudget(m) {
    var budget = isObj(m.distill_budget) ? m.distill_budget : (isObj(m.budget) ? m.budget : {});
    var used = monitorCount(budget.used, 0);
    var limit = monitorCount(budget.limit, 0);
    var remainingRaw = Number(budget.remaining);
    var remaining = budget.remaining !== undefined && budget.remaining !== null && budget.remaining !== '' && isFinite(remainingRaw)
      ? monitorCount(remainingRaw, 0) : Math.max(0, limit - used);
    var pct = limit > 0 ? Math.min(100, Math.max(0, (used / limit) * 100)) : 0;
    var pctText = (Math.round(pct * 10) / 10) + '%';
    var tone = pct >= 90 ? 'danger' : (pct >= 70 ? 'warn' : 'info');
    var date = s(budget.date);
    var budgetLink = el('a', { class: 'text-link monitor-card-link' }, '调整上限');
    budgetLink.href = '#config';
    var budgetHeadRight = el('span', { class: 'toolbar' },
      date ? el('span', { class: 'chip' }, date) : null,
      budgetLink);
    var card = el('section', { class: 'card', id: 'monitor-budget', 'aria-label': '每日提炼预算' },
      el('div', { class: 'card-head' }, el('h2', null, '每日提炼预算'), budgetHeadRight));
    if (limit <= 0) {
      card.appendChild(el('p', { class: 'empty' }, '尚未设置每日提炼次数上限（0 表示不限制）。'));
    } else {
      card.appendChild(el('div', { class: 'budget-head' },
        el('div', { class: 'budget-used' }, monitorCountText(used), el('small', null, '/ ' + monitorCountText(limit) + ' 次')),
        el('div', { class: 'budget-sub' }, '已用 ' + pctText)));
      var track = el('div', { class: 'bar-track budget-track', role: 'img', 'aria-label': '每日提炼次数已用 ' + pctText + '，剩余 ' + monitorCountText(remaining) + ' 次' });
      var fill = el('div', { class: 'bar-fill tone-' + tone });
      fill.style.width = pct.toFixed(1) + '%';
      track.appendChild(fill);
      card.appendChild(track);
      card.appendChild(el('div', { class: 'budget-meta' },
        el('span', null, '已用 ' + monitorCountText(used) + ' 次'),
        el('span', null, '剩余 ' + monitorCountText(remaining) + ' 次')));
    }
    var tokenLimit = monitorCount(budget.token_limit, 0);
    var tokenUsed = monitorCount(budget.tokens_used, 0);
    var tokenRemainingRaw = Number(budget.token_remaining);
    var tokenRemaining = budget.token_remaining !== undefined && budget.token_remaining !== null && budget.token_remaining !== '' && isFinite(tokenRemainingRaw)
      ? monitorCount(tokenRemainingRaw, 0) : Math.max(0, tokenLimit - tokenUsed);
    if (tokenLimit > 0) {
      var tokenPct = Math.min(100, Math.max(0, (tokenUsed / tokenLimit) * 100));
      var tokenPctText = (Math.round(tokenPct * 10) / 10) + '%';
      var tokenTone = tokenPct >= 90 ? 'danger' : (tokenPct >= 70 ? 'warn' : 'info');
      card.appendChild(el('div', { class: 'budget-head' },
        el('div', { class: 'budget-used' }, monitorCountText(tokenUsed), el('small', null, '/ ' + monitorCountText(tokenLimit) + ' tokens')),
        el('div', { class: 'budget-sub' }, 'Token 已用 ' + tokenPctText)));
      var tokenTrack = el('div', { class: 'bar-track budget-track', role: 'img', 'aria-label': '每日 token 已用 ' + tokenPctText + '，剩余 ' + monitorCountText(tokenRemaining) + ' tokens' });
      var tokenFill = el('div', { class: 'bar-fill tone-' + tokenTone });
      tokenFill.style.width = tokenPct.toFixed(1) + '%';
      tokenTrack.appendChild(tokenFill);
      card.appendChild(tokenTrack);
      card.appendChild(el('div', { class: 'budget-meta' },
        el('span', null, 'Token 已用 ' + monitorCountText(tokenUsed)),
        el('span', null, 'Token 剩余 ' + monitorCountText(tokenRemaining))));
    } else {
      card.appendChild(el('p', { class: 'field-hint' }, '每日 token 上限：未设置（0 表示不限制）；已用 ' + monitorCountText(tokenUsed) + ' tokens。'));
    }
    var scopeLines = monitorScopeBudgetLines(budget.project_limits, '项目').concat(monitorScopeBudgetLines(budget.domain_limits, '知识域'));
    function monitorTokenScopeLines(scopeMap, kind) {
      if (!isObj(scopeMap)) return [];
      var lines = [];
      Object.keys(scopeMap).sort().forEach(function (name) {
        var row = isObj(scopeMap[name]) ? scopeMap[name] : {};
        var used = monitorCount(row.tokens_used, 0);
        var limit = monitorCount(row.token_limit, 0);
        lines.push(kind + ' ' + name + '：已用 ' + monitorCountText(used) + ' / ' + (limit > 0 ? monitorCountText(limit) + ' tokens' : '不限'));
      });
      return lines;
    }
    scopeLines = scopeLines.concat(monitorTokenScopeLines(budget.project_token_limits, '项目 token'), monitorTokenScopeLines(budget.domain_token_limits, '知识域 token'));
    if (scopeLines.length) {
      var scopeWrap = el('div', { class: 'budget-meta' });
      scopeLines.forEach(function (line) { scopeWrap.appendChild(el('span', null, line)); });
      card.appendChild(scopeWrap);
    }
    var callLines = [
      'LLM 尝试 ' + monitorCountText(monitorCount(budget.attempts, 0)) + ' 次',
      '失败 ' + monitorCountText(monitorCount(budget.failures, 0)) + ' 次',
      '重试 ' + monitorCountText(monitorCount(budget.retries, 0)) + ' 次',
      '缓存命中 ' + monitorCountText(monitorCount(budget.cache_hits, 0)) + ' 次'
    ];
    if (monitorCount(budget.tokens_estimated, 0) > 0) callLines.push('估算 token ' + monitorCountText(monitorCount(budget.tokens_estimated, 0)));
    if (monitorCount(budget.llm_call_limit, 0) > 0) callLines.push('调用上限 ' + monitorCountText(monitorCount(budget.llm_call_limit, 0)) + ' 次/日');
    var callWrap = el('div', { class: 'budget-meta' });
    callLines.forEach(function (line) { callWrap.appendChild(el('span', null, line)); });
    card.appendChild(callWrap);
    card.appendChild(el('p', { class: 'field-hint' }, '提炼次数按成功可复用提炼计；token 统计全部 LLM 调用（蒸馏、冲突裁决、Wiki-M、taxonomy 重规划），失败/重试按返回用量或估算计入，缓存命中不计 provider token。达到任一上限后蒸馏/维护回退本地确定性路径，冲突裁决 fail-closed；按 UTC 日统计。项目/知识域限额只约束已配置的 scope，其余仅受全局上限约束。可在「配置」页动态调整，保存后即时生效。'));
    return card;
  }

  function renderMonitorReconcile(m) {
    var rec = m.reconcile;
    var card = el('section', { class: 'card', id: 'monitor-reconcile', 'aria-label': '索引对账' },
      el('div', { class: 'card-head' }, el('h2', null, '索引对账')));
    if (!isObj(rec)) {
      card.appendChild(el('p', { class: 'empty' }, '尚未发现索引对账记录（最近审计中没有 index_reconcile 事件）。'));
      return card;
    }
    card.appendChild(el('div', { class: 'meta-grid' },
      el('div', { class: 'meta-item' },
        el('span', { class: 'meta-label' }, '最近对账'),
        el('div', { class: 'meta-value' }, formatTime(pick(rec, 'last_at', 'lastAt')))),
      el('div', { class: 'meta-item' },
        el('span', { class: 'meta-label' }, '操作者'),
        el('div', { class: 'meta-value' }, s(pick(rec, 'actor')) || '—'))));
    var detail = pick(rec, 'detail');
    if (detail !== undefined && detail !== null && detail !== '') {
      var det = el('details', { class: 'raw-details', open: true });
      det.appendChild(el('summary', null, '对账详情'));
      det.appendChild(el('pre', { class: 'code-block' }, prettyJson(detail)));
      card.appendChild(det);
    }
    return card;
  }

  // ---------- 最近激活 traces ----------
  function renderMonitorTraces(m) {
    var act = isObj(m.activation) ? m.activation : {};
    var traces = Array.isArray(act.traces) ? act.traces : [];
    var card = el('section', { class: 'card', id: 'monitor-traces', 'aria-label': '最近激活 traces' },
      el('div', { class: 'card-head' },
        el('h2', null, '最近激活 traces'),
        el('span', { class: 'muted small' }, traces.length ? '最近 ' + traces.length + ' 条 · 按时间倒序' : '')));
    if (!traces.length) {
      card.appendChild(emptyBox('暂无激活 traces。', 'SNN 激活层未启用，或尚未产生带激活传播的检索。'));
      return card;
    }
    var rows = [];
    traces.forEach(function (t) {
      if (!isObj(t)) return;
      var tid = s(pick(t, 'trace_id', 'id'));
      var query = s(pick(t, 'query'));
      var project = s(pick(t, 'project_id'));
      var domain = s(pick(t, 'knowledge_domain'));
      var paramsText = s(pick(t, 'params'));
      var durationRaw = pick(t, 'duration_ms');
      var durationNum = Number(durationRaw);
      var durationText = durationRaw === undefined || durationRaw === null || !isFinite(durationNum) ? '—' : (durationNum >= 1000 ? (durationNum / 1000).toFixed(2) + ' s' : Math.round(durationNum) + ' ms');
      var weightVersionRaw = pick(t, 'weight_version');
      var weightVersionText = weightVersionRaw === undefined || weightVersionRaw === null || weightVersionRaw === '' ? '—' : 'v' + s(weightVersionRaw);
      var queryEl = el('div', { class: 'cell-main' }, monitorTruncate(query, 160) || '—');
      if (query) queryEl.setAttribute('title', query);
      var queryWrap = el('div', { class: 'cell-body' }, queryEl);
      var scopeBits = [];
      if (project) scopeBits.push('项目 ' + project);
      if (domain) scopeBits.push('知识域 ' + domain);
      if (scopeBits.length) queryWrap.appendChild(el('div', { class: 'cell-sub' }, scopeBits.join(' · ')));
      var idEl = el('span', { class: 'mono trace-id' }, monitorTruncate(tid, 24) || '—');
      if (tid) idEl.setAttribute('title', tid);
      var paramsEl = el('span', { class: 'mono trace-params' }, monitorTruncate(paramsText, 64) || '—');
      if (paramsText) paramsEl.setAttribute('title', paramsText);
      rows.push([
        cell('时间', formatTime(pick(t, 'created_at', 'createdAt'))),
        cell('Trace ID', idEl),
        el('td', { 'data-label': '查询' }, queryWrap),
        cell('Seeds', monitorCountText(pick(t, 'seed_count'))),
        cell('Lit', monitorCountText(pick(t, 'lit_count'))),
        cell('路径', monitorCountText(pick(t, 'path_count'))),
        cell('耗时', durationText),
        cell('权重', weightVersionText),
        cell('参数', paramsEl)
      ]);
    });
    if (!rows.length) {
      card.appendChild(emptyBox('暂无激活 traces。', 'traces 数据为空或格式无法识别。'));
      return card;
    }
    card.appendChild(buildTable(['时间', 'Trace ID', '查询', 'Seeds', 'Lit', '路径', '耗时', '权重', '参数'], rows));
    return card;
  }

  // ---------- 最近审计时间线 ----------
  function renderMonitorAudit(m) {
    var items = Array.isArray(m.recent_audit) ? m.recent_audit : [];
    var link = el('a', { class: 'text-link monitor-card-link' }, '查看全部审计');
    link.href = '#audit';
    var card = el('section', { class: 'card', id: 'monitor-audit', 'aria-label': '最近审计' },
      el('div', { class: 'card-head' }, el('h2', null, '最近审计'), link));
    if (!items.length) {
      card.appendChild(el('p', { class: 'empty' }, '暂无最近审计记录。'));
      return card;
    }
    var list = el('ol', { class: 'timeline' });
    items.forEach(function (item) {
      if (!isObj(item)) return;
      var decision = s(pick(item, 'decision')).trim();
      var dk = decision.toLowerCase();
      var dotTone = (dk === 'allow' || dk === 'allowed' || dk === 'permit') ? 'ok' : ((dk === 'deny' || dk === 'denied') ? 'danger' : 'neutral');
      var head = el('div', { class: 'timeline-head' },
        el('span', { class: 'timeline-action code-text' }, s(pick(item, 'action', 'event')) || '—'));
      if (decision) head.appendChild(badge(decision, dotTone === 'ok' ? 'ok' : (dotTone === 'danger' ? 'danger' : 'neutral')));
      head.appendChild(el('time', { class: 'timeline-time muted small' }, formatTime(pick(item, 'ts', 'time', 'timestamp', 'created_at'))));
      var meta = el('div', { class: 'timeline-meta' });
      var actor = s(pick(item, 'actor'));
      var actorType = s(pick(item, 'actor_type'));
      meta.appendChild(el('span', null, '操作者：' + (actor || '—') + (actorType ? '（' + actorType + '）' : '')));
      var rtype = s(pick(item, 'resource_type'));
      var rid = s(pick(item, 'resource_id'));
      if (rtype || rid) {
        meta.appendChild(el('span', { class: 'sep', 'aria-hidden': 'true' }, '·'));
        meta.appendChild(el('span', null, '资源：' + (rtype || '—') + (rid ? ' ' + rid : '')));
      }
      var main = el('div', { class: 'timeline-main' }, head, meta);
      var detail = pick(item, 'detail');
      if (detail !== undefined && detail !== null && detail !== '') {
        var detailStr = s(detail).trim();
        var looksJson = isObj(detail) || Array.isArray(detail) || (detailStr && (detailStr.charAt(0) === '{' || detailStr.charAt(0) === '['));
        if (looksJson) {
          var det = el('details', { class: 'audit-details timeline-details' });
          det.appendChild(el('summary', null, '详情'));
          det.appendChild(el('pre', { class: 'code-block' }, prettyJson(detail)));
          main.appendChild(det);
        } else {
          main.appendChild(el('div', { class: 'timeline-detail cell-pre' }, s(detail)));
        }
      }
      list.appendChild(el('li', { class: 'timeline-item' },
        el('span', { class: 'timeline-dot tone-' + dotTone, 'aria-hidden': 'true' }),
        main));
    });
    if (!list.firstChild) {
      card.appendChild(el('p', { class: 'empty' }, '暂无最近审计记录。'));
      return card;
    }
    card.appendChild(list);
    return card;
  }

  // ---------- 治理概览 ----------
  function monitorGovItem(label, value, sub) {
    return el('div', { class: 'monitor-gov-item' },
      el('span', { class: 'monitor-gov-label' }, label),
      el('span', { class: 'monitor-gov-value' }, value === undefined || value === null || value === '' ? '—' : value),
      el('span', { class: 'monitor-gov-sub' }, sub === undefined || sub === null || sub === '' ? '—' : sub));
  }

  function renderMonitorGovernance(m) {
    var wiki = isObj(m.wiki) ? m.wiki : {};
    var review = isObj(m.review) ? m.review : {};
    var observation = isObj(m.observation) ? m.observation : {};
    var apiKeys = isObj(m.api_keys) ? m.api_keys : {};
    var budget = isObj(m.distill_budget) ? m.distill_budget : (isObj(m.budget) ? m.budget : {});
    var apiStatus = isObj(apiKeys.by_status) ? apiKeys.by_status : null;
    var keySummary = apiStatus ? monitorStatusSummary(apiStatus) : '';
    var keyTotalText = apiStatus ? monitorCountText(monitorMapTotal(apiStatus)) : '—';
    var keySub = keySummary || (apiStatus ? '暂无 API Key' : '—');
    var budgetSub = (budget.used !== undefined || budget.limit !== undefined)
      ? '已用 ' + monitorCountText(budget.used) + ' / ' + monitorCountText(budget.limit) + ' 次' : '—';
    var card = el('section', { class: 'card', id: 'monitor-governance', 'aria-label': '治理概览' },
      el('div', { class: 'card-head' }, el('h2', null, '治理概览'), el('span', { class: 'muted small' }, '资产与待办摘要')));
    card.appendChild(el('div', { class: 'monitor-gov-grid' },
      monitorGovItem('LLM-Wiki 节点', monitorCountText(wiki.nodes), '正式发布节点'),
      monitorGovItem('待复核', monitorCountText(review.open), 'open 复核工单'),
      monitorGovItem('观察期', monitorCountText(observation.observed), '到期 ' + monitorCountText(observation.due)),
      monitorGovItem('API Key', keyTotalText, keySub),
      monitorGovItem('今日剩余提炼', monitorCountText(budget.remaining), budgetSub)));
    return card;
  }

  // ---------- 检索采纳与噪声（monitor.feedback） ----------
  function monitorRateText(value) {
    if (value === null || value === undefined) return '—';
    var n = Number(value);
    if (!isFinite(n)) return '—';
    return (Math.round(n * 1000) / 10).toFixed(1) + '%';
  }

  function monitorFeedbackMetric(label, valueText, subText, opts) {
    var options = opts || {};
    return el('div', { class: 'monitor-feedback-metric' + (options.tone ? ' tone-' + options.tone : '') },
      el('span', { class: 'monitor-feedback-metric-label' }, label),
      el('span', { class: 'monitor-feedback-metric-value' }, valueText),
      el('span', { class: 'monitor-feedback-metric-sub' }, subText));
  }

  function monitorFeedbackCountChip(label, count, tone) {
    return el('span', { class: 'monitor-feedback-count' + (tone ? ' tone-' + tone : '') },
      el('span', { class: 'monitor-feedback-count-label' }, label),
      el('strong', null, count));
  }

  function monitorFeedbackArmSummary(arm, d) {
    var a = isObj(d) ? d : {};
    var returned = monitorCount(a.returned_items, 0);
    var adopted = monitorCount(a.adopted, 0);
    var rejected = monitorCount(a.rejected, 0);
    var unused = monitorCount(a.unused, 0);
    var ao = monitorCount(a.activation_only_items, 0);
    return {
      arm: arm,
      tableRow: [
        cell(arm === 'on' ? 'on（激活开启）' : 'off（激活关闭）', badge(arm === 'on' ? 'on' : 'off', arm === 'on' ? 'ok' : 'neutral')),
        cell('检索', monitorCountText(a.searches_total) + ' · 已反馈 ' + monitorCountText(a.searches_with_feedback)),
        cell('返回项', monitorCountText(returned)),
        cell('采纳 / 拒绝 / 未采纳', monitorCountText(adopted) + ' / ' + monitorCountText(rejected) + ' / ' + monitorCountText(unused)),
        cell('采纳率', monitorRateText(a.adoption_rate)),
        cell('噪声率', ao > 0 ? monitorRateText(a.noise_rate) : 'N/A', ao > 0 ? '未采纳 ' + monitorCountText(ao - monitorCount(a.activation_only_adopted, 0)) + ' / 浮出 ' + monitorCountText(ao) : '无激活浮出项')
      ]
    };
  }

  function renderMonitorFeedbackArms(fb) {
    var by = fb && isObj(fb.by_activation_enabled) ? fb.by_activation_enabled : null;
    if (!by) return null;
    var rows = ['on', 'off'].map(function (arm) { return { cells: monitorFeedbackArmSummary(arm, by[arm]).tableRow }; });
    var block = el('div', { class: 'monitor-feedback-block', id: 'monitor-feedback-arms' },
      el('h3', { class: 'monitor-feedback-subhead' }, '按 activation_enabled 分组（SNN A/B 对照）'),
      el('p', { class: 'monitor-feedback-ao' }, '服务端按 session（无 session 时为 api_key + UTC 日期）hash 分配实验臂；调用方不能自选。在线实验开启时按 experiment 校验；本表按实际生效的 activation_enabled 统计。'),
      buildTable(['臂', '检索', '返回项', '采纳 / 拒绝 / 未采纳', '采纳率', '噪声率'], rows));
    return block;
  }

  function monitorErrorCitationBlock(fb) {
    var ec = fb && isObj(fb.error_citation) ? fb.error_citation : null;
    var block = el('div', { class: 'monitor-feedback-block', id: 'monitor-error-citation' },
      el('h3', { class: 'monitor-feedback-subhead' }, '人工错误引用复核（error_citation_rate）'));
    if (!ec) {
      block.appendChild(el('p', { class: 'monitor-feedback-ao' }, '尚未接入人工复核数据；提交复核后，此处显示 reviewed adopted 项、错误引用率与 on/off 分组。'));
    } else {
      var by = isObj(ec.by_activation_enabled) ? ec.by_activation_enabled : {};
      var metrics = el('div', { class: 'monitor-feedback-metrics monitor-error-citation-metrics' },
        monitorFeedbackMetric('错误引用率', monitorRateText(ec.error_citation_rate),
          '错误 ' + monitorCountText(ec.errors) + ' / 已复核 adopted ' + monitorCountText(ec.reviewed_adopted_items), { tone: 'danger' }),
        monitorFeedbackMetric('on 臂错误引用率', monitorRateText(isObj(by.on) ? by.on.error_citation_rate : null),
          '错误 ' + monitorCountText(isObj(by.on) ? by.on.errors : 0) + ' / 已复核 ' + monitorCountText(isObj(by.on) ? by.on.reviewed_adopted_items : 0), { tone: 'info' }),
        monitorFeedbackMetric('off 臂错误引用率', monitorRateText(isObj(by.off) ? by.off.error_citation_rate : null),
          '错误 ' + monitorCountText(isObj(by.off) ? by.off.errors : 0) + ' / 已复核 ' + monitorCountText(isObj(by.off) ? by.off.reviewed_adopted_items : 0), { tone: 'info' }));
      block.appendChild(metrics);
      block.appendChild(el('p', { class: 'monitor-feedback-ao' }, '口径：只复核 verdict=adopted 的返回项；同一 (search_id, knowledge_id) 只要有任一条非 correct 复核即计为错误；样本不足时仅作参考，不用 rejection_rate 代替。'));
    }

    // Manual review entry form. Reviewers must not be the feedback submitter and only adopted items qualify.
    var form = el('form', { class: 'form monitor-error-form', id: 'error-citation-form', novalidate: true });
    var searchID = el('input', { id: 'ec-search-id', type: 'text', placeholder: 'srch_…', autocomplete: 'off', spellcheck: 'false' });
    var knowledgeID = el('input', { id: 'ec-knowledge-id', type: 'text', placeholder: 'k_…', autocomplete: 'off', spellcheck: 'false' });
    var reviewer = el('input', { id: 'ec-reviewer', type: 'text', placeholder: '复核人（不能是反馈提交者）', autocomplete: 'off' });
    var verdict = el('select', { id: 'ec-verdict' },
      el('option', { value: 'correct' }, 'correct · 正确'),
      el('option', { value: 'wrong' }, 'wrong · 错误'),
      el('option', { value: 'outdated' }, 'outdated · 已过期'),
      el('option', { value: 'conflict' }, 'conflict · 与权威事实冲突'),
      el('option', { value: 'irrelevant' }, 'irrelevant · 明显不适用'));
    var note = el('input', { id: 'ec-note', type: 'text', placeholder: '备注（可选）', autocomplete: 'off' });
    var err = el('p', { class: 'form-error', id: 'ec-error', role: 'alert', hidden: true });
    var submit = el('button', { class: 'btn btn-secondary btn-sm', type: 'submit' }, '提交人工复核');
    form.appendChild(el('div', { class: 'field-row' },
      el('div', { class: 'field' }, el('label', { class: 'field-label', for: 'ec-search-id' }, 'search_id'), searchID),
      el('div', { class: 'field' }, el('label', { class: 'field-label', for: 'ec-knowledge-id' }, 'knowledge_id'), knowledgeID)));
    form.appendChild(el('div', { class: 'field-row' },
      el('div', { class: 'field' }, el('label', { class: 'field-label', for: 'ec-reviewer' }, '复核人'), reviewer),
      el('div', { class: 'field' }, el('label', { class: 'field-label', for: 'ec-verdict' }, '复核结论'), verdict)));
    form.appendChild(el('div', { class: 'field' }, el('label', { class: 'field-label', for: 'ec-note' }, '备注'), note));
    form.appendChild(err);
    form.appendChild(el('div', { class: 'form-actions' }, submit,
      safeLink('/api/admin/error-citation/reviews?format=jsonl', '导出复核 JSONL')));
    form.addEventListener('submit', function (ev) {
      ev.preventDefault();
      err.hidden = true;
      var payload = {
        search_id: searchID.value.trim(), knowledge_id: knowledgeID.value.trim(),
        reviewer: reviewer.value.trim(), verdict: verdict.value, note: note.value.trim()
      };
      if (!payload.search_id || !payload.knowledge_id || !payload.reviewer) {
        err.textContent = 'search_id、knowledge_id、reviewer 均为必填。'; err.hidden = false; return;
      }
      submit.disabled = true;
      api('/api/admin/error-citation/reviews', { method: 'POST', json: payload })
        .then(function () {
          toast('已保存人工复核。', 'success');
          searchID.value = ''; knowledgeID.value = ''; note.value = '';
          return loadMonitor({ silent: true });
        })
        .catch(function (e) {
          err.textContent = '提交失败：' + ((e && e.message) || '未知错误'); err.hidden = false;
        })
        .then(function () { submit.disabled = false; });
    });
    block.appendChild(form);
    return block;
  }

  function renderMonitorFeedbackDefinitions(fb) {
    var det = el('details', { class: 'monitor-feedback-defs' });
    det.open = true;
    det.appendChild(el('summary', null, '定义与统计口径'));
    det.appendChild(el('ul', { class: 'monitor-feedback-def-list' },
      el('li', null, '采纳 = Agent 通过 search_feedback 显式标记 adopted；rejected = 明确判为错误/不相关；unused = 返回但未采用（未在 items 中列出的返回项默认按 unused 记）。task_outcome ∈ success | partial | failed | unknown。'),
      el('li', null, '采纳率 = adopted / 已反馈检索的返回项总数；噪声率 = 激活浮出项中未采纳（rejected+unused）的占比；无激活浮出项时显示 N/A；明确拒绝率 = rejected / 返回项总数。'),
      el('li', null, '只统计已提交反馈的检索（最近 30 天 UTC）；未反馈的检索不计入采纳/噪声率分母，但计入总检索数用于反馈覆盖率。属于自选样本、非随机对照。'),
      el('li', null, '错误引用率 = 人工复核为非 correct 的 adopted 项 / 已复核 adopted 项；只复核 adopted，按 activation_enabled=on/off 分层，不能以明确拒绝率 rejection_rate 代替。'),
      el('li', null, '如何产生反馈：search_knowledge 的返回含 search_id；Agent 调用 MCP 工具 search_feedback（或 POST /api/search/feedback）提交 search_id + task_outcome + items[{knowledge_id, verdict}]。')));
    var since = fb && s(fb.since) ? s(fb.since) : '';
    if (since) det.appendChild(el('p', { class: 'field-hint monitor-feedback-since' }, '统计窗口：最近 ' + (fb.window_days !== undefined && fb.window_days !== null ? s(fb.window_days) : '30') + ' 天（UTC），起点 ' + since));
    return det;
  }

  function renderMonitorFeedback(m) {
    var fb = isObj(m.feedback) ? m.feedback : null;
    var windowDays = fb && fb.window_days !== undefined && fb.window_days !== null ? s(fb.window_days) : '30';
    var withFb = fb ? monitorCount(fb.searches_with_feedback, 0) : 0;
    var total = fb ? monitorCount(fb.searches_total, 0) : 0;
    var card = el('section', { class: 'card monitor-feedback', id: 'monitor-feedback', 'aria-label': '检索采纳反馈' },
      el('div', { class: 'card-head' },
        el('h2', null, '检索采纳与噪声'),
        el('div', { class: 'monitor-feedback-head-right' },
          badge('近 ' + windowDays + ' 天', 'info'),
          el('span', { class: 'muted small' }, '已反馈检索 ' + (fb ? monitorCountText(fb.searches_with_feedback) : '—') + ' / 总检索 ' + (fb ? monitorCountText(fb.searches_total) : '—')))));

    if (!fb || withFb <= 0) {
      var howHint = '如何产生反馈：search_knowledge 的返回含 search_id；Agent 调用 MCP 工具 search_feedback（或 POST /api/search/feedback）提交 search_id + task_outcome + items[{knowledge_id, verdict}]。';
      if (fb && total > 0) howHint = '近 ' + windowDays + ' 天共 ' + monitorCountText(total) + ' 次检索，但尚未收到任何检索反馈。' + howHint;
      card.appendChild(emptyBox('暂无反馈数据', howHint));
      card.appendChild(renderMonitorFeedbackDefinitions(fb));
      return card;
    }

    var returned = monitorCount(fb.returned_items, 0);
    var adopted = monitorCount(fb.adopted, 0);
    var rejected = monitorCount(fb.rejected, 0);
    var unused = monitorCount(fb.unused, 0);
    var ao = monitorCount(fb.activation_only_items, 0);
    var aoAdopted = monitorCount(fb.activation_only_adopted, 0);
    var aoRejected = monitorCount(fb.activation_only_rejected, 0);
    var aoUnused = monitorCount(fb.activation_only_unused, 0);
    var noiseAvailable = ao > 0 && fb.noise_rate !== null && fb.noise_rate !== undefined;
    var noiseValue = noiseAvailable ? monitorRateText(fb.noise_rate) : 'N/A';
    var noiseSub = noiseAvailable
      ? '未采纳 ' + monitorCountText(aoRejected + aoUnused) + ' / 激活浮出 ' + monitorCountText(ao)
      : '无激活浮出项 · N/A';
    var noiseNum = noiseAvailable ? Number(fb.noise_rate) : 0;
    var noiseTone = noiseAvailable ? (noiseNum >= 0.5 ? 'warn' : 'info') : 'muted';

    var metrics = el('div', { class: 'monitor-feedback-metrics' },
      monitorFeedbackMetric('采纳率', monitorRateText(fb.adoption_rate), '采纳 ' + monitorCountText(adopted) + ' / 返回 ' + monitorCountText(returned), { tone: 'ok' }),
      monitorFeedbackMetric('噪声率', noiseValue, noiseSub, { tone: noiseTone }),
      monitorFeedbackMetric('反馈覆盖率', monitorRateText(fb.feedback_coverage_rate), '已反馈检索 ' + monitorCountText(withFb) + ' / 总检索 ' + monitorCountText(total), { tone: 'info' }),
      monitorFeedbackMetric('明确拒绝率', monitorRateText(fb.rejection_rate), '拒绝 ' + monitorCountText(rejected) + ' / 返回 ' + monitorCountText(returned), { tone: 'danger' }));

    var counts = el('div', { class: 'monitor-feedback-counts', 'aria-label': '返回项计数' },
      monitorFeedbackCountChip('已采纳 adopted', monitorCountText(adopted), 'ok'),
      monitorFeedbackCountChip('已拒绝 rejected', monitorCountText(rejected), 'danger'),
      monitorFeedbackCountChip('未采纳 unused', monitorCountText(unused), 'neutral'),
      monitorFeedbackCountChip('激活浮出项 activation_only_items', monitorCountText(ao), 'info'));

    var aoNote = el('p', { class: 'monitor-feedback-ao' }, '激活浮出项拆分：已采纳 ' + monitorCountText(aoAdopted) + ' · 已拒绝 ' + monitorCountText(aoRejected) + ' · 未采纳 ' + monitorCountText(aoUnused) + '（activation_only 未采纳占比 = 噪声率）');

    var outcomes = isObj(fb.task_outcomes) ? fb.task_outcomes : {};
    var outcomeDefs = [['success', '成功', 'ok'], ['partial', '部分完成', 'warn'], ['failed', '失败', 'danger'], ['unknown', '未知', 'neutral']];
    var outcomeChips = el('div', { class: 'monitor-feedback-outcome-chips' });
    outcomeDefs.forEach(function (o) {
      outcomeChips.appendChild(el('span', { class: 'monitor-feedback-outcome tone-' + o[2], title: 'task_outcome = ' + o[0] },
        el('code', null, o[0]),
        el('strong', null, monitorCountText(monitorCount(outcomes[o[0]], 0))),
        el('span', { class: 'monitor-feedback-outcome-zh' }, o[1])));
    });
    var outcomesBlock = el('div', { class: 'monitor-feedback-block' },
      el('h3', { class: 'monitor-feedback-subhead' }, '任务结果'),
      outcomeChips);

    card.appendChild(metrics);
    card.appendChild(counts);
    card.appendChild(aoNote);
    card.appendChild(outcomesBlock);
    var armsBlock = renderMonitorFeedbackArms(fb);
    if (armsBlock) card.appendChild(armsBlock);
    card.appendChild(monitorErrorCitationBlock(fb));
    card.appendChild(renderMonitorFeedbackDefinitions(fb));
    return card;
  }

  // ---------- AUC 使用率与 Wiki-Hint（monitor.usage） ----------
  function monitorDecimalText(value, digits) {
    if (value === null || value === undefined || value === '') return '—';
    var n = Number(value);
    if (!isFinite(n)) return '—';
    var d = digits === undefined ? 3 : digits;
    return (Math.round(n * Math.pow(10, d)) / Math.pow(10, d)).toString();
  }

  function renderMonitorUsage(m) {
    var u = isObj(m.usage) ? m.usage : null;
    var windowDays = u && u.window_days !== undefined && u.window_days !== null ? s(u.window_days) : '30';
    var card = el('section', { class: 'card monitor-feedback monitor-usage', id: 'monitor-usage', 'aria-label': 'AUC 使用率与 Wiki-Hint 指标' },
      el('div', { class: 'card-head' },
        el('h2', null, 'AUC 使用率与 Wiki-Hint'),
        el('div', { class: 'monitor-feedback-head-right' },
          badge('近 ' + windowDays + ' 天 UTC', 'info'),
          el('span', { class: 'muted small' }, u && s(u.window_since) ? '窗口起点 ' + formatTime(u.window_since) : '持久事件统计'))));
    if (!u || u.error) {
      card.appendChild(emptyBox('暂无使用率数据', u && u.error ? '使用率统计不可用：' + s(u.error) : 'monitor.usage 尚未返回；请稍后刷新。'));
      return card;
    }

    var wh = isObj(u.wiki_hint) ? u.wiki_hint : {};
    var uMetrics = el('div', { class: 'monitor-feedback-metrics' },
      monitorFeedbackMetric('任务检索覆盖率 search_task_coverage', monitorRateText(u.search_task_coverage),
        '有检索且有 turn 的 session ' + monitorCountText(u.sessions_with_search) + ' / 有 turn 的 session ' + monitorCountText(u.sessions_total), { tone: 'info' }),
      monitorFeedbackMetric('每 turn 检索次数 search_calls_per_turn', monitorDecimalText(u.search_calls_per_turn),
        'search_event ' + monitorCountText(u.searches) + ' / turn_conclusion ' + monitorCountText(u.turn_conclusions), { tone: 'info' }),
      monitorFeedbackMetric('反馈覆盖率 feedback_coverage_rate', monitorRateText(u.feedback_coverage_rate),
        '已反馈 search ' + monitorCountText(u.feedback_searches) + ' / 有结果 search ' + monitorCountText(u.searches_with_results), { tone: 'info' }),
      monitorFeedbackMetric('session_id 覆盖率 session_id_coverage', monitorRateText(u.session_id_coverage),
        '带 session 检索 ' + monitorCountText(u.searches_with_session) + ' / 全部检索 ' + monitorCountText(u.searches), { tone: 'info' }));
    var uCounts = el('div', { class: 'monitor-feedback-counts', 'aria-label': 'AUC 使用率原始计数' },
      monitorFeedbackCountChip('turn_conclusion', monitorCountText(u.turn_conclusions), 'neutral'),
      monitorFeedbackCountChip('search_event', monitorCountText(u.searches), 'info'),
      monitorFeedbackCountChip('sessions_total', monitorCountText(u.sessions_total), 'neutral'),
      monitorFeedbackCountChip('sessions_with_search', monitorCountText(u.sessions_with_search), 'ok'),
      monitorFeedbackCountChip('带 session 检索', monitorCountText(u.searches_with_session), 'info'),
      monitorFeedbackCountChip('无 session 检索', monitorCountText(u.searches_without_session), 'warn'),
      monitorFeedbackCountChip('有结果检索', monitorCountText(u.searches_with_results), 'neutral'),
      monitorFeedbackCountChip('已反馈检索', monitorCountText(u.feedback_searches), 'ok'));

    var whBlock = el('div', { class: 'monitor-feedback-block', id: 'monitor-usage-wikihint' },
      el('h3', { class: 'monitor-feedback-subhead' }, 'Wiki-Hint 提示指标'));
    if (wh.error) {
      whBlock.appendChild(el('p', { class: 'monitor-feedback-ao' }, 'Wiki-Hint 指标读取失败：' + s(wh.error)));
    }
    whBlock.appendChild(el('div', { class: 'monitor-feedback-metrics monitor-usage-wikihint-metrics' },
      monitorFeedbackMetric('提示 turn 覆盖率 wiki_hint_turn_coverage', monitorRateText(wh.wiki_hint_turn_coverage),
        '有 hint 的 turn ' + monitorCountText(wh.hinted_turns) + ' / agent_turn 上报 ' + monitorCountText(wh.agent_turns), { tone: 'info' }),
      monitorFeedbackMetric('hint 曝光数 hint_exposure_count', monitorCountText(wh.hint_exposure_count),
        'hint_event ' + monitorCountText(wh.hint_events) + ' 次 · hint_count 合计', { tone: 'neutral' }),
      monitorFeedbackMetric('提示→检索率 hint_to_search_rate', monitorRateText(wh.hint_to_search_rate),
        '提示后同 session 检索的 turn ' + monitorCountText(wh.hinted_turns_with_search) + ' / 有 hint 的 turn ' + monitorCountText(wh.hinted_turns), { tone: 'info' }),
      monitorFeedbackMetric('提示→采纳率 hint_to_adoption_rate', monitorRateText(wh.hint_to_adoption_rate),
        '提示后被 adopted 的曝光 ' + monitorCountText(wh.hint_adopted_exposures) + ' / 总曝光 ' + monitorCountText(wh.hint_exposure_count), { tone: 'info' }),
      monitorFeedbackMetric('知识利用率 knowledge_utilization_rate', monitorRateText(wh.knowledge_utilization_rate),
        'adopted distinct knowledge ' + monitorCountText(wh.adopted_knowledge) + ' / active knowledge ' + monitorCountText(wh.active_knowledge), { tone: 'info' })));
    whBlock.appendChild(el('div', { class: 'monitor-feedback-counts', 'aria-label': 'Wiki-Hint 原始计数' },
      monitorFeedbackCountChip('agent_turn', monitorCountText(wh.agent_turns), 'neutral'),
      monitorFeedbackCountChip('hinted_turns', monitorCountText(wh.hinted_turns), 'info'),
      monitorFeedbackCountChip('hint_events', monitorCountText(wh.hint_events), 'neutral'),
      monitorFeedbackCountChip('hint_exposure_count', monitorCountText(wh.hint_exposure_count), 'info'),
      monitorFeedbackCountChip('hinted_turns_with_search', monitorCountText(wh.hinted_turns_with_search), 'ok'),
      monitorFeedbackCountChip('hint_adopted_exposures', monitorCountText(wh.hint_adopted_exposures), 'ok'),
      monitorFeedbackCountChip('adopted_knowledge', monitorCountText(wh.adopted_knowledge), 'ok'),
      monitorFeedbackCountChip('active_knowledge', monitorCountText(wh.active_knowledge), 'neutral')));

    var defs = el('details', { class: 'monitor-feedback-defs' });
    defs.open = true;
    defs.appendChild(el('summary', null, '指标定义与统计口径'));
    defs.appendChild(el('ul', { class: 'monitor-feedback-def-list' },
      el('li', null, '窗口：最近 30 天（UTC）；排除 smoke-*、selftest*、eval-* 会话（不区分大小写的前缀），与检索采纳反馈使用同一规则。'),
      el('li', null, 'search_task_coverage = 有 ≥1 次检索且 ≥1 条 turn_conclusion 的 session / 有 turn_conclusion 的 session；session_id_coverage = 非空 session_id 的检索 / 全部检索，用于衡量 session 关联缺口。'),
      el('li', null, 'search_calls_per_turn = search_event 数 / turn_conclusion 数；feedback_coverage_rate = 有 search_feedback 的 search_id 数 / 有结果的 search_id 数。'),
      el('li', null, 'Wiki-Hint 只是不可引用的概要提示，不写入 search_event；hint 不是检索，不会改变 search_task_coverage。'),
      el('li', null, 'wiki_hint_turn_coverage = 有 wiki_hint 的 (session_id, turn_id) / 通过 POST /api/agent/turn 上报的 agent_turn；平台 hook 负责上报每个 turn 作为分母。'),
      el('li', null, 'hint_to_search_rate / hint_to_adoption_rate 目前为近似归因：search_event 尚未记录 hint_id，按同 session 且事件时间在 hint 之后（检索限 30 分钟内）推断，不是精确因果；提示→采纳率分母为 hint 曝光条数（hint_count 合计）。'),
      el('li', null, 'knowledge_utilization_rate = 窗口内通过 search_feedback 被 adopted 的 distinct knowledge / 当前 status=active 的知识数。'),
      el('li', null, '空分母显示「—」而不是 0%；上方同时给出原始计数与分母，所有比率均可复算。')));
    if (s(u.window_since)) defs.appendChild(el('p', { class: 'field-hint monitor-feedback-since' }, '统计窗口：最近 ' + windowDays + ' 天（UTC），起点 ' + s(u.window_since)));

    card.appendChild(uMetrics);
    card.appendChild(uCounts);
    card.appendChild(whBlock);
    card.appendChild(defs);
    return card;
  }

  // ---------- 存储与保留（monitor.storage + 顶层 scheduler 兼容） ----------
  function monitorBytes(v) {
    if (v === undefined || v === null || v === '') return '—';
    var text = formatBytes(v);
    return text || s(v);
  }

  function monitorMsText(v) {
    if (v === undefined || v === null || v === '') return '—';
    var n = Number(v);
    if (!isFinite(n)) return s(v);
    if (n >= 1000) return (n / 1000).toFixed(2) + ' s';
    return Math.round(n) + ' ms';
  }

  function monitorAnyText(v) {
    if (v === undefined || v === null || v === '') return '—';
    if (Array.isArray(v)) return v.length ? v.map(function (x) { return s(x); }).join('、') : '无';
    if (isObj(v)) {
      var keys = Object.keys(v);
      return keys.length ? keys.map(function (k) { return k + ':' + s(v[k]); }).join(' · ') : '无';
    }
    return s(v);
  }

  function monitorPendingChainChips(raw) {
    var items = [];
    if (isObj(raw)) {
      Object.keys(raw).forEach(function (k) {
        items.push({ key: k, raw: raw[k], count: monitorCount(raw[k], 0) });
      });
    } else if (Array.isArray(raw)) {
      raw.forEach(function (item, i) {
        if (isObj(item)) {
          items.push({
            key: s(pick(item, 'job_type', 'type', 'kind')) || ('#' + (i + 1)),
            raw: pick(item, 'count', 'value', 'pending'),
            count: monitorCount(pick(item, 'count', 'value', 'pending'), 0)
          });
        } else {
          items.push({ key: '#' + (i + 1), raw: item, count: monitorCount(item, 0) });
        }
      });
    } else {
      return el('span', { class: 'muted' }, '—');
    }
    if (!items.length) return el('span', { class: 'muted' }, '暂无');
    items.sort(function (a, b) { return b.count - a.count || String(a.key).localeCompare(String(b.key)); });
    return el('div', { class: 'monitor-chip-row' }, items.map(function (item) {
      return el('span', { class: 'monitor-chip' + (item.count > 1 ? ' is-warn' : '') },
        el('code', null, item.key),
        el('strong', null, monitorCountText(item.raw)));
    }));
  }

  function renderMonitorStorage(m) {
    var storage = isObj(m.storage) ? m.storage : {};
    var topScheduler = isObj(m.scheduler) ? m.scheduler : {};
    var db = isObj(storage.db) ? storage.db : {};
    var backups = isObj(storage.backups) ? storage.backups : {};
    var scheduler = isObj(storage.scheduler) ? storage.scheduler : {};
    var index = isObj(storage.index) ? storage.index : {};
    var lancedb = isObj(storage.lancedb) ? storage.lancedb : {};
    var lastMaint = isObj(lancedb.last_maintenance) ? lancedb.last_maintenance : {};

    // 兼容约定：优先 storage.scheduler.*，同时回退顶层 monitor.scheduler.*。
    var pendingChains = null;
    if (hasOwn(scheduler, 'pending_chains') && scheduler.pending_chains !== undefined && scheduler.pending_chains !== null) {
      pendingChains = scheduler.pending_chains;
    } else if (hasOwn(topScheduler, 'pending_chains')) {
      pendingChains = topScheduler.pending_chains;
    }
    var terminalRows = pick(scheduler, 'terminal_rows');
    if (terminalRows === undefined) terminalRows = pick(topScheduler, 'terminal_rows');
    // 最近运行：优先 monitor.storage.scheduler.recent_runs，兼容顶层 monitor.scheduler.recent_runs。
    var recentRuns = [];
    if (Array.isArray(scheduler.recent_runs)) recentRuns = scheduler.recent_runs;
    else if (Array.isArray(storage.recent_runs)) recentRuns = storage.recent_runs;
    else if (Array.isArray(topScheduler.recent_runs)) recentRuns = topScheduler.recent_runs;

    var dbPath = s(pick(db, 'path'));
    var dbPathNode = dbPath ? el('code', { class: 'mono' }, dbPath) : '—';
    var capText = '—';
    if (backups.max_total_mb !== undefined && backups.max_total_mb !== null && backups.max_total_mb !== '') {
      var cap = Number(backups.max_total_mb);
      capText = isFinite(cap) ? (cap === 0 ? '不限' : s(cap) + ' MB') : s(backups.max_total_mb);
    }
    var ftsReadyNode = lancedb.fts_ready === true ? badge('就绪', 'ok')
      : lancedb.fts_ready === false ? badge('未就绪', 'warn') : '—';
    var maintOkNode = lastMaint.ok === true ? badge('成功', 'ok')
      : lastMaint.ok === false ? badge('失败', 'danger') : '—';
    var maintError = s(pick(lastMaint, 'error')).trim();

    var card = el('section', { class: 'card monitor-detail-card', id: 'monitor-storage', 'aria-label': '存储与保留' },
      el('div', { class: 'card-head' },
        el('h2', null, '存储与保留'),
        el('span', { class: 'muted small' }, 'SQLite / 备份 / 调度 / LanceDB')));

    card.appendChild(el('div', { class: 'monitor-storage-block' },
      el('h3', { class: 'monitor-subhead' }, '数据库与备份'),
      el('div', { class: 'meta-grid' },
        monitorFact('数据库后端', s(pick(db, 'backend')) || '—'),
        monitorFact('数据库路径', dbPathNode),
        monitorFact('数据库大小', monitorBytes(db.size_bytes)),
        monitorFact('WAL 大小', monitorBytes(db.wal_bytes)),
        monitorFact('SHM 大小', monitorBytes(db.shm_bytes)),
        monitorFact('Freelist', monitorBytes(db.freelist_bytes)),
        monitorFact('备份份数', monitorCountText(backups.count)),
        monitorFact('备份总大小', monitorBytes(backups.total_bytes)),
        monitorFact('最近成功备份', formatTime(backups.last_success_at)),
        monitorFact('保留份数', monitorCountText(backups.keep)),
        monitorFact('备份总量上限', capText))));

    card.appendChild(el('div', { class: 'monitor-storage-block' },
      el('h3', { class: 'monitor-subhead' }, '调度与索引'),
      el('div', { class: 'monitor-pending-block' },
        el('span', { class: 'meta-label' }, '调度 pending 链（按类型）'),
        monitorPendingChainChips(pendingChains)),
      el('div', { class: 'meta-grid' },
        monitorFact('终态任务行数', monitorCountText(terminalRows)),
        monitorFact('索引 dirty', monitorCountText(index.dirty)),
        monitorFact('索引 stale', monitorCountText(index.stale)),
        monitorFact('最近 reconcile', formatTime(index.last_reconcile_at)))));

    card.appendChild(el('div', { class: 'monitor-storage-block' },
      el('h3', { class: 'monitor-subhead' }, 'LanceDB 派生索引'),
      el('div', { class: 'meta-grid' },
        monitorFact('版本数', monitorCountText(lancedb.version)),
        monitorFact('行数', monitorCountText(lancedb.rows)),
        monitorFact('删除行', monitorCountText(lancedb.deleted_rows)),
        monitorFact('Fragments', monitorCountText(lancedb.fragments)),
        monitorFact('Small fragments', monitorCountText(lancedb.small_fragments)),
        monitorFact('目录大小', monitorBytes(lancedb.total_bytes)),
        monitorFact('索引', monitorAnyText(lancedb.indices)),
        monitorFact('FTS', ftsReadyNode),
        monitorFact('最近维护', formatTime(lastMaint.at)),
        monitorFact('维护结果', maintOkNode))));
    if (maintError) card.appendChild(el('p', { class: 'monitor-alert' }, '最近维护错误：' + maintError));

    var runRows = [];
    recentRuns.forEach(function (run) {
      if (!isObj(run)) return;
      if (runRows.length >= 100) return;
      var jobType = s(pick(run, 'job_type', 'jobType')) || '—';
      var jobNode = el('code', { class: 'mono' }, monitorTruncate(jobType, 48));
      var kind = s(pick(run, 'kind'));
      jobNode.setAttribute('title', jobType + (kind ? ' · ' + kind : ''));
      var errText = s(pick(run, 'error'));
      var errNode = errText
        ? el('span', { class: 'mono monitor-run-error' }, monitorTruncate(errText, 120))
        : el('span', { class: 'muted' }, '—');
      if (errText) errNode.setAttribute('title', errText);
      runRows.push([
        cell('任务类型', jobNode),
        cell('状态', statusBadge(run.status)),
        cell('尝试', monitorCountText(run.attempt)),
        cell('开始', formatTime(run.started_at)),
        cell('结束', formatTime(run.finished_at)),
        cell('耗时', monitorMsText(run.duration_ms)),
        cell('错误', errNode)
      ]);
    });
    var runsWrap = el('div', { id: 'monitor-recent-runs' });
    if (runRows.length) {
      runsWrap.appendChild(buildTable(['任务类型', '状态', '尝试', '开始', '结束', '耗时', '错误'], runRows));
    } else {
      runsWrap.appendChild(el('p', { class: 'empty' }, '暂无最近运行记录。'));
    }
    card.appendChild(el('div', { class: 'monitor-storage-block' },
      el('h3', { class: 'monitor-subhead' }, '最近运行记录' + (runRows.length ? ' · 最近 ' + runRows.length + ' 条' : '')),
      runsWrap));
    return card;
  }

  // ---------- 组合与加载 ----------
  function renderMonitor() {
    var root = $('monitor-root');
    if (!root) return;
    var m = state.monitor;
    if (!isObj(m)) {
      renderLoadError(root, '运行监控响应为空或格式无法识别。', function () { loadMonitor(); });
      return;
    }
    // 管理台布局改版：监控页由 admin-monitor.js 渲染（无该模块时保留旧渲染兜底）。
    if (window.SeanMonitorUI && typeof window.SeanMonitorUI.render === 'function') {
      root.setAttribute('aria-busy', 'false');
      window.SeanMonitorUI.render(root, m, {
        systemStatus: state.systemStatus || null,
        monitorError: state.monitorError || '',
        reloadMonitor: function () { loadMonitor(); },
        api: api,
        toast: toast
      });
      return;
    }
    var kpiSection = el('section', { class: 'card', id: 'monitor-metrics', 'aria-label': '关键指标' },
      el('div', { class: 'card-head' },
        el('h2', null, '关键指标'),
        el('span', { class: 'muted small' }, '累计计数器已落库，重启不清零')),
      el('div', { class: 'kpi-grid', id: 'monitor-kpis' }, renderMonitorKpis(m)));
    root.setAttribute('aria-busy', 'false');
    var distributions = renderMonitorDistributions(m);
    root.replaceChildren(
      el('div', { class: 'monitor-group' },
        el('h3', { class: 'eyebrow' }, '健康与调用'),
        el('div', { class: 'monitor-grid' }, renderMonitorStatus(m), kpiSection)),
      el('div', { class: 'monitor-group' },
        el('h3', { class: 'eyebrow' }, '存储与系统状态'),
        el('div', { class: 'monitor-grid' }, renderMonitorSystem(m), renderMonitorStorage(m))),
      el('div', { class: 'monitor-group' },
        el('h3', { class: 'eyebrow' }, '资产与治理'),
        el('div', { class: 'monitor-grid' }, distributions[0], distributions[1], renderMonitorGovernance(m), renderMonitorUsage(m), renderMonitorFeedback(m), renderMonitorReconcile(m))),
      el('div', { class: 'monitor-group' },
        el('h3', { class: 'eyebrow' }, '激活与质量门'),
        el('div', { class: 'monitor-grid' }, renderMonitorActivation(m), renderMonitorGate(m), renderMonitorBudget(m))),
      el('div', { class: 'monitor-group' },
        el('h3', { class: 'eyebrow' }, '审计与追踪'),
        el('div', { class: 'monitor-grid' }, renderMonitorTraces(m), renderMonitorAudit(m))));
  }

  function updateMonitorUpdated() {
    var node = $('monitor-updated');
    if (!node) return;
    var bits = [];
    if (state.monitor && state.monitor.generated_at) bits.push('数据生成于 ' + formatTime(state.monitor.generated_at));
    if (state.monitorError) bits.push('刷新失败：' + state.monitorError + (state.monitor ? '（显示上次数据）' : ''));
    bits.push('每 15 秒自动刷新');
    node.textContent = bits.join(' · ');
    node.classList.toggle('is-error', !!state.monitorError);
  }

  async function loadMonitor(opts) {
    var options = opts || {};
    var silent = !!options.silent;
    if (state.loading.monitor) return;
    state.loading.monitor = true;
    var epoch = authEpoch;
    var btn = $('monitor-refresh');
    if (!silent) {
      setButtonBusy(btn, true, '刷新中…', '刷新');
      if (!state.loaded.monitor) renderLoading($('monitor-root'), '正在加载运行监控…');
    }
    try {
      var data = await api('/api/admin/monitor');
      if (epoch !== authEpoch) return;
      if (!isObj(data)) throw new ApiError('运行监控响应格式无法识别。', 0, 'BAD_RESPONSE', null);
      state.monitor = data;
      state.monitorError = '';
      state.loaded.monitor = true;
      renderMonitor();
      updateMonitorUpdated();
    } catch (err) {
      if (epoch !== authEpoch || (err && err.status === 401)) return;
      state.monitorError = (err && err.message) || '运行监控加载失败';
      if (state.loaded.monitor && state.monitor) {
        updateMonitorUpdated();
      } else {
        renderLoadError($('monitor-root'), state.monitorError, function () { loadMonitor(); });
        updateMonitorUpdated();
      }
    } finally {
      if (epoch === authEpoch) setButtonBusy(btn, false, '', '刷新');
      state.loading.monitor = false;
    }
  }

  function stopMonitorAutoRefresh() {
    if (state.monitorTimer !== null && state.monitorTimer !== undefined) {
      clearInterval(state.monitorTimer);
      state.monitorTimer = null;
    }
  }

  // 仅当已登录且当前标签页为 monitor（且页面可见）时运行；每次启动前先清除旧定时器，避免重复。
  function startMonitorAutoRefresh() {
    stopMonitorAutoRefresh();
    state.monitorTimer = window.setInterval(function () {
      if (state.me === null || state.tab !== 'monitor' || document.hidden) return;
      if (state.loading.monitor) return;
      loadMonitor({ silent: true });
    }, MONITOR_REFRESH_MS);
  }

  function syncMonitorAutoRefresh() {
    if (state.me !== null && state.tab === 'monitor' && !document.hidden) startMonitorAutoRefresh();
    else stopMonitorAutoRefresh();
  }

  // ===========================================================================
  // Agent 接入教程（纯静态，无后端请求）
  // ===========================================================================
  function fillHostMarkers() {
    var host = '';
    try { host = String(window.location.host || '').trim(); } catch (e) { host = ''; }
    if (!host) return;
    Array.prototype.forEach.call(document.querySelectorAll('[data-host]'), function (node) {
      node.textContent = host;
    });
  }

  function bindGuideJumps() {
    var reduceMotion = false;
    try { reduceMotion = !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches); } catch (e) { reduceMotion = false; }
    Array.prototype.forEach.call(document.querySelectorAll('[data-guide-target]'), function (btn) {
      btn.addEventListener('click', function () {
        var id = btn.getAttribute('data-guide-target');
        var target = id ? document.getElementById(id) : null;
        if (!target || typeof target.scrollIntoView !== 'function') return;
        try { target.scrollIntoView({ behavior: reduceMotion ? 'auto' : 'smooth', block: 'start' }); }
        catch (e) { target.scrollIntoView(); }
      });
    });
  }

  // ===========================================================================
  // 事件绑定与启动
  // ===========================================================================
  // ===========================================================================
  // Agent 适配器（手动启停；默认不启动）
  // ===========================================================================
  function adapterStatusMeta(a) {
    if (!a) return { label: '未知', tone: 'neutral' };
    if (a.status === 'running') {
      return a.healthy ? { label: '运行中', tone: 'ok' } : { label: '运行中（健康检查失败）', tone: 'warn' };
    }
    if (a.status === 'starting') return { label: '启动中', tone: 'info' };
    if (a.status === 'error') return { label: '异常', tone: 'danger' };
    return { label: '已停止', tone: 'neutral' };
  }

  function renderAdapters(data) {
    var root = $('adapters-root');
    if (!root) return;
    var list = (data && Array.isArray(data.adapters)) ? data.adapters : [];
    var keyEnv = !!(data && data.key_env_configured);
    root.replaceChildren();
    if (data && data.adapter_available === false) {
      var pathText = data.adapters_dir ? '（当前解析到：' + data.adapters_dir + '）' : '';
      root.appendChild(el('div', { class: 'guide-callout guide-callout-warn' },
        el('strong', null, '未找到 Agent 适配器代码：'),
        document.createTextNode('请把 SEAN_CLIENT_ADAPTERS_DIR 指向 SEAN 仓库的 integrations/client-adapters 目录后重启 SEAN。' + pathText)));
    }
    var hint = $('adapters-key-hint');
    if (hint) {
      hint.textContent = keyEnv
        ? '服务端已配置转发 Key（SEAN_ADAPTER_AGENT_KEY / SEAN_AGENT_KEY，应为 rd-agent Key），可留空；不要填管理员 Key。Key 仅随本次启动请求发送并由适配器持有，不写入数据库、日志或浏览器存储。'
        : '服务端未配置转发 Key；请填写 Agent 平台用 rd-agent Key（绑定目标 ACL，至少含 propose；不是管理员 Key）。Key 仅随本次启动请求发送并由适配器持有，不写入数据库、日志或浏览器存储。';
    }
    if (!list.length) {
      root.appendChild(el('p', { class: 'muted small' }, '没有可管理的适配器。'));
      return;
    }
    list.forEach(function (a) {
      var meta = adapterStatusMeta(a);
      var active = a.status === 'running' || a.status === 'starting';
      var startBtn = el('button', { class: 'btn btn-primary btn-sm', type: 'button' }, active ? '运行中' : '启动');
      startBtn.disabled = active || a.available === false;
      startBtn.addEventListener('click', function () { onAdapterStart(a.name, startBtn); });
      var stopBtn = el('button', { class: 'btn btn-secondary btn-sm', type: 'button' }, '停止');
      stopBtn.disabled = !active;
      stopBtn.addEventListener('click', function () { onAdapterStop(a.name, stopBtn); });
      var detail = [];
      if (a.description) detail.push(a.description);
      if (a.started_at) detail.push('启动于 ' + formatTime(a.started_at));
      if (a.pid) detail.push('PID ' + a.pid);
      var nameEl = el('strong', { class: 'adapter-name' }, a.label || a.name);
      if (detail.length) nameEl.setAttribute('title', detail.join(' · '));
      var metaRow = el('p', { class: 'adapter-meta' },
        el('span', null, '监听 '), el('code', null, a.listen || '—'));
      metaRow.appendChild(el('span', null, a.key_configured ? 'Key 已配置' : 'Key 未配置'));
      if (a.pid) metaRow.appendChild(el('span', null, 'PID ' + a.pid));
      var main = el('div', { class: 'adapter-main' },
        el('div', { class: 'adapter-head' }, nameEl, badge(meta.label, meta.tone)),
        metaRow);
      if (a.last_error) main.appendChild(el('p', { class: 'adapter-error', role: 'alert' }, a.last_error));
      root.appendChild(el('div', { class: 'adapter-row', dataset: { adapter: a.name } }, main,
        el('div', { class: 'adapter-actions' }, startBtn, stopBtn)));
    });
  }

  async function loadAdapters() {
    var root = $('adapters-root');
    var req = ++state.adaptersRequest;
    if (root && !state.adapters) root.replaceChildren(loadingBox('正在加载适配器状态…'));
    try {
      var data = await api('/api/admin/adapters');
      if (req !== state.adaptersRequest) return;
      state.adapters = data;
      state.adaptersError = '';
      renderAdapters(data);
    } catch (err) {
      if (req !== state.adaptersRequest) return;
      state.adapters = null;
      state.adaptersError = (err && err.message) || '加载适配器状态失败';
      if (root) root.replaceChildren(errorBox(state.adaptersError, function () { loadAdapters(); }));
      if (err && err.status === 401) return;
    } finally {
      state.loaded.adapters = true;
    }
  }

  async function onAdapterStart(name, btn) {
    var data = state.adapters || {};
    var input = $('adapter-api-key');
    var key = input ? input.value.trim() : '';
    if (!key && !data.key_env_configured) {
      toast('请填写 Agent 平台用的 rd-agent Key（不是管理员 Key），或为 SEAN 配置 SEAN_ADAPTER_AGENT_KEY / SEAN_AGENT_KEY 后重启。', 'error');
      if (input) { try { input.focus(); } catch (e) { /* ignore */ } }
      return;
    }
    setButtonBusy(btn, true, '启动中…');
    try {
      var body = {};
      if (key) body.api_key = key;
      await api('/api/admin/adapters/' + encodeURIComponent(name) + '/start', { method: 'POST', json: body });
      if (input) input.value = '';
      toast('适配器已启动：' + name, 'success');
      await loadAdapters();
    } catch (err) {
      if (err && err.status === 401) return;
      toast((err && err.message) || '启动适配器失败', 'error');
      await loadAdapters();
    }
  }

  async function onAdapterStop(name, btn) {
    setButtonBusy(btn, true, '停止中…');
    try {
      await api('/api/admin/adapters/' + encodeURIComponent(name) + '/stop', { method: 'POST', json: {} });
      toast('适配器已停止：' + name, 'success');
      await loadAdapters();
    } catch (err) {
      if (err && err.status === 401) return;
      toast((err && err.message) || '停止适配器失败', 'error');
      await loadAdapters();
    }
  }

  var LOADERS = {
    monitor: loadMonitor,
    adapters: loadAdapters,
    sources: loadSources,
    'api-keys': loadKeys,
    acls: loadAcls,
    knowledge: loadKnowledge,
    content: loadContent,
    review: loadReview,
    config: loadConfigTab,
    audit: loadAudit
  };

  function bindEvents() {
    $('login-form').addEventListener('submit', onLoginSubmit);
    $('logout-btn').addEventListener('click', onLogout);

    $('monitor-refresh').addEventListener('click', function () { loadMonitor(); });

    $('sources-refresh').addEventListener('click', function () { loadSources(); });
    $('import-form').addEventListener('submit', onImportSubmit);
    $('jobs-clear').addEventListener('click', clearFinishedJobs);

    $('keys-refresh').addEventListener('click', function () { loadKeys(); });
    $('key-form').addEventListener('submit', onKeyCreate);
    if ($('rb-refresh')) $('rb-refresh').addEventListener('click', function () { loadRoleBindings(); });
    if ($('rb-form')) $('rb-form').addEventListener('submit', onRoleBindingSubmit);
    $('key-copy-btn').addEventListener('click', onCopyKey);
    $('key-created-dismiss').addEventListener('click', hideOneTimeKey);

    $('acls-refresh').addEventListener('click', function () { loadAcls(); });
    $('acl-form').addEventListener('submit', onAclCreate);

    $('knowledge-refresh').addEventListener('click', function () { loadKnowledge(); });
    if ($('knowledge-include-expired')) $('knowledge-include-expired').addEventListener('change', function () { loadKnowledge(); });
    $('knowledge-form').addEventListener('submit', onKnowledgeCreate);
    $('knowledge-detail-close').addEventListener('click', closeKnowledgeDetail);

    $('content-refresh').addEventListener('click', function () { loadContent(); });
    $('content-search').addEventListener('input', onContentSearchInput);
    $('content-search').addEventListener('search', onContentSearchInput);

    $('review-refresh').addEventListener('click', function () { loadReview(); });
    $('review-status').addEventListener('change', onReviewStatusChange);
    $('review-detail-close').addEventListener('click', closeReviewDetail);

    $('mvp-form').addEventListener('submit', onMvpSubmit);
    $('mvp-reload').addEventListener('click', function () { loadMvpConfig(); });
    $('activation-form').addEventListener('submit', onActivationSubmit);
    $('activation-reload').addEventListener('click', onActivationReload);
    $('act-scope-type').addEventListener('change', syncScopeIdState);

    $('storage-form').addEventListener('submit', onStorageSubmit);
    $('storage-reload').addEventListener('click', function () { loadStorageConfig(); });
    $('storage-db-backend').addEventListener('change', syncStorageBackendFields);
    $('storage-postgres-dsn-clear').addEventListener('change', function () {
      if (this.checked && $('storage-postgres-dsn')) $('storage-postgres-dsn').value = '';
    });
    $('storage-postgres-dsn').addEventListener('input', function () {
      if (this.value && $('storage-postgres-dsn-clear')) $('storage-postgres-dsn-clear').checked = false;
    });

    $('model-form').addEventListener('submit', onModelSubmit);
    $('model-reload').addEventListener('click', function () { loadModelConfig(); });
    ['embedding', 'llm'].forEach(function (prefix) {
      var keyEl = $('model-' + prefix + '-key');
      var clearEl = $('model-' + prefix + '-key-clear');
      if (clearEl) clearEl.addEventListener('change', function () { if (clearEl.checked && keyEl) keyEl.value = ''; });
      if (keyEl) keyEl.addEventListener('input', function () { if (keyEl.value && clearEl) clearEl.checked = false; });
    });

    Object.keys(DESIGN_CONFIGS).forEach(function (name) {
      var g = DESIGN_CONFIGS[name];
      var form = $(g.form);
      if (form) form.addEventListener('submit', function (ev) { onSubmitDesignGroup(name, ev); });
      var reload = $(g.reload);
      if (reload) reload.addEventListener('click', function () { loadDesignGroup(name); });
    });
    $('wiki-plan-form').addEventListener('submit', onWikiPlanSubmit);
    $('wiki-plans-reload').addEventListener('click', function () { loadWikiPlansConfig(); });
    $('wiki-plan-pick').addEventListener('change', onWikiPlanPick);
    $('wiki-plan-delete').addEventListener('click', onWikiPlanDelete);
    $('audit-refresh').addEventListener('click', function () { loadAudit(); });
    if ($('adapters-refresh')) $('adapters-refresh').addEventListener('click', function () { loadAdapters(); });
    $('audit-limit').addEventListener('change', function () {
      state.loaded.audit = false;
      loadAudit();
    });

    window.addEventListener('hashchange', function () {
      if (state.me === null) return;
      var raw = String(window.location.hash || '').replace(/^#/, '');
      if (TABS.indexOf(raw) === -1) return; // 例如跳转链接 #main 不切换标签
      activateTab(raw, { updateHash: false });
    });

    document.addEventListener('visibilitychange', function () {
      syncMonitorAutoRefresh();
      if (!document.hidden && state.me !== null) refreshSystemStatus();
    });
  }

  function init() {
    fillHostMarkers();
    bindEvents();
    bindGuideJumps();
    if (window.SeanConfigUI && typeof window.SeanConfigUI.init === 'function') {
      window.SeanConfigUI.init();
    }
    fillAclSelect($('import-acl'));
    fillAclSelect($('key-acl'));
    syncScopeIdState();
    checkSession();
  }

  // 供新的监控 / 配置前端模块复用现有 API 与工具（不暴露任何密钥或内部状态写入能力）。
  window.SeanAdmin = {
    $: $,
    s: s,
    isObj: isObj,
    pick: pick,
    hasOwn: hasOwn,
    el: el,
    badge: badge,
    statusBadge: statusBadge,
    safeLink: safeLink,
    formatTime: formatTime,
    formatBytes: formatBytes,
    formatConfidence: formatConfidence,
    prettyJson: prettyJson,
    emptyBox: emptyBox,
    errorBox: errorBox,
    api: api,
    toast: toast,
    activateTab: activateTab,
    loadMonitor: loadMonitor,
    loadConfigTab: loadConfigTab,
    getState: function () { return state; }
  };

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
