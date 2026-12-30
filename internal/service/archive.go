package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/Jarcem/SEAN/internal/archive"
)

const archiveConfigSetting = "archive_config"

// ArchiveConfig is the persisted archive configuration (R-05). Local is the
// default. The OSS fields are reserved for a future integration: selecting the
// oss backend makes audit retention fail explicitly before deleting rows and
// never performs network I/O (see internal/archive).
//
// OSSAccessKeySecret is write-only at the API boundary: it is persisted so a
// future OSS integration can use it, but Load/Save views never return it.
type ArchiveConfig struct {
	Backend            string `json:"backend"`
	OSSEndpoint        string `json:"oss_endpoint"`
	OSSBucket          string `json:"oss_bucket"`
	OSSRegion          string `json:"oss_region"`
	OSSPrefix          string `json:"oss_prefix"`
	OSSAccessKeyID     string `json:"oss_access_key_id"`
	OSSAccessKeySecret string `json:"oss_access_key_secret,omitempty"`
}

// DefaultArchiveConfig returns the safe local default.
func DefaultArchiveConfig() ArchiveConfig {
	return ArchiveConfig{Backend: archive.BackendLocal}
}

// normalizeArchiveConfig trims user input and canonicalizes the backend name.
func normalizeArchiveConfig(c ArchiveConfig) ArchiveConfig {
	c.Backend = strings.ToLower(strings.TrimSpace(c.Backend))
	if c.Backend == "" {
		c.Backend = archive.BackendLocal
	}
	c.OSSEndpoint = strings.TrimSpace(c.OSSEndpoint)
	c.OSSBucket = strings.TrimSpace(c.OSSBucket)
	c.OSSRegion = strings.TrimSpace(c.OSSRegion)
	c.OSSPrefix = strings.TrimSpace(c.OSSPrefix)
	c.OSSAccessKeyID = strings.TrimSpace(c.OSSAccessKeyID)
	c.OSSAccessKeySecret = strings.TrimSpace(c.OSSAccessKeySecret)
	return c
}

// Validate checks the archive configuration. For the reserved OSS backend the
// connection fields (endpoint, bucket, region, access key id, secret) are
// required even though no network call is made yet, so a config saved for a
// future integration is complete and mistakes surface immediately.
func (c ArchiveConfig) Validate() error {
	backend := strings.ToLower(strings.TrimSpace(c.Backend))
	if backend == "" {
		backend = archive.BackendLocal
	}
	if backend != archive.BackendLocal && backend != archive.BackendOSS {
		return fmt.Errorf("backend must be local or oss, got %q", c.Backend)
	}
	endpoint := strings.TrimSpace(c.OSSEndpoint)
	if endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("oss_endpoint must be an http(s) URL")
		}
	}
	bucket := strings.TrimSpace(c.OSSBucket)
	if bucket != "" && strings.ContainsAny(bucket, "/\\ \t\r\n") {
		return fmt.Errorf("oss_bucket must not contain path separators or whitespace")
	}
	if backend == archive.BackendOSS {
		if endpoint == "" {
			return fmt.Errorf("oss_endpoint is required when backend=oss")
		}
		if bucket == "" {
			return fmt.Errorf("oss_bucket is required when backend=oss")
		}
		if strings.TrimSpace(c.OSSRegion) == "" {
			return fmt.Errorf("oss_region is required when backend=oss")
		}
		if strings.TrimSpace(c.OSSAccessKeyID) == "" {
			return fmt.Errorf("oss_access_key_id is required when backend=oss")
		}
		if strings.TrimSpace(c.OSSAccessKeySecret) == "" {
			return fmt.Errorf("oss_access_key_secret is required when backend=oss")
		}
	}
	return nil
}

