package service

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"
)

const gateWindow = 20

// gateStateSettingKey persists the auto-publish quality-gate window so the
// monitor's failure rate and open circuit survive restarts (design §4.9).
const gateStateSettingKey = "gate_circuit_state"

// gateCircuitState is the persisted shape: the last <=20 publish outcomes and
// the next ring-buffer index. open is recomputed at load from the current
// threshold instead of trusted from storage, so threshold config changes apply.
type gateCircuitState struct {
	Window    []bool `json:"window"`
	Next      int    `json:"next"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// gateCircuit is an auto-publish circuit breaker. It tracks the last gateWindow
// publish outcomes and opens when the failure rate over a sufficient sample
// reaches the configured threshold, forcing later candidates to human review.
type gateCircuit struct {
	mu     sync.Mutex
	window []bool
	idx    int
	open   bool
}

func (c *gateCircuit) allow() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.open
}

// GateState exposes the auto-publish circuit breaker state for monitoring.
func (s *Service) GateState() (attempts, failures int, open bool) {
	return s.gate.state()
}

func (c *gateCircuit) state() (attempts, failures int, open bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	attempts = len(c.window)
	for _, ok := range c.window {
		if !ok {
			failures++
		}
	}
	return attempts, failures, c.open
}

func (c *gateCircuit) record(ok bool, threshold float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.window == nil {
		c.window = make([]bool, 0, gateWindow)
	}
	if len(c.window) < gateWindow {
		c.window = append(c.window, ok)
	} else {
		c.window[c.idx] = ok
		c.idx = (c.idx + 1) % gateWindow
	}
	if len(c.window) >= 10 {
		failures := 0
		for _, v := range c.window {
			if !v {
				failures++
			}
		}
		c.open = float64(failures)/float64(len(c.window)) >= threshold
	}
}

// export copies the current window and ring-buffer cursor for persistence.
func (c *gateCircuit) export() gateCircuitState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return gateCircuitState{Window: append([]bool(nil), c.window...), Next: c.idx}
}

// restore replaces the window from persisted state and recomputes open with
// the current threshold. Corrupt/oversized windows are normalized rather than
// rejecting startup.
func (c *gateCircuit) restore(st gateCircuitState, threshold float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := append([]bool(nil), st.Window...)
	if len(w) > gateWindow {
		w = w[len(w)-gateWindow:]
	}
	c.window = w
	c.idx = 0
	if len(w) == gateWindow {
		c.idx = ((st.Next % gateWindow) + gateWindow) % gateWindow
	}
	c.open = false
	if len(w) >= 10 {
		failures := 0
		for _, ok := range w {
			if !ok {
				failures++
			}
		}
		c.open = float64(failures)/float64(len(w)) >= threshold
	}
}

// loadGateCircuit restores the quality-gate window at service startup. A
// missing or corrupt setting is ignored (empty window) and logged; it never
// blocks startup or silently rewrites stored data.
func (s *Service) loadGateCircuit(ctx context.Context) {
	raw, ok, err := s.St.GetSetting(ctx, gateStateSettingKey)
	if err != nil {
		log.Printf("sean: load gate circuit state: %v (starting with an empty window)", err)
		return
	}
	if !ok || raw == "" {
		return
	}
	var st gateCircuitState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		log.Printf("sean: ignore invalid gate_circuit_state: %v (starting with an empty window)", err)
		return
	}
	s.gateMu.Lock()
	s.gate.restore(st, s.MVP.CircuitBreakerPct)
	s.gateMu.Unlock()
}

// recordGate records one auto-publish gate outcome and best-effort persists the
// updated window. Persistence failure is logged and does not roll back the
// publish/review result; the next outcome writes the absolute state again.
func (s *Service) recordGate(ctx context.Context, ok bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	s.gate.record(ok, s.MVP.CircuitBreakerPct)
	st := s.gate.export()
	st.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	raw, err := json.Marshal(st)
	if err != nil {
		log.Printf("sean: encode gate circuit state: %v", err)
		return
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := s.St.SetSetting(pctx, gateStateSettingKey, string(raw)); err != nil {
		log.Printf("sean: persist gate circuit state: %v", err)
	}
}
