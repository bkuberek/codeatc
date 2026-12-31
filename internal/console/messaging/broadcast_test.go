package messaging_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// fleet is sessions of every role over two machines and two projects, each with a way to receive, named so that a
// test can say who it expects.
type fleet struct {
	alpha, beta *machine
	demo        store.Project
	example     store.Project
	by          map[string]store.Session
	names       map[string]string // lane to name
}

func (r *rig) fleet() *fleet {
	r.t.Helper()
	f := &fleet{alpha: r.machine("alpha"), beta: r.machine("beta"), demo: r.project("demo"), example: r.project("example"),
		by: map[string]store.Session{}, names: map[string]string{}}
	add := func(name string, m *machine, s seat) store.Session {
		s.name, s.socket = name, "/tmp/cc-socks/"+name+".sock"
		got := r.session(m, s)
		f.by[name], f.names[got.LaneID] = got, name
		return got
	}
	add("demo-coordinator", f.alpha, seat{role: store.RoleCoordinator, project: f.demo.ID})
	add("demo-planner", f.alpha, seat{role: "planner", project: f.demo.ID, state: store.StateWaitingForInput})
	add("demo-reviewer", f.beta, seat{role: "reviewer", project: f.demo.ID})
	dw1 := add("demo-worker-a", f.alpha, seat{role: store.RoleWorker, project: f.demo.ID, state: store.StateWorking})
	add("demo-worker-b", f.beta, seat{role: store.RoleWorker, project: f.demo.ID})
	add("demo-nested", f.alpha, seat{role: store.RoleWorker, project: f.demo.ID, parent: dw1.LaneID})
	add("example-worker", f.alpha, seat{role: store.RoleWorker, project: f.example.ID, state: store.StateStarting})
	add("own", f.beta, seat{})
	return f
}

// namesOf is the names of a preview's recipients, in order.
func (f *fleet) namesOf(p protocol.BroadcastPreview) []string {
	out := make([]string, len(p.Recipients))
	for i, rec := range p.Recipients {
		out[i] = f.names[rec.LaneID]
	}
	return out
}

func (r *rig) preview(sel protocol.BroadcastSelect) (protocol.BroadcastPreview, reply) {
	r.t.Helper()
	got := r.owner.send(http.MethodPost, protocol.PathBroadcastPreview, protocol.BroadcastPreviewRequest{Select: sel})
	var p protocol.BroadcastPreview
	if got.StatusCode == http.StatusOK {
		got.json(r.t, &p)
	}
	return p, got
}

func (r *rig) mustPreview(sel protocol.BroadcastSelect) protocol.BroadcastPreview {
	r.t.Helper()
	p, got := r.preview(sel)
	if got.StatusCode != http.StatusOK {
		r.t.Fatalf("preview = %d %s", got.StatusCode, got.Body)
	}
	return p
}

// confirmed is what a browser sends after the owner confirms a preview.
func confirmed(sel protocol.BroadcastSelect, p protocol.BroadcastPreview, body string) protocol.BroadcastRequest {
	req := protocol.BroadcastRequest{ID: protocol.NewULID(), Select: sel, Body: body}
	for _, rec := range p.Recipients {
		req.Recipients = append(req.Recipients, rec.LaneID)
	}
	return req
}

func (r *rig) post(req protocol.BroadcastRequest) reply {
	r.t.Helper()
	return r.owner.send(http.MethodPost, protocol.PathBroadcasts, req)
}

// send previews, confirms and sends, and fails the test unless the console stores the broadcast.
func (r *rig) broadcast(sel protocol.BroadcastSelect, body string) protocol.BroadcastReply {
	r.t.Helper()
	got := r.post(confirmed(sel, r.mustPreview(sel), body))
	if got.StatusCode != http.StatusCreated {
		r.t.Fatalf("broadcast = %d %s", got.StatusCode, got.Body)
	}
	var out protocol.BroadcastReply
	got.json(r.t, &out)
	return out
}

func (r *rig) broadcastView(id string) messaging.BroadcastView {
	r.t.Helper()
	got := r.owner.get(protocol.PathBroadcasts + "/" + id)
	if got.StatusCode != http.StatusOK {
		r.t.Fatalf("broadcast %s = %d %s", id, got.StatusCode, got.Body)
	}
	var v struct {
		Broadcast messaging.BroadcastView `json:"broadcast"`
	}
	got.json(r.t, &v)
	return v.Broadcast
}

// rows are the stored rows of a broadcast, oldest first.
func (r *rig) rowsInOrder(sent protocol.BroadcastReply, lanes []string) []store.Message {
	r.t.Helper()
	byLane := map[string]store.Message{}
	for _, row := range r.rows(sent.BroadcastID) {
		byLane[*row.ToLaneID] = row
	}
	out := make([]store.Message, 0, len(lanes))
	for _, lane := range lanes {
		out = append(out, byLane[lane])
	}
	return out
}

func (r *rig) rows(broadcastID string) []store.Message {
	r.t.Helper()
	rows, err := r.st.MessagesByBroadcast(r.ctx(), broadcastID)
	if err != nil {
		r.t.Fatal(err)
	}
	return rows
}

// --- owner only ---

// The preview, the send, the lists and the conversation are the owner's browser's alone: a request needs the
// access provider's login, the session cookie and, on POST, the console's own Origin. A machine's credential
// reaches none of them, and no machine route carries a broadcast.
func TestBroadcastAndConversationRoutesAreOwnerOnly(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	sel := protocol.BroadcastSelect{Role: "workers"}
	preview := r.mustPreview(sel)
	send := confirmed(sel, preview, "hello")
	lane := f.by["demo-worker-a"].LaneID

	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, protocol.PathBroadcastPreview, protocol.BroadcastPreviewRequest{Select: sel}},
		{http.MethodPost, protocol.PathBroadcasts, send},
		{http.MethodGet, protocol.PathBroadcasts, nil},
		{http.MethodGet, protocol.PathBroadcasts + "/" + send.ID, nil},
		{http.MethodGet, "/v1/sessions/" + lane + "/messages", nil},
	}
	raw := func(method, path string, body any, headers map[string]string, cookie bool) reply {
		t.Helper()
		var reader io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			reader = bytes.NewReader(b)
			if _, ok := headers["Content-Type"]; !ok {
				headers["Content-Type"] = protocol.MediaJSON
			}
		}
		req, err := http.NewRequestWithContext(r.ctx(), method, r.srv.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		if cookie {
			req.AddCookie(r.owner.cookie)
		}
		resp, err := r.owner.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return reply{Response: resp, Body: out}
	}
	login := map[string]string{console.HeaderTailscaleLogin: ownerLogin}
	with := func(extra map[string]string) map[string]string {
		h := map[string]string{}
		for k, v := range login {
			h[k] = v
		}
		for k, v := range extra {
			h[k] = v
		}
		return h
	}
	for _, rt := range routes {
		post := rt.method == http.MethodPost
		t.Run(rt.method+" "+strings.SplitN(rt.path, "/", 4)[2], func(t *testing.T) {
			expect := func(what string, got reply, status int, code string) {
				t.Helper()
				if got.StatusCode != status || got.code() != code {
					t.Errorf("%s = %d %s, want %d %s", what, got.StatusCode, got.Body, status, code)
				}
			}
			expect("no session cookie", raw(rt.method, rt.path, rt.body, with(map[string]string{"Origin": baseURL}), false), http.StatusUnauthorized, protocol.CodeSessionRequired)
			expect("a machine's credential", raw(rt.method, rt.path, rt.body, with(map[string]string{
				"Origin": baseURL, "Authorization": "Bearer " + f.alpha.credential, "Lab-Epoch": "1",
			}), false), http.StatusUnauthorized, protocol.CodeSessionRequired)
			expect("no login of the access provider", raw(rt.method, rt.path, rt.body, map[string]string{"Origin": baseURL}, true), http.StatusForbidden, protocol.CodeForbidden)
			expect("another login", raw(rt.method, rt.path, rt.body, map[string]string{console.HeaderTailscaleLogin: "intruder@example.com", "Origin": baseURL}, true),
				http.StatusForbidden, protocol.CodeForbidden)
			if post {
				expect("no Origin", raw(rt.method, rt.path, rt.body, with(nil), true), http.StatusForbidden, protocol.CodeForbidden)
				expect("another Origin", raw(rt.method, rt.path, rt.body, with(map[string]string{"Origin": "https://other.example.com"}), true), http.StatusForbidden, protocol.CodeForbidden)
				expect("the opaque Origin", raw(rt.method, rt.path, rt.body, with(map[string]string{"Origin": "null"}), true), http.StatusForbidden, protocol.CodeForbidden)
			}
		})
	}
	if rows := r.rows(send.ID); len(rows) != 0 {
		t.Errorf("a refused request stored %d rows", len(rows))
	}

	// A machine has no route of its own for a broadcast: the machine API names none.
	for _, path := range []string{"/v1/machines/" + f.alpha.id + "/broadcasts", "/v1/machines/" + f.alpha.id + "/broadcasts/preview"} {
		got := raw(http.MethodPost, path, send, with(map[string]string{"Authorization": "Bearer " + f.alpha.credential, "Lab-Epoch": "1"}), false)
		if got.StatusCode != http.StatusNotFound && got.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("POST %s = %d %s, want no such route", path, got.StatusCode, got.Body)
		}
	}
	// A send through the machine's own route takes one address and no selection. A project message of the owner is
	// the one that reaches many sessions, so the console limits it as a broadcast and lists it with the owner's.
	if _, err := f.alpha.asOwner(protocol.SendBody{To: "project:demo", Body: "hi"}); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Broadcasts []messaging.BroadcastSummary `json:"broadcasts"`
	}
	r.owner.get(protocol.PathBroadcasts).json(t, &list)
	if len(list.Broadcasts) != 1 || list.Broadcasts[0].Select == nil || list.Broadcasts[0].Select.Project != "demo" || list.Broadcasts[0].Select.Lanes != nil {
		t.Errorf("the owner's list = %+v", list.Broadcasts)
	}
}

