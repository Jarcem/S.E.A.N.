package service

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// TestDistillReusabilityGateReviewReasons verifies that review tickets name the
// actual reason the reusability gate held an item: missing LLM configuration,
// provider call failure, exhausted daily budget, or a concrete low
// reusable_confidence value. Call failures must also be logged with enough
// context to investigate without mixing them with low-confidence tickets.
func TestDistillReusabilityGateReviewReasons(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name           string
		setup          func(t *testing.T, s *Service, ctx context.Context) *budgetFakeLLM
		wantCalls      int
		wantReason     string
		wantConfidence float64
		wantFailureLog bool
		wantLogDetail  string
	}{
		{
			name: "LLM not configured",
			setup: func(t *testing.T, s *Service, ctx context.Context) *budgetFakeLLM {
				return nil
			},
			wantCalls:      0,
			wantReason:     "reusability unverified (LLM not configured; deterministic fallback); held for review",
			wantConfidence: 0.7,
		},
		{
			name: "LLM call failed",
			setup: func(t *testing.T, s *Service, ctx context.Context) *budgetFakeLLM {
				fake, client := newBudgetFakeLLM(t, func(kind string, call int) (int, string, map[string]int) {
					return http.StatusBadGateway, "", nil
				})
				s.LLM = client
				return fake
			},
			wantCalls:      1,
			wantReason:     "reusability unverified (LLM call failed; deterministic fallback; details in server logs); held for review",
			wantConfidence: 0.7,
			wantFailureLog: true,
			wantLogDetail:  "unexpected status 502 Bad Gateway: budget fake failure",
		},
		{
			name: "LLM response is not valid JSON",
			setup: func(t *testing.T, s *Service, ctx context.Context) *budgetFakeLLM {
				fake, client := newBudgetFakeLLM(t, func(kind string, call int) (int, string, map[string]int) {
					return http.StatusOK, `not-json`, nil
				})
				s.LLM = client
				return fake
			},
			wantCalls:      1,
			wantReason:     "reusability unverified (LLM call failed; deterministic fallback; details in server logs); held for review",
			wantConfidence: 0.7,
			wantFailureLog: true,
			wantLogDetail:  "invalid character",
		},
		{
			name: "LLM daily budget exhausted",
			setup: func(t *testing.T, s *Service, ctx context.Context) *budgetFakeLLM {
				fake, client := newBudgetFakeLLM(t, successUsage(5))
				s.LLM = client
				s.MVP.DailyDistillLimit = 1
				s.consumeDailyDistillCount(ctx, "proj", "delivery")
				return fake
			},
			wantCalls:      0,
			wantReason:     "reusability unverified (LLM daily budget exhausted; deterministic fallback); held for review",
			wantConfidence: 0.7,
		},
		{
			name: "low reusable confidence records value and threshold",
			setup: func(t *testing.T, s *Service, ctx context.Context) *budgetFakeLLM {
				fake, client := newBudgetFakeLLM(t, func(kind string, call int) (int, string, map[string]int) {
					return http.StatusOK, `{"reusable":true,"reusable_confidence":0.45,"reason":"useful but narrow","title":"LLM-distilled title","summary":"LLM-distilled summary","confidence":0.55}`, nil
				})
				s.LLM = client
				return fake
			},
			wantCalls:      1,
			wantReason:     "confidence 0.550 is below threshold 0.600; reusable_confidence 0.450 is below threshold 0.598; held for review",
			wantConfidence: 0.55,
		},
		{
			name: "low reusable confidence only",
			setup: func(t *testing.T, s *Service, ctx context.Context) *budgetFakeLLM {
				fake, client := newBudgetFakeLLM(t, func(kind string, call int) (int, string, map[string]int) {
					return http.StatusOK, `{"reusable":true,"reusable_confidence":0.45,"reason":"useful but narrow","title":"LLM-distilled title","summary":"LLM-distilled summary","confidence":0.9}`, nil
				})
				s.LLM = client
				return fake
			},
			wantCalls:      1,
			wantReason:     "reusable_confidence 0.450 is below threshold 0.598; held for review",
			wantConfidence: 0.9,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, st, acl := testService(t)
			s.MVP.ConfidencePublish = 0.6
			s.MVP.ReusableMinConfidence = 0.598
			tax := DefaultTaxonomyReplanConfig()
			tax.LLMTaxonomyReplanEnabled = false
			if _, err := s.SaveTaxonomyReplanConfig(ctx, tax, "test"); err != nil {
				t.Fatal(err)
			}
			insertTestAPIKey(t, st, "key_reusability_reason", acl)
			sessionID := "sess-reusability-" + strings.ReplaceAll(tc.name, " ", "-")
			task := insertDistillTaskForTest(t, st, sessionID, 1, "key_reusability_reason", acl, "pending")

			fake := tc.setup(t, s, ctx)

			var logs bytes.Buffer
			prevOut, prevFlags := log.Writer(), log.Flags()
			log.SetOutput(&logs)
			log.SetFlags(0)
			t.Cleanup(func() {
				log.SetOutput(prevOut)
				log.SetFlags(prevFlags)
			})

			if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
				t.Fatalf("ProcessDistillationTask: %v", err)
			}

			calls := 0
			if fake != nil {
				calls = len(fake.callKinds())
			}
			if calls != tc.wantCalls {
				t.Fatalf("provider calls = %d, want %d", calls, tc.wantCalls)
			}
			all, err := st.ListAllKnowledge(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(all) != 1 {
				t.Fatalf("knowledge rows = %d, want 1: %+v", len(all), all)
			}
			k := all[0]
			if k.Status != "provisional" || k.Confidence != tc.wantConfidence {
				t.Fatalf("knowledge = status %q confidence %.3f, want provisional/%.3f", k.Status, k.Confidence, tc.wantConfidence)
			}
			ticket := openTicketFor(t, st, k.ID)
			if ticket.Reason != tc.wantReason {
				t.Fatalf("ticket reason = %q, want %q", ticket.Reason, tc.wantReason)
			}
			if strings.Contains(ticket.Reason, "LLM unavailable or low confidence") {
				t.Fatalf("ticket still uses the conflated legacy wording: %q", ticket.Reason)
			}

			gotLogs := logs.String()
			if !tc.wantFailureLog {
				if strings.Contains(gotLogs, "distill LLM call failed") {
					t.Fatalf("unexpected LLM failure log: %q", gotLogs)
				}
				return
			}
			for _, want := range []string{"distill LLM call failed", task.ID, sessionID, tc.wantLogDetail} {
				if !strings.Contains(gotLogs, want) {
					t.Fatalf("failure log = %q, want substring %q", gotLogs, want)
				}
			}
			if lines := strings.Count(gotLogs, "\n"); lines != 1 {
				t.Fatalf("failure log lines = %d, want 1: %q", lines, gotLogs)
			}
			if strings.Contains(gotLogs, "Authorization") || strings.Contains(gotLogs, "Bearer ") {
				t.Fatalf("failure log leaked credentials: %q", gotLogs)
			}
		})
	}
}

