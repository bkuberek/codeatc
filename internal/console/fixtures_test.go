package console_test

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// jsonField reads one top-level field of a JSON object.
func jsonField(t testing.TB, raw json.RawMessage, key string) any {
	t.Helper()
	value, _ := jsonFieldOK(t, raw, key)
	return value
}

// jsonFieldOK reads one top-level field of a JSON object and says whether it is there.
func jsonFieldOK(t testing.TB, raw json.RawMessage, key string) (any, bool) {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("not a JSON object: %s", raw)
	}
	value, ok := fields[key]
	return value, ok
}

// project registers a project, or returns the one of that slug.
func (h *harness) project(slug string) store.Project {
	h.t.Helper()
	if p, err := h.st.GetProjectBySlug(h.ctx(), slug); err == nil {
		return p
	}
	p, err := h.st.CreateProject(h.ctx(), store.NewProject{
		Slug: slug, Name: slug, Repositories: []store.NewRepository{{Slug: slug, RepoURL: "git@github.com:example/" + slug + ".git"}},
	}, ownerLogin)
	if err != nil {
		h.t.Fatal(err)
	}
	return p
}

// launchItem is the desired-state item of a launch of a provider's worker, as the launch route stores it.
func (h *harness) launchItem(p store.Project, provider string) protocol.LaunchItem {
	now := h.nowMs()
	return protocol.LaunchItem{
		Provider: provider, Role: protocol.RoleWorker, Mode: protocol.ModeCheckout, PermissionMode: "default",
		Project: protocol.ProjectRef{
			ID: p.ID, Slug: p.Slug, RepoURL: "git@github.com:example/" + p.Slug + ".git",
			CheckoutPath: "/home/user/development/example/" + p.Slug, DefaultBranch: "main", Repository: p.Slug,
		},
		Prompt: "do the work", RequestedAt: now, ExpiresAt: now + 600_000,
	}
}

// launch accepts a managed launch of a provider's worker on the machine, as the launch route will.
func (h *harness) launch(d *daemon, provider string) store.Session {
	h.t.Helper()
	p := h.project("atc-tower")
	raw, err := json.Marshal(h.launchItem(p, provider))
	if err != nil {
		h.t.Fatal(err)
	}
	s, created, err := h.st.CreateLaunch(h.ctx(), store.LaunchRequest{
		LaunchID: h.st.NewID(), MachineID: d.machineID, ProjectID: p.ID, Provider: provider, Role: store.RoleWorker,
		Spec: raw, RequestedBy: store.OwnerActor(ownerLogin), Mode: protocol.ModeCheckout, Title: "alpha-app-reader",
	})
	if err != nil || !created {
		h.t.Fatalf("create launch: created %v, %v", created, err)
	}
	return s
}
