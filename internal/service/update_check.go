package service

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Jarcem/S.E.A.N/internal/updatecheck"
	"github.com/Jarcem/S.E.A.N/internal/version"
)

// Settings keys for the update-check status and one-time notification marker.
const (
	updateCheckStatusSetting   = "update_check_status"
	updateCheckNotifiedSetting = "update_check_notified_version"
)

// RunUpdateCheck fetches the latest published GitHub Release, stores the
// result in settings for the monitor, and audits a newly discovered update (at
// most once per latest version). A failed check preserves the last known
// successful release metadata while recording the error and check time.
func (s *Service) RunUpdateCheck(ctx context.Context) (updatecheck.Result, error) {
	previous, _ := s.UpdateCheckStatus(ctx)
	checker := updatecheck.New(version.Version)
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
