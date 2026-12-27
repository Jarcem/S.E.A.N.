// Package snneval implements the SNN-V4 offline evaluation harness: evalset
// parsing, paired on/off HTTP calls, SNN-V metric computation, review-based
// error-citation reporting and artifact writers.
package snneval

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// Stratum names locked by the SNN-V detail design (§1.1).
const (
	StratumSNNWin     = "snn_win"
	StratumAlreadyHit = "already_hit"
	StratumNoRelation = "no_relation"
	StratumAmbiguous  = "ambiguous"
)

var allowedStrata = map[string]bool{
	StratumSNNWin:     true,
	StratumAlreadyHit: true,
	StratumNoRelation: true,
	StratumAmbiguous:  true,
}

// EvalContext carries optional per-case context. session_id is sent both as
// the request body session_id and as X-SEAN-Session-Id.
type EvalContext struct {
	SessionID string `json:"session_id,omitempty"`
	PostID    string `json:"post_id,omitempty"`
}

// EvalCase is one line of evalset.jsonl (SNN-V detail design §1.1).
type EvalCase struct {
	CaseID             string      `json:"case_id"`
	Query              string      `json:"query"`
	ProjectID          string      `json:"project_id,omitempty"`
	KnowledgeDomain    string      `json:"knowledge_domain,omitempty"`
	Context            EvalContext `json:"context,omitempty"`
	GoldKnowledgeIDs   []string    `json:"gold_knowledge_ids"`
	AcceptableExtraIDs []string    `json:"acceptable_extra_ids,omitempty"`
	MustNotIDs         []string    `json:"must_not_ids,omitempty"`
	Stratum            string      `json:"stratum"`
	Reason             string      `json:"reason,omitempty"`
	ReviewedBy         string      `json:"reviewed_by,omitempty"`
}

// ParseEvalset parses and validates a JSONL evalset. Blank lines are ignored.
// An empty input yields an empty case list and no error; callers decide whether
// an empty evalset is acceptable.
func ParseEvalset(r io.Reader) ([]EvalCase, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	cases := make([]EvalCase, 0)
	seen := make(map[string]int)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var c EvalCase
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return nil, fmt.Errorf("evalset line %d: invalid JSON: %w", lineNo, err)
		}
		if err := validateEvalCase(&c); err != nil {
			return nil, fmt.Errorf("evalset line %d: %w", lineNo, err)
		}
		if prev, dup := seen[c.CaseID]; dup {
			return nil, fmt.Errorf("evalset line %d: duplicate case_id %q (first seen on line %d)", lineNo, c.CaseID, prev)
		}
		seen[c.CaseID] = lineNo
		cases = append(cases, c)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read evalset: %w", err)
	}
	return cases, nil
}

func validateEvalCase(c *EvalCase) error {
	c.CaseID = strings.TrimSpace(c.CaseID)
	if c.CaseID == "" {
		return fmt.Errorf("case_id is required")
	}
	if strings.TrimSpace(c.Query) == "" {
		return fmt.Errorf("case_id %q: query is required", c.CaseID)
	}
	c.Stratum = strings.ToLower(strings.TrimSpace(c.Stratum))
	if c.Stratum == "" {
		return fmt.Errorf("case_id %q: stratum is required", c.CaseID)
	}
	if !allowedStrata[c.Stratum] {
		return fmt.Errorf("case_id %q: stratum must be one of snn_win, already_hit, no_relation, ambiguous; got %q", c.CaseID, c.Stratum)
	}
	gold, err := normalizeIDList(c.GoldKnowledgeIDs, "gold_knowledge_ids")
	if err != nil {
		return fmt.Errorf("case_id %q: %w", c.CaseID, err)
	}
	if len(gold) == 0 {
		return fmt.Errorf("case_id %q: gold_knowledge_ids must contain at least one knowledge id", c.CaseID)
	}
	c.GoldKnowledgeIDs = gold
	if c.AcceptableExtraIDs, err = normalizeIDList(c.AcceptableExtraIDs, "acceptable_extra_ids"); err != nil {
		return fmt.Errorf("case_id %q: %w", c.CaseID, err)
	}
	if c.MustNotIDs, err = normalizeIDList(c.MustNotIDs, "must_not_ids"); err != nil {
		return fmt.Errorf("case_id %q: %w", c.CaseID, err)
	}
	goldSet := make(map[string]bool, len(c.GoldKnowledgeIDs))
	for _, id := range c.GoldKnowledgeIDs {
		goldSet[id] = true
	}
	for _, id := range c.MustNotIDs {
		if goldSet[id] {
			return fmt.Errorf("case_id %q: knowledge id %q appears in both gold_knowledge_ids and must_not_ids", c.CaseID, id)
		}
	}
	extraSet := make(map[string]bool, len(c.AcceptableExtraIDs))
	for _, id := range c.AcceptableExtraIDs {
		extraSet[id] = true
	}
	for _, id := range c.MustNotIDs {
		if extraSet[id] {
			return fmt.Errorf("case_id %q: knowledge id %q appears in both acceptable_extra_ids and must_not_ids", c.CaseID, id)
		}
	}
	c.Context.SessionID = strings.TrimSpace(c.Context.SessionID)
	c.Context.PostID = strings.TrimSpace(c.Context.PostID)
	return nil
}

// normalizeIDList trims ids, rejects empty ids and removes duplicates while
// preserving first-seen order.
func normalizeIDList(ids []string, field string) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	out := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for i, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			return nil, fmt.Errorf("%s[%d] is empty", field, i)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

// ReadEvalsetFile reads and parses an evalset file, returning the raw bytes for
// stable hashing in the protocol record.
func ReadEvalsetFile(path string) ([]EvalCase, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read evalset %s: %w", path, err)
	}
	cases, err := ParseEvalset(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, err
	}
	return cases, raw, nil
}
