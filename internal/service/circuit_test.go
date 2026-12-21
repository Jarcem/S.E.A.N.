package service

import "testing"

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
