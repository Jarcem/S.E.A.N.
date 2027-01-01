// Package config loads SEAN's process configuration from the environment.
package config

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	Addr            string
	DataDir         string
	DBBackend       string
	SQLitePath      string
	PostgresDSN     string
	SearchBackend   string
	LanceDBPath     string
	EmbeddingAPIURL string
	EmbeddingAPIKey string
	EmbeddingModel  string
	EmbeddingDim    int
	LLMAPIURL       string
	LLMAPIKey       string
	LLMModel        string
	LLMEnabled      bool
	WorkerMode      string
	WorkerAddr      string
	PythonCommand   string
	PythonPath      string
	CacheDir        string
	ConfigSeed      int64
	BootstrapKey    string
	LogLevel        string

	// Input boundaries and abuse controls (M1.1-A R-06). Zero values are
	// replaced with the documented defaults by WithDefaults so configs built
	// directly in tests keep the same effective limits as config.Load().
	KeyRateLimitQPS      int
	KeyRateLimitBurst    int
	KeyMaxConcurrent     int
	AdminRateLimitPerMin int
	LoginMaxFailures     int
	LoginLockSeconds     int
	TrustProxy           bool
	CookieSecure         bool
	MaxUploadMB          int

	// Optional C-end client compatibility adapters (manual start/stop in the
	// admin console; never auto-started by the server).
	ClientAdaptersDir      string
	AdapterAntigravityAddr string
	AdapterMuseAddr        string
	AdapterBaseURL         string
	AdapterAgentKey        string
}

// Default values for the input-boundary settings. Keep these compatible with
// the pre-R-06 behavior where applicable (cookie Secure off, no proxy trust).
const (
	DefaultKeyRateLimitQPS      = 100
	DefaultKeyRateLimitBurst    = 200
	DefaultKeyMaxConcurrent     = 32
	DefaultAdminRateLimitPerMin = 600
	DefaultLoginMaxFailures     = 5
	DefaultLoginLockSeconds     = 900
	DefaultTrustProxy           = false
	DefaultCookieSecure         = false
	DefaultMaxUploadMB          = 512
)

// WithDefaults returns a copy of c with non-positive input-boundary settings
// replaced by their documented defaults. It never modifies unrelated fields so
// callers that construct Config directly (tests, tools) stay compatible.
func (c Config) WithDefaults() Config {
	if c.KeyRateLimitQPS <= 0 {
		c.KeyRateLimitQPS = DefaultKeyRateLimitQPS
	}
	if c.KeyRateLimitBurst <= 0 {
		c.KeyRateLimitBurst = DefaultKeyRateLimitBurst
	}
	if c.KeyMaxConcurrent <= 0 {
		c.KeyMaxConcurrent = DefaultKeyMaxConcurrent
	}
	if c.AdminRateLimitPerMin <= 0 {
		c.AdminRateLimitPerMin = DefaultAdminRateLimitPerMin
	}
	if c.LoginMaxFailures <= 0 {
		c.LoginMaxFailures = DefaultLoginMaxFailures
	}
	if c.LoginLockSeconds <= 0 {
		c.LoginLockSeconds = DefaultLoginLockSeconds
	}
	if c.MaxUploadMB <= 0 {
		c.MaxUploadMB = DefaultMaxUploadMB
	}
	return c
}

