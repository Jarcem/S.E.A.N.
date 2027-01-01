package config

import "testing"

func clearInputBoundaryEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"SEAN_KEY_RATE_LIMIT_QPS",
		"SEAN_KEY_RATE_LIMIT_BURST",
		"SEAN_KEY_MAX_CONCURRENT",
		"SEAN_ADMIN_RATE_LIMIT_PER_MIN",
		"SEAN_LOGIN_MAX_FAILURES",
		"SEAN_LOGIN_LOCK_SECONDS",
		"SEAN_TRUST_PROXY",
		"SEAN_COOKIE_SECURE",
		"SEAN_MAX_UPLOAD_MB",
	} {
		t.Setenv(key, "")
	}
}

func TestLoadInputBoundaryDefaults(t *testing.T) {
	clearInputBoundaryEnv(t)
	cfg := Load()
	if cfg.KeyRateLimitQPS != 100 || cfg.KeyRateLimitBurst != 200 || cfg.KeyMaxConcurrent != 32 {
		t.Fatalf("key limits = qps:%d burst:%d concurrent:%d, want 100/200/32", cfg.KeyRateLimitQPS, cfg.KeyRateLimitBurst, cfg.KeyMaxConcurrent)
	}
	if cfg.AdminRateLimitPerMin != 600 {
		t.Fatalf("AdminRateLimitPerMin = %d, want 600", cfg.AdminRateLimitPerMin)
	}
	if cfg.LoginMaxFailures != 5 || cfg.LoginLockSeconds != 900 {
		t.Fatalf("login limits = failures:%d lock:%d, want 5/900", cfg.LoginMaxFailures, cfg.LoginLockSeconds)
	}
	if cfg.TrustProxy || cfg.CookieSecure {
		t.Fatalf("secure defaults changed: trust_proxy=%v cookie_secure=%v, want false/false", cfg.TrustProxy, cfg.CookieSecure)
	}
	if cfg.MaxUploadMB != 512 || cfg.MaxUploadBytes() != 512<<20 {
		t.Fatalf("upload cap = %d MiB / %d bytes, want 512 MiB", cfg.MaxUploadMB, cfg.MaxUploadBytes())
	}
}

func TestLoadInputBoundaryOverrides(t *testing.T) {
	clearInputBoundaryEnv(t)
	t.Setenv("SEAN_KEY_RATE_LIMIT_QPS", "7")
	t.Setenv("SEAN_KEY_RATE_LIMIT_BURST", "11")
	t.Setenv("SEAN_KEY_MAX_CONCURRENT", "3")
	t.Setenv("SEAN_ADMIN_RATE_LIMIT_PER_MIN", "13")
	t.Setenv("SEAN_LOGIN_MAX_FAILURES", "2")
	t.Setenv("SEAN_LOGIN_LOCK_SECONDS", "17")
	t.Setenv("SEAN_TRUST_PROXY", "true")
	t.Setenv("SEAN_COOKIE_SECURE", "1")
	t.Setenv("SEAN_MAX_UPLOAD_MB", "2")
	cfg := Load()
	if cfg.KeyRateLimitQPS != 7 || cfg.KeyRateLimitBurst != 11 || cfg.KeyMaxConcurrent != 3 {
		t.Fatalf("key limits = %d/%d/%d, want 7/11/3", cfg.KeyRateLimitQPS, cfg.KeyRateLimitBurst, cfg.KeyMaxConcurrent)
	}
	if cfg.AdminRateLimitPerMin != 13 || cfg.LoginMaxFailures != 2 || cfg.LoginLockSeconds != 17 {
		t.Fatalf("limits = admin:%d failures:%d lock:%d, want 13/2/17", cfg.AdminRateLimitPerMin, cfg.LoginMaxFailures, cfg.LoginLockSeconds)
	}
	if !cfg.TrustProxy || !cfg.CookieSecure || cfg.MaxUploadMB != 2 || cfg.MaxUploadBytes() != 2<<20 {
		t.Fatalf("bool/upload overrides = trust:%v secure:%v upload:%d", cfg.TrustProxy, cfg.CookieSecure, cfg.MaxUploadMB)
	}
}

