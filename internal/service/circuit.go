package service

import "sync"

const gateWindow = 20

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