// --- selection ---

// A filter over sessions of every role, state, machine and project resolves each field, and their combinations, to
// the recipients that messaging.md names, in its order.
func TestBroadcastSelectionResolvesEachFilter(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	cases := []struct {
		name string
		sel  protocol.BroadcastSelect
		want []string
	}{
		{"every field absent is every role but driven", protocol.BroadcastSelect{},
			[]string{"demo-coordinator", "demo-planner", "demo-reviewer", "demo-worker-a", "demo-worker-b", "example-worker"}},
		{"empty strings and lists are absent", protocol.BroadcastSelect{Role: "", Project: "", Machine: "", States: []string{}, RoleSlug: ""},
			[]string{"demo-coordinator", "demo-planner", "demo-reviewer", "demo-worker-a", "demo-worker-b", "example-worker"}},
		{"role all names the same", protocol.BroadcastSelect{Role: "all"},
			[]string{"demo-coordinator", "demo-planner", "demo-reviewer", "demo-worker-a", "demo-worker-b", "example-worker"}},
		{"coordinators", protocol.BroadcastSelect{Role: "coordinators"}, []string{"demo-coordinator"}},
		{"workers", protocol.BroadcastSelect{Role: "workers"}, []string{"demo-worker-a", "demo-worker-b", "example-worker"}},
		{"project roles", protocol.BroadcastSelect{Role: "roles"}, []string{"demo-planner", "demo-reviewer"}},
		{"one project role", protocol.BroadcastSelect{Role: "roles", RoleSlug: "reviewer"}, []string{"demo-reviewer"}},
		{"the owner's own sessions", protocol.BroadcastSelect{Role: "driven"}, []string{"own"}},
		{"a project by slug", protocol.BroadcastSelect{Project: "demo"},
			[]string{"demo-coordinator", "demo-planner", "demo-reviewer", "demo-worker-a", "demo-worker-b"}},
		{"a project by ID", protocol.BroadcastSelect{Project: f.example.ID}, []string{"example-worker"}},
		{"a machine by name", protocol.BroadcastSelect{Machine: "beta"}, []string{"demo-reviewer", "demo-worker-b"}},
		{"a machine by ID", protocol.BroadcastSelect{Machine: f.beta.id, Role: "driven"}, []string{"own"}},
		{"states", protocol.BroadcastSelect{States: []string{"working", "waiting_for_input"}}, []string{"demo-planner", "demo-worker-a"}},
		{"a state that only one session is in", protocol.BroadcastSelect{States: []string{"starting"}}, []string{"example-worker"}},
		{"machine and state", protocol.BroadcastSelect{Machine: "alpha", States: []string{"idle"}}, []string{"demo-coordinator"}},
		{"nested sessions on request", protocol.BroadcastSelect{Project: "demo", Role: "workers", IncludeNested: true},
			[]string{"demo-worker-a", "demo-worker-b", "demo-nested"}},
		{"role, project, machine and nesting together", protocol.BroadcastSelect{Role: "all", Project: "demo", Machine: "alpha", IncludeNested: true},
			[]string{"demo-coordinator", "demo-planner", "demo-worker-a", "demo-nested"}},
		{"chosen sessions, driven ones too, ordered as the others",
			protocol.BroadcastSelect{Lanes: []string{f.by["own"].LaneID, f.by["demo-worker-a"].Handle, f.by["demo-coordinator"].LaneID}},
			[]string{"demo-coordinator", "demo-worker-a", "own"}},
		{"a chosen nested session by its handle", protocol.BroadcastSelect{Lanes: []string{"handle:" + f.by["demo-nested"].Handle}}, []string{"demo-nested"}},
		{"nothing matches", protocol.BroadcastSelect{Role: "coordinators", Project: "example"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sel := tc.sel
			p := r.mustPreview(sel)
			got := f.namesOf(p)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("recipients = %v, want %v", got, tc.want)
			}
			if p.Count != len(tc.want) || p.Cap != 50 || p.OverCap || len(p.Skipped) != 0 || p.Rate.Max != 30 || p.Rate.Used != 0 {
				t.Errorf("preview = %+v", p)
			}
			for _, rec := range p.Recipients {
				s := f.by[f.names[rec.LaneID]]
				if rec.Handle != s.Handle || rec.Role != s.Role || rec.Provider != "claude" || rec.Machine == "" || rec.State != s.State || rec.Name == "" ||
					rec.Route != protocol.ViaClaudeSocket {
					t.Errorf("recipient = %+v, session = %+v", rec, s)
				}
			}
		})
	}

	t.Run("the preview stores nothing", func(t *testing.T) {
		before := len(r.eventsOf(protocol.EventMessageChanged))
		r.mustPreview(protocol.BroadcastSelect{})
		if after := len(r.eventsOf(protocol.EventMessageChanged)); after != before || len(r.eventsOf(protocol.EventMessageBroadcastSent)) != 0 {
			t.Errorf("a preview wrote events: %d before, %d after", before, after)
		}
	})
}

// A value outside the table of messaging.md is invalid; a project or machine that does not exist, is archived or
// is revoked is not found.
func TestBroadcastSelectionRefusesWhatItCannotRead(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	archived := r.project("old")
	if err := r.st.ArchiveProject(r.ctx(), archived.ID, ownerLogin); err != nil {
		t.Fatal(err)
	}
	gone := r.machine("gone")
	if err := r.st.RevokeMachine(r.ctx(), gone.id, ownerLogin); err != nil {
		t.Fatal(err)
	}
	ended := r.claude(f.alpha, "ended-one")
	if _, _, err := r.st.EndSession(r.ctx(), ended.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	lanes51 := make([]string, 51)
	for i := range lanes51 {
		lanes51[i] = protocol.NewULID()
	}

	invalid := map[string]protocol.BroadcastSelect{
		"another role":                  {Role: "bosses"},
		"a slug with no roles":          {RoleSlug: "planner"},
		"a slug with another role":      {Role: "workers", RoleSlug: "planner"},
		"a slug that is no slug":        {Role: "roles", RoleSlug: "Not A Slug"},
		"a reserved slug":               {Role: "roles", RoleSlug: "worker"},
		"pending":                       {States: []string{"pending"}},
		"ended":                         {States: []string{"ended"}},
		"an unknown state":              {States: []string{"sleeping"}},
		"lanes with a role":             {Lanes: []string{f.by["own"].LaneID}, Role: "workers"},
		"lanes with a project":          {Lanes: []string{f.by["own"].LaneID}, Project: "demo"},
		"lanes with nesting":            {Lanes: []string{f.by["own"].LaneID}, IncludeNested: true},
		"51 lanes":                      {Lanes: lanes51},
		"a lane named twice":            {Lanes: []string{f.by["own"].LaneID, f.by["own"].LaneID}},
		"a session by lane and handle":  {Lanes: []string{f.by["own"].LaneID, f.by["own"].Handle}},
		"an empty lane":                 {Lanes: []string{f.by["own"].LaneID, ""}},
		"a project with a control byte": {Project: "demo\x00"},
	}
	for name, sel := range invalid {
		t.Run("invalid "+name, func(t *testing.T) {
			p, got := r.preview(sel)
			if got.StatusCode != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
				t.Fatalf("preview = %d %s %+v", got.StatusCode, got.Body, p)
			}
			send := r.post(protocol.BroadcastRequest{ID: protocol.NewULID(), Select: sel, Recipients: []string{f.by["own"].LaneID}, Body: "x"})
			if send.StatusCode != http.StatusBadRequest || send.code() != protocol.CodeInvalid {
				t.Errorf("send = %d %s", send.StatusCode, send.Body)
			}
		})
	}
	missing := map[string]protocol.BroadcastSelect{
		"an unknown project":  {Project: "nowhere"},
		"an archived project": {Project: "old"},
		"an unknown machine":  {Machine: "nowhere"},
		"a revoked machine":   {Machine: "gone"},
	}
	for name, sel := range missing {
		t.Run("not found "+name, func(t *testing.T) {
			if _, got := r.preview(sel); got.StatusCode != http.StatusNotFound || got.code() != protocol.CodeNotFound {
				t.Fatalf("preview = %d %s", got.StatusCode, got.Body)
			}
			send := r.post(protocol.BroadcastRequest{ID: protocol.NewULID(), Select: sel, Recipients: []string{f.by["own"].LaneID}, Body: "x"})
			if send.StatusCode != http.StatusNotFound || send.code() != protocol.CodeNotFound {
				t.Errorf("send = %d %s", send.StatusCode, send.Body)
			}
		})
	}

	t.Run("a malformed request", func(t *testing.T) {
		good := confirmed(protocol.BroadcastSelect{Role: "coordinators"}, r.mustPreview(protocol.BroadcastSelect{Role: "coordinators"}), "hello")
		bad := map[string]func(*protocol.BroadcastRequest){
			"no ID":                          func(q *protocol.BroadcastRequest) { q.ID = "" },
			"an ID that is no ULID":          func(q *protocol.BroadcastRequest) { q.ID = "not-a-ulid" },
			"no recipients":                  func(q *protocol.BroadcastRequest) { q.Recipients = nil },
			"a recipient twice":              func(q *protocol.BroadcastRequest) { q.Recipients = append(q.Recipients, q.Recipients[0]) },
			"a recipient that is no lane ID": func(q *protocol.BroadcastRequest) { q.Recipients = []string{"demo-coordinator-1"} },
			"a reply":                        func(q *protocol.BroadcastRequest) { q.ReplyTo = protocol.NewULID() },
			"the kind answer":                func(q *protocol.BroadcastRequest) { q.Kind = protocol.MessageAnswer },
			"an unknown kind":                func(q *protocol.BroadcastRequest) { q.Kind = "shout" },
			"an empty body":                  func(q *protocol.BroadcastRequest) { q.Body = "  " },
			"too short an expiry":            func(q *protocol.BroadcastRequest) { q.ExpiresInMs = 1000 },
			"too long an expiry":             func(q *protocol.BroadcastRequest) { q.ExpiresInMs = 8 * 24 * 3600 * 1000 },
			"six files":                      func(q *protocol.BroadcastRequest) { q.Attachments = protocolULIDs(6) },
		}
		for name, change := range bad {
			req := good
			req.Recipients = slices.Clone(good.Recipients)
			change(&req)
			if got := r.post(req); got.StatusCode != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
				t.Errorf("%s = %d %s", name, got.StatusCode, got.Body)
			}
		}
		req := good
		req.Body = strings.Repeat("x", protocol.MaxMessageBody+1)
		if got := r.post(req); got.StatusCode != http.StatusRequestEntityTooLarge || got.code() != protocol.CodeTooLarge {
			t.Errorf("a body over the limit = %d %s", got.StatusCode, got.Body)
		}
		if got := r.owner.send(http.MethodPost, protocol.PathBroadcasts, map[string]any{"id": 7}); got.StatusCode != http.StatusBadRequest {
			t.Errorf("a body of the wrong shape = %d %s", got.StatusCode, got.Body)
		}
		if n := len(r.rows(good.ID)); n != 0 || len(r.eventsOf(protocol.EventMessageBroadcastSent)) != 0 {
			t.Errorf("a refusal stored %d rows", n)
		}
	})
}

