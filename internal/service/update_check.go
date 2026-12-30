package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Jarcem/SEAN/internal/updatecheck"
	"github.com/Jarcem/SEAN/internal/version"
)

// Settings keys for the update-check status, config and one-time notification.
const (
	updateCheckStatusSetting   = "update_check_status"
	updateCheckConfigSetting   = "update_check_config"
	updateCheckNotifiedSetting = "update_check_notified_version"
)

// UpdateCheckConfig is the persisted, Web-UI-managed update-check configuration.
// Effective defaults fall back to environment variables when no saved config
// exists (or for URL/token when the saved value is empty).
type UpdateCheckConfig struct {
	Enabled         bool   `json:"enabled"`
	IntervalMinutes int    `json:"interval_minutes"`
	ReleaseAPIURL   string `json:"release_api_url,omitempty"`
	// Token is write-only: accepted by the config API but never returned.
	Token    string `json:"-"`
	TokenSet bool   `json:"token_set,omitempty"`
}

// updateCheckStoredConfig is the settings JSON shape. Pointer fields let us
// distinguish "not stored" from an explicit false/zero when merging defaults.
type updateCheckStoredConfig struct {
	Enabled         *bool  `json:"enabled,omitempty"`
	IntervalMinutes *int   `json:"interval_minutes,omitempty"`
	ReleaseAPIURL   string `json:"release_api_url,omitempty"`
	Token           string `json:"token,omitempty"`
}

// DefaultUpdateCheckConfig returns the shipped defaults (enabled, hourly,
// GitHub Releases latest API, no optional token).
func DefaultUpdateCheckConfig() UpdateCheckConfig {
	return UpdateCheckConfig{Enabled: true, IntervalMinutes: 60}
}

func updateCheckEnvEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SEAN_UPDATE_CHECK_ENABLED"))) {
	case "0", "false", "no", "off", "disabled":
		return false
	default:
		return true
	}
}

func updateCheckEnvIntervalMinutes() int {
	if v := strings.TrimSpace(os.Getenv("SEAN_UPDATE_CHECK_INTERVAL")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			minutes := int(d / time.Minute)
			if minutes < 1 {
				minutes = 1
			}
			if minutes > 10080 {
				minutes = 10080
			}
			return minutes
		}
	}
	return 60
}

// Validate checks the persisted update-check config.
func (c UpdateCheckConfig) Validate() error {
	if c.IntervalMinutes < 1 || c.IntervalMinutes > 10080 {
		return fmt.Errorf("interval_minutes must be in [1,10080], got %d", c.IntervalMinutes)
	}
	if raw := strings.TrimSpace(c.ReleaseAPIURL); raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("release_api_url must be an http(s) URL with a host")
		}
	}
	return nil
}

// LoadUpdateCheckConfig loads the persisted config, falling back to environment
// defaults when no config row exists. Empty saved URL/token fall back to the
// environment (SEAN_UPDATE_CHECK_URL / SEAN_UPDATE_CHECK_TOKEN).
func (s *Service) LoadUpdateCheckConfig(ctx context.Context) (UpdateCheckConfig, error) {
	cfg := DefaultUpdateCheckConfig()
	raw, ok, err := s.St.GetSetting(ctx, updateCheckConfigSetting)
	if err != nil {
		return cfg, err
	}
	saved := ok && strings.TrimSpace(raw) != ""
	if saved {
		var stored updateCheckStoredConfig
		if err := json.Unmarshal([]byte(raw), &stored); err != nil {
			return cfg, fmt.Errorf("parse %s: %w", updateCheckConfigSetting, err)
		}
		if stored.Enabled != nil {
			cfg.Enabled = *stored.Enabled
		}
		if stored.IntervalMinutes != nil {
			cfg.IntervalMinutes = *stored.IntervalMinutes
		}
		cfg.ReleaseAPIURL = strings.TrimSpace(stored.ReleaseAPIURL)
		cfg.Token = strings.TrimSpace(stored.Token)
	} else {
		cfg.Enabled = updateCheckEnvEnabled()
		cfg.IntervalMinutes = updateCheckEnvIntervalMinutes()
	}
	if cfg.IntervalMinutes < 1 || cfg.IntervalMinutes > 10080 {
		cfg.IntervalMinutes = 60
	}
	if cfg.ReleaseAPIURL == "" {
		cfg.ReleaseAPIURL = strings.TrimSpace(os.Getenv("SEAN_UPDATE_CHECK_URL"))
	}
	if cfg.Token == "" {
		cfg.Token = strings.TrimSpace(os.Getenv("SEAN_UPDATE_CHECK_TOKEN"))
	}
	cfg.TokenSet = cfg.Token != ""
	return cfg, nil
}

