package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"
)

const searchExperimentSetting = "snn_experiment"

// SearchExperiment describes one online randomized A/B experiment for the SNN
// activation layer. It is persisted as JSON in the settings table and, while
// enabled, overrides activation_enabled server-side so callers cannot self-select.
type SearchExperiment struct {
	ID        string  `json:"id"`
	Enabled   bool    `json:"enabled"`
	ScopeType string  `json:"scope_type,omitempty"` // "", "project", "knowledge_domain"
	ScopeID   string  `json:"scope_id,omitempty"`
	Salt      string  `json:"salt,omitempty"`
	StartAt   string  `json:"start_at,omitempty"`
	EndAt     string  `json:"end_at,omitempty"`
	Ratio     float64 `json:"ratio"` // fraction assigned to the on arm
}

// Validate checks the experiment config without touching storage.
func (e SearchExperiment) Validate() error {
	if e.ID == "" {
		return fmt.Errorf("experiment id is required")
	}
	if e.Ratio <= 0 || e.Ratio > 1 || math.IsNaN(e.Ratio) {
		return fmt.Errorf("ratio must be in (0,1], got %v", e.Ratio)
	}
	if e.ScopeType != "" && e.ScopeType != "project" && e.ScopeType != "knowledge_domain" {
		return fmt.Errorf("scope_type must be empty, project or knowledge_domain")
	}
	for _, ts := range []string{e.StartAt, e.EndAt} {
		if ts != "" {
			if _, err := time.Parse(time.RFC3339, ts); err != nil {
				return fmt.Errorf("invalid RFC3339 time %q: %w", ts, err)
			}
		}
	}
	return nil
}

// LoadSearchExperiment reads the current experiment config (zero value when absent).
func (s *Service) LoadSearchExperiment(ctx context.Context) (SearchExperiment, error) {
	raw, ok, err := s.St.GetSetting(ctx, searchExperimentSetting)
	if err != nil {
		return SearchExperiment{}, err
	}
	if !ok || raw == "" {
		return SearchExperiment{}, nil
	}
	var e SearchExperiment
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		return SearchExperiment{}, fmt.Errorf("parse %s: %w", searchExperimentSetting, err)
	}
	return e, nil
}

// SaveSearchExperiment validates and persists the experiment config and audits it.
func (s *Service) SaveSearchExperiment(ctx context.Context, e SearchExperiment, actor string) (SearchExperiment, error) {
	if err := e.Validate(); err != nil {
		return e, err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return e, err
	}
	if err := s.St.SetSetting(ctx, searchExperimentSetting, string(raw)); err != nil {
		return e, err
	}
	_ = s.audit(ctx, actor, "config_change", "snn_experiment", e.ID, "", "allow", fmt.Sprintf("enabled=%t ratio=%v", e.Enabled, e.Ratio))
	return e, nil
}

// assignExperiment returns the deterministic arm for one search when e is active
// and matches the search scope. assigned is false when no experiment applies.
func assignExperiment(e SearchExperiment, opts SearchOptions, now time.Time) (id, arm, source string, enabled, assigned bool) {
	if !e.Enabled || e.ID == "" {
		return "", "", "", false, false
	}
	if e.StartAt != "" {
		if t, err := time.Parse(time.RFC3339, e.StartAt); err == nil && now.Before(t) {
			return "", "", "", false, false
		}
	}
	if e.EndAt != "" {
		if t, err := time.Parse(time.RFC3339, e.EndAt); err == nil && now.After(t) {
			return "", "", "", false, false
		}
	}
	switch e.ScopeType {
	case "project":
		if e.ScopeID == "" || opts.ProjectID != e.ScopeID {
			return "", "", "", false, false
		}
	case "knowledge_domain":
		if e.ScopeID == "" || opts.KnowledgeDomain != e.ScopeID {
			return "", "", "", false, false
		}
	}
	unit := opts.SessionID
	if unit == "" {
		unit = opts.APIKeyID + ":" + now.UTC().Format("2006-01-02")
	}
	sum := sha256.Sum256([]byte(e.ID + ":" + unit + ":" + e.Salt))
	first8 := hex.EncodeToString(sum[:])[:8]
	n, _ := strconv.ParseUint(first8, 16, 32)
	bucket := float64(n) / float64(0xffffffff)
	if bucket < e.Ratio {
		return e.ID, "on", "hash", true, true
	}
	return e.ID, "off", "hash", false, true
}