func protocolULIDs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = protocol.NewULID()
	}
	return out
}

// --- who receives, and who is skipped ---

// A pending launch, a session no route reaches, and with lanes an ended session and an unknown lane are listed with
// a code in the preview, the answer and the event, and get no row.
func TestBroadcastSkipsWhatCannotReceive(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	pending := r.pending(f.alpha, f.demo.ID)
	noRoute := r.session(f.alpha, seat{name: "no-route", role: store.RoleWorker, project: f.demo.ID})
	ended := r.claude(f.alpha, "ended-one")
	if _, _, err := r.st.EndSession(r.ctx(), ended.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	unknown := protocol.NewULID()

	skip := func(p protocol.BroadcastPreview) map[string]protocol.BroadcastSkipped {
		out := map[string]protocol.BroadcastSkipped{}
		for _, s := range p.Skipped {
			out[s.LaneID] = s
		}
		return out
	}
	sel := protocol.BroadcastSelect{Project: "demo", Role: "workers"}
	p := r.mustPreview(sel)
	got := skip(p)
	if len(got) != 2 || got[pending.LaneID].Code != protocol.SkipNotStarted || got[pending.LaneID].Reason != "the launch has not started" ||
		got[pending.LaneID].Handle != pending.Handle || got[noRoute.LaneID].Code != protocol.SkipNoRoute ||
		!strings.Contains(got[noRoute.LaneID].Reason, "no messaging socket") {
		t.Fatalf("skipped = %+v", p.Skipped)
	}
	if want := []string{"demo-worker-a", "demo-worker-b"}; !slices.Equal(f.namesOf(p), want) {
		t.Errorf("recipients = %v, want %v", f.namesOf(p), want)
	}
	// A state filter that names the live states leaves a pending launch out.
	if p := r.mustPreview(protocol.BroadcastSelect{Project: "demo", Role: "workers", States: []string{"idle"}}); len(skip(p)) != 1 || skip(p)[noRoute.LaneID].Code != protocol.SkipNoRoute {
		t.Errorf("an idle filter skipped %+v", p.Skipped)
	}

	chosen := protocol.BroadcastSelect{Lanes: []string{f.by["demo-worker-a"].LaneID, ended.LaneID, unknown, "no-such-handle", noRoute.Handle, pending.LaneID}}
	p = r.mustPreview(chosen)
	got = skip(p)
	if len(p.Skipped) != 5 || got[ended.LaneID].Code != protocol.SkipEnded || got[ended.LaneID].Reason != "the session has ended" ||
		got[unknown].Code != protocol.SkipNotFound || got[unknown].Handle != "" || got["no-such-handle"].Code != protocol.SkipNotFound ||
		got[noRoute.LaneID].Code != protocol.SkipNoRoute || got[pending.LaneID].Code != protocol.SkipNotStarted {
		t.Fatalf("skipped = %+v", p.Skipped)
	}
	if want := []string{"demo-worker-a"}; !slices.Equal(f.namesOf(p), want) {
		t.Errorf("recipients = %v, want %v", f.namesOf(p), want)
	}

	sent := r.broadcast(chosen, "look at this")
	if len(sent.Messages) != 1 || !slices.Equal(sent.Skipped, p.Skipped) {
		t.Fatalf("answer = %+v", sent)
	}
	if rows := r.rows(sent.BroadcastID); len(rows) != 1 || *rows[0].ToLaneID != f.by["demo-worker-a"].LaneID {
		t.Errorf("rows = %+v", rows)
	}
	var data protocol.BroadcastSent
	events := r.eventsOf(protocol.EventMessageBroadcastSent)
	if len(events) != 1 {
		t.Fatalf("events = %d", len(events))
	}
	if err := json.Unmarshal(events[0].Data, &data); err != nil || !slices.Equal(data.Skipped, p.Skipped) ||
		!slices.Equal(data.Select.Lanes, []string{f.by["demo-worker-a"].LaneID, ended.LaneID, unknown, "no-such-handle", noRoute.LaneID, pending.LaneID}) {
		t.Errorf("event = %s (%v)", events[0].Data, err)
	}

	// Only skipped sessions: nothing can receive.
	only := protocol.BroadcastSelect{Lanes: []string{ended.LaneID, unknown}}
	if got := r.post(confirmed(only, r.mustPreview(only), "x")); got.StatusCode != http.StatusBadRequest {
		// The request names no recipient, which is a malformed request before it is a search with no result.
		t.Errorf("a send with no recipient = %d %s", got.StatusCode, got.Body)
	}
	req := protocol.BroadcastRequest{ID: protocol.NewULID(), Select: only, Recipients: []string{f.by["own"].LaneID}, Body: "x"}
	if got := r.post(req); got.StatusCode != http.StatusNotFound || got.code() != protocol.CodeNotFound {
		t.Errorf("a send whose selection nobody can receive = %d %s", got.StatusCode, got.Body)
	}
}

// A paused project, hands-off and an unreachable machine do not skip: the owner's message is never held by a kill
// switch. The preview flags them, and the rows are stored.
func TestBroadcastFlagsPausedHandsOffAndUnreachableAndSendsAll(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	if _, err := r.st.SetPaused(r.ctx(), f.demo.ID, true, ownerLogin); err != nil {
		t.Fatal(err)
	}
	if err := r.st.SetHandsOff(r.ctx(), true, ownerLogin); err != nil {
		t.Fatal(err)
	}
	// beta's last heartbeat is older than the console tolerates.
	r.clock.Advance(protocol.MachineStaleAfter + time.Second)
	if _, err := r.st.MarkUnreachable(r.ctx(), protocol.MachineStaleAfter); err != nil {
		t.Fatal(err)
	}

	sel := protocol.BroadcastSelect{Role: "workers"}
	p := r.mustPreview(sel)
	if !p.HandsOff || p.Count != 3 || len(p.Skipped) != 0 {
		t.Fatalf("preview = %+v", p)
	}
	for _, rec := range p.Recipients {
		name := f.names[rec.LaneID]
		if rec.Paused != (strings.HasPrefix(name, "demo")) || !rec.Unreachable {
			t.Errorf("%s: paused %v, unreachable %v", name, rec.Paused, rec.Unreachable)
		}
	}
	sent := r.broadcast(sel, "keep going")
	for _, m := range sent.Messages {
		if m.State != store.MsgQueued {
			t.Errorf("message %+v", m)
		}
	}
	if len(sent.Messages) != 3 || len(r.rows(sent.BroadcastID)) != 3 {
		t.Fatalf("answer = %+v", sent)
	}
	// The rows wait for their machines: an unreachable machine reads them when it is back.
	if ids := f.beta.messageIDs(); len(ids) != 1 {
		t.Errorf("beta's desired messages = %v", ids)
	}
	if ids := f.alpha.messageIDs(); len(ids) != 2 {
		t.Errorf("alpha's desired messages = %v", ids)
	}
}

// --- limits ---

// 50 recipients pass and 51 are invalid.
func TestBroadcastCapsRecipientsAtFifty(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	for i := range 51 {
		r.session(alpha, seat{name: fmt.Sprintf("worker-%02d", i), role: store.RoleWorker, socket: fmt.Sprintf("/tmp/cc-socks/w%d.sock", i)})
	}
	over := r.mustPreview(protocol.BroadcastSelect{})
	if over.Count != 51 || !over.OverCap || over.Cap != 50 {
		t.Fatalf("preview = count %d, over_cap %v", over.Count, over.OverCap)
	}
	got := r.post(confirmed(protocol.BroadcastSelect{}, over, "too many"))
	if got.StatusCode != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
		t.Fatalf("51 recipients = %d %s", got.StatusCode, got.Body)
	}
	if n := len(r.eventsOf(protocol.EventMessageBroadcastSent)); n != 0 {
		t.Errorf("a refusal wrote %d events", n)
	}

	// Ending one leaves 50.
	if _, _, err := r.st.EndSession(r.ctx(), over.Recipients[0].LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	sent := r.broadcast(protocol.BroadcastSelect{}, "just right")
	if len(sent.Messages) != 50 || len(r.rows(sent.BroadcastID)) != 50 {
		t.Fatalf("answer = %d messages", len(sent.Messages))
	}

	// Skipped sessions do not count against the cap.
	r.session(alpha, seat{name: "no-route", role: store.RoleWorker})
	if p := r.mustPreview(protocol.BroadcastSelect{}); p.Count != 50 || p.OverCap || len(p.Skipped) != 1 {
		t.Errorf("preview = count %d, skipped %d", p.Count, len(p.Skipped))
	}
}

// 30 broadcasts pass in any 60 minutes and the 31st is limit_reached, with the time until the oldest of the 30 is
// an hour old; a retry of a stored broadcast is no new one and is not counted.
func TestBroadcastRateIsThirtyAnHourOnTheStoreClock(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	sel := protocol.BroadcastSelect{Lanes: []string{f.by["demo-coordinator"].LaneID}}
	preview := r.mustPreview(sel)
	first := confirmed(sel, preview, "ping 0")
	for i := range 30 {
		req := first
		if i > 0 {
			req = confirmed(sel, preview, fmt.Sprintf("ping %d", i))
		}
		r.clock.Advance(10 * time.Second)
		got := r.post(req)
		if got.StatusCode != http.StatusCreated {
			t.Fatalf("broadcast %d = %d %s", i, got.StatusCode, got.Body)
		}
	}
	oldest := t0.Add(10 * time.Second)

	// A retry is the stored broadcast again, and is not counted.
	r.clock.Advance(10 * time.Second)
	retry := r.post(first)
	var dup protocol.BroadcastReply
	retry.json(t, &dup)
	if retry.StatusCode != http.StatusOK || !dup.Duplicate || dup.BroadcastID != first.ID || len(dup.Messages) != 1 {
		t.Fatalf("retry = %d %s", retry.StatusCode, retry.Body)
	}
	if n := len(r.rows(first.ID)); n != 1 {
		t.Errorf("the retry stored %d rows", n)
	}

	now := r.clock.Now()
	wait := oldest.Add(time.Hour).Sub(now)
	refused := r.post(confirmed(sel, preview, "one too many"))
	if refused.StatusCode != http.StatusTooManyRequests || refused.code() != protocol.CodeLimitReached {
		t.Fatalf("the 31st = %d %s", refused.StatusCode, refused.Body)
	}
	var body protocol.ErrorBody
	refused.json(t, &body)
	if body.Error.RetryAfterMs != wait.Milliseconds() || refused.Header.Get("Retry-After") != fmt.Sprint(int64((wait+time.Second-1)/time.Second)) {
		t.Errorf("retry_after_ms = %d, Retry-After = %q, want %s", body.Error.RetryAfterMs, refused.Header.Get("Retry-After"), wait)
	}
	if p := r.mustPreview(sel); p.Rate.Used != 30 || p.Rate.Max != 30 || p.Rate.RetryAfterMs != wait.Milliseconds() {
		t.Errorf("rate = %+v", p.Rate)
	}
	// The rate is checked before the selection: a selection that names no project is limit_reached at the limit.
	if got := r.post(confirmed(protocol.BroadcastSelect{Project: "no-such-project"}, preview, "no such project")); got.StatusCode != http.StatusTooManyRequests {
		t.Errorf("an unknown project at the limit = %d %s", got.StatusCode, got.Body)
	}
	if n := len(r.eventsOf(protocol.EventMessageBroadcastSent)); n != 30 {
		t.Errorf("events = %d", n)
	}
	// The owner's project: messages through the message route are not counted.
	if got := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{To: "project:demo", Body: "hello"}); got.StatusCode != http.StatusCreated {
		t.Fatalf("project message = %d %s", got.StatusCode, got.Body)
	}

	r.clock.Advance(wait - time.Millisecond)
	if got := r.post(confirmed(sel, preview, "not yet")); got.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("a millisecond early = %d %s", got.StatusCode, got.Body)
	}
	r.clock.Advance(time.Millisecond)
	if got := r.post(confirmed(sel, preview, "now")); got.StatusCode != http.StatusCreated {
		t.Fatalf("once the oldest is an hour old = %d %s", got.StatusCode, got.Body)
	}
	if p := r.mustPreview(sel); p.Rate.Used != 30 {
		t.Errorf("rate after the next = %+v", p.Rate)
	}
}

