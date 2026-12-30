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
