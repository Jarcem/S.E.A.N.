package service

import (
	"context"
	"encoding/json"
	"testing"
)

func TestGateCircuitOpensAtThreshold(t *testing.T) {
	var c gateCircuit
	threshold := 0.2
	// 10 attempts, 2 failures = 0.2 -> opens.
	for i := 0; i < 10; i++ {
		ok := i >= 8
		c.record(ok, threshold)
	}
	if c.allow() {
		t.Fatal("circuit should open at threshold")
	}
}

func TestGateCircuitSuccessResets(t *testing.T) {
	var c gateCircuit
	c.record(false, 0.2)
	c.record(true, 0.2)
	if _, _, open := c.state(); open {
		t.Fatal("circuit should be closed after success")
	}
}

func TestGateCircuitStatePersistsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	s, st, _ := testService(t)
	for i := 0; i < 10; i++ {
		s.recordGate(ctx, false)
	}
	if attempts, failures, open := s.GateState(); attempts != 10 || failures != 10 || !open {
		t.Fatalf("gate state = attempts=%d failures=%d open=%v, want 10/10/open", attempts, failures, open)
	}
	raw, ok, err := st.GetSetting(ctx, gateStateSettingKey)
	if err != nil || !ok {
		t.Fatalf("gate_circuit_state setting missing: ok=%v err=%v", ok, err)
	}
	var persisted gateCircuitState
	if err := json.Unmarshal([]byte(raw), &persisted); err != nil || len(persisted.Window) != 10 {
		t.Fatalf("persisted gate state = %s err=%v", raw, err)
	}

	// A fresh service over the same store restores the window and re-opens the
	// circuit under the current threshold (simulating a process restart).
	s2 := &Service{St: st, MVP: s.MVP}
	s2.loadGateCircuit(ctx)
	attempts, failures, open := s2.GateState()
	if attempts != 10 || failures != 10 || !open {
		t.Fatalf("restored gate state = %d/%d/open=%v, want 10/10/open", attempts, failures, open)
	}

	// The persisted window is re-evaluated against the current threshold rather
	// than trusting the old open flag.
	s3 := &Service{St: st, MVP: s.MVP}
	s3.MVP.CircuitBreakerPct = 1.01
	s3.loadGateCircuit(ctx)
	if _, _, open := s3.GateState(); open {
		t.Fatal("gate should close when the current threshold exceeds the observed failure rate")
	}
}