// ArchiveConfigView is the API-safe representation of ArchiveConfig. The
// access key secret is never included; callers only learn whether one is
// stored via has_secret.
type ArchiveConfigView struct {
	Backend         string `json:"backend"`
	OSSEndpoint     string `json:"oss_endpoint"`
	OSSBucket       string `json:"oss_bucket"`
	OSSRegion       string `json:"oss_region"`
	OSSPrefix       string `json:"oss_prefix"`
	OSSAccessKeyID  string `json:"oss_access_key_id"`
	HasSecret       bool   `json:"has_secret"`
	SecretWriteOnly bool   `json:"secret_write_only"`
	OSSImplemented  bool   `json:"oss_implemented"`
	OSSStatus       string `json:"oss_status"`
	OSSNote         string `json:"oss_note"`
}

// View returns the redacted API representation. The secret is never copied.
func (c ArchiveConfig) View() ArchiveConfigView {
	return ArchiveConfigView{
		Backend:         c.Backend,
		OSSEndpoint:     c.OSSEndpoint,
		OSSBucket:       c.OSSBucket,
		OSSRegion:       c.OSSRegion,
		OSSPrefix:       c.OSSPrefix,
		OSSAccessKeyID:  c.OSSAccessKeyID,
		HasSecret:       c.OSSAccessKeySecret != "",
		SecretWriteOnly: true,
		OSSImplemented:  false,
		OSSStatus:       "reserved_not_connected",
		OSSNote:         "OSS 归档未对接（预留）：选择 oss 时审计归档会明确失败且不删除审计行，不发起网络请求",
	}
}

// LoadArchiveConfig reads archive_config from settings, falling back to the
// local default when unset. It returns the full config including the stored
// secret; API handlers must render View() instead.
func (s *Service) LoadArchiveConfig(ctx context.Context) (ArchiveConfig, error) {
	cfg := DefaultArchiveConfig()
	raw, ok, err := s.St.GetSetting(ctx, archiveConfigSetting)
	if err != nil {
		return cfg, err
	}
	if ok && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return cfg, fmt.Errorf("parse %s: %w", archiveConfigSetting, err)
		}
	}
	return normalizeArchiveConfig(cfg), nil
}

// SaveArchiveConfig validates and persists archive_config. An empty incoming
// oss_access_key_secret preserves the already stored secret (write-only
// semantics); a non-empty secret replaces it. It writes a config_change audit
// event that never contains the secret.
func (s *Service) SaveArchiveConfig(ctx context.Context, cfg ArchiveConfig, actor string) (ArchiveConfig, error) {
	existing, err := s.LoadArchiveConfig(ctx)
	if err != nil {
		return cfg, err
	}
	cfg = normalizeArchiveConfig(cfg)
	if cfg.OSSAccessKeySecret == "" {
		cfg.OSSAccessKeySecret = existing.OSSAccessKeySecret
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return cfg, err
	}
	if err := s.St.SetSetting(ctx, archiveConfigSetting, string(raw)); err != nil {
		return cfg, err
	}
	detail := fmt.Sprintf("backend=%s oss_endpoint=%s oss_bucket=%s oss_region=%s oss_prefix=%s oss_access_key_id=%s has_secret=%t",
		cfg.Backend, cfg.OSSEndpoint, cfg.OSSBucket, cfg.OSSRegion, cfg.OSSPrefix, cfg.OSSAccessKeyID, cfg.OSSAccessKeySecret != "")
	_ = s.audit(ctx, actor, "config_change", "archive_config", "default", "", "allow", detail)
	return cfg, nil
}

// archiverFor builds the archiver selected by the persisted archive_config.
func (s *Service) archiverFor(ctx context.Context) (archive.Archiver, error) {
	cfg, err := s.LoadArchiveConfig(ctx)
	if err != nil {
		return nil, err
	}
	return archive.New(archive.Config{
		Backend:            cfg.Backend,
		DataDir:            s.Cfg.DataDir,
		OSSEndpoint:        cfg.OSSEndpoint,
		OSSBucket:          cfg.OSSBucket,
		OSSRegion:          cfg.OSSRegion,
		OSSPrefix:          cfg.OSSPrefix,
		OSSAccessKeyID:     cfg.OSSAccessKeyID,
		OSSAccessKeySecret: cfg.OSSAccessKeySecret,
	})
}
