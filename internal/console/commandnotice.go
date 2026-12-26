package console

import (
	"fmt"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// SessionRef names a session the way atc takes it: its handle, or lane:<id> when it has none.
func SessionRef(s store.Session) string {
	if s.Handle != "" {
		return s.Handle
	}
	return protocol.AddressLane + s.LaneID
}

// UnconfirmedCommandNotices are the notices of a queued slash command that may have been typed but whose submission
// was not confirmed (coordinators.md, "Commands"): one for the coordinator that asked for it, one for the owner. The command
// may have been submitted, or its text, whole or cut short, may still sit in the target's input, where a message
// typed later would join it; each notice says how to finish or clear it. A coordinator cannot read or clear its own
// input, so for a command it queued for itself the owner is the one who can. Neither holds the command's
// instructions.
func UnconfirmedCommandNotices(command, commandID string, requester, target store.Session) (toRequester, toOwner string) {
	what := command
	if commandID != "" {
		what = fmt.Sprintf("%s (command %s)", command, commandID)
	}
	ref := SessionRef(target)
	if requester.LaneID == target.LaneID {
		toRequester = fmt.Sprintf("Your %s may have been typed at your prompt, but its submission was not confirmed, so it is dropped "+
			"and will not be typed again. Its text, whole or cut short, may still be in your input: the owner is told to "+
			"check your screen and to submit or clear it. Ask again once your input is empty.", what)
		toOwner = fmt.Sprintf("The %s that coordinator %s asked for itself may have been typed, but its submission was not "+
			"confirmed; it is dropped and will not be typed again. Its text, whole or cut short, may still be in the "+
			"coordinator's input, which keeps messages from reaching it. Open its terminal: if the whole command is "+
			"there, press Enter; if it is cut short, use Clear input.", what, ref)
		return toRequester, toOwner
	}
	toRequester = fmt.Sprintf("Your %s for %s may have been typed, but its submission was not confirmed, so it is dropped and "+
		"will not be typed again. Its text, whole or cut short, may still be in the input of %s. Check with "+
		"`atc screen %s`: if the whole command is there, submit it with `atc answer %s -key Enter`; if it is cut "+
		"short, clear it with `atc command %s --clear` and ask again. The owner is told too.", what, ref, ref, ref, ref, ref)
	toOwner = fmt.Sprintf("The %s that %s queued for %s may have been typed, but its submission was not confirmed; it is "+
		"dropped and will not be typed again. Its text, whole or cut short, may still be in the input of %s; %s is "+
		"told to check it. From its terminal: if the whole command is there, press Enter; if it is cut short, use "+
		"Clear input.", what, SessionRef(requester), ref, ref, SessionRef(requester))
	return toRequester, toOwner
}
