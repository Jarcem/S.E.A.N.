package web

import (
	"strings"
	"testing"
)

// TestAdminUpdateLinkUsesSafeLink guards the monitor's update notice. el()
// intentionally drops raw href/src attributes and external links must go
// through safeLink(); building the Release link with el("a", {href: ...})
// silently produced an anchor without a destination.
func TestAdminUpdateLinkUsesSafeLink(t *testing.T) {
	raw, err := Assets.ReadFile("admin.js")
	if err != nil {
		t.Fatalf("read admin.js: %v", err)
	}
	js := string(raw)

	const want = "safeLink(update.latest_url, '查看 Release')"
	if !strings.Contains(js, want) {
		t.Fatalf("update notice must build its Release link with %s", want)
	}
	if strings.Contains(js, "el('a', { class: 'text-link', href:") {
		t.Fatal("el() ignores href attributes; anchor links must be built with safeLink()")
	}
}

// TestAdminM11APanelsWired guards the M1.1-A WebUI additions so a refactor
// cannot silently drop the archive config form, structured-claim inputs,
// knowledge version rollback, error-citation review form, or admin feedback
// panel wiring.
func TestAdminM11APanelsWired(t *testing.T) {
	htmlRaw, err := Assets.ReadFile("admin.html")
	if err != nil {
		t.Fatalf("read admin.html: %v", err)
	}
	jsRaw, err := Assets.ReadFile("admin.js")
	if err != nil {
		t.Fatalf("read admin.js: %v", err)
	}
	html := string(htmlRaw)
	js := string(jsRaw)

	for _, id := range []string{
		"archive-form", "archive-backend", "archive-oss-endpoint",
		"archive-oss-bucket", "archive-oss-region", "archive-oss-access-key-id",
		"archive-oss-access-key-secret",
		"knowledge-claim-key", "knowledge-claim-value", "knowledge-include-expired",
	} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("admin.html missing element id %q", id)
		}
	}
	for _, needle := range []string{
		"'/api/config/archive'", "loadDesignGroup('archive')",
		"/api/admin/knowledge/' + encodeURIComponent(kId) + '/rollback'",
		"/api/admin/knowledge/' + encodeURIComponent(key) + '/versions'",
		"/api/admin/error-citation/reviews", "monitor-error-citation",
		"monitor-feedback-arms", "knowledge-conflict-recheck",
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("admin.js missing M1.1-A hook %q", needle)
		}
	}
}

// TestAdminStorageGovernanceWired guards the storage-growth remediation WebUI
// additions: the R-12 operations form fields (including the scheduler run
// history checkbox), the global embedding status banner backed by
// GET /api/admin/system-status, and the monitor system/storage cards.
func TestAdminStorageGovernanceWired(t *testing.T) {
	htmlRaw, err := Assets.ReadFile("admin.html")
	if err != nil {
		t.Fatalf("read admin.html: %v", err)
	}
	jsRaw, err := Assets.ReadFile("admin.js")
	if err != nil {
		t.Fatalf("read admin.js: %v", err)
	}
	cssRaw, err := Assets.ReadFile("admin.css")
	if err != nil {
		t.Fatalf("read admin.css: %v", err)
	}
	html := string(htmlRaw)
	js := string(jsRaw)
	css := string(cssRaw)

	for _, id := range []string{
		"ops-backup-max-total", "ops-scheduler-retention", "ops-scheduler-run-history",
		"ops-scheduler-run-retention", "ops-vector-maint-interval",
		"ops-vector-version-retention", "ops-vector-maint-wait",
		"system-status-banner", "system-status-badge", "system-status-models",
		"system-status-progress", "system-status-error", "system-status-action",
	} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Errorf("admin.html missing element id %q", id)
		}
	}

	for _, needle := range []string{
		"{ key: 'backup_max_total_mb', id: 'ops-backup-max-total', int: true, default: 0, zeroOrRange: [64, 102400] }",
		"{ key: 'scheduler_retention_days', id: 'ops-scheduler-retention', int: true, default: 7, min: 1, max: 365 }",
		"{ key: 'scheduler_run_history_enabled', id: 'ops-scheduler-run-history', type: 'checkbox', default: true }",
		"{ key: 'scheduler_run_retention_days', id: 'ops-scheduler-run-retention', int: true, default: 7, min: 1, max: 365 }",
		"{ key: 'vector_maintenance_interval_hours', id: 'ops-vector-maint-interval', int: true, default: 1, min: 1, max: 168 }",
		"{ key: 'vector_version_retention_hours', id: 'ops-vector-version-retention', int: true, default: 1, min: 1, max: 720 }",
		"{ key: 'vector_maintenance_wait_seconds', id: 'ops-vector-maint-wait', int: true, default: 30, min: 5, max: 600 }",
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("admin.js missing operations designGroup field %s", needle)
		}
	}

	for _, needle := range []string{
		"'/api/admin/system-status'",
		"renderSystemStatusBanner",
		"refreshSystemStatus",
		"startSystemStatusPolling",
		"system-status-banner",
		"'monitor-system'",
		"'monitor-storage'",
		"'monitor-recent-runs'",
		"renderMonitorSystem(m)",
		"renderMonitorStorage(m)",
		"monitor.system.index",
		"storage.scheduler.recent_runs",
		"pending_chains",
		"recent_runs",
		"terminal_rows",
		"last_maintenance",
		"fts_ready",
		"max_total_mb",
		"last_success_at",
		"freelist_bytes",
		"deleted_rows",
		"small_fragments",
		"last_reconcile_at",
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("admin.js missing storage/system hook %q", needle)
		}
	}

	for _, sel := range []string{".system-status-banner", "#monitor-system", "#monitor-storage", ".monitor-chip"} {
		if !strings.Contains(css, sel) {
			t.Errorf("admin.css missing style hook %q", sel)
		}
	}
}

