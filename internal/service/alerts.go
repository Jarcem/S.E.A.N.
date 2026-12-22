package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/scheduler"
)

// AlertEvent is one evaluated alert condition (R-12).
type AlertEvent struct {
	Rule     string `json:"rule"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

// EvaluateAlerts is a pure evaluation of the current operational signals.
func (s *Service) EvaluateAlerts(ctx context.Context) ([]AlertEvent, error) {
	var events []AlertEvent
	lastRaw, ok, err := s.St.GetSetting(ctx, "backup_last_success_at")
	if err == nil {
		stale := false
		if !ok || lastRaw == "" {
			stale = true
		} else if t, err := time.Parse(time.RFC3339Nano, lastRaw); err != nil || time.Since(t) > 26*time.Hour {
			stale = true
		}
		if stale {
			events = append(events, AlertEvent{Rule: "backup_stale", Severity: "P1", Message: "no successful backup in the last 26 hours"})
		}
	}
	if s.Sched != nil {
		if n, err := s.Sched.CountByStatus(ctx, scheduler.StatusPending); err == nil && n > 500 {
			events = append(events, AlertEvent{Rule: "queue_backlog", Severity: "P2", Message: fmt.Sprintf("pending scheduler jobs = %d", n)})
		}
	}
	return events, nil
}

func (s *Service) sendAlertWebhook(url string, events []AlertEvent) error {
	if url == "" || len(events) == 0 {
		return nil
	}
	b, err := json.Marshal(events)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("alert webhook returned %d", resp.StatusCode)
	}
	return nil
}

// RunAlertEvaluation evaluates alerts, writes audit events, and posts the webhook.
func (s *Service) RunAlertEvaluation(ctx context.Context, actor string) error {
	cfg, err := s.LoadOperationsConfig(ctx)
	if err != nil {
		cfg = DefaultOperationsConfig()
	}
	events, err := s.EvaluateAlerts(ctx)
	if err != nil {
		return err
	}
	for _, e := range events {
		_ = s.audit(ctx, actor, "alert", "alert", e.Rule, "", "allow", e.Message)
	}
	if len(events) > 0 {
		return s.sendAlertWebhook(cfg.AlertWebhookURL, events)
	}
	return nil
}
