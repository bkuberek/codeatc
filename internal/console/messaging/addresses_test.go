package messaging_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The directory lists, for each live session, "the addresses that reach it and no other" (messaging.md,
// "Addressing"). A session whose provider name ends in @<a machine's name> is not listed with name:<its name>, which
// the console reads as name:<prefix>@<machine> (here the session named "docs" on beta), but with
// name:<its name>@<machine>, which reaches it (X125, found by the Q1 hunt).
func TestDirectoryNameEndingInAMachineIsListedWithItsMachine(t *testing.T) {
	r := newRig(t)
	alpha, beta := r.machine("alpha"), r.machine("beta")
	sender := r.claude(alpha, "sender")
	listed := r.claude(alpha, "docs@beta")
	other := r.claude(beta, "docs")

	dir, err := alpha.client.Directory(r.ctx(), alpha.epoch)
	if err != nil {
		t.Fatal(err)
	}
	var addresses []string
	for _, s := range dir.Sessions {
		if s.LaneID == listed.LaneID {
			addresses = s.Addresses
		}
	}
	if !slices.Contains(addresses, "name:docs@beta@alpha") {
		t.Errorf("the directory lists %v for lane:%s, want name:docs@beta@alpha among them", addresses, listed.LaneID)
	}
	for _, address := range addresses {
		got, err := alpha.as(sender.LaneID, to(address, "for docs@beta"))
		if err != nil {
			t.Errorf("the directory lists %s for lane:%s, and a send to it is refused: %v", address, listed.LaneID, err)
			continue
		}
		if lane := got.Messages[0].LaneID; lane != listed.LaneID {
			who := lane
			if lane == other.LaneID {
				who = "the session named docs on beta (lane:" + lane + ")"
			}
			t.Errorf("the directory lists %s as an address of lane:%s (named docs@beta on alpha), and the message went to %s",
				address, listed.LaneID, who)
		}
	}
}

// A coordinator: address names the project's coordinator: "the one the project names as its coordinator when several
// are live" (messaging.md, "Addressing"), and a session cannot message itself. With two or three live coordinators,
// the one the project names is the recipient of coordinator:<project>, so when it sends there itself the send is
// invalid, not delivered to another coordinator nor ambiguous (X125, found by the Q1 hunt).
func TestNamedCoordinatorMessagingItsOwnAddressIsInvalid(t *testing.T) {
	for _, n := range []int{2, 3} {
		r := newRig(t)
		alpha := r.machine("alpha")
		p := r.project("ropeshift")
		named := r.session(alpha, seat{name: "named", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/named.sock"})
		second := r.session(alpha, seat{name: "second", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/second.sock"})
		if n == 3 {
			r.session(alpha, seat{name: "third", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/third.sock"})
		}
		if err := r.st.SetCoordinatorLane(r.ctx(), p.ID, named.LaneID); err != nil {
			t.Fatal(err)
		}
		// From another coordinator the address reaches the named one, as the spec says.
		if got, err := alpha.as(second.LaneID, to("coordinator:ropeshift", "to the coordinator")); err != nil || got.Messages[0].LaneID != named.LaneID {
			t.Fatalf("%d coordinators: coordinator:ropeshift from the second coordinator = %+v, %v; want lane:%s", n, got, err, named.LaneID)
		}
		got, err := alpha.as(named.LaneID, to("coordinator:ropeshift", "to the coordinator"))
		if err == nil {
			t.Fatalf("%d coordinators: the project's named coordinator sent to coordinator:ropeshift, its own address, and the "+
				"message went to lane:%s; want invalid: a session cannot message itself", n, got.Messages[0].LaneID)
		}
		refusedWith(t, err, protocol.CodeInvalid)
	}
}

// With two live coordinators and none named, the address from either reaches the other, as before X125.
func TestUnnamedCoordinatorMessagingCoordinatorReachesTheOther(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	first := r.session(alpha, seat{name: "first", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/first.sock"})
	second := r.session(alpha, seat{name: "second", role: store.RoleCoordinator, project: p.ID, socket: "/tmp/cc-socks/second.sock"})
	got, err := alpha.as(first.LaneID, to("coordinator:ropeshift", "to the coordinator"))
	if err != nil || got.Messages[0].LaneID != second.LaneID {
		t.Fatalf("coordinator:ropeshift from the first of two unnamed coordinators = %+v, %v; want lane:%s", got, err, second.LaneID)
	}
}

// The owner's project: message from a shell is an owner broadcast: "A retry with the same id answers 200 with
// duplicate, the stored rows in the order of the first answer (the event's), and the skipped sessions read from the
// event" (messaging.md, "Storage and audit"). The retry answers the sessions the first answer skipped (X125, found by
// the Q1 hunt).
func TestOwnerShellProjectRetryAnswersTheSkippedSessions(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	r.session(alpha, seat{name: "w1", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/w1.sock"})
	mute := r.session(alpha, seat{name: "mute", role: store.RoleWorker, project: p.ID})

	body := to("project:ropeshift", "to everyone")
	first, err := alpha.asOwner(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Skipped) != 1 || first.Skipped[0].LaneID != mute.LaneID {
		t.Fatalf("first answer skipped = %+v, want lane:%s", first.Skipped, mute.LaneID)
	}
	again, err := alpha.asOwner(body)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Duplicate {
		t.Fatalf("retry = %+v, want duplicate", again)
	}
	if !reflect.DeepEqual(again.Skipped, first.Skipped) || !reflect.DeepEqual(again.Messages, first.Messages) {
		t.Errorf("the retry answered %+v skipped %+v; the first answer said %+v skipped %+v",
			again.Messages, again.Skipped, first.Messages, first.Skipped)
	}
}
