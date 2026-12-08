package routeinventory

import "testing"

func TestForwardingHealthFailureThreshold(t *testing.T) {
	state := forwardingState{Status: "healthy", Failures: 0, Successes: 2}
	for i, want := range []string{"degraded", "degraded", "unhealthy"} {
		state = nextForwardingState(state, false)
		if state.Status != want {
			t.Fatalf("failure %d: got %q, want %q", i+1, state.Status, want)
		}
		if state.Successes != 0 {
			t.Fatalf("failure must reset successes: %+v", state)
		}
	}
}

func TestForwardingHealthRecoveryThreshold(t *testing.T) {
	state := forwardingState{Status: "unhealthy", Failures: 3}
	state = nextForwardingState(state, true)
	if state.Status != "unhealthy" || state.Successes != 1 {
		t.Fatalf("first recovery success: %+v", state)
	}
	state = nextForwardingState(state, true)
	if state.Status != "healthy" || state.Successes != 2 || state.Failures != 0 {
		t.Fatalf("second recovery success: %+v", state)
	}
}

func TestForwardingHealthInitialSuccessRequiresConfirmation(t *testing.T) {
	state := nextForwardingState(forwardingState{Status: "unverified"}, true)
	if state.Status != "unverified" || state.Successes != 1 {
		t.Fatalf("first success: %+v", state)
	}
	state = nextForwardingState(state, true)
	if state.Status != "healthy" {
		t.Fatalf("second success: %+v", state)
	}
}
