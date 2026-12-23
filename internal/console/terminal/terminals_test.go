package terminal_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestMachineTerminalRoutes(t *testing.T) {
	e := newEnv(t)
	m := pendingMachine(t, e, "beta")
	owner := e.owner()
	const path = "/v1/machines/beta/terminals"
	post := func() reply { return owner.post(path, struct{}{}) }
	if r := post(); r.code() != protocol.CodeTerminalsUnsupported {
		t.Fatalf("unsupported: %s", r.Body)
	}
	m.reopen(protocol.FeatureTerminals)
	if r := owner.post(path, map[string]string{"cwd": "/a/../b"}); r.code() != protocol.CodeInvalid {
		t.Fatalf("cwd: %s", r.Body)
	}
	if r := owner.post("/v1/machines/unknown/terminals", struct{}{}); r.StatusCode != 404 {
		t.Fatalf("unknown: %s", r.Body)
	}
	var data struct{ Terminal store.Terminal }
	for range 4 {
		r := post()
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("open: %d %s", r.StatusCode, r.Body)
		}
		r.json(t, &data)
		if data.Terminal.State != "pending" || data.Terminal.ExpiresAt-data.Terminal.RequestedAt != 120000 {
			t.Fatalf("pending: %v", data)
		}
	}
	if r := post(); r.code() != protocol.CodeTooManyTerminals {
		t.Fatalf("limit: %s", r.Body)
	}
	id := data.Terminal.ID
	ref := "/v1/terminals/" + id
	if r := owner.get("/v1/sessions/" + id); r.StatusCode != 404 {
		t.Fatalf("session: %d", r.StatusCode)
	}
	if r := owner.get("/v1/machines/" + id); r.StatusCode != 404 {
		t.Fatalf("machine: %d", r.StatusCode)
	}
	var sessions struct{ Sessions []any }
	owner.get("/v1/sessions").json(t, &sessions)
	if len(sessions.Sessions) > 0 {
		t.Fatal("terminal counted as a session")
	}
	var list struct{ Terminals []store.Terminal }
	owner.get("/v1/terminals?machine="+m.id).json(t, &list)
	if len(list.Terminals) != 4 || len(m.desired().Terminals) != 4 {
		t.Fatal("missing terminals")
	}
	attach := ref + "/attach?cols=80&rows=24&read_only=0"
	if _, r := owner.dial(attach); r.code() != protocol.CodeTerminalPending {
		t.Fatalf("pending: %s", r.Body)
	}
	owner.post(ref+"/close", struct{}{}).json(t, &data)
	if data.Terminal.State != "closed" {
		t.Fatal("pending close")
	}
	if _, r := owner.dial(attach); r.code() != protocol.CodeTerminalClosed {
		t.Fatalf("closed: %s", r.Body)
	}
	opened := protocol.TerminalOpened{TerminalID: id, PID: 123, ProcessStartedAt: time.Now().UnixMilli(), Shell: "/bin/sh", CWD: "/tmp", TmuxTarget: "term-test:@1.%1"}
	m.upload(protocol.EventTerminalOpened, "", 0, opened)
	if closes := m.desired().TerminalCloses; len(closes) != 1 || closes[0].TerminalID != id {
		t.Fatal("missing stray close")
	}
	if r := post(); r.code() != protocol.CodeTooManyTerminals {
		t.Fatal("stray escaped limit")
	}
	m.upload(protocol.EventTerminalClosed, "", 0, protocol.TerminalClosed{TerminalID: id, Reason: "exited"})
	owner.get(ref).json(t, &data)
	if data.Terminal.Stray || *data.Terminal.CloseReason != "closed" || len(m.desired().TerminalCloses) != 0 {
		t.Fatal("stray not settled")
	}
	post().json(t, &data)
	id = data.Terminal.ID
	opened.TerminalID = id
	m.upload(protocol.EventTerminalOpened, "", 0, opened)
	ref = "/v1/terminals/" + id
	owner.post(ref+"/close", struct{}{}).json(t, &data)
	rev := m.desired().Rev
	owner.post(ref+"/close", struct{}{}).json(t, &data)
	if d := m.desired(); d.Rev != rev || len(d.TerminalCloses) != 1 || data.Terminal.CloseRequestedAt == nil {
		t.Fatal("close not idempotent")
	}
	if err := e.st.RevokeMachine(e.ctx(), m.id, "owner"); err != nil {
		t.Fatal(err)
	}
	owner.get(ref).json(t, &data)
	if data.Terminal.State != "closed" || *data.Terminal.CloseReason != "machine_revoked" {
		t.Fatal("revocation left terminal open")
	}
}