func TestConfigWithDefaultsIsCompatibleWithZeroConfig(t *testing.T) {
	cfg := Config{}.WithDefaults()
	if cfg.KeyRateLimitQPS != DefaultKeyRateLimitQPS || cfg.KeyRateLimitBurst != DefaultKeyRateLimitBurst || cfg.KeyMaxConcurrent != DefaultKeyMaxConcurrent {
		t.Fatalf("key defaults = %d/%d/%d", cfg.KeyRateLimitQPS, cfg.KeyRateLimitBurst, cfg.KeyMaxConcurrent)
	}
	if cfg.AdminRateLimitPerMin != DefaultAdminRateLimitPerMin || cfg.LoginMaxFailures != DefaultLoginMaxFailures || cfg.LoginLockSeconds != DefaultLoginLockSeconds {
		t.Fatalf("admin/login defaults = %d/%d/%d", cfg.AdminRateLimitPerMin, cfg.LoginMaxFailures, cfg.LoginLockSeconds)
	}
	if cfg.TrustProxy || cfg.CookieSecure || cfg.MaxUploadMB != DefaultMaxUploadMB {
		t.Fatalf("compat defaults = trust:%v secure:%v upload:%d", cfg.TrustProxy, cfg.CookieSecure, cfg.MaxUploadMB)
	}
	// Explicitly configured values must be preserved.
	custom := Config{KeyRateLimitQPS: 3, MaxUploadMB: 4, TrustProxy: true, CookieSecure: true}.WithDefaults()
	if custom.KeyRateLimitQPS != 3 || custom.MaxUploadMB != 4 || !custom.TrustProxy || !custom.CookieSecure {
		t.Fatalf("WithDefaults overwrote explicit values: %+v", custom)
	}
}

func TestLoadClientAdapterDefaultsAndOverrides(t *testing.T) {
	for _, key := range []string{
		"SEAN_CLIENT_ADAPTERS_DIR",
		"SEAN_ADAPTER_ANTIGRAVITY_ADDR",
		"SEAN_ADAPTER_MUSE_ADDR",
		"SEAN_ADAPTER_BASE_URL",
		"SEAN_ADAPTER_AGENT_KEY",
		"SEAN_AGENT_KEY",
	} {
		t.Setenv(key, "")
	}
	cfg := Load()
	if cfg.AdapterAntigravityAddr != "127.0.0.1:18080" || cfg.AdapterMuseAddr != "127.0.0.1:18081" {
		t.Fatalf("adapter defaults = %q / %q", cfg.AdapterAntigravityAddr, cfg.AdapterMuseAddr)
	}
	if cfg.ClientAdaptersDir != "" || cfg.AdapterBaseURL != "" || cfg.AdapterAgentKey != "" {
		t.Fatalf("unexpected adapter option defaults: %+v", cfg)
	}

	t.Setenv("SEAN_CLIENT_ADAPTERS_DIR", "/tmp/sean-adapters")
	t.Setenv("SEAN_ADAPTER_ANTIGRAVITY_ADDR", "127.0.0.1:19080")
	t.Setenv("SEAN_ADAPTER_MUSE_ADDR", "127.0.0.1:19081")
	t.Setenv("SEAN_ADAPTER_BASE_URL", "http://127.0.0.1:9000")
	t.Setenv("SEAN_ADAPTER_AGENT_KEY", "adapter-key")
	t.Setenv("SEAN_AGENT_KEY", "fallback-key")
	cfg = Load()
	if cfg.ClientAdaptersDir != "/tmp/sean-adapters" || cfg.AdapterAntigravityAddr != "127.0.0.1:19080" ||
		cfg.AdapterMuseAddr != "127.0.0.1:19081" || cfg.AdapterBaseURL != "http://127.0.0.1:9000" ||
		cfg.AdapterAgentKey != "adapter-key" {
		t.Fatalf("adapter overrides = %+v", cfg)
	}

	// The dedicated adapter variable is optional; SEAN_AGENT_KEY is the
	// documented fallback for hook deployments.
	t.Setenv("SEAN_ADAPTER_AGENT_KEY", "")
	cfg = Load()
	if cfg.AdapterAgentKey != "fallback-key" {
		t.Fatalf("adapter fallback key = %q, want fallback-key", cfg.AdapterAgentKey)
	}
}
