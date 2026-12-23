package messaging_test

import (
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// <role>:<project> reaches the role's live session, the oldest of several; a role with none, and a role the project
// lacks, are not_found, and a message starts nothing (roles.md, "Addresses"). The directory lists the address first
// for the only live session of a role, and the project's roles.
func TestRoleAddresses(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("ropeshift")
	for _, n := range []store.NewRole{
		{Slug: "planner", Name: "Planner", Description: "Plans tasks.", Lifecycle: protocol.LifecycleStanding},
		{Slug: "reviewer", Name: "Reviewer", Lifecycle: protocol.LifecycleOnDemand, MaxSessions: 2},
	} {
		n.HomeKind, n.HomeID = protocol.HomeRepository, *p.HomeRepositoryID
		if _, err := r.st.CreateRole(r.ctx(), p.ID, n, ownerLogin); err != nil {
			t.Fatal(err)
		}
	}
	sender := r.claude(alpha, "sender")
	if _, err := alpha.as(sender.LaneID, to("reviewer:ropeshift", "review PR 7")); !protocol.IsCode(err, protocol.CodeNotFound) {
		t.Fatalf("a role with no live session: %v", err)
	}
	if _, err := alpha.as(sender.LaneID, to("auditor:ropeshift", "hi")); !protocol.IsCode(err, protocol.CodeNotFound) {
		t.Fatalf("a role the project lacks: %v", err)
	}
	planner := r.session(alpha, seat{name: "plans", role: "planner", project: p.ID, socket: "/tmp/cc-socks/plans.sock"})
	first := r.session(alpha, seat{provider: store.ProviderCodex, name: "rev-1", role: "reviewer", project: p.ID})
	r.clock.Advance(time.Second)
	second := r.session(alpha, seat{provider: store.ProviderCodex, name: "rev-2", role: "reviewer", project: p.ID})

	for address, want := range map[string]string{"planner:ropeshift": planner.LaneID, "reviewer:ropeshift": first.LaneID} {
		got, err := alpha.as(sender.LaneID, to(address, "hi"))
		if err != nil || len(got.Messages) != 1 || got.Messages[0].LaneID != want {
			t.Errorf("%s = %+v, %v", address, got, err)
		}
	}
	if _, err := alpha.as(planner.LaneID, to("planner:ropeshift", "me")); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Errorf("a role's session to itself: %v", err)
	}

	dir, err := alpha.client.Directory(r.ctx(), alpha.epoch)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range dir.Sessions {
		switch s.LaneID {
		case planner.LaneID:
			if s.Addresses[0] != "planner:ropeshift" {
				t.Errorf("planner addresses = %v", s.Addresses)
			}
		case second.LaneID:
			if s.Addresses[0] == "reviewer:ropeshift" {
				t.Errorf("one of two reviewers is listed at the role's address: %v", s.Addresses)
			}
		}
	}
	var roles []protocol.DirectoryRole
	for _, dp := range dir.Projects {
		if dp.Slug == "ropeshift" {
			roles = dp.Roles
		}
	}
	if len(roles) != 2 || roles[0] != (protocol.DirectoryRole{Slug: "planner", Name: "Planner", Address: "planner:ropeshift", Description: "Plans tasks.", Lifecycle: "standing", Live: 1}) ||
		roles[1].Address != "reviewer:ropeshift" || roles[1].Live != 2 {
		t.Errorf("directory roles = %+v", roles)
	}
}