// MaxUploadBytes is the single-request upload body cap derived from MaxUploadMB.
func (c Config) MaxUploadBytes() int64 {
	mb := c.MaxUploadMB
	if mb <= 0 {
		mb = DefaultMaxUploadMB
	}
	return int64(mb) << 20
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func envBool(key string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch v {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

// Load reads only environment and filesystem locations; it does not touch the database.
func Load() Config {
	dataDir := env("SEAN_DATA_DIR", "data")
	absData, _ := filepath.Abs(dataDir)
	dbBackend := strings.ToLower(env("DB_BACKEND", "sqlite"))
	sqlitePath := env("SQLITE_PATH", filepath.Join(dataDir, "sean.db"))
	if !filepath.IsAbs(sqlitePath) {
		if p, err := filepath.Abs(sqlitePath); err == nil {
			sqlitePath = p
		}
	}
	lancedbPath := env("LANCEDB_PATH", filepath.Join(dataDir, "lancedb"))
	if !filepath.IsAbs(lancedbPath) {
		if p, err := filepath.Abs(lancedbPath); err == nil {
			lancedbPath = p
		}
	}
	cacheDir := env("SEAN_CACHE_DIR", filepath.Join(dataDir, "cache"))
	if !filepath.IsAbs(cacheDir) {
		if p, err := filepath.Abs(cacheDir); err == nil {
			cacheDir = p
		}
	}
	seedStr := strings.TrimSpace(os.Getenv("MVP_CONFIG_SEED"))
	var seed int64
	if seedStr != "" {
		seed, _ = strconv.ParseInt(seedStr, 10, 64)
	}
	if seed == 0 {
		seed = randomSeed()
	}
	return Config{
		Addr:            env("SEAN_ADDR", ":8000"),
		DataDir:         absData,
		DBBackend:       dbBackend,
		SQLitePath:      sqlitePath,
		PostgresDSN:     strings.TrimSpace(os.Getenv("POSTGRES_DSN")),
		SearchBackend:   strings.ToLower(env("SEARCH_BACKEND", "lancedb")),
		LanceDBPath:     lancedbPath,
		EmbeddingAPIURL: strings.TrimSpace(os.Getenv("EMBEDDING_API_BASE")),
		EmbeddingAPIKey: strings.TrimSpace(os.Getenv("EMBEDDING_API_KEY")),
		EmbeddingModel:  env("EMBEDDING_MODEL", "sean-hash-64"),
		EmbeddingDim:    envInt("EMBEDDING_DIM", 64),
		LLMAPIURL:       strings.TrimSpace(os.Getenv("LLM_API_BASE")),
		LLMAPIKey:       strings.TrimSpace(os.Getenv("LLM_API_KEY")),
		LLMModel:        env("LLM_MODEL", ""),
		LLMEnabled:      envBool("LLM_ENABLED", false),
		WorkerMode:      strings.ToLower(env("SEAN_WORKER_MODE", "embedded")),
		WorkerAddr:      env("SEAN_WORKER_ADDR", "127.0.0.1:8765"),
		PythonCommand:   env("SEAN_PYTHON", "python"),
		PythonPath:      env("SEAN_PYTHONPATH", "python"),
		CacheDir:        cacheDir,
		ConfigSeed:      seed,
		BootstrapKey:    strings.TrimSpace(os.Getenv("SEAN_BOOTSTRAP_KEY")),
		LogLevel:        env("SEAN_LOG_LEVEL", "info"),

		KeyRateLimitQPS:      envInt("SEAN_KEY_RATE_LIMIT_QPS", DefaultKeyRateLimitQPS),
		KeyRateLimitBurst:    envInt("SEAN_KEY_RATE_LIMIT_BURST", DefaultKeyRateLimitBurst),
		KeyMaxConcurrent:     envInt("SEAN_KEY_MAX_CONCURRENT", DefaultKeyMaxConcurrent),
		AdminRateLimitPerMin: envInt("SEAN_ADMIN_RATE_LIMIT_PER_MIN", DefaultAdminRateLimitPerMin),
		LoginMaxFailures:     envInt("SEAN_LOGIN_MAX_FAILURES", DefaultLoginMaxFailures),
		LoginLockSeconds:     envInt("SEAN_LOGIN_LOCK_SECONDS", DefaultLoginLockSeconds),
		TrustProxy:           envBool("SEAN_TRUST_PROXY", DefaultTrustProxy),
		CookieSecure:         envBool("SEAN_COOKIE_SECURE", DefaultCookieSecure),
		MaxUploadMB:          envInt("SEAN_MAX_UPLOAD_MB", DefaultMaxUploadMB),

		ClientAdaptersDir:      strings.TrimSpace(os.Getenv("SEAN_CLIENT_ADAPTERS_DIR")),
		AdapterAntigravityAddr: env("SEAN_ADAPTER_ANTIGRAVITY_ADDR", "127.0.0.1:18080"),
		AdapterMuseAddr:        env("SEAN_ADAPTER_MUSE_ADDR", "127.0.0.1:18081"),
		AdapterBaseURL:         strings.TrimSpace(os.Getenv("SEAN_ADAPTER_BASE_URL")),
		AdapterAgentKey:        adapterAgentKey(),
	}
}

// adapterAgentKey prefers the dedicated adapter variable and falls back to the
// already-documented SEAN_AGENT_KEY hook variable. The value is only passed to
// adapter child processes; it is never persisted or returned by the API.
func adapterAgentKey() string {
	if v := strings.TrimSpace(os.Getenv("SEAN_ADAPTER_AGENT_KEY")); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("SEAN_AGENT_KEY"))
}

func randomSeed() int64 {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		v := int64(binary.LittleEndian.Uint64(b[:]) & 0x7fffffffffffffff)
		if v != 0 {
			return v
		}
	}
	return 1
}

func (c Config) Validate() error {
	if c.Addr == "" {
		return fmt.Errorf("SEAN_ADDR is empty")
	}
	switch c.DBBackend {
	case "sqlite", "postgres":
	default:
		return fmt.Errorf("unsupported DB_BACKEND %q (want sqlite or postgres)", c.DBBackend)
	}
	if c.SearchBackend != "lancedb" && c.SearchBackend != "embedded" {
		return fmt.Errorf("unsupported SEARCH_BACKEND %q (want lancedb or embedded)", c.SearchBackend)
	}
	switch c.WorkerMode {
	case "embedded", "external":
	default:
		return fmt.Errorf("unsupported SEAN_WORKER_MODE %q (want embedded or external)", c.WorkerMode)
	}
	if c.EmbeddingDim < 8 || c.EmbeddingDim > 4096 {
		return fmt.Errorf("EMBEDDING_DIM must be in [8,4096]")
	}
	return nil
}
