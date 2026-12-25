package work_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestGitLabTrackerDoesNotRequireACheckout(t *testing.T) {
	r := newRig(t)
	machine := r.machine("alpha", protocol.FeatureWork)
	p, err := r.st.CreateProject(t.Context(), store.NewProject{Slug: "example", Name: "Example", TrackerKind: protocol.TrackerGitLab, TrackerRef: "example/repo", TrackerMachineID: machine.id}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	views := r.views(ctx, p.Slug)
	until(t, views, "an API tracker read", func(view work.View) bool { return view.Reading })
	relays := machine.workRelays()
	if len(relays) != 1 || relays[0].Work.Kind != protocol.TrackerGitLab || relays[0].Work.CheckoutPath != "" {
		t.Fatalf("API relay without checkout: %+v", relays)
	}
}

func TestGitLabProgressUsesItsOwnIDPattern(t *testing.T) {
	r := newRig(t)
	machine := r.machine("alpha", protocol.FeatureWork)
	p, err := r.st.CreateProject(t.Context(), store.NewProject{Slug: "example", Name: "Example", TrackerKind: protocol.TrackerGitLab, TrackerRef: "example/repo"}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	worker, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: r.st.NewID(), MachineID: machine.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleWorker, Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor("owner")})
	if err != nil {
		t.Fatal(err)
	}
	from := protocol.SendFrom{Kind: protocol.FromSession, LaneID: worker.LaneID, Generation: 1}
	for _, id := range []string{"#1", "example/group/repo#2"} {
		reply, err := machine.client.Progress(t.Context(), protocol.ProgressRequest{Epoch: machine.epoch, From: from, ProgressBody: protocol.ProgressBody{Item: id, State: protocol.WorkInProgress}})
		if err != nil || reply.Item != id {
			t.Fatalf("GitLab progress: %+v %v", reply, err)
		}
	}
	if _, err := machine.client.Progress(t.Context(), protocol.ProgressRequest{Epoch: machine.epoch, From: from, ProgressBody: protocol.ProgressBody{Item: "E1"}}); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Fatal("accepted another tracker's ID", err)
	}
}
