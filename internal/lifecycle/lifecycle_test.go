package lifecycle

import (
	"errors"
	"testing"
)

func TestLifecycleHappyPath(t *testing.T) {
	l := New()
	for _, s := range []State{StateValidating, StateInitializing, StateReady, StateDraining, StateStopping, StateStopped} {
		if err := l.Set(s, "ok"); err != nil {
			t.Fatalf("transition to %s: %v", s, err)
		}
	}
	if st, _, v, _ := l.Snapshot(); st != StateStopped || v != 6 {
		t.Fatalf("snapshot = %s v=%d", st, v)
	}
}

func TestLifecycleRejectsInvalid(t *testing.T) {
	l := New()
	if err := l.Set(StateReady, "skip"); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("want invalid transition, got %v", err)
	}
	if st, _, v, _ := l.Snapshot(); st != StateBooting || v != 0 {
		t.Fatalf("state mutated: %s v=%d", st, v)
	}
}

func TestLifecycleDegradedRecovery(t *testing.T) {
	l := New()
	_ = l.Set(StateValidating, "v")
	_ = l.Set(StateInitializing, "i")
	_ = l.Set(StateReady, "r")
	_ = l.Set(StateDegraded, "d")
	_ = l.Set(StateReady, "recovered")
	if st, _, _, _ := l.Snapshot(); !st.Ready() {
		t.Fatalf("state = %s", st)
	}
}