// A retry with the id of a stored broadcast answers the stored rows and writes nothing; an id that another sender
// used, or that names a message that is no broadcast of the owner, is invalid.
func TestBroadcastRetryAndIDsInUse(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	sel := protocol.BroadcastSelect{Role: "coordinators"}
	req := confirmed(sel, r.mustPreview(sel), "once")
	first := r.post(req)
	var created protocol.BroadcastReply
	first.json(t, &created)
	if first.StatusCode != http.StatusCreated || created.Duplicate || len(created.Messages) != 1 {
		t.Fatalf("first = %d %s", first.StatusCode, first.Body)
	}
	changed := len(r.eventsOf(protocol.EventMessageChanged))
	// A retry whose selection has since changed still answers the stored rows.
	r.session(f.alpha, seat{name: "late", role: store.RoleCoordinator, project: f.example.ID, socket: "/tmp/cc-socks/late.sock"})
	retry := r.post(req)
	var again protocol.BroadcastReply
	retry.json(t, &again)
	if retry.StatusCode != http.StatusOK || !again.Duplicate || !slices.Equal(again.Messages, created.Messages) || again.BroadcastID != req.ID {
		t.Fatalf("retry = %d %s", retry.StatusCode, retry.Body)
	}
	if len(r.eventsOf(protocol.EventMessageChanged)) != changed || len(r.eventsOf(protocol.EventMessageBroadcastSent)) != 1 {
		t.Error("the retry wrote events")
	}

	otherSender, err := f.alpha.as(f.by["demo-coordinator"].LaneID, protocol.SendBody{ID: protocol.NewULID(), To: "owner", Body: "mine"})
	if err != nil {
		t.Fatal(err)
	}
	single := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ID: protocol.NewULID(), To: "lane:" + f.by["own"].LaneID, Body: "single"})
	if single.StatusCode != http.StatusCreated {
		t.Fatalf("single = %d %s", single.StatusCode, single.Body)
	}
	var singleID protocol.SendReply
	single.json(t, &singleID)
	project := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ID: protocol.NewULID(), To: "project:demo", Body: "to the project"})
	var projectReply protocol.SendReply
	project.json(t, &projectReply)
	for name, id := range map[string]string{
		"another sender's message":      otherSender.Messages[0].ID,
		"the owner's message to a lane": singleID.Messages[0].ID,
		"the owner's project message":   projectReply.BroadcastID,
	} {
		fresh := req
		fresh.ID = id
		if got := r.post(fresh); got.StatusCode != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
			t.Errorf("an ID that names %s = %d %s", name, got.StatusCode, got.Body)
		}
	}
	if len(r.eventsOf(protocol.EventMessageBroadcastSent)) != 1 {
		t.Error("a refusal wrote an event")
	}
}

// A retry with the id of a stored broadcast answers what was stored, whatever else it says: another body, kind, expiry,
// selection or recipients change nothing. The size of the body is checked before the id, so a body over the limit is
// too_large for any id, and an id that another sender used is invalid only for a body that fits.
func TestBroadcastRetryWithAnotherBodyAnswersWhatWasStored(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	sel := protocol.BroadcastSelect{Role: "coordinators"}
	req := confirmed(sel, r.mustPreview(sel), "the first body")
	var created protocol.BroadcastReply
	first := r.post(req)
	first.json(t, &created)
	if first.StatusCode != http.StatusCreated || len(created.Messages) != 1 {
		t.Fatalf("first = %d %s", first.StatusCode, first.Body)
	}

	other := req
	other.Body, other.Kind, other.ExpiresInMs = "another body entirely", protocol.MessageNotice, 3600*1000
	other.Select = protocol.BroadcastSelect{Role: "workers", Project: "demo"}
	other.Recipients = []string{f.by["demo-worker-a"].LaneID, f.by["demo-worker-b"].LaneID}
	retry := r.post(other)
	var again protocol.BroadcastReply
	retry.json(t, &again)
	if retry.StatusCode != http.StatusOK || !again.Duplicate || again.BroadcastID != req.ID || !slices.Equal(again.Messages, created.Messages) {
		t.Fatalf("retry = %d %s", retry.StatusCode, retry.Body)
	}
	rows := r.rows(req.ID)
	if len(rows) != 1 || rows[0].Body != "the first body" || rows[0].Kind != protocol.MessageInstruction || *rows[0].ToLaneID != f.by["demo-coordinator"].LaneID {
		t.Errorf("rows = %+v", rows)
	}
	if n := len(r.eventsOf(protocol.EventMessageBroadcastSent)); n != 1 {
		t.Errorf("broadcast events = %d", n)
	}

	big := strings.Repeat("x", protocol.MaxMessageBody+1)
	other.Body = big
	if got := r.post(other); got.StatusCode != http.StatusRequestEntityTooLarge || got.code() != protocol.CodeTooLarge {
		t.Errorf("a retry with a body over the limit = %d %s", got.StatusCode, got.Body)
	}
	sent, err := f.alpha.as(f.by["demo-coordinator"].LaneID, protocol.SendBody{ID: protocol.NewULID(), To: "owner", Body: "mine"})
	if err != nil {
		t.Fatal(err)
	}
	used := other
	used.ID, used.Body = sent.Messages[0].ID, "fits"
	if got := r.post(used); got.StatusCode != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
		t.Errorf("an ID in use with a body that fits = %d %s", got.StatusCode, got.Body)
	}
	used.Body = big
	if got := r.post(used); got.StatusCode != http.StatusRequestEntityTooLarge || got.code() != protocol.CodeTooLarge {
		t.Errorf("an ID in use with a body over the limit = %d %s", got.StatusCode, got.Body)
	}
}

// --- confirmation ---

