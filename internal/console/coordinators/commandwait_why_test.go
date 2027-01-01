package coordinators

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The notice says the worker's state in words, as a person writes it (X165 review).
func TestWaitingWhySaysTheStateInWords(t *testing.T) {
	for state, want := range map[string]string{
		protocol.StateStarting:        "the worker is starting, not at its prompt",
		protocol.StateWorking:         "the worker is working, not at its prompt",
		protocol.StateWaitingForInput: "the worker is waiting for input, not at its prompt",
		protocol.StateIdle:            "the worker is idle, not at its prompt",
	} {
		if got := waitingWhy(protocol.CommandWaiting{Reason: protocol.CommandWaitingNotAtPrompt, State: state}, "example-fix"); got != want {
			t.Errorf("%s: %q, want %q", state, got, want)
		}
	}
}
