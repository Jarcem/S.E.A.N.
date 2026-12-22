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
	}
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