// A session that starts, ends or loses its route between the preview and the send makes the send 409
// recipients_changed with the new preview, and nothing is stored.
func TestBroadcastRefusesRecipientsThatChanged(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	sel := protocol.BroadcastSelect{Role: "workers", Project: "demo"}
	confirmedPreview := r.mustPreview(sel)
	req := confirmed(sel, confirmedPreview, "to the workers")

	check := func(what string, wantNames []string) {
		t.Helper()
		got := r.post(req)
		var body struct {
			Error   protocol.ErrorDetail      `json:"error"`
			Preview protocol.BroadcastPreview `json:"preview"`
		}
		got.json(t, &body)
		if got.StatusCode != http.StatusConflict || body.Error.Code != protocol.CodeRecipientsChanged || !slices.Equal(f.namesOf(body.Preview), wantNames) ||
			body.Preview.Count != len(wantNames) {
			t.Fatalf("%s: %d %s", what, got.StatusCode, got.Body)
		}
		if len(r.rows(req.ID)) != 0 || len(r.eventsOf(protocol.EventMessageBroadcastSent)) != 0 {
			t.Fatalf("%s: a refusal stored rows or an event", what)
		}
		if p := r.mustPreview(sel); p.Rate.Used != 0 {
			t.Fatalf("%s: a refusal was counted", what)
		}
	}

	late := r.session(f.beta, seat{name: "late", role: store.RoleWorker, project: f.demo.ID, socket: "/tmp/cc-socks/late.sock"})
	f.names[late.LaneID] = "late"
	check("a session started", []string{"demo-worker-a", "demo-worker-b", "late"})

	if _, _, err := r.st.EndSession(r.ctx(), late.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.st.EndSession(r.ctx(), f.by["demo-worker-b"].LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	check("a session ended", []string{"demo-worker-a"})

	// What was previewed is what is sent once the owner confirms the new list.
	req = confirmed(sel, r.mustPreview(sel), "to the workers")
	if got := r.post(req); got.StatusCode != http.StatusCreated {
		t.Fatalf("after the new confirmation = %d %s", got.StatusCode, got.Body)
	}
}

// A set of the same size with other members is as changed as one of another size: a session that ends and another
// that starts between the preview and the send leave the count as it was, and the send is refused.
func TestBroadcastRefusesRecipientsOfTheSameSizeWithOtherMembers(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	sel := protocol.BroadcastSelect{Role: "workers", Project: "demo"}
	req := confirmed(sel, r.mustPreview(sel), "to the workers")
	if want := []string{f.by["demo-worker-a"].LaneID, f.by["demo-worker-b"].LaneID}; len(req.Recipients) != 2 || !slices.Equal(slices.Sorted(slices.Values(req.Recipients)), slices.Sorted(slices.Values(want))) {
		t.Fatalf("confirmed = %v", req.Recipients)
	}

	if _, _, err := r.st.EndSession(r.ctx(), f.by["demo-worker-b"].LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	late := r.session(f.beta, seat{name: "late", role: store.RoleWorker, project: f.demo.ID, socket: "/tmp/cc-socks/late.sock"})
	f.names[late.LaneID] = "late"
	if now := r.mustPreview(sel); now.Count != len(req.Recipients) {
		t.Fatalf("the sets differ in size: %d and %d", now.Count, len(req.Recipients))
	}

	got := r.post(req)
	var body struct {
		Error   protocol.ErrorDetail      `json:"error"`
		Preview protocol.BroadcastPreview `json:"preview"`
	}
	got.json(t, &body)
	if got.StatusCode != http.StatusConflict || body.Error.Code != protocol.CodeRecipientsChanged || !slices.Equal(f.namesOf(body.Preview), []string{"demo-worker-a", "late"}) {
		t.Fatalf("send = %d %s", got.StatusCode, got.Body)
	}
	if len(r.rows(req.ID)) != 0 || len(r.eventsOf(protocol.EventMessageBroadcastSent)) != 0 {
		t.Error("the refusal stored rows or an event")
	}
	if rate := r.mustPreview(sel).Rate; rate.Used != 0 {
		t.Errorf("the refusal was counted: %+v", rate)
	}
	if got := r.post(confirmed(sel, body.Preview, "to the workers")); got.StatusCode != http.StatusCreated {
		t.Errorf("after the new confirmation = %d %s", got.StatusCode, got.Body)
	}
}

// Chosen sessions name each session once: its lane ID and its handle are two names of one session, and a selection
// that holds both is invalid, in the preview and in the send, whether the session is live or has ended.
func TestBroadcastRefusesAChosenSessionNamedTwice(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	worker := f.by["demo-worker-a"]
	gone := r.claude(f.alpha, "gone")
	if _, _, err := r.st.EndSession(r.ctx(), gone.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
		t.Fatal(err)
	}
	for name, lanes := range map[string][]string{
		"a lane ID and its handle":       {worker.LaneID, worker.Handle},
		"a handle and its lane ID":       {worker.Handle, worker.LaneID},
		"a handle in two cases":          {worker.Handle, strings.ToUpper(worker.Handle)},
		"an ended session by both names": {gone.LaneID, gone.Handle},
	} {
		sel := protocol.BroadcastSelect{Lanes: lanes}
		if _, got := r.preview(sel); got.StatusCode != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
			t.Errorf("preview of %s = %d %s", name, got.StatusCode, got.Body)
		}
		req := protocol.BroadcastRequest{ID: protocol.NewULID(), Select: sel, Recipients: []string{worker.LaneID}, Body: "twice"}
		if got := r.post(req); got.StatusCode != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
			t.Errorf("send to %s = %d %s", name, got.StatusCode, got.Body)
		}
		if len(r.rows(req.ID)) != 0 {
			t.Errorf("the refused send to %s stored rows", name)
		}
	}
	if n := len(r.eventsOf(protocol.EventMessageBroadcastSent)); n != 0 {
		t.Errorf("a refusal wrote %d events", n)
	}
	if rate := r.mustPreview(protocol.BroadcastSelect{}).Rate; rate.Used != 0 {
		t.Errorf("a refusal was counted: %+v", rate)
	}

	// A session named once, by either name, is one recipient, and each name that finds none is a skip of its own,
	// listed in the order the owner named them with the text given.
	for _, name := range []string{worker.LaneID, worker.Handle} {
		p := r.mustPreview(protocol.BroadcastSelect{Lanes: []string{"no-such-one", name, gone.Handle, "no-such-two"}})
		if p.Count != 1 || p.Recipients[0].LaneID != worker.LaneID || len(p.Skipped) != 3 ||
			p.Skipped[0].Code != protocol.SkipNotFound || p.Skipped[0].LaneID != "no-such-one" ||
			p.Skipped[1].Code != protocol.SkipEnded || p.Skipped[1].LaneID != gone.LaneID ||
			p.Skipped[2].Code != protocol.SkipNotFound || p.Skipped[2].LaneID != "no-such-two" {
			t.Errorf("preview naming the worker by %q = %+v", name, p)
		}
	}
}

// --- storage ---

// One transaction stores a row for each recipient with the shared broadcast_id, one sender_seq, its own thread and
// the redacted body; the files are copied to every row; one event holds the selection, the recipients, the rows and
// the skipped codes and neither the body nor a file's name; a refusal after the rows stores nothing.
func TestBroadcastStoresRowsAndOneEvent(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	// An earlier message of the owner moves the owner's sequence on.
	if _, err := f.alpha.asOwner(protocol.SendBody{To: "lane:" + f.by["own"].LaneID, Body: "an earlier message"}); err != nil {
		t.Fatal(err)
	}
	pending := r.pending(f.beta, f.demo.ID)

	up := r.owner.upload(part{name: "screenshot-of-the-error.png", claimed: "image/png", data: pngBytes})
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d %s", up.StatusCode, up.Body)
	}
	var files protocol.Attachments
	up.json(t, &files)

	sel := protocol.BroadcastSelect{Project: "demo", Role: "workers"}
	preview := r.mustPreview(sel)
	req := confirmed(sel, preview, "The key is sk-ant-"+strings.Repeat("a1B2", 8)+" and the plan holds")
	req.Attachments = []string{files.Attachments[0].ID}
	req.ExpiresInMs = 2 * 3600 * 1000
	req.Kind = protocol.MessageNotice
	got := r.post(req)
	var sent protocol.BroadcastReply
	got.json(t, &sent)
	if got.StatusCode != http.StatusCreated || !sent.Redacted || sent.Attached != 1 || sent.BroadcastID != req.ID || sent.Duplicate {
		t.Fatalf("answer = %d %s", got.StatusCode, got.Body)
	}

	rows := r.rowsInOrder(sent, req.Recipients)
	if len(rows) != 2 || len(sent.Messages) != 2 {
		t.Fatalf("rows = %d, answer = %d", len(rows), len(sent.Messages))
	}
	seen := map[string]bool{}
	for i, row := range rows {
		lane := req.Recipients[i]
		if row.BroadcastID == nil || *row.BroadcastID != req.ID || row.SenderSeq != rows[0].SenderSeq || row.SenderSeq < 2 || row.ThreadID != row.ID ||
			row.Address != "lane:"+lane || *row.ToLaneID != lane || row.FromKind != store.FromOwner || row.FromID != ownerLogin ||
			row.Kind != store.MsgNotice || *row.ToGeneration != 1 || row.State != store.MsgQueued || row.ReplyTo != nil ||
			row.ExpiresAt-row.CreatedAt != (2*time.Hour).Milliseconds() || row.StaleAt-row.CreatedAt != (10*time.Minute).Milliseconds() ||
			!strings.Contains(row.Body, "[redacted:anthropic_key] and the plan holds") || strings.Contains(row.Body, "sk-ant") {
			t.Errorf("row %d = %+v", i, row)
		}
		if seen[row.ID] || row.ID == req.ID {
			t.Errorf("row %d reuses the ID %s", i, row.ID)
		}
		seen[row.ID] = true
		if sent.Messages[i].ID != row.ID || sent.Messages[i].To != "lane:"+lane || sent.Messages[i].State != store.MsgQueued || sent.Messages[i].ExpiresAt != row.ExpiresAt {
			t.Errorf("answer %d = %+v", i, sent.Messages[i])
		}
	}

	attached, err := r.st.MessageAttachments(r.ctx(), []string{rows[0].ID, rows[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(attached[rows[0].ID]) != 1 || len(attached[rows[1].ID]) != 1 || attached[rows[0].ID][0].ID == attached[rows[1].ID][0].ID ||
		attached[rows[0].ID][0].SHA256 != attached[rows[1].ID][0].SHA256 {
		t.Errorf("attachments = %+v", attached)
	}

	events := r.eventsOf(protocol.EventMessageBroadcastSent)
	if len(events) != 1 {
		t.Fatalf("broadcast events = %d", len(events))
	}
	ev := events[0]
	var data protocol.BroadcastSent
	if err := json.Unmarshal(ev.Data, &data); err != nil {
		t.Fatal(err)
	}
	if ev.Actor.Kind != store.ActorOwner || ev.Actor.ID != ownerLogin || ev.Subject.Kind != store.SubjectMessage || ev.Subject.ID != req.ID ||
		!slices.Equal(data.Recipients, req.Recipients) || !slices.Equal(data.MessageIDs, []string{rows[0].ID, rows[1].ID}) ||
		data.Select.Role != "workers" || data.Select.Project != "demo" || data.Select.ProjectID != f.demo.ID ||
		data.Kind != protocol.MessageNotice || data.BodyBytes != len(rows[0].Body) || data.Attached != 1 || !data.Redacted || data.ExpiresAt != rows[0].ExpiresAt ||
		len(data.Skipped) != 1 || data.Skipped[0].LaneID != pending.LaneID || data.Skipped[0].Code != protocol.SkipNotStarted {
		t.Errorf("event = %+v\n%s", ev, ev.Data)
	}
	for _, leak := range []string{"plan holds", "sk-ant", "screenshot-of-the-error", ".png", "an earlier"} {
		if strings.Contains(string(ev.Data), leak) {
			t.Errorf("the event holds %q: %s", leak, ev.Data)
		}
	}
	// Each row writes message.changed, which the radar draws as one line a recipient.
	changed := 0
	for _, e := range r.eventsOf(protocol.EventMessageChanged) {
		var c protocol.MessageChanged
		if json.Unmarshal(e.Data, &c) == nil && c.BroadcastID == req.ID {
			changed++
		}
	}
	if changed != 2 {
		t.Errorf("message.changed for the broadcast = %d", changed)
	}

	t.Run("a refusal after the rows are made stores nothing", func(t *testing.T) {
		bad := confirmed(sel, preview, "never stored")
		bad.Attachments = []string{protocol.NewULID()}
		if got := r.post(bad); got.StatusCode != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
			t.Fatalf("a file that is no upload = %d %s", got.StatusCode, got.Body)
		}
		if len(r.rows(bad.ID)) != 0 || len(r.eventsOf(protocol.EventMessageBroadcastSent)) != 1 {
			t.Error("the refused broadcast left rows or an event")
		}
		if next, err := r.st.NextSenderSeq(r.ctx(), store.FromOwner, ownerLogin); err != nil || next != rows[0].SenderSeq+1 {
			t.Errorf("sender sequence = %d, %v: the refusal used one", next, err)
		}
	})

	t.Run("the rows go the way of the owner's send to a lane", func(t *testing.T) {
		single := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{To: "lane:" + preview.Recipients[0].LaneID, Body: "The key is sk-ant-" + strings.Repeat("a1B2", 8) + " and the plan holds", Kind: protocol.MessageNotice, ExpiresInMs: 2 * 3600 * 1000})
		var one protocol.SendReply
		single.json(t, &one)
		alone := r.stored(one.Messages[0].ID)
		same := rows[0]
		if alone.Body != same.Body || alone.Kind != same.Kind || alone.Address != same.Address || alone.FromKind != same.FromKind || alone.State != same.State ||
			alone.ExpiresAt-alone.CreatedAt != same.ExpiresAt-same.CreatedAt || alone.StaleAt-alone.CreatedAt != same.StaleAt-same.CreatedAt {
			t.Errorf("single = %+v, broadcast row = %+v", alone, same)
		}
	})
}

// --- delivery, replies and the pages ---

// Each row reaches its own machine's desired state and moves as a single message does; a recipient's answer moves its
// row to replied, carries reply_to_broadcast_id in the inbox, and is grouped under its recipient by the broadcast's
// page and counted by its list.
func TestBroadcastDeliveryRepliesAndPages(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	sel := protocol.BroadcastSelect{Project: "demo", Role: "workers"}
	sent := r.broadcast(sel, "report your status")
	rows := r.rows(sent.BroadcastID)
	if len(rows) != 2 {
		t.Fatalf("rows = %d", len(rows))
	}
	byLane := map[string]store.Message{}
	for _, row := range rows {
		byLane[*row.ToLaneID] = row
	}
	rowA, rowB := byLane[f.by["demo-worker-a"].LaneID], byLane[f.by["demo-worker-b"].LaneID]

	// Each machine's desired state holds the rows of its own sessions, from the owner.
	for machine, want := range map[*machine]store.Message{f.alpha: rowA, f.beta: rowB} {
		items := machine.desired().Messages
		if len(items) != 1 || items[0].ID != want.ID || items[0].LaneID != *want.ToLaneID || items[0].From.Kind != protocol.FromOwner ||
			items[0].Body != "report your status" || items[0].Kind != protocol.MessageInstruction {
			t.Fatalf("%s's messages = %+v", machine.name, items)
		}
	}

	// alpha's session takes its message; beta's has not been reported yet.
	f.alpha.report(protocol.MessageReport{MessageID: rowA.ID, State: protocol.MessageAtWorker},
		protocol.MessageReport{MessageID: rowA.ID, State: protocol.MessageHandedOff, DeliveredVia: protocol.ViaClaudeSocket},
		protocol.MessageReport{MessageID: rowA.ID, State: protocol.MessageAdmitted, DeliveredVia: protocol.ViaClaudeSocket})
	if a, b := r.stored(rowA.ID), r.stored(rowB.ID); a.State != store.MsgAdmitted || *a.DeliveredVia != protocol.ViaClaudeSocket || b.State != store.MsgQueued {
		t.Fatalf("states = %s and %s", a.State, b.State)
	}
	if v := r.broadcastView(sent.BroadcastID); v.Counts.Delivered != 1 || v.Counts.Waiting != 1 || v.Counts.Replied != 0 {
		t.Errorf("counts = %+v", v.Counts)
	}

	// beta's session answers the owner in its row's thread.
	f.beta.report(protocol.MessageReport{MessageID: rowB.ID, State: protocol.MessageAtWorker},
		protocol.MessageReport{MessageID: rowB.ID, State: protocol.MessageAdmitted, DeliveredVia: protocol.ViaClaudeSocket})
	r.clock.Advance(time.Minute)
	answer, err := f.beta.as(f.by["demo-worker-b"].LaneID, protocol.SendBody{ReplyTo: rowB.ID, Body: "idle, nothing to report"})
	if err != nil {
		t.Fatal(err)
	}
	if got := r.stored(rowB.ID); got.State != store.MsgReplied || got.Reply == nil || *got.Reply != "idle, nothing to report" {
		t.Fatalf("row B = %+v", got)
	}
	reply := r.view(answer.Messages[0].ID)
	if reply.ReplyTo != rowB.ID || reply.ReplyToBroadcastID != sent.BroadcastID || reply.ThreadID != rowB.ThreadID || reply.BroadcastID != "" {
		t.Errorf("the answer = %+v", reply)
	}
	var inbox struct {
		Messages []messaging.MessageView `json:"messages"`
	}
	r.owner.get(protocol.PathInbox).json(t, &inbox)
	if len(inbox.Messages) != 1 || inbox.Messages[0].ID != answer.Messages[0].ID || inbox.Messages[0].ReplyToBroadcastID != sent.BroadcastID {
		t.Errorf("inbox = %+v", inbox.Messages)
	}
	var thread struct {
		Messages []messaging.MessageView `json:"messages"`
	}
	r.owner.get(protocol.PathThreads+"/"+rowB.ThreadID).json(t, &thread)
	if len(thread.Messages) != 2 || thread.Messages[0].BroadcastID != sent.BroadcastID || thread.Messages[1].ReplyToBroadcastID != sent.BroadcastID {
		t.Errorf("thread = %+v", thread.Messages)
	}

	v := r.broadcastView(sent.BroadcastID)
	if v.ID != sent.BroadcastID || v.Kind != protocol.MessageInstruction || v.Body != "report your status" || !v.Kept || len(v.Recipients) != 2 ||
		v.Select == nil || v.Select.Project != "demo" || v.Select.Role != "workers" ||
		v.Counts != (messaging.BroadcastCounts{Recipients: 2, Delivered: 1, Replied: 1}) {
		t.Fatalf("broadcast = %+v", v)
	}
	got := map[string]messaging.BroadcastRecipientView{}
	for _, rec := range v.Recipients {
		got[rec.Session.ID] = rec
	}
	a, b := got[*rowA.ToLaneID], got[*rowB.ToLaneID]
	if a.Handle != f.by["demo-worker-a"].Handle || a.Message.ID != rowA.ID || a.Message.State != store.MsgAdmitted || len(a.Replies) != 0 || a.Replies == nil ||
		b.Message.State != store.MsgReplied || len(b.Replies) != 1 || b.Replies[0].ID != answer.Messages[0].ID || b.Replies[0].Body != "idle, nothing to report" {
		t.Errorf("recipients = %+v", v.Recipients)
	}
	if v.Recipients[0].Session.ID != *rowA.ToLaneID || v.Recipients[1].Session.ID != *rowB.ToLaneID {
		t.Errorf("the recipients are not in the order of the event: %v", []string{v.Recipients[0].Session.ID, v.Recipients[1].Session.ID})
	}

	// The list reads the events, newest first, with its counts and a body cut for a summary.
	r.clock.Advance(time.Minute)
	long := strings.Repeat("0123456789", 30)
	second := r.broadcast(protocol.BroadcastSelect{Role: "coordinators"}, long)
	var list struct {
		Broadcasts []messaging.BroadcastSummary `json:"broadcasts"`
		Next       string                       `json:"next"`
	}
	r.owner.get(protocol.PathBroadcasts).json(t, &list)
	if len(list.Broadcasts) != 2 || list.Next != "" || list.Broadcasts[0].ID != second.BroadcastID || list.Broadcasts[1].ID != sent.BroadcastID {
		t.Fatalf("list = %+v", list)
	}
	if s := list.Broadcasts[0]; s.Body != long[:200]+"..." || s.Counts.Recipients != 1 || s.Counts.Waiting != 1 || !s.Kept || s.Select.Role != "coordinators" {
		t.Errorf("summary = %+v", s)
	}
	if s := list.Broadcasts[1]; s.Counts != (messaging.BroadcastCounts{Recipients: 2, Delivered: 1, Replied: 1}) || s.CreatedAt != rows[0].CreatedAt {
		t.Errorf("summary = %+v", s)
	}
	var page struct {
		Broadcasts []messaging.BroadcastSummary `json:"broadcasts"`
		Next       string                       `json:"next"`
	}
	r.owner.get(protocol.PathBroadcasts+"?limit=1").json(t, &page)
	if len(page.Broadcasts) != 1 || page.Broadcasts[0].ID != second.BroadcastID || page.Next == "" {
		t.Fatalf("first page = %+v", page)
	}
	var rest struct {
		Broadcasts []messaging.BroadcastSummary `json:"broadcasts"`
		Next       string                       `json:"next"`
	}
	r.owner.get(protocol.PathBroadcasts+"?limit=1&cursor="+page.Next).json(t, &rest)
	if len(rest.Broadcasts) != 1 || rest.Broadcasts[0].ID != sent.BroadcastID {
		t.Fatalf("second page = %+v", rest)
	}
	if got := r.owner.get(protocol.PathBroadcasts + "?cursor=junk"); got.StatusCode != http.StatusBadRequest {
		t.Errorf("a cursor that is no revision = %d %s", got.StatusCode, got.Body)
	}

	// A row that waits past its expiry is expired, as a single message is, and the list counts it as failed.
	r.clock.Advance(25 * time.Hour)
	r.owner.signIn()
	r.sweep()
	if v := r.broadcastView(second.BroadcastID); v.Counts.Failed != 1 || v.Counts.Waiting != 0 || v.Recipients[0].Message.State != store.MsgExpired {
		t.Errorf("after the expiry: %+v", v.Counts)
	}
}

// The page of a broadcast reads any broadcast_id of messages: the owner's project message has rows and no event.
// An ID with neither is not found.
func TestBroadcastPageOfAProjectMessageAndUnknownIDs(t *testing.T) {
	r := newRig(t)
	r.fleet()
	got := r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{To: "project:demo", Body: "status please"})
	var sent protocol.SendReply
	got.json(t, &sent)
	if got.StatusCode != http.StatusCreated || sent.BroadcastID == "" {
		t.Fatalf("send = %d %s", got.StatusCode, got.Body)
	}
	v := r.broadcastView(sent.BroadcastID)
	// A project message reaches every live session of the project, nested ones included.
	if v.Select != nil || len(v.Skipped) != 0 || len(v.Recipients) != 6 || v.Body != "status please" || v.Counts.Recipients != 6 || v.Counts.Skipped != 0 {
		t.Fatalf("broadcast = %+v", v)
	}
	if got := r.owner.get(protocol.PathBroadcasts); !strings.Contains(string(got.Body), `"broadcasts":[]`) {
		t.Errorf("the list of broadcasts through the broadcast route holds %s", got.Body)
	}
	if got := r.owner.get(protocol.PathBroadcasts + "/" + protocol.NewULID()); got.StatusCode != http.StatusNotFound || got.code() != protocol.CodeNotFound {
		t.Errorf("an unknown broadcast = %d %s", got.StatusCode, got.Body)
	}
}