// SaveUpdateCheckConfig validates and persists the config and audits it. An
// empty token keeps the previously stored token (environment tokens are never
// persisted unless explicitly submitted); a non-empty token replaces it.
func (s *Service) SaveUpdateCheckConfig(ctx context.Context, cfg UpdateCheckConfig, actor string) (UpdateCheckConfig, error) {
	cfg.ReleaseAPIURL = strings.TrimSpace(cfg.ReleaseAPIURL)
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	storedToken := ""
	if raw, ok, err := s.St.GetSetting(ctx, updateCheckConfigSetting); err == nil && ok && strings.TrimSpace(raw) != "" {
		var prev updateCheckStoredConfig
		if jerr := json.Unmarshal([]byte(raw), &prev); jerr == nil {
			storedToken = strings.TrimSpace(prev.Token)
		}
	}
	token := strings.TrimSpace(cfg.Token)
	if token == "" {
		token = storedToken
	}
	stored := updateCheckStoredConfig{
		Enabled:         &cfg.Enabled,
		IntervalMinutes: &cfg.IntervalMinutes,
		ReleaseAPIURL:   cfg.ReleaseAPIURL,
		Token:           token,
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return cfg, err
	}
	if err := s.St.SetSetting(ctx, updateCheckConfigSetting, string(raw)); err != nil {
		return cfg, err
	}
	cfg.Token = token
	cfg.TokenSet = token != ""
	_ = s.audit(ctx, actor, "config_change", "update_check_config", "default", "", "allow",
		fmt.Sprintf("enabled=%t interval_minutes=%d release_api_url=%s token_set=%t", cfg.Enabled, cfg.IntervalMinutes, cfg.ReleaseAPIURL, cfg.TokenSet))
	// Wake the periodic checker so a changed interval/enabled flag is applied
	// immediately instead of waiting for the previous timer to expire.
	if s.updateCheckWake != nil {
		select {
		case s.updateCheckWake <- struct{}{}:
		default:
		}
	}
	return cfg, nil
}

// UpdateCheckConfigChanged returns a channel that receives a signal whenever
// the persisted update-check configuration is saved. The channel is buffered
// (size 1) and coalesces bursts, so callers should reload the config after
// receiving a signal.
func (s *Service) UpdateCheckConfigChanged() <-chan struct{} {
	return s.updateCheckWake
}

// RunUpdateCheck fetches the latest published GitHub Release, stores the
// result in settings for the monitor, and audits a newly discovered update (at
// most once per latest version). A failed check preserves the last known
// successful release metadata while recording the error and check time.
func (s *Service) RunUpdateCheck(ctx context.Context) (updatecheck.Result, error) {
	previous, _ := s.UpdateCheckStatus(ctx)
	cfg, cfgErr := s.LoadUpdateCheckConfig(ctx)
	if cfgErr != nil {
		cfg = DefaultUpdateCheckConfig()
	}
	checker := updatecheck.New(version.Version)
	if strings.TrimSpace(cfg.ReleaseAPIURL) != "" {
		checker.ReleaseAPI = cfg.ReleaseAPIURL
	}
	if strings.TrimSpace(cfg.Token) != "" {
		checker.Token = cfg.Token
	}
	result, err := checker.Check(ctx)
	if err != nil {
		result.Status = "error"
		if result.CheckedAt == "" {
			result.CheckedAt = checker.NowForResult()
		}
		if previous.Status == "ok" {
			result.LatestVersion = previous.LatestVersion
			result.LatestTag = previous.LatestTag
			result.ReleaseName = previous.ReleaseName
			result.LatestURL = previous.LatestURL
			result.PublishedAt = previous.PublishedAt
			result.UpdateAvailable = previous.UpdateAvailable
		}
	} else if result.UpdateAvailable && result.LatestVersion != "" {
		notified := ""
		if raw, ok, gerr := s.St.GetSetting(ctx, updateCheckNotifiedSetting); gerr == nil && ok {
			notified = raw
		}
		if notified != result.LatestVersion {
			if serr := s.St.SetSetting(ctx, updateCheckNotifiedSetting, result.LatestVersion); serr == nil {
				_ = s.audit(ctx, "system", "update_available", "release", result.LatestVersion, "", "allow",
					fmt.Sprintf("current=%s latest=%s url=%s", result.CurrentVersion, result.LatestVersion, result.LatestURL))
			}
		}
	}
	if raw, merr := json.Marshal(result); merr == nil {
		_ = s.St.SetSetting(ctx, updateCheckStatusSetting, string(raw))
	}
	return result, err
}

// UpdateCheckStatus returns the last persisted update-check result. When no
// check has run yet it reports status "not_checked" with the current version.
func (s *Service) UpdateCheckStatus(ctx context.Context) (updatecheck.Result, error) {
	out := updatecheck.Result{CurrentVersion: version.Version, Status: "not_checked", Source: updatecheck.Source}
	raw, ok, err := s.St.GetSetting(ctx, updateCheckStatusSetting)
	if err != nil {
		return out, err
	}
	if !ok || raw == "" {
		return out, nil
	}
	var stored updatecheck.Result
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		out.Status = "error"
		out.Error = "decode persisted update check status: " + err.Error()
		return out, nil
	}
	if stored.CurrentVersion == "" {
		stored.CurrentVersion = version.Version
	}
	if stored.Source == "" {
		stored.Source = updatecheck.Source
	}
	if stored.Status == "" {
		stored.Status = "error"
	}
	return stored, nil
}
