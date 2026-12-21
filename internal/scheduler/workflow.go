package scheduler

import (
	"errors"
	"fmt"
)

// ErrInvalidTransition is returned when a workflow moves between states that
// are not connected in the state machine.
var ErrInvalidTransition = errors.New("scheduler: invalid workflow transition")

// WorkflowState enumerates the lifecycle of an import or distillation workflow.
type WorkflowState string

const (
	WorkflowCreated      WorkflowState = "CREATED"
	WorkflowValidating   WorkflowState = "VALIDATING"
	WorkflowInitializing WorkflowState = "INITIALIZING"
	WorkflowReady        WorkflowState = "READY"
	WorkflowRunning      WorkflowState = "RUNNING"
	WorkflowCompleting   WorkflowState = "COMPLETING"
	WorkflowWaiting      WorkflowState = "WAITING"
	WorkflowResuming     WorkflowState = "RESUMING"
	WorkflowSuspended    WorkflowState = "SUSPENDED"
	WorkflowCancelling   WorkflowState = "CANCELLING"
	WorkflowSucceeded    WorkflowState = "SUCCEEDED"
	WorkflowFailed       WorkflowState = "FAILED"
	WorkflowCancelled    WorkflowState = "CANCELLED"
)

var workflowTransitions = map[WorkflowState]map[WorkflowState]bool{
	WorkflowCreated:      {WorkflowValidating: true, WorkflowFailed: true, WorkflowCancelled: true},
	WorkflowValidating:   {WorkflowInitializing: true, WorkflowFailed: true, WorkflowCancelled: true},
	WorkflowInitializing: {WorkflowReady: true, WorkflowFailed: true, WorkflowCancelled: true},
	WorkflowReady:        {WorkflowRunning: true, WorkflowFailed: true, WorkflowCancelled: true},
	WorkflowRunning:      {WorkflowCompleting: true, WorkflowWaiting: true, WorkflowSuspended: true, WorkflowCancelling: true, WorkflowFailed: true},
	WorkflowCompleting:   {WorkflowSucceeded: true, WorkflowFailed: true, WorkflowCancelling: true},
	WorkflowWaiting:      {WorkflowRunning: true, WorkflowSuspended: true, WorkflowCancelling: true, WorkflowFailed: true},
	WorkflowResuming:     {WorkflowRunning: true, WorkflowFailed: true, WorkflowCancelling: true},
	WorkflowSuspended:    {WorkflowResuming: true, WorkflowCancelling: true, WorkflowFailed: true},
	WorkflowCancelling:   {WorkflowCancelled: true, WorkflowFailed: true},
	WorkflowSucceeded:    {},
	WorkflowFailed:       {},
	WorkflowCancelled:    {},
}

var allWorkflowStates = []WorkflowState{
	WorkflowCreated, WorkflowValidating, WorkflowInitializing, WorkflowReady,
	WorkflowRunning, WorkflowCompleting, WorkflowWaiting, WorkflowResuming, WorkflowSuspended, WorkflowCancelling,
	WorkflowSucceeded, WorkflowFailed, WorkflowCancelled,
}

// Valid reports whether s is a known workflow state.
func (s WorkflowState) Valid() bool {
	_, ok := workflowTransitions[s]
	return ok
}

// Terminal reports whether s is a final workflow state.
func (s WorkflowState) Terminal() bool {
	return s == WorkflowSucceeded || s == WorkflowFailed || s == WorkflowCancelled
}

// CanTransition reports whether from may move to to.
func CanTransition(from, to WorkflowState) bool {
	if !from.Valid() || !to.Valid() {
		return false
	}
	return workflowTransitions[from][to]
}

// AllowedTransitions returns the states reachable from s in canonical order,
// or nil when s is not a known state.
func AllowedTransitions(s WorkflowState) []WorkflowState {
	m, ok := workflowTransitions[s]
	if !ok {
		return nil
	}
	out := make([]WorkflowState, 0, len(m))
	for _, t := range allWorkflowStates {
		if m[t] {
			out = append(out, t)
		}
	}
	return out
}

// Workflow records a workflow's current state, a monotonically increasing
// Version incremented on every valid transition, and the Reason for the latest
// transition.
type Workflow struct {
	State   WorkflowState `json:"state"`
	Version int           `json:"version"`
	Reason  string        `json:"reason,omitempty"`
}

// NewWorkflow returns a workflow in the CREATED state at version 1.
func NewWorkflow() Workflow {
	return Workflow{State: WorkflowCreated, Version: 1}
}

// Transition validates from -> to, then advances the state, bumps Version, and
// records reason. It returns ErrInvalidTransition on an illegal move without
// mutating the workflow.
func (w *Workflow) Transition(to WorkflowState, reason string) error {
	if !CanTransition(w.State, to) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, w.State, to)
	}
	w.State = to
	w.Version++
	w.Reason = reason
	return nil
}
