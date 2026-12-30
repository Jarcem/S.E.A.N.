/*
 * SEAN 管理台 · 配置页布局增强（纯前端、无构建步骤）
 *
 * 运行时把 admin.html 中 #panel-config 内的 13 个现有配置组（<form>）重组为
 * 5 个 Tab、语义分组、ⓘ tooltip、搜索与未保存状态机。所有字段 id / name、
 * 表单 id、提交 handler、笔记 / 错误 / raw JSON 区域保持原样，移动 DOM 不丢监听。
 *
 * 暴露：window.SeanConfigUI = { init, reset, markSaved, markLoaded, setTab,
 *                              gotoConfigTab, getTab }
 */
(function () {
  'use strict';

  var STORAGE_KEY = 'sean.admin.config.tab';
  var DEFAULT_TAB = 'search';

  /* 动态 / 状态提示必须保持可见（不得移入 tooltip）。 */
  var KEEP_HINT_IDS = [
    'model-embedding-key-state',
    'model-llm-key-state',
    'storage-postgres-dsn-state',
    'act-reachability'
  ];

  /* ---------- Tab 定义（顺序与设计稿一致） ---------- */
  var TABS = [
    {
      id: 'search', label: '检索与激活', icon: 'sliders',
      desc: '调整混合检索权重、自动发布阈值、每日预算，以及 SNN 激活层的传播参数。',
      cards: ['mvp-form', 'activation-form']
    },
    {
      id: 'models', label: '模型与存储', icon: 'database',
      desc: '配置 Embedding / LLM 提供方、数据库与检索后端，以及 OSS 归档预留参数。',
      cards: ['model-form', 'storage-form', 'archive-form']
    },
    {
      id: 'governance', label: '治理与质量', icon: 'shield',
      desc: '控制去重、冲突裁决、到期复核、蒸馏一致性与 LLM 归属重规划。',
      cards: ['gov-form', 'tax-form', 'dist-form']
    },
    {
      id: 'feedback', label: '反馈与实验', icon: 'flask',
      desc: 'SNN 反馈学习的权重更新与在线 A/B 实验范围。',
      cards: ['feedback-form', 'experiment-form']
    },
    {
      id: 'operations', label: '运维与计划', icon: 'wrench',
      desc: '备份与保留、调度与告警、向量维护，以及 Wiki 维护计划和更新检查。',
      cards: ['ops-form', 'wiki-plan-form', 'update-form']
    }
  ];

  /* ---------- 字段级选项（span / 短提示 / 锁图标 / 额外 tooltip 文案） ---------- */
  var FIELD_OPTIONS = {
    'mvp-search-vector': { shortHint: 'w1 + w2 + w3 ≈ 1' },
    'mvp-project-limits': { span: 2 },
    'mvp-domain-limits': { span: 2 },
    'mvp-project-token-limits': { span: 2 },
    'mvp-domain-token-limits': { span: 2 },
    'mvp-seed': { lockIcon: true, readonlyLike: true },
    'mvp-version': { lockIcon: true, readonlyLike: true },
    'act-scope-id': { lockIcon: true, readonlyLike: true },
    'act-enabled': { extraTip: '关闭后检索退化为向量 + BM25 融合。' },
    'act-guard': { extraTip: '开启后抑制已经出现在结果中的节点再次被强化。' },
    'act-trace-enabled': { extraTip: '记录最近激活路径，供监控页 trace 与调参使用。' },
    'model-embedding-base': { span: 2 },
    'model-embedding-model': { extraTip: '当前生效的 Embedding 模型 ID；切换后需重建检索索引。' },
    'model-embedding-key': { span: 2, extraTip: '仅写入，接口不回显；留空表示保留当前密钥。' },
    'model-llm-base': { span: 2 },
    'model-llm-model': { span: 2, extraTip: 'LLM 模型 ID，用于蒸馏、冲突裁决、Wiki-M 与 text taxonomy 重规划。' },
    'model-llm-key': { span: 2, extraTip: '仅写入，接口不回显；留空表示保留当前密钥。' },
    'storage-sqlite-path': { span: 2 },
    'storage-postgres-dsn': { span: 2, extraTip: '仅 db_backend=postgres 时使用；DSN 只存服务端文件且页面不回显，留空保持原值。' },
    'storage-lancedb-path': { span: 2 },
    'storage-data-dir': { lockIcon: true, readonlyBlock: true },
    'storage-worker-mode': { lockIcon: true, readonlyBlock: true },
    'archive-oss-prefix': { extraTip: '对象存储中的归档路径前缀；使用预留接口时填写。' },
    'archive-oss-endpoint': { extraTip: 'OSS Endpoint；使用预留接口时填写。' },
    'archive-oss-bucket': { extraTip: '归档对象所在的 Bucket。' },
    'archive-oss-region': { extraTip: 'Bucket 所在地域。' },
    'archive-oss-access-key-id': { extraTip: 'OSS 访问凭据；仅写入，接口不回显。当前版本不使用该凭据访问 OSS。' },
    'archive-oss-access-key-secret': { span: 2 },
    'gov-authority-rules': { span: 2 },
    'gov-llm-resolution': { extraTip: '开启后，高置信度冲突由 LLM 裁决；否则转人工复核。' },
    'tax-llm-enabled': { extraTip: '允许 LLM 对知识归属进行重规划。' },
    'tax-human-lock': { extraTip: '人工修正过的归属不再被自动重规划覆盖。' },
    'tax-allow-new-project': { extraTip: '允许 LLM 在重规划时提出新项目。' },
    'tax-allow-new-domain': { extraTip: '允许 LLM 在重规划时提出新知识域。' },
    'tax-snn-enabled': { extraTip: '使用 SNN 关联性参与归属决策（后期启用）。' },
    'feedback-enabled': { extraTip: '关闭后不再根据 search_feedback 更新激活权重。' },
    'feedback-delta-neg': { lockIcon: true, readonlyLike: true },
    'experiment-enabled': { extraTip: '关闭后实验配置保留，但不参与检索分流。' },
    'experiment-salt': { extraTip: '用于稳定分桶的盐值；变更后同一请求可能落入不同臂。' },
    'experiment-scope-type': { extraTip: '实验作用域类型；选择全局时 scope_id 可留空。' },
    'experiment-start-at': { extraTip: 'RFC3339 格式；实验在此时间前不生效。' },
    'ops-backup-keep': { shortHint: '默认 7，建议 3–7' },
    'ops-backup-max-total': { shortHint: '0 = 不限' },
    'ops-alert-webhook': { span: 2 },
    'ops-scheduler-run-history': { extraTip: '控制是否写入 scheduler_run；关闭后不再新增逐次运行记录。' },
    'wiki-plan-pick': { span: 2, extraTip: '选择要编辑的既有计划；切换后载入该知识域的参数。' },
    'wiki-risk-categories': { span: 2 },
    'wiki-risk-keywords': { span: 2, extraTip: '命中关键词的补丁进入人工复核；逗号分隔。' },
    'wiki-risk-regex': { span: 2, extraTip: '命中正则的补丁进入人工复核。' },
    'wiki-plan-enabled': { extraTip: '关闭后该知识域不再执行 Wiki 维护。' },
    'wiki-plan-llm': { extraTip: '允许 LLM 生成 Wiki 补丁；关闭后使用确定性路径。' },
    'wiki-risk-auto': { extraTip: '低风险且通过质量门的补丁自动发布；关闭则全部人工审核。' },
    'wiki-risk-evidence': { extraTip: '高风险补丁必须附带证据才允许进入审核。' },
    'update-enabled': { extraTip: '关闭后不再请求 Release API，也不显示更新提示。' }
  };

  /* ---------- 13 个配置卡片的分组与元信息 ---------- */
  var CARD_SPECS = {
    'mvp-form': {
      tab: 'search', icon: 'search', span: 7, reload: 'mvp-reload', errorId: 'mvp-error', noteId: 'mvp-note',
      title: 'MVP 参数',
      desc: '混合检索、发布与观察、预算限额、Wiki-Hint 与可复用阈值。',
      footNote: '保存后即时生效，并写入审计。',
      groups: [
        { title: '检索融合', cols: 3, fields: ['mvp-search-vector', 'mvp-search-bm25', 'mvp-search-activation'] },
        { title: '发布与观察', cols: 2, fields: ['mvp-confidence', 'mvp-circuit', 'mvp-observation', 'mvp-merge-window', 'mvp-auto-publish', 'mvp-breaker-enabled', 'mvp-breaker-threshold', 'mvp-breaker-window', 'mvp-breaker-cooldown'] },
        { title: '预算与限额', cols: 2, fields: ['mvp-budget', 'mvp-token-budget', 'mvp-llm-call-limit', 'mvp-llm-cache-ttl', 'mvp-project-limits', 'mvp-domain-limits', 'mvp-project-token-limits', 'mvp-domain-token-limits'] },
        { title: 'Wiki-Hint 与可复用', cols: 2, fields: ['mvp-reusable-min', 'mvp-hybrid-valid-days', 'mvp-wiki-hint-limit', 'mvp-wiki-hint-chars', 'mvp-wiki-hint-enabled'] },
        { title: '元信息', cols: 2, fields: ['mvp-seed', 'mvp-version'] }
      ]
    },
    'activation-form': {
      tab: 'search', icon: 'activity', span: 5, reload: 'activation-reload', errorId: 'activation-error', noteId: 'activation-note',
      title: '激活层参数',
      desc: 'SNN 激活层的作用域、传播参数与开关。',
      footNote: '保存后即时生效；作用域覆盖优先级 knowledge_domain > project > global。',
      switchHintsGroup: '开关',
      groups: [
        { title: '作用域', cols: 2, fields: ['act-scope-type', 'act-scope-id'] },
        { title: '传播参数', cols: 2, fields: ['act-alpha', 'act-max-hops', 'act-threshold', 'act-edge-scale'] },
        { title: '开关', cols: 2, fields: ['act-enabled', 'act-guard', 'act-trace-enabled'] }
      ]
    },
    'model-form': {
      tab: 'models', icon: 'cpu', span: 5, reload: 'model-reload', errorId: 'model-error', noteId: 'model-note',
      title: '模型配置',
      desc: 'Embedding / LLM API 与模型；保存后可能触发无感重启。',
      footNote: '模型 / 存储变更保存后触发无感重启。',
      callout: {
        tone: 'warn', icon: 'alert-triangle',
        parts: ['修改 Embedding 模型或维度后，服务会进入 ', { code: 'rebuild_required' }, ' 并暂停向量检索。请停服执行 ', { code: 'sean maintenance index rebuild --reembed' }, '。']
      },
      groups: [
        { title: 'Embedding', sub: 'Embedding（向量检索）', cols: 2, fields: ['model-embedding-base', 'model-embedding-model', 'model-embedding-dim', 'model-embedding-key'] },
        { title: 'LLM', sub: 'LLM（提炼 / 辅助）', cols: 2, fields: ['model-llm-base', 'model-llm-model', 'model-llm-key'] }
      ]
    },
    'storage-form': {
      tab: 'models', icon: 'hard-drive', span: 7, reload: 'storage-reload', errorId: 'storage-error', noteId: 'storage-note',
      title: '存储配置',
      desc: '数据库、检索后端与 LanceDB 路径；LanceDB 是派生索引，可重建。',
      footNote: '保存后触发无感重启；切换检索后端需确认索引已就绪。',
      callout: {
        tone: 'info', icon: 'info',
        parts: ['SQLite / PostgreSQL 是向量真相；LanceDB 是派生索引，不纳入数据库备份，恢复后执行 ', { code: 'sean maintenance index rebuild' }, '。']
      },
      groups: [
        { title: '数据库与检索', sub: '业务数据库 · 检索引擎', cols: 2, fields: ['storage-db-backend', 'storage-sqlite-path', 'storage-postgres-dsn', 'storage-search-backend', 'storage-lancedb-path'] },
        { title: '运行时只读', sub: '由环境变量与启动配置决定，不在 UI 编辑', cols: 2, fields: ['storage-data-dir', 'storage-worker-mode'] }
      ]
    },
    'archive-form': {
      tab: 'models', icon: 'archive', span: 12, reload: 'archive-reload', errorId: 'archive-error', noteId: 'archive-note',
      title: '归档（OSS 预留）',
      desc: '审计归档目标；OSS 为预留接口，当前版本仅 local 生效。',
      footNote: '保存后即时生效，并写入审计。',
      callout: {
        tone: 'info', icon: 'info',
        parts: ['OSS 归档为预留接口；当前版本仅 ', { code: 'local' }, ' 生效。切换归档位置前请先确认历史归档完整性。']
      },
      groups: [
        { title: '归档目标', cols: 3, fields: ['archive-backend', 'archive-oss-prefix', 'archive-oss-endpoint'] },
        { title: 'OSS 凭据（预留）', cols: 3, fields: ['archive-oss-bucket', 'archive-oss-region', 'archive-oss-access-key-id', 'archive-oss-access-key-secret'] }
      ]
    },
    'gov-form': {
      tab: 'governance', icon: 'shield', span: 7, reload: 'gov-reload', errorId: 'gov-error', noteId: 'gov-note',
      title: '知识治理（R-03）',
      desc: '去重、冲突相似度、低置信度降权与权威规则。',
      footNote: '保存后即时生效，并写入审计。',
      switchHintsGroup: '冲突裁决',
      groups: [
        { title: '治理阈值', cols: 2, fields: ['gov-dedup', 'gov-conflict-sim', 'gov-low-threshold', 'gov-low-factor', 'gov-llm-min', 'gov-expiry-days'] },
        { title: '冲突裁决', cols: 2, fields: ['gov-llm-resolution', 'gov-authority-rules'] }
      ]
    },
    'tax-form': {
      tab: 'governance', icon: 'layers', span: 5, reload: 'tax-reload', errorId: 'tax-error', noteId: 'tax-note',
      title: 'LLM 归属重规划（Taxonomy Replan）',
      desc: '项目 / 知识域归属的重规划开关与最低置信度。',
      footNote: '保存后即时生效；人工修正后锁定默认开启。',
      groups: [
        { title: '重规划', cols: 2, fields: ['tax-llm-enabled', 'tax-human-lock', 'tax-allow-new-project', 'tax-allow-new-domain', 'tax-snn-enabled', 'tax-min-confidence', 'tax-snn-weight'] }
      ]
    },
    'dist-form': {
      tab: 'governance', icon: 'activity', span: 12, reload: 'dist-reload', errorId: 'dist-error', noteId: 'dist-note',
      title: '蒸馏一致性（R-09）',
      desc: '缺号策略、等待超时、会话租约与最大重试次数。',
      footNote: '保存后即时生效，并写入审计。',
      groups: [
        { title: '缺号与租约', cols: 4, fields: ['dist-gap-policy', 'dist-gap-wait', 'dist-lease', 'dist-retries'] }
      ]
    },
    'feedback-form': {
      tab: 'feedback', icon: 'bar-chart', span: 7, reload: 'feedback-reload', errorId: 'feedback-error', noteId: 'feedback-note',
      title: 'SNN 反馈学习（V3）',
      desc: '窗口、权重上下限、正负步长与每次检索的采纳约束。',
      footNote: '保存后即时生效；权重更新在下一轮激活计算中生效。',
      groups: [
        { title: '学习窗口', cols: 3, fields: ['feedback-window-days', 'feedback-initial-weight', 'feedback-cap'] },
        { title: '更新步长', cols: 3, fields: ['feedback-delta-pos', 'feedback-neg-coeff', 'feedback-delta-neg'] },
        { title: '采纳约束', cols: 3, fields: ['feedback-min-adopted', 'feedback-max-adopted', 'feedback-session-dedupe'] },
        { title: '开关', cols: 3, fields: ['feedback-enabled'] }
      ]
    },
    'experiment-form': {
      tab: 'feedback', icon: 'target', span: 5, reload: 'experiment-reload', errorId: 'experiment-error', noteId: 'experiment-note',
      title: '在线 A/B 实验（SNN-V4）',
      desc: '实验 ID、分桶比例、作用域与起止时间。',
      footNote: '保存后即时生效；仅影响命中实验范围的检索。',
      groups: [
        { title: '实验范围', cols: 2, fields: ['experiment-id', 'experiment-ratio', 'experiment-salt', 'experiment-scope-type', 'experiment-scope-id', 'experiment-start-at', 'experiment-end-at', 'experiment-enabled'] }
      ]
    },
    'ops-form': {
      tab: 'operations', icon: 'wrench', span: 7, reload: 'ops-reload', errorId: 'ops-error', noteId: 'ops-note',
      title: '可观测与运维（R-12）',
      desc: '备份、保留期、调度运行历史、告警与 LanceDB 维护。',
      footNote: '所有保留期 / 上限 / 间隔运行时读取此配置；保存后即时重排并写审计。',
      switchHintsGroup: '调度与告警',
      groups: [
        { title: '备份与保留', cols: 2, fields: ['ops-backup-interval', 'ops-backup-keep', 'ops-backup-max-total', 'ops-log-retention', 'ops-audit-retention'] },
        { title: '调度与告警', cols: 2, fields: ['ops-scheduler-retention', 'ops-scheduler-run-retention', 'ops-alert-eval', 'ops-alert-webhook', 'ops-scheduler-run-history'] },
        { title: '向量维护', cols: 2, fields: ['ops-vector-maint-interval', 'ops-vector-version-retention', 'ops-vector-maint-wait'] }
      ]
    },
    'wiki-plan-form': {
      tab: 'operations', icon: 'book-open', span: 5, reload: 'wiki-plans-reload', errorId: 'wiki-plan-error', noteId: 'wiki-plan-note',
      title: 'Wiki 维护计划（Wiki-M）',
      desc: '按知识域维护 Wiki 节点的计划、风险控制与发布开关。',
      footNote: '保存后即时生效；计划为每知识域一条。',
      groups: [
        { title: '计划与范围', cols: 2, fields: ['wiki-plan-pick', 'wiki-plan-domain', 'wiki-plan-interval', 'wiki-plan-window', 'wiki-risk-min-confidence'] },
        { title: '风险控制', sub: '风险策略 risk_policy（人工可动态配置）', cols: 2, fields: ['wiki-risk-categories', 'wiki-risk-keywords', 'wiki-risk-regex'] },
        { title: '开关', cols: 2, fields: ['wiki-plan-enabled', 'wiki-plan-llm', 'wiki-risk-auto', 'wiki-risk-evidence'] }
      ]
    },
    'update-form': {
      tab: 'operations', icon: 'refresh', span: 12, reload: 'update-reload', errorId: 'update-error', noteId: 'update-note',
      title: '更新检查（GitHub Release）',
      desc: '检查频率、Release API 与可选 Token。',
      footNote: '保存后即时重排更新检查；仅提示，不下载 / 安装。',
      groups: [
        { title: '更新检查', cols: 4, fields: ['update-enabled', 'update-interval', 'update-api-url', 'update-token'] }
      ]
    }
  };

  /* Tab 别名：便于监控页 / 外部按配置组 id 跳转。 */
  var TAB_ALIASES = {
    mvp: 'search', activation: 'search', 'mvp-form': 'search', 'activation-form': 'search',
    model: 'models', storage: 'models', archive: 'models',
    'model-form': 'models', 'storage-form': 'models', 'archive-form': 'models',
    gov: 'governance', tax: 'governance', dist: 'governance',
    'gov-form': 'governance', 'tax-form': 'governance', 'dist-form': 'governance',
    experiment: 'feedback', 'feedback-form': 'feedback', 'experiment-form': 'feedback',
    ops: 'operations', wiki: 'operations', update: 'operations', operation: 'operations',
    'ops-form': 'operations', 'wiki-plan-form': 'operations', 'update-form': 'operations'
  };

  var state = {
    initialized: false,
    tab: DEFAULT_TAB,
    searchQuery: '',
    dirty: Object.create(null),
    pendingReload: Object.create(null),
    busy: Object.create(null),
    busyWasDirty: Object.create(null),
    reloadBusy: Object.create(null),
    deleteRequested: false,
    dirtyCount: 0,
    cards: Object.create(null),
    formOrder: [],
    tabCards: Object.create(null),
    tabButtons: Object.create(null),
    tabPanels: Object.create(null),
    tabCounts: Object.create(null),
    haystacks: Object.create(null),
    searchInput: null,
    searchWrap: null,
    emptyEl: null,
    statusEl: null,
    floatingEl: null,
    toolbarEl: null,
    tabList: null,
    activeTip: null,
    suppressScrollUntil: 0
  };

  /* ======================================================================
   * 基础工具
   * ==================================================================== */

  function byId(id) {
    return id ? document.getElementById(id) : null;
  }

  function make(tag, cls, text) {
    var node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined && text !== null) node.textContent = String(text);
    return node;
  }

  function icon(name, cls) {
    var svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('class', 'ico' + (cls ? ' ' + cls : ''));
    svg.setAttribute('aria-hidden', 'true');
    svg.setAttribute('focusable', 'false');
    var use = document.createElementNS('http://www.w3.org/2000/svg', 'use');
    use.setAttribute('href', '#i-' + name);
    svg.appendChild(use);
    return svg;
  }

  function directChildren(parent, selector) {
    var out = [];
    if (!parent) return out;
    Array.prototype.forEach.call(parent.children, function (child) {
      if (!selector || (child.matches && child.matches(selector))) out.push(child);
    });
    return out;
  }

  function normalizeText(v) {
    return String(v === undefined || v === null ? '' : v).replace(/\s+/g, ' ').trim();
  }

  function prefersReducedMotion() {
    try {
      return !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
    } catch (e) {
      return false;
    }
  }

  function isEditableTarget(target) {
    if (!target || target.nodeType !== 1) return false;
    var tag = target.tagName;
    if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return true;
    if (target.isContentEditable) return true;
    return !!(target.closest && target.closest('[contenteditable="true"]'));
  }

  function logWarn(message, detail) {
    try {
      if (window.console && typeof console.warn === 'function') console.warn('[SEAN config UI] ' + message + (detail ? ': ' + detail : ''));
    } catch (e) { /* ignore */ }
  }

  /* ======================================================================
   * Tooltip
   * ==================================================================== */

  function labelInfoFrom(node) {
    var clone = node.cloneNode(true);
    var codes = clone.querySelectorAll('code');
    var code = codes.length ? normalizeText(codes[0].textContent) : '';
    Array.prototype.forEach.call(codes, function (c) { if (c.parentNode) c.parentNode.removeChild(c); });
    var text = normalizeText(clone.textContent);
    return { text: text, code: code };
  }

  function buildTip(idSuffix, labelInfo, hintNodes, extraTip) {
    var nodes = [];
    (hintNodes || []).forEach(function (n) { nodes.push(n); });
    if (extraTip) {
      var extra = make('span', 'cfg-tip-extra', extraTip);
      nodes.push(extra);
    }
    if (!nodes.length) return null;

    var pop = make('div', 'cfg-tip-pop');
    pop.id = 'cfg-tip-' + idSuffix;
    pop.setAttribute('role', 'tooltip');
    pop.hidden = true;

    var title = make('strong', 'cfg-tip-title', labelInfo.text || labelInfo.code || idSuffix);
    pop.appendChild(title);
    if (labelInfo.code) pop.appendChild(make('code', 'cfg-tip-code', labelInfo.code));
    var body = make('div', 'cfg-tip-body');
    nodes.forEach(function (n) { body.appendChild(n); });
    pop.appendChild(body);

    var btn = make('button', 'cfg-tip');
    btn.type = 'button';
    btn.setAttribute('aria-label', '查看「' + (labelInfo.text || labelInfo.code || idSuffix) + '」的详细说明');
    btn.setAttribute('aria-describedby', pop.id);
    btn.setAttribute('data-cfg-tip', idSuffix);
    btn.appendChild(icon('info'));

    btn.addEventListener('mouseenter', function () {
      state.suppressScrollUntil = 0;
      showTip(btn, pop);
    });
    btn.addEventListener('mouseleave', function () { if (state.activeTip && state.activeTip.btn === btn) hideTip(); });
    btn.addEventListener('focus', function () {
      showTip(btn, pop);
      /* 键盘聚焦可能触发浏览器自动滚动到视口；短暂忽略滚动关闭，避免刚显示就被收起。 */
      state.suppressScrollUntil = Date.now() + 300;
    });
    btn.addEventListener('blur', function () { if (state.activeTip && state.activeTip.btn === btn) hideTip(); });
    btn.addEventListener('click', function (ev) {
      ev.preventDefault();
      state.suppressScrollUntil = 0;
      showTip(btn, pop);
    });

    return { btn: btn, pop: pop };
  }

  function showTip(btn, pop) {
    var panel = byId('panel-config');
    if (!panel || panel.hidden || !btn) return;
    if (btn.getClientRects && btn.getClientRects().length === 0) return;
    if (state.activeTip && state.activeTip.pop !== pop) hideTip();
    state.activeTip = { btn: btn, pop: pop };
    pop.hidden = false;
    positionTip(btn, pop);
  }

  function positionTip(btn, pop) {
    var rect = btn.getBoundingClientRect();
    var vw = window.innerWidth || document.documentElement.clientWidth || 0;
    var vh = window.innerHeight || document.documentElement.clientHeight || 0;
    var pw = pop.offsetWidth;
    var ph = pop.offsetHeight;
    var left = rect.left + rect.width / 2 - pw / 2;
    left = Math.max(8, Math.min(left, Math.max(8, vw - pw - 8)));
    var top = rect.bottom + 8;
    if (top + ph > vh - 8) top = rect.top - ph - 8;
    if (top < 8) top = 8;
    if (top + ph > vh - 8) top = Math.max(8, vh - ph - 8);
    pop.style.left = Math.round(left) + 'px';
    pop.style.top = Math.round(top) + 'px';
  }

  function hideTip() {
    if (!state.activeTip) return;
    if (state.activeTip.pop) state.activeTip.pop.hidden = true;
    state.activeTip = null;
  }

  /* ======================================================================
   * 字段单元构建
   * ==================================================================== */

  function keepHintVisible(hint) {
    if (hint.id && KEEP_HINT_IDS.indexOf(hint.id) !== -1) return true;
    if (hint.classList.contains('cfg-hint-short')) return true;
    if (hint.classList.contains('switch-hint')) return true;
    return false;
  }

  function buildInputUnit(fieldRoot, control, fieldId) {
    var opt = FIELD_OPTIONS[fieldId] || {};
    var label = fieldRoot.querySelector('.field-label');
    var labelInfo = label ? labelInfoFrom(label) : { text: '', code: control.id || fieldId };

    var hints = [];
    Array.prototype.forEach.call(fieldRoot.querySelectorAll('.field-hint'), function (h) {
      if (h.closest('.field') === fieldRoot) hints.push(h);
    });
    var moved = [];
    var keptText = [];
    hints.forEach(function (h) {
      if (keepHintVisible(h)) { keptText.push(h.textContent); return; }
      moved.push(h);
    });
    moved.forEach(function (h) { if (h.parentNode) h.parentNode.removeChild(h); });

    /* 标签 + ⓘ 头部 */
    var head = make('div', 'field-head cfg-field-head');
    fieldRoot.insertBefore(head, fieldRoot.firstChild);
    if (label) {
      label.classList.add('cfg-field-label');
      head.appendChild(label);
    }

    /* 只读 / 展示字段锁图标 */
    if (opt.lockIcon) {
      fieldRoot.classList.add('cfg-has-lock');
      if (label) {
        var lock = make('span', 'cfg-lock');
        lock.setAttribute('aria-hidden', 'true');
        lock.appendChild(icon('lock'));
        label.insertBefore(lock, label.firstChild);
      }
    }

    /* tooltip */
    if (moved.length || opt.extraTip) {
      var tip = buildTip(fieldId, labelInfo, moved, opt.extraTip);
      if (tip) {
        head.appendChild(tip.btn);
        fieldRoot.appendChild(tip.pop);
      }
    }

    fieldRoot.classList.add('cfg-field');
    fieldRoot.setAttribute('data-cfg-field', fieldId);
    if (opt.span) fieldRoot.classList.add('cfg-span-' + opt.span);
    if (opt.readonlyLike) fieldRoot.classList.add('cfg-readonly-like');

    if (opt.readonlyBlock) {
      fieldRoot.classList.add('cfg-readonly-block');
      /* admin.js 加载时会用 textContent 更新只读值，锁图标放在 label 上避免被覆盖。 */
      Array.prototype.forEach.call(fieldRoot.querySelectorAll('.storage-readonly'), function (block) {
        block.classList.add('cfg-readonly-value');
      });
    }

    /* 少数关键字段保留一行短提示 */
    if (opt.shortHint) {
      var shortEl = make('p', 'cfg-hint-short', opt.shortHint);
      fieldRoot.appendChild(shortEl);
    }

    var bits = [labelInfo.text, labelInfo.code].concat(keptText);
    moved.forEach(function (h) { bits.push(h.textContent); });
    if (opt.extraTip) bits.push(opt.extraTip);
    if (opt.shortHint) bits.push(opt.shortHint);

    return { el: fieldRoot, searchText: normalizeText(bits.join(' ')), fieldId: fieldId };
  }

  function buildSwitchUnit(label, control, fieldId) {
    var opt = FIELD_OPTIONS[fieldId] || {};
    var textSpan = label.querySelector('span');
    var infoSource = textSpan || label;
    var labelInfo = labelInfoFrom(infoSource);
    var textNodes = [];
    Array.prototype.slice.call(infoSource.childNodes).forEach(function (n) { textNodes.push(n); });

    var outer = label.parentElement && label.parentElement.classList && label.parentElement.classList.contains('field') ? label.parentElement : null;
    var hints = outer ? Array.prototype.slice.call(outer.querySelectorAll('.field-hint')) : [];
    var moved = [];
    hints.forEach(function (h) {
      if (keepHintVisible(h)) return;
      moved.push(h);
      if (h.parentNode) h.parentNode.removeChild(h);
    });

    var wrapper = make('div', 'field cfg-field cfg-switch-field');
    wrapper.setAttribute('data-cfg-field', fieldId);
    var row = make('div', 'cfg-switch-row');
    if (control.checked) row.classList.add('is-on');

    var lbl = make('label', 'cfg-switch-label');
    lbl.htmlFor = fieldId;
    var txt = make('span', 'cfg-switch-text');
    textNodes.forEach(function (n) { txt.appendChild(n); });
    lbl.appendChild(txt);
    row.appendChild(lbl);

    if (moved.length || opt.extraTip) {
      var tip = buildTip(fieldId, labelInfo, moved, opt.extraTip);
      if (tip) row.appendChild(tip.btn);
      wrapper.appendChild(row);
      if (tip) wrapper.appendChild(tip.pop);
    } else {
      wrapper.appendChild(row);
    }

    var toggle = make('span', 'cfg-switch-toggle');
    toggle.appendChild(control);
    var ui = make('span', 'cfg-switch-ui');
    ui.setAttribute('aria-hidden', 'true');
    toggle.appendChild(ui);
    row.appendChild(toggle);

    /* 清掉原来的空壳 label / .field 包装 */
    if (label.parentNode) label.parentNode.removeChild(label);
    if (outer && outer.parentNode) outer.parentNode.removeChild(outer);

    var bits = [labelInfo.text, labelInfo.code];
    moved.forEach(function (h) { bits.push(h.textContent); });
    if (opt.extraTip) bits.push(opt.extraTip);

    return { el: wrapper, searchText: normalizeText(bits.join(' ')), fieldId: fieldId };
  }

  function extractFieldUnit(fieldId) {
    var control = byId(fieldId);
    if (!control) return null;
    if (control.tagName === 'INPUT' && control.type === 'checkbox') {
      var swLabel = control.closest('label.switch');
      if (swLabel) return buildSwitchUnit(swLabel, control, fieldId);
      var chkLabel = control.closest('label.check-item');
      if (chkLabel && !chkLabel.classList.contains('model-key-clear')) return buildSwitchUnit(chkLabel, control, fieldId);
      return null;
    }
    var fieldRoot = control.closest('.field');
    if (!fieldRoot) return null;
    return buildInputUnit(fieldRoot, control, fieldId);
  }

  /* ======================================================================
   * 卡片构建
   * ==================================================================== */

  function buildCard(formId, tabDef) {
    var spec = CARD_SPECS[formId];
    var form = byId(formId);
    if (!form || !spec) return null;
    var section = form.closest('section.card') || form.closest('section');
    if (!section) return null;

    /* ---- 1. 先收集需要保留的节点引用 ---- */
    var oldHead = directChildren(section, '.card-head')[0] || null;
    var heading = oldHead ? oldHead.querySelector('h2') : section.querySelector('h2');
    var reloadBtn = byId(spec.reload) || section.querySelector('[id$="-reload"]');
    var badges = oldHead ? Array.prototype.slice.call(oldHead.querySelectorAll('.badge')) : [];
    var activeGrid = directChildren(section, '.model-active-grid')[0] || null;
    var rawDetails = directChildren(section, '.raw-details')[0] || null;
    var errorEl = directChildren(form, '.form-error')[0] || (spec.errorId ? byId(spec.errorId) : null);
    var actionsEl = directChildren(form, '.form-actions')[0] || form.querySelector('.form-actions');
    var switchHints = Array.prototype.slice.call(form.querySelectorAll('.switch-hint'));
    var modelHints = directChildren(form, '.model-hints')[0] || null;
    var storageHints = directChildren(form, '.storage-hints')[0] || null;
    var introHints = directChildren(section, '.field-hint');

    /* 说明区域：卡片级说明（保留可见） */
    var notesFrag = document.createDocumentFragment();
    introHints.forEach(function (n) { notesFrag.appendChild(n); });
    if (modelHints) notesFrag.appendChild(modelHints);
    if (storageHints) notesFrag.appendChild(storageHints);

    /* 先把 error / actions 从 form 中摘出，避免后续清理或误分类 */
    if (errorEl && errorEl.parentNode) errorEl.parentNode.removeChild(errorEl);
    if (actionsEl && actionsEl.parentNode) actionsEl.parentNode.removeChild(actionsEl);

    /* ---- 2. fieldset 级分组说明（移至分组标题 ⓘ） ---- */
    var fieldGroupIndex = {};
    spec.groups.forEach(function (g, gi) {
      g.fields.forEach(function (fid) { fieldGroupIndex[fid] = gi; });
    });
    var groupHints = {};
    Array.prototype.forEach.call(form.querySelectorAll('fieldset'), function (fs) {
      if (!fs.classList || !fs.classList.contains('field')) return;
      var hintEls = directChildren(fs, '.field-hint').filter(function (h) {
        return !h.classList.contains('switch-hint');
      });
      if (!hintEls.length) return;
      var firstCtl = fs.querySelector('input[id],select[id],textarea[id]');
      var gi = firstCtl ? fieldGroupIndex[firstCtl.id] : undefined;
      if (gi === undefined) return;
      groupHints[gi] = (groupHints[gi] || []).concat(hintEls);
      hintEls.forEach(function (h) { if (h.parentNode) h.parentNode.removeChild(h); });
    });

    /* ---- 3. 提取所有字段单元（按设计稿分组顺序） ---- */
    var unitsById = {};
    var unitOrder = [];
    spec.groups.forEach(function (g) {
      g.fields.forEach(function (fid) {
        if (unitsById[fid]) return;
        var unit = extractFieldUnit(fid);
        if (unit) { unitsById[fid] = unit; unitOrder.push(unit); }
      });
    });

    /* 收集未被字段单元吸收的 form 级说明（ops 末尾说明等） */
    Array.prototype.forEach.call(form.querySelectorAll('.field-hint'), function (h) {
      if (h.classList.contains('switch-hint')) return;
      if (h.closest('.field')) return;
      notesFrag.appendChild(h);
    });

    /* ---- 4. 组装分组 ---- */
    var groupsWrap = make('div', 'cfg-groups');
    spec.groups.forEach(function (g, gi) {
      var groupEl = make('div', 'cfg-group');
      groupEl.setAttribute('data-cfg-group', g.title);
      var head = make('div', 'cfg-group-head');
      head.appendChild(make('h3', 'cfg-group-title', g.title));
      var gTip = null;
      if (groupHints[gi] && groupHints[gi].length) {
        gTip = buildTip('group-' + formId + '-' + gi, { text: g.title, code: '' }, groupHints[gi], null);
        if (gTip) head.appendChild(gTip.btn);
      }
      groupEl.appendChild(head);
      if (g.sub) groupEl.appendChild(make('p', 'cfg-group-sub', g.sub));
      var grid = make('div', 'cfg-field-grid cols-' + (g.cols || 2));
      g.fields.forEach(function (fid) {
        var unit = unitsById[fid];
        if (unit && unit.el) grid.appendChild(unit.el);
      });
      groupEl.appendChild(grid);
      if (gTip) groupEl.appendChild(gTip.pop);
      if (spec.switchHintsGroup === g.title && switchHints.length) {
        switchHints.forEach(function (h) {
          if (h.parentNode) h.parentNode.removeChild(h);
          groupEl.appendChild(h);
        });
      }
      groupsWrap.appendChild(groupEl);
    });

    /* 安全网：如有未分组控件，收入兜底分组，确保字段不丢失 */
    var leftover = Array.prototype.slice.call(form.querySelectorAll('input[id],select[id],textarea[id]'));
    if (leftover.length) {
      var seenRoots = [];
      var fbGrid = make('div', 'cfg-field-grid cols-2');
      leftover.forEach(function (ctl) {
        var root = ctl.closest('.field') || ctl;
        if (seenRoots.indexOf(root) !== -1) return;
        seenRoots.push(root);
        if (root === ctl) {
          var wrap = make('div', 'field cfg-field');
          wrap.appendChild(ctl);
          root = wrap;
        }
        fbGrid.appendChild(root);
      });
      var fb = make('div', 'cfg-group');
      fb.setAttribute('data-cfg-group', '其他');
      var fbHead = make('div', 'cfg-group-head');
      fbHead.appendChild(make('h3', 'cfg-group-title', '其他'));
      fb.appendChild(fbHead);
      fb.appendChild(fbGrid);
      groupsWrap.appendChild(fb);
      logWarn('存在未映射分组的配置控件，已收入「其他」分组', leftover.map(function (c) { return c.id; }).join(', '));
    }

    /* ---- 5. 重建 section / form（保留原节点与监听） ---- */
    section.replaceChildren();
    form.replaceChildren();
    form.classList.add('cfg-form');

    var header = make('div', 'cfg-card-head');
    var titleWrap = make('div', 'cfg-card-title');
    var iconWrap = make('span', 'cfg-card-icon');
    iconWrap.appendChild(icon(spec.icon || 'sliders'));
    var headingWrap = make('div', 'cfg-card-heading');
    if (heading) {
      headingWrap.appendChild(heading);
    } else {
      var fallbackH2 = make('h2', null, spec.title || formId);
      fallbackH2.id = formId + '-title';
      heading = fallbackH2;
      headingWrap.appendChild(fallbackH2);
    }
    headingWrap.appendChild(make('p', 'cfg-card-desc', spec.desc || ''));
    titleWrap.appendChild(iconWrap);
    titleWrap.appendChild(headingWrap);
    header.appendChild(titleWrap);

    var actions = make('div', 'cfg-card-actions');
    var saveState = make('span', 'cfg-save-state');
    saveState.setAttribute('data-cfg-save-state', '');
    actions.appendChild(saveState);
    if (reloadBtn) {
      reloadBtn.classList.add('cfg-reload');
      actions.appendChild(reloadBtn);
    }
    header.appendChild(actions);
    section.appendChild(header);

    if (badges.length) {
      var badgeRow = make('div', 'cfg-card-badges');
      badges.forEach(function (b) { badgeRow.appendChild(b); });
      section.appendChild(badgeRow);
    }
    if (activeGrid) section.appendChild(activeGrid);

    /* callout（静态文案，DOM 安全构建） */
    var calloutEl = null;
    if (spec.callout) {
      calloutEl = make('div', 'cfg-callout cfg-callout-' + (spec.callout.tone || 'info'));
      calloutEl.appendChild(icon(spec.callout.icon || 'info', 'cfg-callout-icon'));
      var coBody = make('div', 'cfg-callout-body');
      (spec.callout.parts || []).forEach(function (part) {
        if (typeof part === 'string') {
          coBody.appendChild(document.createTextNode(part));
        } else if (part && part.code !== undefined) {
          coBody.appendChild(make('code', null, part.code));
        } else if (part && part.text !== undefined) {
          coBody.appendChild(document.createTextNode(part.text));
        }
      });
      calloutEl.appendChild(coBody);
      form.appendChild(calloutEl);
    }

    var notesEl = null;
    if (notesFrag.childNodes.length) {
      notesEl = make('div', 'cfg-card-notes');
      notesEl.appendChild(notesFrag);
      form.appendChild(notesEl);
    }
    form.appendChild(groupsWrap);

    if (errorEl) form.appendChild(errorEl);

    var foot = make('div', 'cfg-card-foot');
    var footNote = make('span', 'cfg-foot-note');
    footNote.appendChild(icon('lock'));
    footNote.appendChild(document.createTextNode(spec.footNote || '保存后即时生效，并写入审计。'));
    foot.appendChild(footNote);
    if (actionsEl) {
      actionsEl.classList.add('cfg-form-actions');
      foot.appendChild(actionsEl);
    }
    form.appendChild(foot);
    section.appendChild(form);

    if (rawDetails) {
      var rawWrap = make('div', 'cfg-card-raw');
      rawWrap.appendChild(rawDetails);
      section.appendChild(rawWrap);
    }

    section.classList.add('cfg-card');
    section.setAttribute('data-cfg-form', formId);
    section.setAttribute('data-cfg-tab', tabDef.id);
    section.setAttribute('data-cfg-span', String(spec.span || 12));

    /* ---- 6. 登记并计算搜索文本 ---- */
    var saveBtn = form.querySelector('button[type="submit"]') || null;
    var reloadBtnNow = section.querySelector('[id$="-reload"]') || reloadBtn;
    var card = {
      formId: formId,
      form: form,
      section: section,
      spec: spec,
      tabId: tabDef.id,
      title: heading ? normalizeText(heading.textContent) : (spec.title || formId),
      saveState: saveState,
      saveBtn: saveBtn,
      reloadBtn: reloadBtnNow,
      haystack: '',
      fieldCount: 0
    };
    state.cards[formId] = card;

    /* 字段计数（排除隐藏的清除密钥 checkbox） */
    var count = 0;
    Array.prototype.forEach.call(form.querySelectorAll('input,select,textarea'), function (ctl) {
      if (ctl.closest('.model-key-clear')) return;
      count++;
    });
    card.fieldCount = count;

    /* 搜索索引：Tab/卡片/分组/字段标签/代码/提示与 tooltip 文本 */
    var bits = [tabDef.label, tabDef.desc, spec.title, spec.desc || '', spec.footNote || ''];
    if (notesEl) bits.push(notesEl.textContent || '');
    if (calloutEl) bits.push(calloutEl.textContent || '');
    spec.groups.forEach(function (g, gi) {
      bits.push(g.title || '', g.sub || '');
      if (groupHints[gi]) groupHints[gi].forEach(function (h) { bits.push(h.textContent || ''); });
    });
    switchHints.forEach(function (h) { bits.push(h.textContent || ''); });
    unitOrder.forEach(function (u) { bits.push(u.searchText || ''); });
    card.haystack = normalizeText(bits.join(' ')).toLowerCase();
    state.haystacks[formId] = card.haystack;

    /* ---- 7. 首次状态与监听 ---- */
    renderSaveState(card);
    syncSaveButton(formId);
    observeSaveButton(formId);
    observeReloadButton(formId);

    return section;
  }

  /* ======================================================================
   * 状态 / 保存按钮 / 监听
   * ==================================================================== */

  function renderSaveState(card) {
    if (!card || !card.saveState) return;
    var dirty = !!state.dirty[card.formId];
    card.saveState.replaceChildren(
      icon(dirty ? 'alert-triangle' : 'check'),
      document.createTextNode(dirty ? '未保存' : '已保存')
    );
    card.saveState.classList.toggle('is-dirty', dirty);
  }

  function refreshSwitches(form) {
    if (!form) return;
    Array.prototype.forEach.call(form.querySelectorAll('.cfg-switch-toggle input[type="checkbox"]'), function (input) {
      var row = input.closest('.cfg-switch-row');
      if (row) row.classList.toggle('is-on', !!input.checked);
    });
  }

  function syncSaveButton(formId) {
    var card = state.cards[formId];
    if (!card || !card.saveBtn) return;
    var btn = card.saveBtn;
    if (btn.getAttribute('aria-busy') === 'true' || btn.classList.contains('is-busy')) return;
    var dirty = !!state.dirty[formId];
    if (btn.disabled !== !dirty) btn.disabled = !dirty;
    if (btn.textContent !== '保存更改') btn.textContent = '保存更改';
    /* 只在值真正变化时才写 DOM：即使写入相同的 class / 属性也会触发 MutationObserver。 */
    if (!btn.classList.contains('cfg-save-btn')) btn.classList.add('cfg-save-btn');
    if (dirty) {
      if (!btn.classList.contains('btn-primary')) btn.classList.add('btn-primary');
      if (btn.classList.contains('btn-secondary')) btn.classList.remove('btn-secondary');
    } else {
      if (!btn.classList.contains('btn-secondary')) btn.classList.add('btn-secondary');
      if (btn.classList.contains('btn-primary')) btn.classList.remove('btn-primary');
    }
    if (!btn.hasAttribute('data-cfg-save')) btn.setAttribute('data-cfg-save', '');
  }

  function refreshCard(formId) {
    var card = state.cards[formId];
    if (!card) return;
    var dirty = !!state.dirty[formId];
    card.section.classList.toggle('is-dirty', dirty);
    renderSaveState(card);
    refreshSwitches(card.form);
    syncSaveButton(formId);
  }

  function updateTabAria(tab) {
    var btn = state.tabButtons[tab.id];
    if (!btn) return;
    var count = state.tabCounts[tab.id];
    if (count === undefined) count = state.tabCards[tab.id] ? state.tabCards[tab.id].length : 0;
    var dirty = tab.cards.some(function (fid) { return !!state.dirty[fid]; });
    btn.setAttribute('aria-label', tab.label + '，' + count + ' 个配置组' + (dirty ? '，有未保存修改' : ''));
  }

  function updateTabCount(tab, n) {
    state.tabCounts[tab.id] = n;
    var btn = state.tabButtons[tab.id];
    if (btn) {
      var elx = btn.querySelector('.cfg-tab-count');
      if (elx) elx.textContent = String(n);
    }
    updateTabAria(tab);
  }

  function updateDirtyUI() {
    var count = 0;
    state.formOrder.forEach(function (fid) {
      if (state.dirty[fid]) count++;
      refreshCard(fid);
    });
    state.dirtyCount = count;
    TABS.forEach(function (tab) {
      var btn = state.tabButtons[tab.id];
      if (!btn) return;
      var dirty = tab.cards.some(function (fid) { return !!state.dirty[fid]; });
      btn.classList.toggle('has-dirty', dirty);
      updateTabAria(tab);
    });
    if (state.floatingEl) {
      if (count > 0) {
        var textEl = state.floatingEl.querySelector('.cfg-floating-text');
        if (textEl) textEl.textContent = count + ' 个配置组未保存 · 查看';
        state.floatingEl.setAttribute('aria-label', count + ' 个配置组未保存，查看第一个未保存的配置组');
        state.floatingEl.hidden = false;
      } else {
        state.floatingEl.hidden = true;
      }
    }
  }

  function markDirty(formId) {
    if (!state.cards[formId]) return;
    if (state.dirty[formId]) return;
    state.dirty[formId] = true;
    updateDirtyUI();
  }

  function clearDirtyInternal(formId) {
    var was = !!state.dirty[formId];
    if (was) delete state.dirty[formId];
    if (was) updateDirtyUI();
    else refreshCard(formId);
  }

  function observeSaveButton(formId) {
    var card = state.cards[formId];
    if (!card || !card.saveBtn || typeof MutationObserver === 'undefined') return;
    var btn = card.saveBtn;
    var observeOpts = {
      attributes: true,
      attributeFilter: ['disabled', 'aria-busy', 'class', 'data-idle-text'],
      childList: true,
      characterData: true,
      subtree: true
    };
    var observer = new MutationObserver(function () {
      /* 先断开再同步，避免自身写 DOM 再次触发回调形成微任务死循环。 */
      observer.disconnect();
      try {
        var busy = btn.getAttribute('aria-busy') === 'true';
        if (busy) {
          if (!state.busy[formId]) {
            state.busy[formId] = true;
            state.busyWasDirty[formId] = !!state.dirty[formId];
          }
          return;
        }
        if (state.busy[formId]) {
          state.busy[formId] = false;
          handleSaveBusyEnd(formId);
        }
        syncSaveButton(formId);
      } finally {
        observer.observe(btn, observeOpts);
      }
    });
    observer.observe(btn, observeOpts);
    card.saveObserver = observer;
  }

  function handleSaveBusyEnd(formId) {
    var card = state.cards[formId];
    if (!card) return;
    var wasDirty = !!state.busyWasDirty[formId];
    state.busyWasDirty[formId] = false;
    if (!wasDirty || !state.dirty[formId]) return;
    /* 兜底：若 admin.js 未调用 markSaved，但保存按钮已结束忙碌、无错误且提示已保存，则清除 dirty。 */
    var errEl = card.spec.errorId ? byId(card.spec.errorId) : null;
    var errText = errEl && !errEl.hidden ? normalizeText(errEl.textContent) : '';
    var noteEl = card.spec.noteId ? byId(card.spec.noteId) : null;
    var noteText = noteEl ? normalizeText(noteEl.textContent) : '';
    if (!errText && /已保存/.test(noteText)) {
      delete state.dirty[formId];
      updateDirtyUI();
    }
  }

  function observeReloadButton(formId) {
    var card = state.cards[formId];
    if (!card || !card.reloadBtn || typeof MutationObserver === 'undefined') return;
    var btn = card.reloadBtn;
    var observeOpts = {
      attributes: true,
      attributeFilter: ['disabled', 'aria-busy', 'class'],
      childList: true,
      characterData: true,
      subtree: true
    };
    var observer = new MutationObserver(function () {
      observer.disconnect();
      try {
        var busy = btn.getAttribute('aria-busy') === 'true';
        if (busy) { state.reloadBusy[formId] = true; return; }
        if (state.reloadBusy[formId]) {
          state.reloadBusy[formId] = false;
          if (state.pendingReload[formId]) {
            state.pendingReload[formId] = false;
            delete state.dirty[formId];
            updateDirtyUI();
            refreshCard(formId);
          }
        }
      } finally {
        observer.observe(btn, observeOpts);
      }
    });
    observer.observe(btn, observeOpts);
    card.reloadObserver = observer;
  }

  /* ======================================================================
   * Tab / 搜索
   * ==================================================================== */

  function tabExists(id) {
    for (var i = 0; i < TABS.length; i++) if (TABS[i].id === id) return true;
    return false;
  }

  function normalizeTabId(input) {
    if (input === undefined || input === null) return null;
    var raw = normalizeText(input);
    if (!raw) return null;
    if (tabExists(raw)) return raw;
    var key = raw.toLowerCase();
    if (tabExists(key)) return key;
    if (TAB_ALIASES[key] && tabExists(TAB_ALIASES[key])) return TAB_ALIASES[key];
    return null;
  }

  function readStoredTab() {
    try {
      var raw = window.sessionStorage.getItem(STORAGE_KEY);
      return normalizeTabId(raw);
    } catch (e) { return null; }
  }

  function storeTab(id) {
    try { window.sessionStorage.setItem(STORAGE_KEY, id); } catch (e) { /* ignore */ }
  }

  function updateTabsUI() {
    TABS.forEach(function (tab) {
      var btn = state.tabButtons[tab.id];
      var panelEl = state.tabPanels[tab.id];
      var active = tab.id === state.tab;
      if (btn) {
        btn.classList.toggle('is-active', active);
        btn.setAttribute('aria-selected', active ? 'true' : 'false');
        btn.tabIndex = active ? 0 : -1;
        updateTabAria(tab);
      }
      if (panelEl) panelEl.hidden = !active;
    });
  }

  function setTabInternal(id, opts) {
    if (!id || !tabExists(id)) return false;
    var changed = state.tab !== id;
    state.tab = id;
    if (!opts || opts.persist !== false) storeTab(id);
    if (changed) hideTip();
    updateTabsUI();
    return true;
  }

  function hasAnyHit() {
    if (!state.searchQuery) return false;
    var total = 0;
    TABS.forEach(function (tab) {
      if (tabExists(tab.id) && (state.tabCounts[tab.id] || 0) > 0) total += state.tabCounts[tab.id];
    });
    return total > 0;
  }

  function tabHasHits(id) {
    return (state.tabCounts[id] || 0) > 0;
  }

  function firstHitTab() {
    for (var i = 0; i < TABS.length; i++) {
      if ((state.tabCounts[TABS[i].id] || 0) > 0) return TABS[i].id;
    }
    return null;
  }

  function setTab(id) {
    var target = normalizeTabId(id);
    if (!target) return false;
    if (state.searchQuery && hasAnyHit() && !tabHasHits(target)) {
      var first = firstHitTab();
      if (first) target = first;
    }
    setTabInternal(target, { persist: true });
    return target;
  }

  function focusTabButton(id) {
    var btn = state.tabButtons[id];
    if (btn && typeof btn.focus === 'function') {
      try { btn.focus(); } catch (e) { /* ignore */ }
    }
  }

  function visibleTabIds() {
    if (state.searchQuery && hasAnyHit()) {
      return TABS.filter(function (tab) { return (state.tabCounts[tab.id] || 0) > 0; }).map(function (tab) { return tab.id; });
    }
    return TABS.map(function (tab) { return tab.id; });
  }

  function applySearch() {
    var input = state.searchInput;
    if (!input) return;
    var raw = input.value || '';
    var q = normalizeText(raw).toLowerCase();
    var terms = q ? q.split(' ') : [];
    state.searchQuery = q;
    if (state.searchWrap) state.searchWrap.classList.toggle('has-value', raw.length > 0);
    hideTip();

    var total = 0;
    var firstHit = null;
    var counts = {};
    TABS.forEach(function (tab) {
      var matched = 0;
      tab.cards.forEach(function (fid) {
        var card = state.cards[fid];
        if (!card) return;
        var hay = state.haystacks[fid] || '';
        var hit = !terms.length || terms.every(function (term) { return hay.indexOf(term) !== -1; });
        card.section.classList.toggle('is-hidden', !hit);
        if (hit) matched++;
      });
      counts[tab.id] = matched;
      if (terms.length && matched === 0) { /* no hit in this tab */ }
      else if (terms.length && !firstHit && matched > 0) firstHit = tab.id;
      total += matched;
    });
    TABS.forEach(function (tab) {
      var totalInTab = state.tabCards[tab.id] ? state.tabCards[tab.id].length : tab.cards.length;
      updateTabCount(tab, terms.length ? counts[tab.id] : totalInTab);
    });

    var any = total > 0;
    if (state.emptyEl) state.emptyEl.hidden = !terms.length || any;
    if (terms.length && any) {
      if ((counts[state.tab] || 0) === 0 && firstHit) setTabInternal(firstHit, { persist: true });
    }
    if (state.statusEl) {
      state.statusEl.textContent = terms.length ? (any ? '找到 ' + total + ' 个配置组' : '没有匹配的配置项') : '';
    }
  }

  function clearSearch(opts) {
    var input = state.searchInput;
    if (input) input.value = '';
    state.searchQuery = '';
    if (state.searchWrap) state.searchWrap.classList.remove('has-value');
    applySearch();
    if (opts && opts.focus && input) {
      try { input.focus(); } catch (e) { /* ignore */ }
    }
  }

  function handleEscape(ev) {
    var hadTip = !!state.activeTip;
    hideTip();
    var search = state.searchInput;
    var focused = !!(search && document.activeElement === search);
    var editable = isEditableTarget(ev && ev.target);
    var did = false;
    if (search && (focused || (search.value && !editable))) {
      if (search.value) { search.value = ''; applySearch(); did = true; }
      if (focused) { try { search.blur(); } catch (e) { /* ignore */ } did = true; }
    }
    if (did && ev) { ev.preventDefault(); }
    return did || hadTip;
  }

  /* ======================================================================
   * 浮动未保存按钮 / 跳转
   * ==================================================================== */

  function firstDirtyFormId() {
    for (var i = 0; i < state.formOrder.length; i++) {
      if (state.dirty[state.formOrder[i]]) return state.formOrder[i];
    }
    return null;
  }

  function jumpToFirstDirty() {
    var fid = firstDirtyFormId();
    if (!fid) return;
    var card = state.cards[fid];
    if (!card) return;
    if (state.searchQuery) clearSearch();
    setTabInternal(card.tabId, { persist: true });
    var behavior = prefersReducedMotion() ? 'auto' : 'smooth';
    var doScroll = function () {
      try { card.section.scrollIntoView({ behavior: behavior, block: 'start' }); }
      catch (e) { card.section.scrollIntoView(); }
    };
    if (typeof window.requestAnimationFrame === 'function') window.requestAnimationFrame(doScroll);
    else window.setTimeout(doScroll, 0);
  }

  /* ======================================================================
   * 守卫
   * ==================================================================== */

  function onBeforeUnload(ev) {
    if (state.dirtyCount > 0) {
      ev.preventDefault();
      ev.returnValue = '';
      return '';
    }
  }

  function onNavClickCapture(ev) {
    var panel = byId('panel-config');
    if (!panel || panel.hidden) return;
    var target = ev.target;
    if (!target || !target.closest) return;
    var nav = target.closest('.nav-link');
    if (!nav) return;
    var isConfigLink = nav.getAttribute('data-tab') === 'config' || nav.getAttribute('href') === '#config';
    if (isConfigLink) return;
    if (state.dirtyCount <= 0) return;
    var ok = true;
    try {
      ok = window.confirm('当前有 ' + state.dirtyCount + ' 个配置组未保存，确定离开配置页吗？未保存的修改将保留在本页，但不会写入服务端。');
    } catch (e) { ok = true; }
    if (!ok) {
      ev.preventDefault();
      ev.stopImmediatePropagation();
      ev.stopPropagation();
    }
  }

  function onPanelClickCapture(ev) {
    var panel = byId('panel-config');
    if (!panel) return;
    var target = ev.target;
    if (!target || !target.closest) return;

    var reload = target.closest('[id$="-reload"]');
    if (reload && panel.contains(reload)) {
      var cardEl = reload.closest('.cfg-card');
      var fid = cardEl ? cardEl.getAttribute('data-cfg-form') : null;
      var card = fid ? state.cards[fid] : null;
      if (!card) return;
      if (state.dirty[fid]) {
        var ok = true;
        try {
          ok = window.confirm('放弃「' + card.title + '」的未保存修改并重新读取？');
        } catch (e) { ok = true; }
        if (!ok) {
          state.pendingReload[fid] = false;
          ev.preventDefault();
          ev.stopImmediatePropagation();
          ev.stopPropagation();
          return;
        }
        delete state.dirty[fid];
        updateDirtyUI();
      }
      state.pendingReload[fid] = true;
      return;
    }

    if (target.closest('#wiki-plan-delete')) state.deleteRequested = true;
  }

  function onPanelClick(ev) {
    var panel = byId('panel-config');
    if (!panel) return;
    var target = ev.target;
    if (!target || !target.closest) return;

    var tabBtn = target.closest('.cfg-tab');
    if (tabBtn && panel.contains(tabBtn)) {
      var requested = tabBtn.getAttribute('data-config-tab');
      var actual = setTab(requested);
      if (actual && actual !== requested) focusTabButton(actual);
      return;
    }

    if (target.closest('.cfg-search-clear')) {
      clearSearch({ focus: true });
      return;
    }

    if (target.closest('.cfg-floating-dirty')) {
      jumpToFirstDirty();
      return;
    }
  }

  function onPanelInput(ev) {
    var target = ev.target;
    if (!target || target === state.searchInput) return;
    if (target.id === 'wiki-plan-pick') return;
    if (!target.closest) return;
    var form = target.closest('form');
    if (!form || !form.id || !state.cards[form.id]) return;
    markDirty(form.id);
  }

  function onPanelChange(ev) {
    var target = ev.target;
    if (!target) return;
    if (target.id === 'wiki-plan-pick') {
      /* 选择已有计划：切换载入表单内容，不标 dirty，并清除当前 dirty。 */
      if (state.dirty['wiki-plan-form']) {
        delete state.dirty['wiki-plan-form'];
        updateDirtyUI();
      }
      var wikiCard = state.cards['wiki-plan-form'];
      if (wikiCard) refreshSwitches(wikiCard.form);
      return;
    }
    if (!target.closest) return;
    var form = target.closest('form');
    if (!form || !form.id || !state.cards[form.id]) return;
    var row = target.closest ? target.closest('.cfg-switch-row') : null;
    if (row && target.type === 'checkbox') row.classList.toggle('is-on', !!target.checked);
    markDirty(form.id);
  }

  function onTabListKeydown(ev) {
    var target = ev.target;
    if (!target || !target.closest) return;
    var tabBtn = target.closest('.cfg-tab');
    if (!tabBtn) return;
    var key = ev.key;
    if (key !== 'ArrowRight' && key !== 'ArrowLeft' && key !== 'Home' && key !== 'End') return;
    var ids = visibleTabIds();
    if (!ids.length) return;
    ev.preventDefault();
    var currentId = tabBtn.getAttribute('data-config-tab');
    var idx = ids.indexOf(currentId);
    var nextIdx = 0;
    if (key === 'Home') nextIdx = 0;
    else if (key === 'End') nextIdx = ids.length - 1;
    else if (idx === -1) nextIdx = 0;
    else nextIdx = (idx + (key === 'ArrowRight' ? 1 : -1) + ids.length) % ids.length;
    var nextId = ids[nextIdx];
    setTabInternal(nextId, { persist: true });
    focusTabButton(nextId);
  }

  function onDocumentKeydown(ev) {
    if (ev.defaultPrevented) return;
    var key = ev.key;
    if (key === 'Escape') {
      handleEscape(ev);
      return;
    }
    if (key === '/' && !isEditableTarget(ev.target)) {
      var panel = byId('panel-config');
      if (!panel || panel.hidden || !panel.offsetParent) return;
      var input = state.searchInput;
      if (!input) return;
      ev.preventDefault();
      try { input.focus(); input.select(); } catch (e) { /* ignore */ }
    }
  }

  function onDocumentClick(ev) {
    var target = ev.target;
    if (!target || !target.closest) return;
    var elx = target.closest('[data-config-tab]');
    if (!elx || elx.closest('#panel-config')) return;
    if (elx.tagName !== 'A' && elx.tagName !== 'BUTTON') return;
    ev.preventDefault();
    gotoConfigTab(elx.getAttribute('data-config-tab'));
  }

  function onDocumentPointerDown(ev) {
    var target = ev.target;
    if (target && target.closest && target.closest('.cfg-tip')) return;
    hideTip();
  }

  function onWindowScroll() {
    if (state.activeTip && Date.now() < state.suppressScrollUntil) {
      positionTip(state.activeTip.btn, state.activeTip.pop);
      return;
    }
    hideTip();
  }

  function onWindowResize() {
    hideTip();
    updateStickyMetrics();
  }

  /* ======================================================================
   * 搜索 / 骨架构建
   * ==================================================================== */

  function buildToolbar() {
    var toolbar = make('div', 'cfg-toolbar');
    var tabList = make('div', 'cfg-tabs');
    tabList.setAttribute('role', 'tablist');
    tabList.setAttribute('aria-label', '配置分区');
    tabList.setAttribute('aria-orientation', 'horizontal');
    state.tabList = tabList;

    TABS.forEach(function (tab) {
      var btn = make('button', 'cfg-tab');
      btn.type = 'button';
      btn.id = 'cfg-tab-' + tab.id;
      btn.setAttribute('role', 'tab');
      btn.setAttribute('data-config-tab', tab.id);
      btn.setAttribute('aria-controls', 'cfg-panel-' + tab.id);
      btn.setAttribute('aria-selected', 'false');
      btn.setAttribute('tabindex', '-1');
      btn.appendChild(icon(tab.icon));
      btn.appendChild(make('span', 'cfg-tab-label', tab.label));
      var dot = make('span', 'cfg-tab-dirty');
      dot.setAttribute('aria-hidden', 'true');
      btn.appendChild(dot);
      btn.appendChild(make('span', 'cfg-tab-count', '0'));
      state.tabButtons[tab.id] = btn;
      tabList.appendChild(btn);
    });

    tabList.addEventListener('keydown', onTabListKeydown);
    tabList.addEventListener('click', function (ev) {
      var btn = ev.target && ev.target.closest ? ev.target.closest('.cfg-tab') : null;
      if (!btn) return;
      var requested = btn.getAttribute('data-config-tab');
      var actual = setTab(requested);
      if (actual && actual !== requested) focusTabButton(actual);
    });

    toolbar.appendChild(tabList);

    var searchWrap = make('div', 'cfg-search');
    searchWrap.appendChild(icon('search', 'cfg-search-icon'));
    var input = make('input', 'cfg-search-input');
    input.id = 'config-search';
    input.type = 'search';
    input.setAttribute('placeholder', '搜索配置项 / 字段代码…');
    input.setAttribute('aria-label', '搜索配置项或字段代码');
    input.setAttribute('autocomplete', 'off');
    input.setAttribute('spellcheck', 'false');
    input.setAttribute('enterkeyhint', 'search');
    searchWrap.appendChild(input);
    searchWrap.appendChild(make('kbd', null, '/'));
    var clearBtn = make('button', 'cfg-search-clear');
    clearBtn.type = 'button';
    clearBtn.setAttribute('aria-label', '清空搜索');
    var clearGlyph = make('span', 'cfg-search-clear-glyph', '×');
    clearGlyph.setAttribute('aria-hidden', 'true');
    clearBtn.appendChild(clearGlyph);
    searchWrap.appendChild(clearBtn);
    toolbar.appendChild(searchWrap);

    var status = make('span', 'cfg-sr-only');
    status.id = 'cfg-search-status';
    status.setAttribute('role', 'status');
    status.setAttribute('aria-live', 'polite');
    toolbar.appendChild(status);
    state.statusEl = status;

    state.toolbarEl = toolbar;
    state.searchWrap = searchWrap;
    state.searchInput = input;

    input.addEventListener('input', applySearch);
    input.addEventListener('search', applySearch);
    input.addEventListener('keydown', function (ev) {
      if (ev.key === 'Escape') {
        ev.preventDefault();
        ev.stopPropagation();
        handleEscape(ev);
      }
    });

    return toolbar;
  }

  function buildEmptyState() {
    var empty = make('div', 'cfg-empty');
    empty.id = 'cfg-search-empty';
    empty.hidden = true;
    empty.appendChild(make('strong', null, '没有匹配的配置项'));
    empty.appendChild(make('p', null, '试试字段代码（如 backup_keep）或更短的关键词。'));
    state.emptyEl = empty;
    return empty;
  }

  function buildFloatingDirty() {
    var btn = make('button', 'cfg-floating-dirty');
    btn.type = 'button';
    btn.hidden = true;
    btn.appendChild(icon('alert-triangle'));
    btn.appendChild(make('span', 'cfg-floating-text', '0 个配置组未保存 · 查看'));
    state.floatingEl = btn;
    return btn;
  }

  function buildTabPanels() {
    var frag = document.createDocumentFragment();
    TABS.forEach(function (tab) {
      var panelEl = make('section', 'cfg-tab-panel');
      panelEl.id = 'cfg-panel-' + tab.id;
      panelEl.setAttribute('role', 'tabpanel');
      panelEl.setAttribute('aria-labelledby', 'cfg-tab-' + tab.id);
      panelEl.setAttribute('data-cfg-panel', tab.id);
      panelEl.hidden = true;
      var grid = make('div', 'cfg-grid');
      grid.setAttribute('data-cfg-grid', tab.id);
      panelEl.appendChild(grid);
      state.tabPanels[tab.id] = panelEl;
      state.tabCards[tab.id] = [];
      frag.appendChild(panelEl);
    });
    return frag;
  }

  function fillTabIntros() {
    TABS.forEach(function (tab) {
      var panelEl = state.tabPanels[tab.id];
      if (!panelEl) return;
      var cards = state.tabCards[tab.id] || [];
      var fieldCount = 0;
      cards.forEach(function (fid) {
        var card = state.cards[fid];
        if (card) fieldCount += card.fieldCount;
      });
      var intro = make('div', 'cfg-tab-intro');
      var left = make('div', 'cfg-tab-intro-main');
      left.appendChild(make('h2', null, tab.label));
      left.appendChild(make('p', null, tab.desc));
      intro.appendChild(left);
      var meta = make('div', 'cfg-tab-meta');
      meta.appendChild(make('span', null, cards.length + ' 个配置组'));
      meta.appendChild(make('span', 'cfg-dot-sep'));
      meta.appendChild(make('span', null, fieldCount + ' 个字段'));
      meta.appendChild(make('span', 'cfg-dot-sep'));
      meta.appendChild(make('span', null, '独立保存 · 保存即写审计'));
      intro.appendChild(meta);
      panelEl.insertBefore(intro, panelEl.firstChild);
    });
  }

  function buildAll() {
    var panel = byId('panel-config');
    if (!panel) return false;

    var pageHead = directChildren(panel, '.panel-head')[0] || null;

    /* 先建 Tab 面板骨架（detached） */
    var panelsFrag = buildTabPanels();
    var toolbar = buildToolbar();
    var empty = buildEmptyState();
    var floating = buildFloatingDirty();

    /* 逐卡片重组；卡片 section 会被移入对应 Tab 的 grid */
    TABS.forEach(function (tab) {
      tab.cards.forEach(function (fid) {
        if (!CARD_SPECS[fid] || !byId(fid)) return;
        var cardEl = buildCard(fid, tab);
        if (!cardEl) return;
        var grid = state.tabPanels[tab.id].querySelector('.cfg-grid');
        if (grid) grid.appendChild(cardEl);
        state.tabCards[tab.id].push(fid);
        state.formOrder.push(fid);
        state.tabCounts[tab.id] = (state.tabCounts[tab.id] || 0) + 1;
      });
    });

    /* 清理旧布局：移除旧的 grid-2 / eyebrow 等空壳，仅保留页头 */
    Array.prototype.slice.call(panel.children).forEach(function (child) {
      if (child !== pageHead) panel.removeChild(child);
    });
    panel.appendChild(toolbar);
    panel.appendChild(panelsFrag);
    panel.appendChild(empty);
    panel.appendChild(floating);

    fillTabIntros();

    /* 初始化搜索状态、Tab 与卡片计数 */
    state.tabList = state.tabList || toolbar.querySelector('.cfg-tabs');
    var stored = readStoredTab();
    var initial = stored || DEFAULT_TAB;
    if (!tabExists(initial)) initial = DEFAULT_TAB;
    state.tab = initial;
    TABS.forEach(function (tab) {
      var total = state.tabCards[tab.id] ? state.tabCards[tab.id].length : 0;
      state.tabCounts[tab.id] = total;
      updateTabCount(tab, total);
    });
    updateTabsUI();
    applySearch();

    /* 初始 dirty UI（clean） */
    updateDirtyUI();

    /* Wiki 计划删除兜底：raw 更新后表单被重置为空域则清 dirty */
    var raw = byId('wiki-plans-raw');
    if (raw && typeof MutationObserver !== 'undefined') {
      var rawOpts = { childList: true, characterData: true, subtree: true };
      var rawObs = new MutationObserver(function () {
        rawObs.disconnect();
        try {
          if (!state.deleteRequested) return;
          var dom = byId('wiki-plan-domain');
          var pick = byId('wiki-plan-pick');
          if (dom && dom.value === '' && (!pick || pick.value === '')) {
            state.deleteRequested = false;
            if (state.dirty['wiki-plan-form']) {
              delete state.dirty['wiki-plan-form'];
              updateDirtyUI();
            }
          }
        } finally {
          rawObs.observe(raw, rawOpts);
        }
      });
      rawObs.observe(raw, rawOpts);
    }

    return true;
  }

  /* ======================================================================
   * 粘性定位度量 / 事件绑定
   * ==================================================================== */

  function updateStickyMetrics() {
    var panel = byId('panel-config');
    if (!panel) return;
    var topbar = document.querySelector('.topbar');
    var h = 62;
    if (topbar) {
      var rect = topbar.getBoundingClientRect();
      if (rect.height > 0) h = Math.round(rect.height);
      else if (topbar.offsetHeight > 0) h = Math.round(topbar.offsetHeight);
    }
    panel.style.setProperty('--cfg-sticky-top', h + 'px');
    if (state.toolbarEl) {
      var th = Math.round(state.toolbarEl.getBoundingClientRect().height);
      if (th > 0) panel.style.setProperty('--cfg-toolbar-h', th + 'px');
    }
  }

  function setupStickyMetrics() {
    updateStickyMetrics();
    if (typeof ResizeObserver !== 'undefined') {
      try {
        var topbar = document.querySelector('.topbar');
        if (topbar) new ResizeObserver(updateStickyMetrics).observe(topbar);
        if (state.toolbarEl) new ResizeObserver(updateStickyMetrics).observe(state.toolbarEl);
      } catch (e) { /* ignore */ }
    }
  }

  function bindEvents() {
    var panel = byId('panel-config');
    if (!panel) return;
    panel.addEventListener('click', onPanelClickCapture, true);
    panel.addEventListener('click', onPanelClick, false);
    panel.addEventListener('input', onPanelInput, false);
    panel.addEventListener('change', onPanelChange, false);

    document.addEventListener('click', onNavClickCapture, true);
    document.addEventListener('click', onDocumentClick, false);
    document.addEventListener('keydown', onDocumentKeydown, false);
    document.addEventListener('pointerdown', onDocumentPointerDown, true);
    window.addEventListener('scroll', onWindowScroll, true);
    window.addEventListener('resize', onWindowResize, { passive: true });
    window.addEventListener('beforeunload', onBeforeUnload);
  }

  /* ======================================================================
   * 公共 API
   * ==================================================================== */

  function init() {
    if (state.initialized) return;
    var panel = byId('panel-config');
    if (!panel) return;
    try {
      var ok = buildAll();
      if (!ok) return;
      state.initialized = true;
      bindEvents();
      setupStickyMetrics();
    } catch (err) {
      logWarn('配置页增强初始化失败，已保留原有表单布局', err && err.message ? err.message : String(err));
    }
  }

  function reset() {
    if (!state.initialized) return;
    hideTip();
    state.deleteRequested = false;
    Object.keys(state.dirty).forEach(function (fid) { delete state.dirty[fid]; });
    Object.keys(state.pendingReload).forEach(function (fid) { delete state.pendingReload[fid]; });
    Object.keys(state.busy).forEach(function (fid) { delete state.busy[fid]; });
    Object.keys(state.busyWasDirty).forEach(function (fid) { delete state.busyWasDirty[fid]; });
    Object.keys(state.reloadBusy).forEach(function (fid) { delete state.reloadBusy[fid]; });
    clearSearch();
    updateDirtyUI();
  }

  function markSaved(formId) {
    if (!state.initialized || !state.cards[formId]) return;
    delete state.dirty[formId];
    state.pendingReload[formId] = false;
    state.busyWasDirty[formId] = false;
    updateDirtyUI();
  }

  function markLoaded(formId) {
    if (!state.initialized || !state.cards[formId]) return;
    delete state.dirty[formId];
    state.pendingReload[formId] = false;
    state.busyWasDirty[formId] = false;
    updateDirtyUI();
  }

  function getTab() {
    return state.tab;
  }

  function gotoConfigTab(tabId) {
    var target = normalizeTabId(tabId);
    if (!target) return false;
    if (state.searchQuery) clearSearch();
    if (state.searchQuery && hasAnyHit() && !tabHasHits(target)) {
      var first = firstHitTab();
      if (first) target = first;
    }
    setTabInternal(target, { persist: true });
    var admin = window.SeanAdmin;
    var activated = false;
    if (admin && typeof admin.activateTab === 'function') {
      try {
        admin.activateTab('config', { updateHash: true, scroll: false });
        activated = true;
      } catch (e) { activated = false; }
    }
    if (!activated) {
      var panel = byId('panel-config');
      if (panel) panel.hidden = false;
      if (window.location.hash !== '#config') {
        try { window.location.hash = '#config'; } catch (e) { /* ignore */ }
      }
    }
    try { window.scrollTo({ top: 0, behavior: 'auto' }); } catch (e) { try { window.scrollTo(0, 0); } catch (e2) { /* ignore */ } }
    return true;
  }

  window.SeanConfigUI = {
    init: init,
    reset: reset,
    markSaved: markSaved,
    markLoaded: markLoaded,
    setTab: setTab,
    gotoConfigTab: gotoConfigTab,
    getTab: getTab
  };
})();
