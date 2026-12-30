package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/config"
)

// ---- helpers -------------------------------------------------------------

func apiGetWithHeaders(t *testing.T, client *http.Client, rawURL, token string, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func rawMCPPost(t *testing.T, rawURL, token string, headers ...map[string]string) (*http.Response, []byte) {
	t.Helper()
	payload := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"input-boundary-test","version":"1.0"}}}`
	req, err := http.NewRequest(http.MethodPost, rawURL, strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, h := range headers {
		for k, v := range h {
			req.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func findResponseCookie(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// ---- trusted proxy / client IP -------------------------------------------

func TestClientIPTrustProxyBehavior(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "203.0.113.5:4321"
	req.Header.Set("X-Forwarded-For", "198.51.100.7, 10.0.0.1")
	req.Header.Set("X-Real-IP", "198.51.100.8")

	untrusted := &Server{}
	if got := untrusted.clientIP(req); got != "203.0.113.5" {
		t.Fatalf("untrusted clientIP = %q, want RemoteAddr 203.0.113.5", got)
	}

	trusted := &Server{Cfg: config.Config{TrustProxy: true}}
	if got := trusted.clientIP(req); got != "198.51.100.7" {
		t.Fatalf("trusted X-Forwarded-For clientIP = %q, want first hop 198.51.100.7", got)
	}

	req.Header.Set("X-Forwarded-For", "not-an-ip, 198.51.100.9")
	if got := trusted.clientIP(req); got != "198.51.100.9" {
		t.Fatalf("trusted malformed XFF clientIP = %q, want first valid 198.51.100.9", got)
	}

	req.Header.Del("X-Forwarded-For")
	if got := trusted.clientIP(req); got != "198.51.100.8" {
		t.Fatalf("trusted X-Real-IP fallback = %q, want 198.51.100.8", got)
	}

	req.Header.Set("X-Real-IP", "also-not-an-ip")
	if got := trusted.clientIP(req); got != "203.0.113.5" {
		t.Fatalf("trusted invalid headers fallback = %q, want RemoteAddr 203.0.113.5", got)
	}

	req.Header.Set("X-Forwarded-For", "2001:db8::1")
	req.Header.Set("X-Real-IP", "198.51.100.8")
	if got := trusted.clientIP(req); got != "2001:db8::1" {
		t.Fatalf("trusted IPv6 XFF clientIP = %q, want 2001:db8::1", got)
	}

	req.RemoteAddr = "203.0.113.6"
	req.Header.Del("X-Forwarded-For")
	req.Header.Del("X-Real-IP")
	if got := untrusted.clientIP(req); got != "203.0.113.6" {
		t.Fatalf("RemoteAddr without port = %q, want 203.0.113.6", got)
	}
}

func TestRateLimitUsesTrustProxySetting(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	untrusted := &Server{}
	h := untrusted.rateLimit(1, time.Minute, next)
	for i, xff := range []string{"198.51.100.1", "198.51.100.2"} {
		req := httptest.NewRequest(http.MethodPost, "/x", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		req.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		h(rec, req)
		if i == 0 && rec.Code != http.StatusNoContent {
			t.Fatalf("untrusted first call = %d, want 204", rec.Code)
		}
		if i == 1 {
			if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "E4291") {
				t.Fatalf("untrusted second call with different XFF = %d: %s, want 429 E4291 (headers ignored)", rec.Code, rec.Body.String())
			}
		}
	}

	trusted := &Server{Cfg: config.Config{TrustProxy: true}}
	h2 := trusted.rateLimit(1, time.Minute, next)
	call := func(xff string) int {
		req := httptest.NewRequest(http.MethodPost, "/x", nil)
		req.RemoteAddr = "10.0.0.1:1234"
		req.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		h2(rec, req)
		return rec.Code
	}
	if code := call("198.51.100.1"); code != http.StatusNoContent {
		t.Fatalf("trusted first IP first call = %d, want 204", code)
	}
	if code := call("198.51.100.1"); code != http.StatusTooManyRequests {
		t.Fatalf("trusted first IP second call = %d, want 429", code)
	}
	if code := call("198.51.100.2"); code != http.StatusNoContent {
		t.Fatalf("trusted second IP first call = %d, want 204 (independent per-IP budget)", code)
	}
}

// ---- per-key QPS / burst / concurrency -----------------------------------

// TestPerKeyRateLimitAndIndependence verifies the per-API-key token bucket:
// invalid credentials never consume a key's budget, different keys are
// independent, HTTP and MCP share one bucket, and over-budget calls get 429
// E4291 JSON.
func TestPerKeyRateLimitAndIndependence(t *testing.T) {
	f := newACLIsolationFixture(t, func(c *config.Config) {
		c.KeyRateLimitQPS = 1
		c.KeyRateLimitBurst = 6
	})

	// Invalid credentials must not consume any key's bucket (neither HTTP nor MCP).
	for i := 0; i < 10; i++ {
		resp, body := apiGetWithHeaders(t, http.DefaultClient, f.ts.URL+"/api/knowledge", "sean_invalid_key", nil)
		if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "E4011") {
			t.Fatalf("invalid-auth GET %d = %d: %s, want 401 E4011", i, resp.StatusCode, body)
		}
	}
	if resp, body := rawMCPPost(t, f.ts.URL+"/mcp", "sean_invalid_key"); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "E4011") {
		t.Fatalf("invalid-auth MCP = %d: %s, want 401 E4011", resp.StatusCode, body)
	}

	// API-key authentication hashes with Argon2id, so use admin sessions for
	// the rapid request loop: a session reuses the same key ID bucket without
	// per-request password hashing. The fixture has consumed 4 of the admin
	// key's 6 tokens; creating two more admin keys exactly reaches the burst.
	key1, _ := createScopedAPIKey(t, f, "rate-key-1", auth.RoleAdmin, f.aclA, []string{"*"})
	key2, _ := createScopedAPIKey(t, f, "rate-key-2", auth.RoleAdmin, f.aclA, []string{"*"})

	loginCookie := func(apiKey, label string) map[string]string {
		t.Helper()
		resp, body := postJSON(t, http.DefaultClient, f.ts.URL+"/api/admin/session", apiKey, map[string]any{"api_key": apiKey})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s login = %d: %s, want 200", label, resp.StatusCode, body)
		}
		c := findResponseCookie(resp, sessionCookie)
		if c == nil {
			t.Fatalf("%s login did not set the session cookie", label)
		}
		return map[string]string{"Cookie": sessionCookie + "=" + c.Value}
	}

	// key1 burst = 6: the login credential exchange is not an authenticated API
	// call, one MCP call uses 1 token and five HTTP calls use the remaining 5;
	// the next MCP call is rejected with 429 E4291. The 10 invalid-auth
	// attempts above did not consume any of these tokens.
	c1 := loginCookie(key1, "key1")
	resp, body := rawMCPPost(t, f.ts.URL+"/mcp", "", c1)
	if resp.StatusCode == http.StatusTooManyRequests {
		t.Fatalf("under-budget MCP call unexpectedly rate limited: %s", body)
	}
	for i := 0; i < 5; i++ {
		resp, body = apiGetWithHeaders(t, http.DefaultClient, f.ts.URL+"/api/admin/me", "", c1)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("key1 HTTP request %d/5 = %d: %s, want 200 under budget", i+1, resp.StatusCode, body)
		}
	}
	resp, body = rawMCPPost(t, f.ts.URL+"/mcp", "", c1)
	requireRateLimitedE4291(t, "key1 MCP over shared burst", resp, body)
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("MCP 429 Content-Type = %q, want JSON", ct)
	}

	// key2 has an independent bucket (login + one HTTP request both succeed
	// while key1 is exhausted).
	c2 := loginCookie(key2, "key2")
	resp, body = apiGetWithHeaders(t, http.DefaultClient, f.ts.URL+"/api/admin/me", "", c2)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("key2 after key1 exhausted = %d: %s, want 200 (independent bucket)", resp.StatusCode, body)
	}
}

// TestPerKeyConcurrencyLimitAndRelease verifies the max-concurrent cap per key,
// that a different key is unaffected, and that the slot is released when the
// handler returns.
func TestPerKeyConcurrencyLimitAndRelease(t *testing.T) {
	f := newACLIsolationFixture(t, func(c *config.Config) {
		c.KeyMaxConcurrent = 1
	})

	started := make(chan struct{})
	unblock := make(chan struct{})
	var once sync.Once
	f.srv.Mux.HandleFunc("GET /test/slow", f.srv.authHandler(func(w http.ResponseWriter, r *http.Request, p auth.Principal) {
		if p.ID == f.keyAItem.ID {
			once.Do(func() {
				close(started)
				<-unblock
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))

	type result struct {
		status int
		body   string
	}
	firstDone := make(chan result, 1)
	go func() {
		req, err := http.NewRequest(http.MethodGet, f.ts.URL+"/test/slow", nil)
		if err != nil {
			firstDone <- result{status: -1, body: err.Error()}
			return
		}
		req.Header.Set("Authorization", "Bearer "+f.keyA)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			firstDone <- result{status: -1, body: err.Error()}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		firstDone <- result{status: resp.StatusCode, body: string(b)}
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the slow request to start")
	}

	// While keyA holds its only slot, a second keyA request is rejected.
	resp, body := apiGetWithHeaders(t, http.DefaultClient, f.ts.URL+"/test/slow", f.keyA, nil)
	requireRateLimitedE4291(t, "keyA concurrent request", resp, body)
	if !strings.Contains(string(body), "concurrent") {
		t.Fatalf("concurrency rejection body = %s, want a clear concurrency message", body)
	}

	// keyB is not blocked by keyA's in-flight request.
	resp, body = apiGetWithHeaders(t, http.DefaultClient, f.ts.URL+"/test/slow", f.keyB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("keyB while keyA in flight = %d: %s, want 200 (independent concurrency)", resp.StatusCode, body)
	}

	close(unblock)
	select {
	case res := <-firstDone:
		if res.status != http.StatusOK {
			t.Fatalf("first keyA slow request = %d: %s, want 200", res.status, res.body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the slow request to finish")
	}

	// Slot released: keyA can use the endpoint again.
	resp, body = apiGetWithHeaders(t, http.DefaultClient, f.ts.URL+"/test/slow", f.keyA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("keyA after release = %d: %s, want 200", resp.StatusCode, body)
	}
}

// ---- admin per-IP limiter -------------------------------------------------

// TestAdminIPRateLimitSharedAndPerIP verifies one shared per-IP admin budget
// (default 600/min, overridden here) across admin endpoints and trust-proxy
// awareness.
func TestAdminIPRateLimitSharedAndPerIP(t *testing.T) {
	f := newACLIsolationFixture(t, func(c *config.Config) {
		c.TrustProxy = true
		c.AdminRateLimitPerMin = 6
	})
	ipA := "203.0.113.10"
	ipB := "203.0.113.11"

	// Six requests to two different admin endpoints consume one shared budget.
	for i := 0; i < 3; i++ {
		resp, body := apiGetWithHeaders(t, http.DefaultClient, f.ts.URL+"/api/admin/me", f.adminKey, map[string]string{"X-Forwarded-For": ipA})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("admin me %d/3 = %d: %s, want 200", i+1, resp.StatusCode, body)
		}
	}
	for i := 0; i < 3; i++ {
		resp, body := apiGetWithHeaders(t, http.DefaultClient, f.ts.URL+"/api/admin/api-keys", f.adminKey, map[string]string{"X-Forwarded-For": ipA})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("admin list keys %d/3 = %d: %s, want 200", i+1, resp.StatusCode, body)
		}
	}
	resp, body := apiGetWithHeaders(t, http.DefaultClient, f.ts.URL+"/api/admin/api-keys", f.adminKey, map[string]string{"X-Forwarded-For": ipA})
	requireRateLimitedE4291(t, "admin over shared per-IP budget", resp, body)

	// Another client IP has its own admin budget.
	resp, body = apiGetWithHeaders(t, http.DefaultClient, f.ts.URL+"/api/admin/me", f.adminKey, map[string]string{"X-Forwarded-For": ipB})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin me from second IP = %d: %s, want 200", resp.StatusCode, body)
	}
}

// ---- login failure lockout ------------------------------------------------

func loginFrom(tsURL, ip, apiKey string) (*http.Response, []byte) {
	req, _ := http.NewRequest(http.MethodPost, tsURL+"/api/admin/session", strings.NewReader(`{"api_key":`+quoteJSON(apiKey)+`}`))
	req.Header.Set("Content-Type", "application/json")
	if ip != "" {
		req.Header.Set("X-Forwarded-For", ip)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, []byte(err.Error())
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func quoteJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestLoginFailureLockoutResetAndAuditIP(t *testing.T) {
	f := newACLIsolationFixture(t, func(c *config.Config) {
		c.TrustProxy = true
		c.LoginMaxFailures = 3
		c.LoginLockSeconds = 1
	})
	ipA := "203.0.113.50"
	ipB := "203.0.113.51"
	ipC := "203.0.113.52"

	// Three failed attempts for IP A return 401; the next attempt (even with
	// valid admin credentials) is locked with 429 E4291 and a clear message.
	for i := 0; i < 3; i++ {
		resp, body := loginFrom(f.ts.URL, ipA, "sean_wrong_key")
		if resp == nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("failed login %d/3 = %v: %s, want 401", i+1, resp, body)
		}
	}
	resp, body := loginFrom(f.ts.URL, ipA, f.adminKey)
	requireRateLimitedE4291(t, "locked login with valid admin key", resp, body)
	if !strings.Contains(strings.ToLower(string(body)), "locked") {
		t.Fatalf("lockout message = %s, want a clear locked/too-many-attempts message", body)
	}
	if resp.Header.Get("Retry-After") == "" {
		t.Fatal("locked login response missing Retry-After header")
	}

	// Audit trail records the failed/locked logins with the trusted client IP.
	events, err := f.st.ListAudit(context.Background(), 500, 0)
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	deniedLoginFromA := 0
	sawLockEngaged := false
	for _, ev := range events {
		if ev.Action != "admin_login" || ev.Decision != "deny" || ev.IP != ipA {
			continue
		}
		deniedLoginFromA++
		if strings.Contains(ev.Detail, "lock engaged") {
			sawLockEngaged = true
		}
	}
	if deniedLoginFromA < 4 {
		t.Fatalf("denied admin_login audit rows for IP A = %d, want >= 4 (3 failures + locked attempt)", deniedLoginFromA)
	}
	if !sawLockEngaged {
		t.Fatal("audit trail missing the failure-lock-engaged admin_login event")
	}

	// Another IP is independent: two failures then a success resets the counter;
	// two more failures still do not lock.
	for i := 0; i < 2; i++ {
		resp, body = loginFrom(f.ts.URL, ipB, "sean_wrong_key")
		if resp == nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("IP B failed login %d = %v: %s, want 401", i+1, resp, body)
		}
	}
	resp, body = loginFrom(f.ts.URL, ipB, f.adminKey)
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("IP B successful login = %v: %s, want 200 (independent of locked IP A)", resp, body)
	}
	for i := 0; i < 2; i++ {
		resp, body = loginFrom(f.ts.URL, ipB, "sean_wrong_key")
		if resp == nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("IP B post-reset failed login %d = %v: %s, want 401 (counter was reset)", i+1, resp, body)
		}
	}
	resp, body = loginFrom(f.ts.URL, ipB, f.adminKey)
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("IP B second successful login = %v: %s, want 200", resp, body)
	}

	// The lock expires after LoginLockSeconds; a correct login then succeeds.
	for i := 0; i < 3; i++ {
		resp, body = loginFrom(f.ts.URL, ipC, "sean_wrong_key")
		if resp == nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("IP C failed login %d = %v: %s, want 401", i+1, resp, body)
		}
	}
	resp, body = loginFrom(f.ts.URL, ipC, f.adminKey)
	requireRateLimitedE4291(t, "IP C locked login", resp, body)
	time.Sleep(1200 * time.Millisecond)
	resp, body = loginFrom(f.ts.URL, ipC, f.adminKey)
	if resp == nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("IP C login after lock expiry = %v: %s, want 200", resp, body)
	}
}

func TestLoginLockoutIgnoresForwardedHeadersWhenUntrusted(t *testing.T) {
	f := newACLIsolationFixture(t, func(c *config.Config) {
		c.LoginMaxFailures = 3
		c.LoginLockSeconds = 60
	})
	// TrustProxy defaults to false: different X-Forwarded-For values still map
	// to the same RemoteAddr and therefore the same failure counter.
	for i := 0; i < 3; i++ {
		resp, body := loginFrom(f.ts.URL, "198.51.100.20", "sean_wrong_key")
		if resp == nil || resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("untrusted failed login %d = %v: %s, want 401", i+1, resp, body)
		}
	}
	resp, body := loginFrom(f.ts.URL, "198.51.100.99", f.adminKey)
	requireRateLimitedE4291(t, "untrusted login lock across XFF values", resp, body)
}

// ---- secure cookie --------------------------------------------------------

func TestSessionCookieSecureFlag(t *testing.T) {
	checkCookie := func(t *testing.T, c *http.Cookie, wantSecure bool) {
		t.Helper()
		if c == nil {
			t.Fatal("session cookie not set")
		}
		if c.Secure != wantSecure {
			t.Fatalf("cookie Secure = %v, want %v", c.Secure, wantSecure)
		}
		if !c.HttpOnly {
			t.Fatal("cookie HttpOnly = false, want true")
		}
		if c.SameSite != http.SameSiteLaxMode {
			t.Fatalf("cookie SameSite = %v, want Lax", c.SameSite)
		}
	}

	t.Run("plain HTTP default is not Secure", func(t *testing.T) {
		f := newACLIsolationFixture(t)
		jar, _ := cookiejar.New(nil)
		client := &http.Client{Jar: jar}
		resp, body := postJSON(t, client, f.ts.URL+"/api/admin/session", "", map[string]any{"api_key": f.adminKey})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("login = %d: %s, want 200", resp.StatusCode, body)
		}
		checkCookie(t, findResponseCookie(resp, sessionCookie), false)
		req, _ := http.NewRequest(http.MethodDelete, f.ts.URL+"/api/admin/session", nil)
		lresp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer lresp.Body.Close()
		if lresp.StatusCode != http.StatusOK {
			t.Fatalf("logout = %d, want 200", lresp.StatusCode)
		}
		logoutCookie := findResponseCookie(lresp, sessionCookie)
		checkCookie(t, logoutCookie, false)
		if logoutCookie.MaxAge >= 0 || logoutCookie.Value != "" {
			t.Fatalf("logout cookie not cleared: %+v", logoutCookie)
		}
	})

	t.Run("SEAN_COOKIE_SECURE true", func(t *testing.T) {
		f := newACLIsolationFixture(t, func(c *config.Config) { c.CookieSecure = true })
		jar, _ := cookiejar.New(nil)
		client := &http.Client{Jar: jar}
		resp, body := postJSON(t, client, f.ts.URL+"/api/admin/session", "", map[string]any{"api_key": f.adminKey})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("login = %d: %s, want 200", resp.StatusCode, body)
		}
		checkCookie(t, findResponseCookie(resp, sessionCookie), true)
		req, _ := http.NewRequest(http.MethodDelete, f.ts.URL+"/api/admin/session", nil)
		lresp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer lresp.Body.Close()
		checkCookie(t, findResponseCookie(lresp, sessionCookie), true)
	})

	t.Run("TLS request sets Secure automatically", func(t *testing.T) {
		f := newACLIsolationFixture(t)
		tlsTS := httptest.NewTLSServer(f.srv.Handler())
		defer tlsTS.Close()
		jar, _ := cookiejar.New(nil)
		client := tlsTS.Client()
		client.Jar = jar
		resp, body := postJSON(t, client, tlsTS.URL+"/api/admin/session", "", map[string]any{"api_key": f.adminKey})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("TLS login = %d: %s, want 200", resp.StatusCode, body)
		}
		checkCookie(t, findResponseCookie(resp, sessionCookie), true)
		req, _ := http.NewRequest(http.MethodDelete, tlsTS.URL+"/api/admin/session", nil)
		lresp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer lresp.Body.Close()
		checkCookie(t, findResponseCookie(lresp, sessionCookie), true)
	})
}

// ---- upload total cap -----------------------------------------------------

type uploadFile struct {
	name string
	data []byte
}

func uploadMultipart(t *testing.T, files []uploadFile, fields map[string]string) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range files {
		fw, err := mw.CreateFormFile("files", f.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

func postUpload(t *testing.T, tsURL, token, contentType string, buf *bytes.Buffer, chunked bool) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, tsURL+"/api/sources/import", buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+token)
	if chunked {
		req.ContentLength = -1
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, body
}

func TestImportTotalUploadCap(t *testing.T) {
	f := newACLIsolationFixture(t, func(c *config.Config) {
		c.MaxUploadMB = 1
	})
	fields := map[string]string{"project_id": "proj-cap", "knowledge_domain": "delivery", "acl_policy_id": f.aclA}
	big := bytes.Repeat([]byte("a"), 600*1024)

	// Known Content-Length over the 1 MiB total cap: rejected before parsing.
	buf, ct := uploadMultipart(t, []uploadFile{{"a.txt", big}, {"b.txt", big}}, fields)
	resp, body := postUpload(t, f.ts.URL, f.keyA, ct, buf, false)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "E4001") {
		t.Fatalf("over-cap known-length upload = %d: %s, want 400 E4001", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "maximum total size") {
		t.Fatalf("over-cap known-length upload message = %s, want total-size message", body)
	}

	// Unknown/chunked Content-Length: MaxBytesReader rejects during multipart parse.
	buf, ct = uploadMultipart(t, []uploadFile{{"a.txt", big}, {"b.txt", big}}, fields)
	resp, body = postUpload(t, f.ts.URL, f.keyA, ct, buf, true)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "E4001") {
		t.Fatalf("over-cap chunked upload = %d: %s, want 400 E4001", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "maximum total size") {
		t.Fatalf("over-cap chunked upload message = %s, want total-size message", body)
	}

	// File count and extension whitelist limits are preserved.
	many := make([]uploadFile, 0, 21)
	for i := 0; i < 21; i++ {
		many = append(many, uploadFile{name: "f" + string(rune('a'+i)) + ".txt", data: []byte("hi")})
	}
	buf, ct = uploadMultipart(t, many, fields)
	resp, body = postUpload(t, f.ts.URL, f.keyA, ct, buf, false)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "too many files") {
		t.Fatalf("21-file upload = %d: %s, want 400 too many files", resp.StatusCode, body)
	}
	buf, ct = uploadMultipart(t, []uploadFile{{"payload.exe", []byte("MZ")}}, fields)
	resp, body = postUpload(t, f.ts.URL, f.keyA, ct, buf, false)
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "unsupported file type") {
		t.Fatalf("bad-extension upload = %d: %s, want 400 unsupported file type", resp.StatusCode, body)
	}

	// Under-cap upload still succeeds.
	buf, ct = uploadMultipart(t, []uploadFile{{"small.txt", []byte("A small under-cap source document about input boundaries and upload limits.")}}, fields)
	resp, body = postUpload(t, f.ts.URL, f.keyA, ct, buf, false)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("under-cap upload = %d: %s, want 202", resp.StatusCode, body)
	}
	var accepted struct {
		JobID string `json:"job_id"`
	}
	if err := json.Unmarshal(body, &accepted); err != nil || accepted.JobID == "" {
		t.Fatalf("under-cap upload response = %s (%v), want job_id", body, err)
	}
	// Wait for async processing so the fixture cleanup does not race the worker.
	deadline := time.Now().Add(5 * time.Second)
	for {
		jresp, jbody := apiGetWithHeaders(t, http.DefaultClient, f.ts.URL+"/api/sources/imports/"+accepted.JobID, f.keyA, nil)
		if jresp.StatusCode == http.StatusOK {
			var job struct {
				Status string `json:"status"`
			}
			_ = json.Unmarshal(jbody, &job)
			if job.Status == "ready" {
				break
			}
			if job.Status == "failed" {
				t.Fatalf("under-cap import job failed: %s", jbody)
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("under-cap import job did not become ready: %s", jbody)
		}
		time.Sleep(25 * time.Millisecond)
	}
}
