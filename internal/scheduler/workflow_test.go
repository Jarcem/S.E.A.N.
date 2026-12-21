package scheduler

import (
	"errors"
	"testing"
)

func TestWorkflowHappyPath(t *testing.T) {
	w := NewWorkflow()
	steps := []WorkflowState{
		WorkflowValidating,
		WorkflowInitializing,
		WorkflowReady,
		WorkflowRunning,
		WorkflowCompleting,
		WorkflowSucceeded,
	}
	for i, s := range steps {
		if err := w.Transition(s, "step"); err != nil {
			t.Fatalf("step %d (%s): %v", i, s, err)
		}
	}
	if w.State != WorkflowSucceeded {
		t.Fatalf("state = %s", w.State)
	}
	if w.Version != 7 {
		t.Fatalf("version = %d, want 7", w.Version)
	}
	if w.Reason != "step" {
		t.Fatalf("reason = %q", w.Reason)
	}
	if !w.State.Terminal() {
		t.Fatal("expected terminal state")
	}
}

func TestWorkflowInvalidTransitionIsRejected(t *testing.T) {
	w := NewWorkflow()
	err := w.Transition(WorkflowRunning, "jump")
	if !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("want ErrInvalidTransition, got %v", err)
	}
	if w.State != WorkflowCreated || w.Version != 1 || w.Reason != "" {
		t.Fatalf("state mutated on invalid transition: %+v", w)
	}
}

func TestWorkflowTerminalStatesDoNotMove(t *testing.T) {
	for _, term := range []WorkflowState{WorkflowSucceeded, WorkflowFailed, WorkflowCancelled} {
		w := Workflow{State: term, Version: 3}
		if err := w.Transition(WorkflowRunning, "x"); !errors.Is(err, ErrInvalidTransition) {
			t.Fatalf("%s should not transition: %v", term, err)
		}
		if w.Version != 3 {
			t.Fatalf("%s version changed", term)
		}
	}
}

func TestWorkflowCancellationPaths(t *testing.T) {
	direct := []WorkflowState{WorkflowCreated, WorkflowValidating, WorkflowInitializing, WorkflowReady}
	for _, from := range direct {
		if !CanTransition(from, WorkflowCancelled) {
			t.Fatalf("%s should be directly cancellable", from)
		}
		w := Workflow{State: from, Version: 1}
		if err := w.Transition(WorkflowCancelled, "cancelled"); err != nil {
			t.Fatalf("%s -> CANCELLED: %v", from, err)
		}
		if w.Version != 2 || w.Reason != "cancelled" {
			t.Fatalf("%s cancel did not record reason/version: %+v", from, w)
		}
	}
	viaCancelling := []WorkflowState{WorkflowRunning, WorkflowWaiting, WorkflowSuspended, WorkflowResuming, WorkflowCompleting}
	for _, from := range viaCancelling {
		if !CanTransition(from, WorkflowCancelling) {
			t.Fatalf("%s should move to CANCELLING", from)
		}
		w := Workflow{State: from, Version: 1}
		if err := w.Transition(WorkflowCancelling, "cancelling"); err != nil {
			t.Fatalf("%s -> CANCELLING: %v", from, err)
		}
		if err := w.Transition(WorkflowCancelled, "cancelled"); err != nil {
			t.Fatalf("CANCELLING -> CANCELLED: %v", err)
		}
		if w.Version != 3 {
			t.Fatalf("%s cancel version = %d, want 3", from, w.Version)
		}
	}
}

func TestWorkflowInvalidAndUnknownStates(t *testing.T) {
	if WorkflowState("BOGUS").Valid() {
		t.Fatal("bogus state should be invalid")
	}
	if CanTransition(WorkflowState("BOGUS"), WorkflowRunning) {
		t.Fatal("bogus from-state should not transition")
	}
	if CanTransition(WorkflowCreated, WorkflowState("BOGUS")) {
		t.Fatal("bogus to-state should not transition")
	}
	if got := AllowedTransitions(WorkflowState("BOGUS")); got != nil {
		t.Fatalf("allowed for bogus state = %v", got)
	}
	if got := AllowedTransitions(WorkflowSucceeded); len(got) != 0 {
		t.Fatalf("succeeded should have no transitions, got %v", got)
	}
	if got := AllowedTransitions(WorkflowCreated); len(got) != 3 {
		t.Fatalf("created should have 3 transitions, got %v", got)
	}
}