func TestDistillReusabilityGateDiscardStillSkipsTicket(t *testing.T) {
	ctx := context.Background()
	s, st, acl := testService(t)
	s.MVP.ConfidencePublish = 0.6
	s.MVP.ReusableMinConfidence = 0.598
	tax := DefaultTaxonomyReplanConfig()
	tax.LLMTaxonomyReplanEnabled = false
	if _, err := s.SaveTaxonomyReplanConfig(ctx, tax, "test"); err != nil {
		t.Fatal(err)
	}
	fake, client := newBudgetFakeLLM(t, func(kind string, call int) (int, string, map[string]int) {
		return http.StatusOK, `{"reusable":false,"reusable_confidence":0.99,"reason":"transient task status","title":"","summary":"","confidence":0.9}`, nil
	})
	s.LLM = client
	insertTestAPIKey(t, st, "key_reusability_discard", acl)
	task := insertDistillTaskForTest(t, st, "sess-reusability-discard", 1, "key_reusability_discard", acl, "pending")
	if err := s.ProcessDistillationTask(ctx, task.ID); err != nil {
		t.Fatalf("ProcessDistillationTask: %v", err)
	}
	if got := len(fake.callKinds()); got != 1 {
		t.Fatalf("provider calls = %d, want 1", got)
	}
	all, err := st.ListAllKnowledge(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 0 {
		t.Fatalf("non-reusable turn created knowledge: %+v", all)
	}
	tickets, err := st.ListDecisionTickets(ctx, "open", 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(tickets) != 0 {
		t.Fatalf("non-reusable turn created review tickets: %+v", tickets)
	}
	tc, err := st.GetTurnConclusionBySessionSeq(ctx, "sess-reusability-discard", 1)
	if err != nil {
		t.Fatal(err)
	}
	if tc.Status != "discarded" {
		t.Fatalf("turn status = %q, want discarded", tc.Status)
	}
}

func TestSingleLineErrorFlattensAndBounds(t *testing.T) {
	if got := singleLineError(nil, 500); got != "" {
		t.Fatalf("singleLineError(nil) = %q, want empty", got)
	}
	raw := errors.New("line one\n\tline\x1b[31m two " + strings.Repeat("x", 600))
	got := singleLineError(raw, 500)
	for _, r := range got {
		if unicode.IsControl(r) {
			t.Fatalf("singleLineError retained control character %U: %q", r, got)
		}
	}
	if n := utf8.RuneCountInString(got); n != 501 {
		t.Fatalf("singleLineError length = %d runes, want 501 (500 + ellipsis)", n)
	}
	if !strings.HasPrefix(got, "line one line [31m two ") || !strings.HasSuffix(got, "…") {
		t.Fatalf("singleLineError = %q, want flattened prefix and truncation ellipsis", got)
	}
}
