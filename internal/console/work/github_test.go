package work_test

import (
	"context"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestGitHubTrackerDoesNotRequireACheckout(t *testing.T) {
	r := newRig(t)
	machine := r.machine("alpha", protocol.FeatureWork)
	p, err := r.st.CreateProject(t.Context(), store.NewProject{Slug: "example", Name: "Example", TrackerKind: protocol.TrackerGitHub, TrackerRef: "example/repo", TrackerMachineID: machine.id}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	views := r.views(ctx, p.Slug)
	until(t, views, "an API tracker read", func(view work.View) bool { return view.Reading })
	relays := machine.workRelays()
	if len(relays) != 1 || relays[0].Work.Kind != protocol.TrackerGitHub || relays[0].Work.CheckoutPath != "" {
		t.Fatalf("API relay without checkout: %+v", relays)
	}
}
