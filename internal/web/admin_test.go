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