// TestAdminConsoleRedesignWired guards the 2026-12-31 admin console layout
// redesign: the monitor is rendered by admin-monitor.js (12 KPIs, 8 quality
// rings, storage/gate cards, full-width recent runs and error-citation review),
// and the configuration page is reorganized by admin-config.js into 5 tabs
// with search, dirty tracking, tooltips and unsaved-change guards while keeping
// the 13 existing forms and their handlers untouched.
func TestAdminConsoleRedesignWired(t *testing.T) {
	html := readAsset(t, "admin.html")
	js := readAsset(t, "admin.js")
	monitor := readAsset(t, "admin-monitor.js")
	config := readAsset(t, "admin-config.js")
	consoleCSS := readAsset(t, "admin-console.css")
	configCSS := readAsset(t, "admin-config.css")

	// The shell must load the redesign modules before admin.js and never use
	// inline style attributes (CSP style-src 'self').
	for _, asset := range []string{
		`href="./admin-console.css"`, `href="./admin-config.css"`,
		`src="./admin-monitor.js"`, `src="./admin-config.js"`, `src="./admin.js"`,
		`class="icon-sprite"`, `id="monitor-head-pill"`,
	} {
		if !strings.Contains(html, asset) {
			t.Errorf("admin.html missing redesign asset/hook %q", asset)
		}
	}
	if strings.Contains(html, `style="`) {
		t.Error("admin.html must not contain inline style attributes under CSP style-src 'self'")
	}
	monitorAt := strings.Index(html, `src="./admin-monitor.js"`)
	configAt := strings.Index(html, `src="./admin-config.js"`)
	adminAt := strings.Index(html, `src="./admin.js"`)
	if monitorAt == -1 || configAt == -1 || adminAt == -1 || !(monitorAt < adminAt && configAt < adminAt) {
		t.Error("admin-monitor.js and admin-config.js must load before admin.js")
	}

	// admin.js delegates monitor rendering and wires the config state machine
	// and save/load hooks. The admin page still derives data from the existing
	// endpoints; no new backend API is introduced.
	for _, needle := range []string{
		"window.SeanMonitorUI.render(root, m, {",
		"window.SeanConfigUI.init()",
		"window.SeanConfigUI.reset()",
		"notifyConfigState('markLoaded', 'mvp-form')",
		"notifyConfigState('markSaved', 'mvp-form')",
		"notifyConfigState('markSaved', 'model-form')",
		"notifyConfigState('markSaved', 'wiki-plan-form')",
		"window.SeanAdmin = {",
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("admin.js missing redesign integration hook %q", needle)
		}
	}

	// Monitor module: new layout sections and preserved review form.
	for _, needle := range []string{
		"window.SeanMonitorUI = { render: render }",
		"id: 'monitor-status'", "id: 'monitor-metrics'", "id: 'monitor-quality'",
		"id: 'monitor-storage'", "id: 'monitor-gate'", "id: 'monitor-knowledge'",
		"id: 'monitor-queue'", "id: 'monitor-feedback'", "id: 'monitor-usage'",
		"id: 'monitor-activation'", "id: 'monitor-reconcile'", "id: 'monitor-runs'",
		"id: 'monitor-traces'", "id: 'monitor-audit'",
		"12 项", "mon-tip", "mon-ring", "buildRuns", "RUNS_DEFAULT",
		"error-citation-form", "/api/admin/error-citation/reviews",
		"data-config-tab", "data-details-key",
	} {
		if !strings.Contains(monitor, needle) {
			t.Errorf("admin-monitor.js missing redesign hook %q", needle)
		}
	}

	// Config module: tabs, search, dirty state, tooltips and guards.
	for _, needle := range []string{
		"window.SeanConfigUI = {", "role", "aria-selected", "cfg-tab",
		"id: 'search'", "id: 'models'", "id: 'governance'", "id: 'feedback'", "id: 'operations'",
		"cfg-field-grid", "cfg-group", "cfg-tip", "config-search",
		"cfg-floating-dirty", "cfg-save-state", "beforeunload",
		"sessionStorage", "markSaved", "markLoaded", "gotoConfigTab",
	} {
		if !strings.Contains(config, needle) {
			t.Errorf("admin-config.js missing redesign hook %q", needle)
		}
	}

	for _, needle := range []string{"#panel-monitor", ".mon-kpi", ".mon-ring", "@media", "prefers-reduced-motion"} {
		if !strings.Contains(consoleCSS, needle) {
			t.Errorf("admin-console.css missing style hook %q", needle)
		}
	}
	for _, needle := range []string{"#panel-config", ".cfg-tab", ".cfg-card", ".cfg-field-grid", ".cfg-tip-pop", ".cfg-floating-dirty", "@media", "prefers-reduced-motion"} {
		if !strings.Contains(configCSS, needle) {
			t.Errorf("admin-config.css missing style hook %q", needle)
		}
	}
}

