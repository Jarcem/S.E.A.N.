package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

func TestValidatePublicSourceURL(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{"public https", "https://8.8.8.8/doc.txt", false},
		{"public http", "http://1.1.1.1/doc.txt", false},
		{"loopback", "http://127.0.0.1/meta", true},
		{"private", "http://10.0.0.8/meta", true},
		{"link-local metadata", "http://169.254.169.254/latest/meta-data", true},
		{"non-standard port", "http://8.8.8.8:8080/x", true},
		{"userinfo", "http://user:pass@8.8.8.8/x", true},
		{"ftp scheme", "ftp://8.8.8.8/x", true},
		{"empty host", "http:///x", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			err = validatePublicSourceURL(ctx, u)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %s", tc.raw)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %s: %v", tc.raw, err)
			}
		})
	}
}

func staticLookup(hosts map[string][]string) lookupIPFunc {
	return func(_ context.Context, host string) ([]net.IPAddr, error) {
		raw, ok := hosts[host]
		if !ok {
			return nil, errors.New("no such host")
		}
		out := make([]net.IPAddr, 0, len(raw))
		for _, s := range raw {
			ip := net.ParseIP(s)
			if ip == nil {
				return nil, errors.New("bad test IP " + s)
			}
			out = append(out, net.IPAddr{IP: ip})
		}
		return out, nil
	}
}

func TestValidatePublicSourceURLWithResolver(t *testing.T) {
	lookup := staticLookup(map[string][]string{
		"public.test":  {"93.184.216.34"},
		"private.test": {"10.0.0.5"},
		"mixed.test":   {"93.184.216.34", "127.0.0.1"},
	})
	cases := []struct {
		raw     string
		wantErr bool
	}{
		{"http://public.test/doc.txt", false},
		{"http://private.test/doc.txt", true},
		{"http://mixed.test/doc.txt", true}, // all resolved IPs must be public
		{"http://missing.test/doc.txt", true},
		{"http://127.0.0.1/doc.txt", true},
	}
	for _, tc := range cases {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		err = validatePublicSourceURLWith(context.Background(), u, lookup)
		if tc.wantErr && err == nil {
			t.Fatalf("%s: expected rejection", tc.raw)
		}
		if !tc.wantErr && err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.raw, err)
		}
	}
}

func TestPublicOnlyDialContextPinsValidatedIP(t *testing.T) {
	lookup := staticLookup(map[string][]string{
		"public.test":  {"93.184.216.34", "93.184.216.35"},
		"private.test": {"10.0.0.5"},
		"mixed.test":   {"93.184.216.34", "10.0.0.5"},
	})
	var mu sync.Mutex
	var dialed []string
	dial := func(_ context.Context, _, addr string) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, addr)
		mu.Unlock()
		return nil, errors.New("test dial stop")
	}

	// Only validated IP literals are passed to the underlying dialer; the
	// hostname is never handed down (so net.Dialer cannot trigger a second
	// lookup). When the first validated IP fails to connect, the next validated
	// IP is tried.
	_, _ = publicOnlyDialContext(lookup, dial)(context.Background(), "tcp", "public.test:80")
	if len(dialed) != 2 || dialed[0] != "93.184.216.34:80" || dialed[1] != "93.184.216.35:80" {
		t.Fatalf("dialed addresses = %v, want [93.184.216.34:80 93.184.216.35:80]", dialed)
	}

	for _, host := range []string{"private.test", "mixed.test", "127.0.0.1"} {
		dialed = nil
		if _, err := publicOnlyDialContext(lookup, dial)(context.Background(), "tcp", host+":443"); err == nil {
			t.Fatalf("dial %s: expected rejection", host)
		}
		if len(dialed) != 0 {
			t.Fatalf("dial %s reached underlying dialer: %v", host, dialed)
		}
	}
}

// TestPublicOnlyDialContextBlocksRebinding simulates DNS rebinding: the first
// resolution (URL validation) returns a public IP, the second (dial time)
// returns a private IP. The dial-time check must reject it before connecting.
func TestPublicOnlyDialContextBlocksRebinding(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	lookup := func(_ context.Context, _ string) ([]net.IPAddr, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if calls == 1 {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}
		return []net.IPAddr{{IP: net.ParseIP("10.0.0.9")}}, nil
	}
	dialed := 0
	dial := func(_ context.Context, _, _ string) (net.Conn, error) {
		dialed++
		return nil, nil
	}
	u, _ := url.Parse("http://rebind.test/doc.txt")
	if err := validatePublicSourceURLWith(context.Background(), u, lookup); err != nil {
		t.Fatalf("initial validation: %v", err)
	}
	if _, err := publicOnlyDialContext(lookup, dial)(context.Background(), "tcp", "rebind.test:80"); err == nil {
		t.Fatal("dial after rebinding must be rejected")
	}
	if dialed != 0 {
		t.Fatalf("rebinding dial reached underlying dialer %d times", dialed)
	}
	if calls != 2 {
		t.Fatalf("resolver calls = %d, want 2 (validation + dial)", calls)
	}
}

