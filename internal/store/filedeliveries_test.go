package store_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// withFeatures opens a session of the machine's atcd that names the features.
func (f *fixture) withFeatures(t *testing.T, m store.Machine, features ...string) store.Machine {
	t.Helper()
	raw, _ := json.Marshal(features)
	m, err := f.OpenMachineSession(f.ctx, m.ID, store.SessionOpen{Protocol: protocol.Version, LabdVersion: "0.4.0",
		Manifest: json.RawMessage(`{"hostname":"` + m.Name + `","os":"linux","arch":"amd64","tmux":{"present":true},"providers":[],"features":` + string(raw) + `}`)})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// upload stores an upload of a sender, as POST /v1/attachments does.
func (f *fixture) upload(t *testing.T, kind, by, name string, size int64) store.Attachment {
	t.Helper()
	a, err := f.CreateAttachment(f.ctx, store.NewAttachment{Filename: name, MediaType: protocol.MediaPNG, SizeBytes: size,
		SHA256: strings.Repeat("ab", 32), UploadedByKind: kind, UploadedByID: by})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func codeOf(err error) string {
	var pe *protocol.Error
	if errors.As(err, &pe) {
		return pe.Code()
	}
	return ""
}

// A file delivery claims the owner's uploads, is offered to its machine's atcd with its pane and files, lets the
// machine fetch them, settles once, and goes with its rows after a week (data-model.md, "File deliveries").
func TestFileDeliveries(t *testing.T) {
	f := newFixture(t)
	alpha := f.withFeatures(t, f.machine(t, "alpha"), protocol.FeatureTerminals, protocol.FeatureTerminalFiles)
	beta := f.withFeatures(t, f.machine(t, "beta"), protocol.FeatureTerminals)
	p := f.project(t, "acme")
	s := f.started(t, alpha.ID, p.ID, 4100)

	f.zone(t, "UTC")
	shot := f.upload(t, store.FromOwner, owner, "shot.png", 300)
	f.clock.Advance(time.Millisecond)
	notes := f.upload(t, store.FromOwner, owner, "shot.png", 200)
	agents := f.upload(t, store.FromSession, s.LaneID, "agent.png", 10)
	id := f.NewID()
	ask := store.NewFileDelivery{ID: id, MachineID: alpha.ID, LaneID: s.LaneID, Generation: s.Generation,
		Attachments: []string{shot.ID, notes.ID}, RequestedBy: owner}

	// Refusals change nothing.
	for name, c := range map[string]struct {
		n    store.NewFileDelivery
		code string
		err  error
	}{
		"older atcd":     {store.NewFileDelivery{ID: f.NewID(), MachineID: beta.ID, LaneID: s.LaneID, Generation: 1, Attachments: []string{shot.ID}, RequestedBy: owner}, protocol.CodeTerminalFilesUnsupported, nil},
		"a session's":    {store.NewFileDelivery{ID: f.NewID(), MachineID: alpha.ID, LaneID: s.LaneID, Generation: 1, Attachments: []string{agents.ID}, RequestedBy: owner}, "", store.ErrInvalid},
		"named twice":    {store.NewFileDelivery{ID: f.NewID(), MachineID: alpha.ID, LaneID: s.LaneID, Generation: 1, Attachments: []string{shot.ID, shot.ID}, RequestedBy: owner}, "", store.ErrInvalid},
		"six files":      {store.NewFileDelivery{ID: f.NewID(), MachineID: alpha.ID, LaneID: s.LaneID, Generation: 1, Attachments: make([]string, 6), RequestedBy: owner}, "", store.ErrInvalid},
		"no pane":        {store.NewFileDelivery{ID: f.NewID(), MachineID: alpha.ID, Attachments: []string{shot.ID}, RequestedBy: owner}, "", store.ErrInvalid},
		"another owner":  {store.NewFileDelivery{ID: f.NewID(), MachineID: alpha.ID, LaneID: s.LaneID, Generation: 1, Attachments: []string{shot.ID}, RequestedBy: "someone"}, "", store.ErrInvalid},
		"not an ID":      {store.NewFileDelivery{ID: "x", MachineID: alpha.ID, LaneID: s.LaneID, Generation: 1, Attachments: []string{shot.ID}, RequestedBy: owner}, "", store.ErrInvalid},
		"unknown upload": {store.NewFileDelivery{ID: f.NewID(), MachineID: alpha.ID, LaneID: s.LaneID, Generation: 1, Attachments: []string{f.NewID()}, RequestedBy: owner}, "", store.ErrInvalid},
	} {
		_, _, err := f.CreateFileDelivery(f.ctx, c.n)
		if c.code != "" && codeOf(err) != c.code || c.err != nil && !errors.Is(err, c.err) {
			t.Errorf("%s: %v", name, err)
		}
	}

	d, created, err := f.CreateFileDelivery(f.ctx, ask)
	if err != nil || !created {
		t.Fatalf("create: %v %v", created, err)
	}
	if d.State != protocol.DeliveryPending || d.FileCount != 2 || d.TotalBytes != 500 || d.Machine != "alpha" ||
		*d.LaneID != s.LaneID || d.ExpiresAt != f.ms()+protocol.FileDeliveryExpiry.Milliseconds() {
		t.Errorf("the delivery = %+v", d)
	}
	f.hasEvents(t, store.SubjectSession, s.LaneID, protocol.EventTerminalFilesRequested)
	if got, _ := f.GetAttachment(f.ctx, shot.ID); got.DeliveryID == nil || *got.DeliveryID != id || got.ExpiresAt != got.CreatedAt+store.AttachmentKeep.Milliseconds() {
		t.Errorf("the claimed upload = %+v", got)
	}
	// A repeat answers the same delivery; another request under its ID is a conflict; its files are taken.
	if again, created, err := f.CreateFileDelivery(f.ctx, store.NewFileDelivery{ID: id, MachineID: alpha.ID, LaneID: s.LaneID,
		Generation: s.Generation, Attachments: []string{notes.ID, shot.ID}, RequestedBy: owner}); err != nil || created || again.ID != id {
		t.Errorf("a repeat: %v %v %v", again, created, err)
	}
	if _, _, err := f.CreateFileDelivery(f.ctx, store.NewFileDelivery{ID: id, MachineID: alpha.ID, LaneID: s.LaneID, Generation: 1,
		Attachments: []string{shot.ID}, RequestedBy: owner}); codeOf(err) != protocol.CodeDeliveryIDConflict {
		t.Errorf("another request under the ID: %v", err)
	}
	if _, err := f.AttachToMessage(f.ctx, []string{shot.ID}, store.FromOwner, owner, f.NewID()); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("a send of a delivery's file: %v", err)
	}

	// Desired state: the pane and the files, in upload order; only for its machine.
	var desired protocol.DesiredState
	if err := f.DesiredFileDeliveries(f.ctx, alpha.ID, &desired); err != nil {
		t.Fatal(err)
	}
	if len(desired.FileDeliveries) != 1 {
		t.Fatalf("desired = %+v", desired.FileDeliveries)
	}
	item := desired.FileDeliveries[0]
	if item.DeliveryID != id || item.LaneID != s.LaneID || item.Generation != s.Generation || !item.TmuxConsole ||
		item.TmuxTarget != "lab-x:@1.%1" || len(item.Files) != 2 || item.Files[0].ID != shot.ID || item.Files[1].ID != notes.ID {
		t.Errorf("the item = %+v", item)
	}
	if err := item.Validate(); err != nil {
		t.Error(err)
	}
	var other protocol.DesiredState
	if err := f.DesiredFileDeliveries(f.ctx, beta.ID, &other); err != nil || len(other.FileDeliveries) != 0 {
		t.Errorf("beta's desired = %+v %v", other.FileDeliveries, err)
	}
	if _, err := f.MachineAttachment(f.ctx, shot.ID, alpha.ID); err != nil {
		t.Errorf("alpha fetches its delivery's file: %v", err)
	}
	if _, err := f.MachineAttachment(f.ctx, shot.ID, beta.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("beta fetches alpha's delivery's file: %v", err)
	}

	// Settling: only the delivery's machine and lane, once; desired state lets it go.
	before, _ := f.GetMachine(f.ctx, alpha.ID)
	if err := f.ApplyFileDeliveryFact(f.ctx, beta.ID, s.LaneID, &protocol.TerminalFilesDelivered{DeliveryID: id, FileCount: 2, TotalBytes: 500}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another machine settles it: %v", err)
	}
	if err := f.ApplyFileDeliveryFact(f.ctx, alpha.ID, f.NewID(), &protocol.TerminalFilesDelivered{DeliveryID: id, FileCount: 2, TotalBytes: 500}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another lane settles it: %v", err)
	}
	if err := f.ApplyFileDeliveryFact(f.ctx, alpha.ID, s.LaneID, &protocol.TerminalFilesDelivered{DeliveryID: id, FileCount: 2, TotalBytes: 500}); err != nil {
		t.Fatal(err)
	}
	if err := f.ApplyFileDeliveryFact(f.ctx, alpha.ID, s.LaneID, &protocol.TerminalFilesFailed{DeliveryID: id, Code: protocol.DeliveryNoPane}); err != nil {
		t.Fatal(err)
	}
	if d, _ = f.GetFileDelivery(f.ctx, id); d.State != protocol.DeliveryDelivered || d.Code != nil || d.SettledAt == nil {
		t.Errorf("settled = %+v", d)
	}
	if after, _ := f.GetMachine(f.ctx, alpha.ID); after.DesiredRev <= before.DesiredRev {
		t.Error("settling did not raise the desired revision")
	}
	desired = protocol.DesiredState{}
	if err := f.DesiredFileDeliveries(f.ctx, alpha.ID, &desired); err != nil || len(desired.FileDeliveries) != 0 {
		t.Errorf("a settled delivery is still desired: %+v %v", desired.FileDeliveries, err)
	}

	// A machine terminal: offered while open, with the console's server; failed with its code.
	term, err := f.OpenTerminal(f.ctx, alpha.ID, "", store.OwnerActor(owner))
	if err != nil {
		t.Fatal(err)
	}
	photo := f.upload(t, store.FromOwner, owner, "photo.png", 50)
	tid := f.NewID()
	if _, _, err := f.CreateFileDelivery(f.ctx, store.NewFileDelivery{ID: tid, MachineID: alpha.ID, TerminalID: term.ID,
		Attachments: []string{photo.ID}, RequestedBy: owner}); err != nil {
		t.Fatal(err)
	}
	f.hasEvents(t, store.SubjectTerminal, term.ID, protocol.EventTerminalFilesRequested)
	desired = protocol.DesiredState{}
	if err := f.DesiredFileDeliveries(f.ctx, alpha.ID, &desired); err != nil || len(desired.FileDeliveries) != 0 {
		t.Errorf("a pending terminal's delivery is desired: %+v %v", desired.FileDeliveries, err)
	}
	if err := f.ApplyTerminalFact(f.ctx, alpha.ID, &protocol.TerminalOpened{TerminalID: term.ID, PID: 77, ProcessStartedAt: f.ms(),
		TmuxTarget: "term-x:@4.%7", Shell: "/bin/sh", CWD: "/home/user"}); err != nil {
		t.Fatal(err)
	}
	if err := f.DesiredFileDeliveries(f.ctx, alpha.ID, &desired); err != nil || len(desired.FileDeliveries) != 1 ||
		desired.FileDeliveries[0].TerminalID != term.ID || !desired.FileDeliveries[0].TmuxConsole || desired.FileDeliveries[0].Validate() != nil {
		t.Fatalf("the terminal's delivery = %+v %v", desired.FileDeliveries, err)
	}
	if err := f.ApplyFileDeliveryFact(f.ctx, alpha.ID, "", &protocol.TerminalFilesFailed{DeliveryID: tid, TerminalID: term.ID, Code: protocol.DeliveryFetchFailed}); err != nil {
		t.Fatal(err)
	}
	if d, _ := f.GetFileDelivery(f.ctx, tid); d.State != protocol.DeliveryFailed || d.Code == nil || *d.Code != protocol.DeliveryFetchFailed {
		t.Errorf("failed = %+v", d)
	}

	// A delivery nobody took leaves desired state at its time, unwritten.
	late := f.upload(t, store.FromOwner, owner, "late.png", 5)
	lid := f.NewID()
	if _, _, err := f.CreateFileDelivery(f.ctx, store.NewFileDelivery{ID: lid, MachineID: alpha.ID, LaneID: s.LaneID, Generation: s.Generation,
		Attachments: []string{late.ID}, RequestedBy: owner}); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(protocol.FileDeliveryExpiry + time.Second)
	desired = protocol.DesiredState{}
	if err := f.DesiredFileDeliveries(f.ctx, alpha.ID, &desired); err != nil || len(desired.FileDeliveries) != 0 {
		t.Errorf("an expired delivery is desired: %+v %v", desired.FileDeliveries, err)
	}
	if d, _ := f.GetFileDelivery(f.ctx, lid); d.State != protocol.DeliveryPending {
		t.Errorf("expiry wrote the row: %+v", d)
	}

	// A week later the rows go, the attachment rows with them.
	f.clock.Advance(store.FileDeliveryKeep)
	if _, err := f.RunRetention(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.GetFileDelivery(f.ctx, id); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a week-old delivery: %v", err)
	}
	if _, err := f.GetAttachment(f.ctx, shot.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a week-old delivery's file row: %v", err)
	}
}
