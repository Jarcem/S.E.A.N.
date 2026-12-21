// Package lifecycle tracks the service-level lifecycle state machine.
package lifecycle

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrInvalidTransition is returned when moving between disconnected states.
var ErrInvalidTransition = errors.New("lifecycle: invalid transition")

type State string

const (
	StateBooting      State = "BOOTING"
	StateValidating   State = "VALIDATING"
	StateInitializing State = "INITIALIZING"
	StateReady        State = "READY"
	StateDegraded     State = "DEGRADED"
	StateDraining     State = "DRAINING"
	StateStopping     State = "STOPPING"
	StateStopped      State = "STOPPED"
	StateFailed       State = "FAILED"
)

var transitions = map[State]map[State]bool{
	StateBooting:      {StateValidating: true},
	StateValidating:   {StateInitializing: true, StateFailed: true},
	StateInitializing: {StateReady: true, StateFailed: true},
	StateReady:        {StateDegraded: true, StateDraining: true, StateFailed: true},
	StateDegraded:     {StateReady: true, StateDraining: true, StateFailed: true},
	StateDraining:     {StateStopping: true, StateFailed: true},
	StateStopping:     {StateStopped: true, StateFailed: true},
	StateStopped:      {},
	StateFailed:       {},
}

func (s State) Valid() bool    { _, ok := transitions[s]; return ok }
func (s State) Ready() bool    { return s == StateReady || s == StateDegraded }
func (s State) Terminal() bool { return s == StateStopped || s == StateFailed }

func CanTransition(from, to State) bool { return transitions[from][to] }

// Lifecycle is a concurrency-safe service lifecycle tracker.
type Lifecycle struct {
	mu        sync.RWMutex
	state     State
	reason    string
	version   int
	startedAt time.Time
}

func New() *Lifecycle { return &Lifecycle{state: StateBooting, startedAt: time.Now().UTC()} }

func (l *Lifecycle) Set(s State, reason string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !CanTransition(l.state, s) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, l.state, s)
	}
	l.state = s
	l.reason = reason
	l.version++
	return nil
}

func (l *Lifecycle) Snapshot() (State, string, int, time.Time) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.state, l.reason, l.version, l.startedAt
}
