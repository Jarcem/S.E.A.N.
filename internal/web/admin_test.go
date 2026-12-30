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
