package protocol_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Each dialog takes only its own causes: trust its three, an unknown dialog not_recognized, the others not_answered.
func TestDialogWaitingCauses(t *testing.T) {
	const launch = "01JF6SPAWN0000000000000000"
	for _, c := range []struct {
		dialog, cause string
		ok            bool
	}{
		{protocol.DialogTrust, protocol.DialogTrustOff, true},
		{protocol.DialogTrust, protocol.DialogOutsideProject, true},
		{protocol.DialogTrust, protocol.DialogUnanswered, true},
		{protocol.DialogTheme, protocol.DialogNotAnswered, true},
		{protocol.DialogUnknown, protocol.DialogNotRecognized, true},
		{protocol.DialogAutoMode, protocol.DialogAnswersOff, true},
		{protocol.DialogAutoMode, protocol.DialogUnanswered, true},
		{protocol.DialogAutoMode, protocol.DialogModeChanged, true},
		{protocol.DialogBypass, protocol.DialogAnswersOff, true},
		{protocol.DialogBypass, protocol.DialogModeChanged, false},
		{protocol.DialogAutoMode, protocol.DialogNotAnswered, false},
		{protocol.DialogTrust, protocol.DialogAnswersOff, false},
		{protocol.DialogBypass, protocol.DialogNotAnswered, false},
		{protocol.DialogTrust, protocol.DialogNotAnswered, false},
		{protocol.DialogTrust, protocol.DialogNotRecognized, false},
		{protocol.DialogLogin, protocol.DialogNotRecognized, false},
		{protocol.DialogUnknown, protocol.DialogNotAnswered, false},
		{protocol.DialogUnknown, protocol.DialogTrustOff, false},
		{"add_dir", protocol.DialogNotAnswered, false},
	} {
		err := protocol.DialogWaiting{LaunchID: launch, Generation: 1, Dialog: c.dialog, Cause: c.cause}.Validate()
		if (err == nil) != c.ok {
			t.Errorf("%s/%s: %v", c.dialog, c.cause, err)
		}
	}
}