func TestAdminMonitorCountersResetWired(t *testing.T) {
	monitor := readAsset(t, "admin-monitor.js")
	consoleCSS := readAsset(t, "admin-console.css")
	for _, needle := range []string{
		"monitor-reset-counters", "'/api/admin/monitor/reset'", "monitor-reset-dialog",
		"monitor-reset-cancel", "monitor-reset-confirm", "monitor-reset-error",
		"aria-modal", "metrics_reset_at", "累计计数器已落库，重启不清零",
		"resetBaselineText", "MCP 检索调用（mcp_search_total）", "HTTP 请求（http_requests_total）",
		"质量门失败率", "reset 不清空、不解除熔断",
	} {
		if !strings.Contains(monitor, needle) {
			t.Errorf("admin-monitor.js missing monitor counter reset hook %q", needle)
		}
	}
	for _, needle := range []string{".mon-reset-overlay", ".mon-reset-dialog", ".mon-reset-error", ".mon-head-actions"} {
		if !strings.Contains(consoleCSS, needle) {
			t.Errorf("admin-console.css missing reset style %q", needle)
		}
	}
}

// TestAdminAdaptersWired guards the manual agent-adapter controls in the
// dedicated Agent adapters sidebar panel: adapters default to stopped,
// start/stop manually through the admin API, and never auto-start with SEAN.
func TestAdminAdaptersWired(t *testing.T) {
	html := readAsset(t, "admin.html")
	js := readAsset(t, "admin.js")
	css := readAsset(t, "admin.css")

	for _, id := range []string{
		"panel-adapters", "adapters-title", "adapters-card", "adapters-default-badge",
		"adapters-root", "adapter-api-key", "adapters-key-hint", "adapters-refresh", "adapters-help",
	} {
		if !strings.Contains(html, "id=\""+id+"\"") {
			t.Errorf("admin.html missing adapter element id %q", id)
		}
	}
	for _, hook := range []string{`data-tab="adapters"`, `data-panel="adapters"`, `href="#adapters"`, `<span>Agent 适配器</span>`, `<h1 id="adapters-title">Agent 适配器</h1>`, `平台管理员 Key（主体 Key / bootstrap）`, `Agent 平台用的 <code>rd-agent</code> Key`, `如何区分：`, `不要填管理员 Key`} {
		if !strings.Contains(html, hook) {
			t.Errorf("admin.html missing adapter navigation hook %q", hook)
		}
	}
	if strings.Contains(html, `<span>客户端适配器</span>`) || strings.Contains(html, `<h1 id="adapters-title">客户端适配器</h1>`) {
		t.Error("old 客户端适配器 label should be renamed to Agent 适配器")
	}
	// The start/stop status and buttons live in a compact top card; explanations
	// stay below it instead of pushing controls down the page.
	controlAt := strings.Index(html, `id="adapters-card"`)
	helpAt := strings.Index(html, `id="adapters-help"`)
	if controlAt == -1 || helpAt == -1 || controlAt > helpAt {
		t.Error("adapters status/buttons card must appear before the help card")
	}
	if !strings.Contains(html, `adapter-top-card`) || !strings.Contains(css, ".adapter-list { display: grid;") {
		t.Error("adapters top controls must use the compact grid layout")
	}
	if strings.Contains(html, `id="guide-adapters"`) || strings.Contains(html, `data-guide-target="guide-adapters"`) {
		t.Error("adapter controls must not remain buried in the Agent guide panel")
	}
	for _, needle := range []string{
		"'/api/admin/adapters'",
		"/api/admin/adapters/' + encodeURIComponent(name) + '/start'",
		"/api/admin/adapters/' + encodeURIComponent(name) + '/stop'",
		"adapters: loadAdapters",
		"tab === 'adapters'",
		"state.loaded.adapters",
		"function loadAdapters()",
		"function renderAdapters(",
		"function onAdapterStart(",
		"function onAdapterStop(",
		"state.adapters",
		"不是管理员 Key",
		"rd-agent Key",
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("admin.js missing adapter hook %q", needle)
		}
	}
	for _, sel := range []string{".adapter-list", ".adapter-row", ".adapter-actions", ".adapter-error"} {
		if !strings.Contains(css, sel) {
			t.Errorf("admin.css missing adapter style %q", sel)
		}
	}
}

func readAsset(t *testing.T, name string) string {
	t.Helper()
	raw, err := Assets.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(raw)
}
