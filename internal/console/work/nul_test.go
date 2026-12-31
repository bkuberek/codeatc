package work_test

import (
	"encoding/json"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// A NUL in a progress note or a message body is refused as invalid, not stored (Postgres refuses it in text, and
// a 500 tells atcd to retry a call that cannot succeed).
func TestNULInNoteAndBodyIsInvalid(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureWork)
	p, err := r.st.CreateProject(t.Context(), store.NewProject{Slug: "example", Name: "Example"}, "owner")
	if err != nil {
		t.Fatal(err)
	}
	worker, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: p.ID,
		Provider: store.ProviderClaude, Role: store.RoleWorker, Spec: json.RawMessage(`{}`), RequestedBy: store.OwnerActor("owner")})
	if err != nil {
		t.Fatal(err)
	}
	from := protocol.SendFrom{Kind: protocol.FromSession, LaneID: worker.LaneID, Generation: 1}
	_, err = m.client.Progress(t.Context(), protocol.ProgressRequest{Epoch: m.epoch, From: from,
		ProgressBody: protocol.ProgressBody{State: protocol.WorkInProgress, Note: "build \x00 green"}})
	if !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Errorf("atc_progress with a NUL in the note: %v, want invalid", err)
	}
	_, err = m.client.SendMessage(t.Context(), protocol.SendRequest{Epoch: m.epoch, From: from,
		SendBody: protocol.SendBody{ID: protocol.NewULID(), To: protocol.AddressOwner, Body: "done \x00 here"}})
	if !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Errorf("atc_send with a NUL in the body: %v, want invalid", err)
	}
}