// A broadcast whose rows retention removed shows its event's selection and counts.
func TestBroadcastWhoseRowsAreGoneShowsItsEvent(t *testing.T) {
	r := newRig(t)
	r.fleet()
	sent := r.broadcast(protocol.BroadcastSelect{Role: "workers", Project: "demo"}, "for a while")
	// The rows settle (their time runs out), and message retention takes them 90 days later; the event stays 180.
	r.clock.Advance(25 * time.Hour)
	r.sweep()
	r.clock.Advance(91 * 24 * time.Hour)
	if _, err := r.st.ChangeSettings(r.ctx(), map[string]any{store.SettingTimeZone: "UTC"}, ownerLogin, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.RunRetention(r.ctx()); err != nil {
		t.Fatal(err)
	}
	if rows := r.rows(sent.BroadcastID); len(rows) != 0 {
		t.Fatalf("retention left %d rows", len(rows))
	}
	r.owner.signIn()
	v := r.broadcastView(sent.BroadcastID)
	if v.Kept || v.Body != "" || len(v.Recipients) != 0 || v.Select == nil || v.Select.Project != "demo" || v.Counts.Recipients != 2 || v.Counts.Waiting != 0 {
		t.Fatalf("broadcast = %+v", v)
	}
	var list struct {
		Broadcasts []messaging.BroadcastSummary `json:"broadcasts"`
	}
	r.owner.get(protocol.PathBroadcasts).json(t, &list)
	if len(list.Broadcasts) != 1 || list.Broadcasts[0].Kept || list.Broadcasts[0].Body != "" || list.Broadcasts[0].Counts.Recipients != 2 {
		t.Errorf("list = %+v", list.Broadcasts)
	}
}

// A broadcast whose rows retention deleted in part stays kept: its page lists the rows that remain, its body is read
// from them, and its counts say how many sessions it messaged and how many rows are gone.
func TestBroadcastWhoseRowsAreGoneInPartShowsTheRest(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	sent := r.broadcast(protocol.BroadcastSelect{Role: "workers", Project: "demo"}, "status please")
	if len(sent.Messages) != 2 {
		t.Fatalf("messages = %d", len(sent.Messages))
	}
	first, second := sent.Messages[0], sent.Messages[1]
	machineOf := map[string]*machine{f.by["demo-worker-a"].LaneID: f.alpha, f.by["demo-worker-b"].LaneID: f.beta}

	// The first row settles at once, when its session takes the message; the second waits a day and expires, so it
	// settles a day later and message retention takes it later.
	machineOf[first.LaneID].report(protocol.MessageReport{MessageID: first.ID, State: protocol.MessageAtWorker},
		protocol.MessageReport{MessageID: first.ID, State: protocol.MessageAdmitted, DeliveredVia: protocol.ViaClaudeSocket})
	r.clock.Advance(25 * time.Hour)
	r.sweep()
	r.clock.Advance(89*24*time.Hour + time.Hour)
	if _, err := r.st.ChangeSettings(r.ctx(), map[string]any{store.SettingTimeZone: "UTC"}, ownerLogin, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.RunRetention(r.ctx()); err != nil {
		t.Fatal(err)
	}
	if rows := r.rows(sent.BroadcastID); len(rows) != 1 || rows[0].ID != second.ID {
		t.Fatalf("retention left %d rows, want only the second", len(r.rows(sent.BroadcastID)))
	}
	r.owner.signIn()

	want := messaging.BroadcastCounts{Recipients: 2, Failed: 1, Purged: 1}
	v := r.broadcastView(sent.BroadcastID)
	if !v.Kept || v.Body != "status please" || v.Select == nil || v.Select.Project != "demo" || v.Counts != want ||
		len(v.Recipients) != 1 || v.Recipients[0].Message.ID != second.ID || v.Recipients[0].Session.ID != second.LaneID {
		t.Fatalf("broadcast = %+v", v)
	}
	var list struct {
		Broadcasts []messaging.BroadcastSummary `json:"broadcasts"`
	}
	r.owner.get(protocol.PathBroadcasts).json(t, &list)
	if len(list.Broadcasts) != 1 || !list.Broadcasts[0].Kept || list.Broadcasts[0].Body != "status please" || list.Broadcasts[0].Counts != want {
		t.Errorf("list = %+v", list.Broadcasts)
	}
}

// --- the conversation ---

// The conversation holds the messages between the owner and the session, both ways and across generations, and
// leaves out what passes between sessions and the console's notices.
func TestConversationOfASession(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("demo")
	s := r.session(alpha, seat{name: "talker", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/talker.sock"})
	peer := r.session(alpha, seat{name: "peer", role: store.RoleWorker, project: p.ID, socket: "/tmp/cc-socks/peer.sock"})

	create := func(m store.NewMessage) store.Message {
		t.Helper()
		r.clock.Advance(time.Second)
		stored, _, err := r.st.CreateMessage(r.ctx(), m)
		if err != nil {
			t.Fatal(err)
		}
		return stored
	}
	gen := func(n int) *int { return &n }
	seq := int64(100)
	next := func() int64 { seq++; return seq }
	toSession := func(from, body string, generation int) store.Message {
		return create(store.NewMessage{Address: "lane:" + s.LaneID, ToLaneID: s.LaneID, ToGeneration: gen(generation), FromKind: store.FromOwner, FromID: from,
			SenderSeq: next(), Kind: store.MsgInstruction, Body: body})
	}
	fromSession := func(body string) store.Message {
		return create(store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: s.LaneID, SenderSeq: next(), Kind: store.MsgInstruction, Body: body})
	}
	msg1 := toSession(ownerLogin, "owner to generation 1", 1)
	msg2 := fromSession("session to owner in generation 1")
	// Messages that are not part of it.
	create(store.NewMessage{Address: "lane:" + s.LaneID, ToLaneID: s.LaneID, ToGeneration: gen(1), FromKind: store.FromSession, FromID: peer.LaneID, SenderSeq: next(), Kind: store.MsgInstruction, Body: "peer to session"})
	create(store.NewMessage{Address: "lane:" + peer.LaneID, ToLaneID: peer.LaneID, ToGeneration: gen(1), FromKind: store.FromSession, FromID: s.LaneID, SenderSeq: next(), Kind: store.MsgInstruction, Body: "session to peer"})
	create(store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: peer.LaneID, SenderSeq: next(), Kind: store.MsgInstruction, Body: "peer to owner"})
	create(store.NewMessage{Address: "owner", FromKind: store.FromSystem, FromID: "console", SenderSeq: next(), Kind: store.MsgNotice, Body: "notice of the console about talker"})
	create(store.NewMessage{Address: "lane:" + s.LaneID, ToLaneID: s.LaneID, ToGeneration: gen(1), FromKind: store.FromSystem, FromID: "console", SenderSeq: next(), Kind: store.MsgNotice, Body: "console to session"})
	msg3 := toSession(ownerLogin, "owner to generation 2", 2)
	msg4 := fromSession("session to owner in generation 2")
	msg5 := toSession("someone-else@example.com", "a message of a schedule or a shell", 2)

	got := r.owner.get("/v1/sessions/" + s.LaneID + "/messages")
	var conv messaging.Conversation
	got.json(t, &conv)
	ids := func(msgs []messaging.MessageView) []string {
		out := make([]string, len(msgs))
		for i, m := range msgs {
			out[i] = m.ID
		}
		return out
	}
	want := []string{msg5.ID, msg4.ID, msg3.ID, msg2.ID, msg1.ID}
	if got.StatusCode != http.StatusOK || !slices.Equal(ids(conv.Messages), want) || conv.LaneID != s.LaneID || conv.Handle != s.Handle || !conv.CanReceive ||
		conv.ReceiveReason != "" || conv.Next != "" {
		t.Fatalf("conversation = %d %s", got.StatusCode, got.Body)
	}
	if conv.Messages[3].From.Kind != store.FromSession || conv.Messages[3].To.Kind != store.FromOwner || conv.Messages[4].From.Kind != store.FromOwner ||
		conv.Messages[4].To.ID != s.LaneID || conv.Messages[4].Body != "owner to generation 1" {
		t.Errorf("parties = %+v", conv.Messages)
	}

	// A handle names the session as its lane ID does.
	var byHandle messaging.Conversation
	r.owner.get("/v1/sessions/"+s.Handle+"/messages").json(t, &byHandle)
	if !slices.Equal(ids(byHandle.Messages), want) || byHandle.LaneID != s.LaneID {
		t.Errorf("by handle = %+v", byHandle)
	}

	// Pages: newest first, a cursor of the last item, and no message twice.
	var paged []string
	cursor := ""
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("the cursor never ends")
		}
		path := "/v1/sessions/" + s.LaneID + "/messages?limit=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		var page messaging.Conversation
		r.owner.get(path).json(t, &page)
		paged = append(paged, ids(page.Messages)...)
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	if !slices.Equal(paged, want) {
		t.Errorf("pages = %v, want %v", paged, want)
	}

	// Messages made in one millisecond are ordered by ID, and a cursor between them loses none.
	tied1 := create(store.NewMessage{Address: "owner", FromKind: store.FromSession, FromID: s.LaneID, SenderSeq: next(), Kind: store.MsgNotice, Body: "tied one"})
	tied2, _, err := r.st.CreateMessage(r.ctx(), store.NewMessage{Address: "lane:" + s.LaneID, ToLaneID: s.LaneID, ToGeneration: gen(2), FromKind: store.FromOwner, FromID: ownerLogin,
		SenderSeq: next(), Kind: store.MsgNotice, Body: "tied two"})
	if err != nil {
		t.Fatal(err)
	}
	if tied1.CreatedAt != tied2.CreatedAt {
		t.Fatalf("the clock moved between the tied messages")
	}
	order := []string{tied1.ID, tied2.ID}
	slices.Sort(order)
	slices.Reverse(order)
	var first, second messaging.Conversation
	r.owner.get("/v1/sessions/"+s.LaneID+"/messages?limit=1").json(t, &first)
	r.owner.get("/v1/sessions/"+s.LaneID+"/messages?limit=1&cursor="+first.Next).json(t, &second)
	if len(first.Messages) != 1 || len(second.Messages) != 1 || first.Messages[0].ID != order[0] || second.Messages[0].ID != order[1] {
		t.Errorf("tied pages = %v then %v, want %v", ids(first.Messages), ids(second.Messages), order)
	}

	// The limit is at most 100, and a malformed cursor or limit is invalid.
	for _, q := range []string{"?cursor=nonsense", "?limit=-1", "?limit=abc"} {
		if got := r.owner.get("/v1/sessions/" + s.LaneID + "/messages" + q); got.StatusCode != http.StatusBadRequest {
			t.Errorf("%s = %d %s", q, got.StatusCode, got.Body)
		}
	}

	// Reading marks nothing read.
	var before, after struct {
		Unread int `json:"unread"`
	}
	r.owner.get(protocol.PathInbox).json(t, &before)
	var all messaging.Conversation
	r.owner.get("/v1/sessions/"+s.LaneID+"/messages?limit=100").json(t, &all)
	r.owner.get(protocol.PathInbox).json(t, &after)
	if before.Unread == 0 || before != after {
		t.Errorf("unread before %d, after %d", before.Unread, after.Unread)
	}
	unread := 0
	for _, m := range all.Messages {
		if m.Unread {
			unread++
		}
	}
	if unread != 3 {
		t.Errorf("unread messages of the session in the conversation = %d, want its three to the owner", unread)
	}

	t.Run("unknown sessions", func(t *testing.T) {
		for _, name := range []string{protocol.NewULID(), "no-such-handle"} {
			if got := r.owner.get("/v1/sessions/" + name + "/messages"); got.StatusCode != http.StatusNotFound || got.code() != protocol.CodeNotFound {
				t.Errorf("%s = %d %s", name, got.StatusCode, got.Body)
			}
		}
	})

	t.Run("can_receive", func(t *testing.T) {
		noRoute := r.session(alpha, seat{name: "silent", role: store.RoleWorker, project: p.ID})
		var c messaging.Conversation
		r.owner.get("/v1/sessions/"+noRoute.LaneID+"/messages").json(t, &c)
		if c.CanReceive || !strings.Contains(c.ReceiveReason, "no messaging socket") || c.Messages == nil || len(c.Messages) != 0 {
			t.Errorf("a session with no route = %+v", c)
		}
		pending := r.pending(alpha, p.ID)
		r.owner.get("/v1/sessions/"+pending.LaneID+"/messages").json(t, &c)
		if !c.CanReceive {
			t.Errorf("a pending launch = %+v", c)
		}
		if _, _, err := r.st.EndSession(r.ctx(), s.LaneID, store.EndParams{Reason: store.EndExited}); err != nil {
			t.Fatal(err)
		}
		got := r.owner.get("/v1/sessions/" + s.Handle + "/messages?limit=100")
		got.json(t, &c)
		if got.StatusCode != http.StatusOK || c.CanReceive || c.ReceiveReason != "the session has ended" || len(c.Messages) != 7 {
			t.Errorf("an ended session = %d %+v", got.StatusCode, c)
		}
	})
}

// The rows of a broadcast count against their projects' hourly limits as any message to a session does: the rows
// past the limit are stored, queued, and held out of desired state until the hour has room, and the owner is told
// once for the project.
func TestBroadcastRowsAreHeldByTheProjectLimit(t *testing.T) {
	r := newRig(t)
	f := r.fleet()
	busy := f.by["demo-coordinator"]
	err := r.st.InTx(r.ctx(), func(ctx context.Context, tx *store.Tx) error {
		for seq := range int64(store.ProjectMessageLimit - 1) {
			chatter, _, err := tx.CreateMessage(ctx, store.NewMessage{
				Address: "lane:" + busy.LaneID, ToLaneID: busy.LaneID, FromKind: store.FromOwner, FromID: ownerLogin, SenderSeq: seq + 1,
				Kind: store.MsgNotice, Body: "chatter",
			})
			if err != nil {
				return err
			}
			// The chatter counts in the project's window but is not offered, so that it does not fill the machine's list.
			if _, _, err := tx.TransitionMessage(ctx, chatter.ID, store.MsgExpired, store.Transition{}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The store clock is frozen: the broadcast's rows are stored after the chatter, so that the order of the window is theirs.
	r.clock.Advance(time.Second)
	sel := protocol.BroadcastSelect{Role: "workers", Project: "demo"}
	sent := r.broadcast(sel, "past the limit")
	if len(sent.Messages) != 2 {
		t.Fatalf("answer = %+v", sent)
	}
	// The one row that fits is offered to its machine; the other waits.
	offered := 0
	for _, m := range []*machine{f.alpha, f.beta} {
		for _, id := range m.messageIDs() {
			for _, row := range r.rows(sent.BroadcastID) {
				if row.ID == id {
					offered++
				}
			}
		}
	}
	if offered != 1 {
		t.Errorf("%d of the broadcast's 2 rows are offered, want the 1 that fits under the limit", offered)
	}
	for _, row := range r.rows(sent.BroadcastID) {
		if row.State != store.MsgQueued {
			t.Errorf("row %s is %s, want queued", row.ID, row.State)
		}
	}
	notices := r.notices()
	if len(notices) != 1 || !strings.Contains(notices[0].Body, "demo") || !strings.Contains(notices[0].Body, "300") {
		t.Errorf("notices = %+v", notices)
	}
}
