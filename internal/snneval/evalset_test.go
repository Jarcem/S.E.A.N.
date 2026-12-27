package snneval

import (
	"strings"
	"testing"
)

func TestParseEvalsetValidAndExtraFields(t *testing.T) {
	input := strings.Join([]string{
		``,
		`{"case_id":"c1","query":"q1","project_id":"p1","knowledge_domain":"d1","context":{"session_id":"s1","post_id":"post1"},"gold_knowledge_ids":["k1","k2","k1"],"acceptable_extra_ids":["k3"],"must_not_ids":["k9"],"stratum":"snn_win","reason":"r","reviewed_by":"owner","extra_field":"ignored"}`,
		`{"case_id":"c2","query":"q2","gold_knowledge_ids":["k4"],"stratum":"already_hit"}`,
		``,
	}, "\n")
	cases, err := ParseEvalset(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseEvalset: %v", err)
	}
	if len(cases) != 2 {
		t.Fatalf("cases = %d, want 2", len(cases))
	}
	c := cases[0]
	if c.CaseID != "c1" || c.Query != "q1" || c.ProjectID != "p1" || c.KnowledgeDomain != "d1" {
		t.Fatalf("unexpected case: %+v", c)
	}
	if c.Context.SessionID != "s1" || c.Context.PostID != "post1" {
		t.Fatalf("context = %+v", c.Context)
	}
	if len(c.GoldKnowledgeIDs) != 2 || c.GoldKnowledgeIDs[0] != "k1" || c.GoldKnowledgeIDs[1] != "k2" {
		t.Fatalf("gold not deduped/preserved: %+v", c.GoldKnowledgeIDs)
	}
	if c.Stratum != StratumSNNWin || c.Reason != "r" || c.ReviewedBy != "owner" {
		t.Fatalf("annotation fields lost: %+v", c)
	}
}

func TestParseEvalsetRejectsInvalidRows(t *testing.T) {
	cases := []struct {
		name string
		line string
		want string
	}{
		{"bad json", `{`, "invalid JSON"},
		{"missing case id", `{"query":"q","gold_knowledge_ids":["k"],"stratum":"snn_win"}`, "case_id is required"},
		{"missing query", `{"case_id":"c","query":"  ","gold_knowledge_ids":["k"],"stratum":"snn_win"}`, "query is required"},
		{"missing stratum", `{"case_id":"c","query":"q","gold_knowledge_ids":["k"]}`, "stratum is required"},
		{"unknown stratum", `{"case_id":"c","query":"q","gold_knowledge_ids":["k"],"stratum":"snn_maybe"}`, "stratum must be one of"},
		{"empty gold", `{"case_id":"c","query":"q","gold_knowledge_ids":[],"stratum":"snn_win"}`, "gold_knowledge_ids must contain"},
		{"empty gold id", `{"case_id":"c","query":"q","gold_knowledge_ids":[" "],"stratum":"snn_win"}`, "gold_knowledge_ids[0] is empty"},
		{"gold/must_not overlap", `{"case_id":"c","query":"q","gold_knowledge_ids":["k1"],"must_not_ids":["k1"],"stratum":"snn_win"}`, "both gold_knowledge_ids and must_not_ids"},
		{"extra/must_not overlap", `{"case_id":"c","query":"q","gold_knowledge_ids":["k1"],"acceptable_extra_ids":["k2"],"must_not_ids":["k2"],"stratum":"snn_win"}`, "both acceptable_extra_ids and must_not_ids"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseEvalset(strings.NewReader(tc.line))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestParseEvalsetRejectsDuplicateCaseID(t *testing.T) {
	input := `{"case_id":"dup","query":"q","gold_knowledge_ids":["k"],"stratum":"snn_win"}` + "\n" +
		`{"case_id":"dup","query":"q2","gold_knowledge_ids":["k"],"stratum":"already_hit"}`
	_, err := ParseEvalset(strings.NewReader(input))
	if err == nil || !strings.Contains(err.Error(), "duplicate case_id") {
		t.Fatalf("err = %v, want duplicate case_id error", err)
	}
}

func TestParseEvalsetEmptyAllowed(t *testing.T) {
	cases, err := ParseEvalset(strings.NewReader("\n \n"))
	if err != nil {
		t.Fatalf("empty parse error: %v", err)
	}
	if len(cases) != 0 {
		t.Fatalf("cases = %d, want 0", len(cases))
	}
}