func TestSourceRedirectPolicy(t *testing.T) {
	lookup := staticLookup(map[string][]string{
		"public.test":  {"93.184.216.34"},
		"private.test": {"10.0.0.5"},
	})
	policy := sourceCheckRedirect(lookup)
	req := func(rawURL string) *http.Request {
		r, err := http.NewRequest(http.MethodGet, rawURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if err := policy(req("http://public.test/next"), nil); err != nil {
		t.Fatalf("public redirect rejected: %v", err)
	}
	for _, raw := range []string{
		"http://127.0.0.1/next",
		"http://10.0.0.5/next",
		"http://private.test/next",
		"http://169.254.169.254/latest/meta-data",
		"file:///etc/passwd",
		"http://user:pass@public.test/next",
		"http://public.test:8080/next",
	} {
		if err := policy(req(raw), nil); err == nil {
			t.Fatalf("redirect to %s must be rejected", raw)
		}
	}
	via := make([]*http.Request, 5)
	for i := range via {
		via[i] = req("http://public.test/next")
	}
	if err := policy(req("http://public.test/next"), via); err == nil {
		t.Fatal("redirect chain of 5 hops must be rejected")
	}
}

// TestDownloadSourcePinsDialAndValidatesRedirects drives the full hardened
// download path against a local test server. The injected resolver maps a
// public hostname to a documentation IP and the injected dialer dials the
// local server, recording the address it was asked to connect to.
func TestDownloadSourcePinsDialAndValidatesRedirects(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/doc.txt":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("safe source body"))
		case "/redirect":
			http.Redirect(w, r, "http://public.test/doc.txt", http.StatusFound)
		case "/to-private":
			http.Redirect(w, r, "http://127.0.0.1/secret", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	})
	ts := httptest.NewServer(handler)
	defer ts.Close()
	target := ts.Listener.Addr().String()

	var mu sync.Mutex
	var dialed []string
	recordDial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, addr)
		mu.Unlock()
		return (&net.Dialer{}).DialContext(ctx, network, target)
	}
	lookup := staticLookup(map[string][]string{"public.test": {"93.184.216.34"}})

	body, contentType, filename, err := downloadSourceWith(context.Background(), "http://public.test/doc.txt", lookup, recordDial)
	if err != nil {
		t.Fatalf("download public source: %v", err)
	}
	if string(body) != "safe source body" || contentType != "text/plain" || filename != "doc.txt" {
		t.Fatalf("download result = body:%q content-type:%q filename:%q", body, contentType, filename)
	}
	if len(dialed) != 1 || dialed[0] != "93.184.216.34:80" {
		t.Fatalf("dialed addresses = %v, want pinned [93.184.216.34:80]", dialed)
	}

	// A redirect to a public hostname is followed and still dialed by pinned IP.
	dialed = nil
	body, _, _, err = downloadSourceWith(context.Background(), "http://public.test/redirect", lookup, recordDial)
	if err != nil {
		t.Fatalf("download public redirect: %v", err)
	}
	if string(body) != "safe source body" {
		t.Fatalf("redirect body = %q", body)
	}
	for _, addr := range dialed {
		if addr != "93.184.216.34:80" {
			t.Fatalf("redirect dialed unpinned address %q (all=%v)", addr, dialed)
		}
	}

	// A redirect to a private target is rejected by the per-hop check before
	// any connection to that target is made.
	dialed = nil
	if _, _, _, err := downloadSourceWith(context.Background(), "http://public.test/to-private", lookup, recordDial); err == nil {
		t.Fatal("redirect to private address must be rejected")
	}
	for _, addr := range dialed {
		if addr != "93.184.216.34:80" {
			t.Fatalf("private redirect reached dialer with %q (all=%v)", addr, dialed)
		}
	}

	// DNS rebinding between initial validation and dial: first lookup returns
	// public, dial-time lookup returns private; no connection may be attempted.
	var callMu sync.Mutex
	calls := 0
	rebindLookup := func(_ context.Context, _ string) ([]net.IPAddr, error) {
		callMu.Lock()
		defer callMu.Unlock()
		calls++
		if calls == 1 {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}
		return []net.IPAddr{{IP: net.ParseIP("10.0.0.9")}}, nil
	}
	dialed = nil
	if _, _, _, err := downloadSourceWith(context.Background(), "http://rebind.test/doc.txt", rebindLookup, recordDial); err == nil {
		t.Fatal("download after DNS rebinding must be rejected")
	}
	if len(dialed) != 0 {
		t.Fatalf("rebinding download reached dialer: %v", dialed)
	}
}
