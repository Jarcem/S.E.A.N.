package service

import (
	"context"
	"testing"
	"time"
)

func TestAssignExperiment(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	e := SearchExperiment{ID: "exp1", Enabled: true, Salt: "s", Ratio: 0.5}
	opts := SearchOptions{SessionID: "sess-a", APIKeyID: "k"}

	id, arm, src, enabled, ok := assignExperiment(e, opts, now)
	if !ok {
		t.Fatal("expected assignment")
	}
	if id != "exp1" || src != "hash" {
		t.Fatalf("id=%q src=%q", id, src)
	}
	if arm != "on" && arm != "off" {
		t.Fatalf("arm=%q", arm)
	}

	// Deterministic for the same unit.
	id2, arm2, _, enabled2, _ := assignExperiment(e, opts, now)
	if id2 != id || arm2 != arm || enabled2 != enabled {
		t.Fatalf("not deterministic: (%q,%q,%t) vs (%q,%q,%t)", id, arm, enabled, id2, arm2, enabled2)
	}

	// Disabled experiments never assign.
	dis := e
	dis.Enabled = false
	if _, _, _, _, ok := assignExperiment(dis, opts, now); ok {
		t.Fatal("disabled experiment should not assign")
	}

	// ratio -> 0 assigns off.
	zero := e
	zero.Ratio = 1e-9
	_, zarm, _, zenabled, zok := assignExperiment(zero, opts, now)
	if !zok || zarm != "off" || zenabled {
		t.Fatalf("ratio 0: arm=%q enabled=%t ok=%t", zarm, zenabled, zok)
	}

	// Scope mismatch does not assign.
	scoped := e
	scoped.ScopeType = "project"
	scoped.ScopeID = "other"
	if _, _, _, _, ok := assignExperiment(scoped, opts, now); ok {
		t.Fatal("scope mismatch should not assign")
	}

	// Future start does not assign.
	future := e
	future.StartAt = now.Add(time.Hour).Format(time.RFC3339)
	if _, _, _, _, ok := assignExperiment(future, opts, now); ok {
		t.Fatal("future start should not assign")
	}
}

func TestSearchKnowledgeRecordsExperiment(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	if _, err := s.ProposeKnowledge(ctx, ProposeInput{Title: "Experiment assignment tracking", Summary: "Knowledge used to verify server-side A/B experiment assignment is recorded.", ProjectID: "proj", KnowledgeDomain: "notes", SourceType: "manual", Confidence: 0.99, Evidence: testProposalEvidence()}, "key_test", acl); err != nil {
		t.Fatal(err)
	}
	exp := SearchExperiment{ID: "exp1", Enabled: true, Salt: "salt", Ratio: 0.5}
	if _, err := s.SaveSearchExperiment(ctx, exp, "admin"); err != nil {
		t.Fatal(err)
	}
	opts := SearchOptions{TopK: 5, APIKeyID: "key_test", SessionID: "sess-exp"}
	wantID, wantArm, wantSrc, wantEnabled, assigned := assignExperiment(exp, opts, time.Now().UTC())
	if !assigned {
		t.Fatal("experiment should be assigned")
	}
	resp, err := s.SearchKnowledge(ctx, "experiment assignment tracking", opts, []string{acl})
	if err != nil {
		t.Fatal(err)
	}
	ev, err := st.GetSearchEvent(ctx, resp.SearchID)
	if err != nil {
		t.Fatal(err)
	}
	if ev.ExperimentID != wantID || ev.ExperimentArm != wantArm || ev.AssignmentSource != wantSrc {
		t.Fatalf("experiment fields: got (%q,%q,%q) want (%q,%q,%q)", ev.ExperimentID, ev.ExperimentArm, ev.AssignmentSource, wantID, wantArm, wantSrc)
	}
	if ev.ActivationEnabled != wantEnabled {
		t.Fatalf("activation enabled = %t, want %t", ev.ActivationEnabled, wantEnabled)
	}
}

func TestSaveLoadSearchExperiment(t *testing.T) {
	ctx := context.Background()
	s, _, _ := testService(t)
	e := SearchExperiment{ID: "exp2", Enabled: true, Salt: "s", Ratio: 0.25, ScopeType: "project", ScopeID: "p1"}
	saved, err := s.SaveSearchExperiment(ctx, e, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID != "exp2" || saved.Ratio != 0.25 {
		t.Fatalf("saved = %+v", saved)
	}
	loaded, err := s.LoadSearchExperiment(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ID != "exp2" || loaded.ScopeID != "p1" {
		t.Fatalf("loaded = %+v", loaded)
	}
}
