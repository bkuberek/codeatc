package work_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	labdwork "github.com/bkuberek/codeatc/internal/daemon/work"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
	"github.com/bkuberek/codeatc/internal/testwait"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const (
	ownerToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	ownerLogin = "owner@example.com"
	baseURL    = "https://lab.example.ts.net"
)

type rig struct {
	t    *testing.T
	con  *console.Console
	st   *store.Store
	srv  *httptest.Server
	ckie *http.Cookie
}

func newRig(t *testing.T, opts ...work.Option) *rig {
	t.Helper()
	st := storetest.New(t)
	vars := map[string]string{
		console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: baseURL,
	}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	term := terminal.New()
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		console.WithModules(term, messaging.New(messaging.WithAttachmentSweepEvery(0)), coordinators.New(term),
			work.New(append([]work.Option{work.WithTiming(2*time.Second, 500*time.Millisecond, 0)}, opts...)...)))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	r := &rig{t: t, con: con, st: st, srv: srv}
	if status, body := r.do(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken}); status != http.StatusOK {
		t.Fatalf("sign-in = %d %s", status, body)
	}
	return r
}

func (r *rig) request(ctx context.Context, method, path string, body any) *http.Response {
	r.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.srv.URL+path, reader)
	if err != nil {
		r.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", protocol.MediaJSON)
	}
	req.Header.Set(console.HeaderTailscaleLogin, ownerLogin)
	req.Header.Set("Origin", baseURL)
	if r.ckie != nil {
		req.AddCookie(r.ckie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, c := range resp.Cookies() {
		if c.Name == console.SessionCookie {
			r.ckie = c
		}
	}
	return resp
}

func (r *rig) do(method, path string, body any) (int, string) {
	r.t.Helper()
	resp := r.request(r.t.Context(), method, path, body)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// atcd is a machine's side: its link to the console, and a work relay served with the real reader.
type atcd struct {
	r      *rig
	id     string
	client *link.Client
	epoch  int64
	// clockReads counts the calls of the served relay's clock: one at the start of each read, so a number of them is
	// a number of passes over the tracker (a send or a refresh adds a few).
	clockReads atomic.Int64
}

func (r *rig) machine(name string, features ...string) *atcd {
	r.t.Helper()
	status, body := r.do(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: name})
	var created protocol.JoinTokenCreated
	if status != http.StatusCreated && status != http.StatusOK || json.Unmarshal([]byte(body), &created) != nil {
		r.t.Fatalf("join token = %d %s", status, body)
	}
	js, err := protocol.ParseJoinString(created.JoinString)
	if err != nil {
		r.t.Fatal(err)
	}
	anonymous, err := link.New(link.ServerLink{URL: r.srv.URL})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(anonymous.Close)
	got, err := anonymous.Register(r.t.Context(), protocol.RegisterRequest{
		JoinToken: js.Token, MachineID: r.st.NewID(), Name: name, OS: "linux", Arch: "amd64", LabdVersion: "0.3.0",
	})
	if err != nil {
		r.t.Fatal(err)
	}
	m := &atcd{r: r, id: got.MachineID, client: anonymous.WithIdentity(got.MachineID, got.Credential)}
	opened, err := m.client.OpenSession(r.t.Context(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.3.0", Features: features, Manifest: protocol.Manifest{Hostname: name, OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	m.epoch = opened.Epoch
	return m
}

// workRelays are the work relays desired state asks this machine for.
func (m *atcd) workRelays() []protocol.RelayItem {
	m.r.t.Helper()
	d, err := m.client.Desired(m.r.t.Context(), m.epoch, 0)
	if err != nil {
		m.r.t.Fatal(err)
	}
	var out []protocol.RelayItem
	for _, rel := range d.Relays {
		if rel.Kind == protocol.RelayWork {
			out = append(out, rel)
		}
	}
	return out
}

// serve waits for a work relay and serves it with the real reader, as atcd does; it answers when the relay ends.
func (m *atcd) serve(ctx context.Context) <-chan struct{} {
	m.r.t.Helper()
	var item protocol.RelayItem
	eventually(m.r.t, "a work relay in desired state", func() bool {
		relays := m.workRelays()
		if len(relays) > 0 {
			item = relays[0]
		}
		return len(relays) > 0
	})
	conn, err := m.client.DialRelay(ctx, m.epoch, item.RelayID)
	if err != nil {
		m.r.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = conn.CloseNow() }()
		labdwork.Serve(ctx, conn, item.Work.Once, func() (labdwork.Reader, error) {
			return labdwork.NewReader(*item.Work, labdwork.Env{Rules: attachpath.Rules{GOOS: runtime.GOOS}})
		}, labdwork.Timing{Every: 100 * time.Millisecond, Now: func() time.Time { m.clockReads.Add(1); return time.Now() }})
	}()
	return done
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	if !testwait.Until(5*time.Second, 5*time.Millisecond, ok) {
		t.Fatalf("timed out waiting for %s", what)
	}
}

// views reads a Work view's stream.
func (r *rig) views(ctx context.Context, project string) <-chan work.View {
	r.t.Helper()
	resp := r.request(ctx, http.MethodGet, "/v1/projects/"+project+"/work/stream", nil) //nolint:bodyclose // the reading goroutine closes it
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		r.t.Fatalf("stream = %d %s", resp.StatusCode, raw)
	}
	out := make(chan work.View, 64)
	go func() {
		defer resp.Body.Close()
		defer close(out)
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 1<<20), 8<<20)
		for scanner.Scan() {
			data, ok := strings.CutPrefix(scanner.Text(), "data: ")
			if !ok {
				continue
			}
			var v work.View
			if json.Unmarshal([]byte(data), &v) == nil {
				out <- v
			}
		}
	}()
	return out
}

// until reads views until one passes.
func until(t *testing.T, views <-chan work.View, what string, ok func(work.View) bool) work.View {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case v, open := <-views:
			if !open {
				t.Fatalf("the stream ended before %s", what)
			}
			if ok(v) {
				return v
			}
		case <-timeout:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// project makes a project on task files in a disposable checkout on the machine.
func (r *rig) project(m *atcd, checkout string) store.Project {
	r.t.Helper()
	status, body := r.do(http.MethodPost, "/v1/projects", map[string]any{
		"slug": "demo", "name": "Demo", "tracker_kind": "files", "tracker_ref": "odd/tasks/*.md", "tracker_machine": m.id,
		"repositories": []map[string]any{{"repo_url": "git@github.com:example/demo.git"}},
	})
	if status != http.StatusCreated {
		r.t.Fatalf("project = %d %s", status, body)
	}
	if status, body := r.do(http.MethodPut, "/v1/projects/demo/repositories/demo/checkouts/"+m.id, map[string]string{"path": checkout}); status != http.StatusOK {
		r.t.Fatalf("checkout = %d %s", status, body)
	}
	p, err := r.st.GetProjectBySlug(r.t.Context(), "demo")
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

// A Work view: the tracker is read only while someone looks; the items come with the sessions on them; a session's
// atc_progress shows on its item; the summary is stored once; and the relay closes after the last viewer.
func TestTheWorkViewReadsTheTrackerWhileSomeoneLooks(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureWork)
	checkout := t.TempDir()
	write(t, filepath.Join(checkout, "odd", "tasks", "T1.md"), "---\nstatus: in progress\nowner: demo-worker-9\n---\n# First task\n")
	write(t, filepath.Join(checkout, "odd", "tasks", "T2.md"), "# Second task\n\nStatus: ready\n")
	p := r.project(m, checkout)

	// Nobody looks: no relay, and no summary.
	if relays := m.workRelays(); len(relays) != 0 {
		t.Fatalf("a relay without a viewer: %+v", relays)
	}
	worker, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleWorker,
		Spec: json.RawMessage(`{"prompt":"x"}`), IssueRef: "T2", RequestedBy: store.OwnerActor(ownerLogin),
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	views := r.views(ctx, "demo")
	first := until(t, views, "a view that reads", func(v work.View) bool { return v.Reading || len(v.Items) > 0 })
	if first.Tracker.Kind != "files" || first.Machine == nil || first.Machine.Name != "alpha" {
		t.Fatalf("header = %+v %+v", first.Tracker, first.Machine)
	}
	served := m.serve(t.Context())
	v := until(t, views, "the two tasks", func(v work.View) bool { return len(v.Items) == 2 })
	byID := map[string]work.ItemView{}
	for _, it := range v.Items {
		byID[it.ID] = it
	}
	if byID["T1"].State != protocol.WorkInProgress || byID["T1"].Assignee != "demo-worker-9" || byID["T2"].State != protocol.WorkTodo || !byID["T2"].Ready {
		t.Fatalf("items = %+v", v.Items)
	}
	if s := byID["T2"].Sessions; len(s) != 1 || s[0].LaneID != worker.LaneID || s[0].Via != work.ViaIssue {
		t.Fatalf("sessions on T2 = %+v", s)
	}
	stored, err := r.st.GetProjectWork(t.Context(), p.ID)
	if err != nil || !strings.Contains(string(stored.Summary), `"ready": 1`) {
		t.Fatalf("summary = %s, %v", stored.Summary, err)
	}

	// atc_progress: the worker moves to T1 and says how it goes; its card shows the note.
	from := protocol.SendFrom{Kind: protocol.FromSession, LaneID: worker.LaneID, Generation: 1}
	reply, err := m.client.Progress(t.Context(), protocol.ProgressRequest{Epoch: m.epoch, From: from,
		ProgressBody: protocol.ProgressBody{Item: "T1", State: protocol.WorkInReview, Note: "PR #41 open"}})
	if err != nil || !reply.Changed || reply.Item != "T1" {
		t.Fatalf("progress = %+v, %v", reply, err)
	}
	v = until(t, views, "the note on T1", func(v work.View) bool {
		for _, it := range v.Items {
			if it.ID == "T1" && len(it.Sessions) == 1 && it.Sessions[0].WorkNote == "PR #41 open" {
				return true
			}
		}
		return false
	})
	if again, err := m.client.Progress(t.Context(), protocol.ProgressRequest{Epoch: m.epoch, From: from,
		ProgressBody: protocol.ProgressBody{Note: "PR #41 open"}}); err != nil || again.Changed {
		t.Fatalf("a repeat = %+v, %v", again, err)
	}
	// Steps reach the reply and the session on the item.
	three, seven := 3, 7
	if steps, err := m.client.Progress(t.Context(), protocol.ProgressRequest{Epoch: m.epoch, From: from,
		ProgressBody: protocol.ProgressBody{Note: "PR #41 open", Done: &three, Total: &seven}}); err != nil || !steps.Changed ||
		steps.Done == nil || *steps.Done != 3 || steps.Total == nil || *steps.Total != 7 {
		t.Fatalf("steps = %+v, %v", steps, err)
	}
	until(t, views, "the steps on T1", func(v work.View) bool {
		for _, it := range v.Items {
			if it.ID == "T1" && len(it.Sessions) == 1 && it.Sessions[0].WorkDone != nil && *it.Sessions[0].WorkDone == 3 {
				return true
			}
		}
		return false
	})
	if _, err := m.client.Progress(t.Context(), protocol.ProgressRequest{Epoch: m.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
		ProgressBody: protocol.ProgressBody{Note: "x"}}); !protocol.IsCode(err, protocol.CodeForbidden) {
		t.Fatalf("the owner's progress = %v", err)
	}

	// The item's detail comes through the open relay.
	status, body := r.do(http.MethodGet, "/v1/projects/demo/work/items/T1", nil)
	if status != http.StatusOK || !strings.Contains(body, "# First task") {
		t.Fatalf("item = %d %s", status, body)
	}
	if status, _ := r.do(http.MethodGet, "/v1/projects/demo/work/items/T9", nil); status != http.StatusNotFound {
		t.Fatalf("an unknown item = %d", status)
	}

	// A changed file shows; an unchanged tracker changes no summary.
	changedAt := stored.ChangedAt
	write(t, filepath.Join(checkout, "odd", "tasks", "T3.md"), "# Third\n\nStatus: blocked\n")
	until(t, views, "the third task", func(v work.View) bool { return len(v.Items) == 3 })
	if stored, _ = r.st.GetProjectWork(t.Context(), p.ID); stored.ChangedAt == changedAt {
		t.Error("a changed summary was not stored")
	}
	changedAt = stored.ChangedAt
	// atcd reads the unchanged tracker again and sends nothing, so the summary is not written: wait for it to read
	// a few times, not for a time to pass.
	reads := m.clockReads.Load()
	eventually(t, "atcd to read the unchanged tracker again", func() bool { return m.clockReads.Load() >= reads+4 })
	if again, _ := r.st.GetProjectWork(t.Context(), p.ID); again.ChangedAt != changedAt {
		t.Error("an unchanged summary was written again")
	}

	// The viewer leaves: the relay closes after the idle wait, and atcd's side ends.
	cancel()
	select {
	case <-served:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay stayed open after the last viewer left")
	}
	if relays := m.workRelays(); len(relays) != 0 {
		t.Fatalf("a relay without a viewer: %+v", relays)
	}
	status, body = r.do(http.MethodGet, "/v1/work/summaries", nil)
	if status != http.StatusOK || !strings.Contains(body, p.ID) {
		t.Fatalf("summaries = %d %s", status, body)
	}
}

// Test connection reads the dialog's settings once, and says what failed when nothing matches.
func TestTestConnection(t *testing.T) {
	// One-shot reads retain their own request deadline.
	r := newRig(t, work.WithReadWait(time.Nanosecond))
	m := r.machine("alpha", protocol.FeatureWork)
	checkout := t.TempDir()
	write(t, filepath.Join(checkout, "docs", "ledger.md"), "## s1\n\n| Unit | Waits on | State |\n|---|---|---|\n| **U1** One | — | queued |\n| **U2** Two | U1 | simmering |\n")
	r.project(m, checkout)

	type result struct {
		status int
		body   string
	}
	results := make(chan result, 1)
	ask := func(body map[string]any) {
		go func() {
			status, out := r.do(http.MethodPost, "/v1/projects/demo/work/test", body)
			results <- result{status, out}
		}()
	}
	ask(map[string]any{"tracker_kind": "files", "tracker_ref": "docs/ledger.md", "tracker_config": map[string]any{"layout": "table"}, "tracker_machine_id": m.id})
	served := m.serve(t.Context())
	got := <-results
	var res work.TestResult
	if got.status != http.StatusOK || json.Unmarshal([]byte(got.body), &res) != nil || !res.OK || res.Total != 2 || res.Counts["unknown"] != 1 || len(res.Samples) != 2 {
		t.Fatalf("test = %d %s", got.status, got.body)
	}
	<-served

	ask(map[string]any{"tracker_kind": "files", "tracker_ref": "nothing/*.md", "tracker_machine_id": m.id})
	m.serve(t.Context())
	got = <-results
	if json.Unmarshal([]byte(got.body), &res) != nil || res.OK || res.Error == nil || res.Error.Code != protocol.WorkErrNothingMatched {
		t.Fatalf("no match = %d %s", got.status, got.body)
	}
	if status, _ := r.do(http.MethodPost, "/v1/projects/demo/work/test", map[string]any{"tracker_kind": "files", "tracker_ref": "../x.md"}); status != http.StatusBadRequest {
		t.Errorf("a bad reference = %d", status)
	}
}

// A machine whose atcd reads no tracker gets no relay: the view says to upgrade it.
func TestAnOlderLabdIsAskedForNothing(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha")
	r.project(m, t.TempDir())
	views := r.views(t.Context(), "demo")
	v := until(t, views, "the error", func(v work.View) bool { return v.Error != nil })
	if v.Error.Code != protocol.WorkErrLabdTooOld {
		t.Fatalf("error = %+v", v.Error)
	}
	if relays := m.workRelays(); len(relays) != 0 {
		t.Fatalf("an older atcd was asked for a relay: %+v", relays)
	}
}

// A ledger's owner items reach the view with the open requests about them: the request names the owner item, so it
// shows on the owner item and on the unit that waits on it, read with the sessions and not per item.
func TestTheWorkViewAttachesRequestsToOwnerItems(t *testing.T) {
	r := newRig(t)
	m := r.machine("alpha", protocol.FeatureWork)
	checkout := t.TempDir()
	write(t, filepath.Join(checkout, "docs", "ledger.md"), "## s1\n\n| Unit | Waits on | State |\n|---|---|---|\n"+
		"| **K1** Print it | the owner: Print budget | blocked |\n| **K2** Mail it | the courier: pickup | blocked |\n\n"+
		"## Waiting on the owner\n\n| Owner item | Decides or does | What waits on it |\n|---|---|---|\n| **Print budget** | Raise the budget | K1 |\n")
	p := r.project(m, checkout)
	if status, body := r.do(http.MethodPatch, "/v1/projects/demo", map[string]any{"tracker_ref": "docs/ledger.md", "tracker_config": map[string]any{"layout": "table"}}); status != http.StatusOK {
		t.Fatalf("patch = %d %s", status, body)
	}
	asker, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleCoordinator,
		Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor(ownerLogin),
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := r.st.CreateRequest(t.Context(), store.NewRequest{ID: r.st.NewID(), AskerLaneID: asker.LaneID, AskerGeneration: asker.Generation,
		ProjectID: p.ID, Item: "print budget", Kind: protocol.RequestDecision, Question: "Raise the print budget?", Options: []string{"Yes", "No"},
		ExpiresAt: r.st.Now().Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	views := r.views(ctx, "demo")
	m.serve(t.Context())
	v := until(t, views, "the ledger's items", func(v work.View) bool { return len(v.Items) == 3 })
	byID := map[string]work.ItemView{}
	for _, it := range v.Items {
		byID[it.ID] = it
	}
	owner, k1, k2 := byID["Print-budget"], byID["K1"], byID["K2"]
	if owner.Kind != protocol.WorkKindOwner || owner.State != protocol.WorkBlocked || owner.Title != "Raise the budget" {
		t.Fatalf("owner item = %+v", owner)
	}
	if len(owner.Requests) != 1 || owner.Requests[0].ID != req.Request.ID || owner.Requests[0].Question != "Raise the print budget?" {
		t.Fatalf("requests on the owner item = %+v", owner.Requests)
	}
	if len(k1.WaitsOnOwner) != 1 || len(k1.Requests) != 1 || k1.Requests[0].ID != req.Request.ID {
		t.Fatalf("K1 = %+v", k1)
	}
	if len(k2.Requests) != 0 || len(k2.Outside) != 1 || k2.Outside[0].Who != "courier" {
		t.Fatalf("K2 = %+v", k2)
	}
}

// A request asked inside the sessions interval of the last read still reaches the open view: the stream reads again
// once the interval has passed, and does not wait for the next commit.
func TestTheWorkViewReadsARequestAskedInsideTheSessionsInterval(t *testing.T) {
	r := newRig(t, work.WithTiming(2*time.Second, 500*time.Millisecond, 2*time.Second))
	m := r.machine("alpha", protocol.FeatureWork)
	beta := r.machine("beta", protocol.FeatureWork)
	checkout := t.TempDir()
	write(t, filepath.Join(checkout, "docs", "ledger.md"), "## s1\n\n| Unit | Waits on | State |\n|---|---|---|\n"+
		"| **K1** Print it | the owner: Print budget | blocked |\n\n"+
		"## Waiting on the owner\n\n| Owner item | Decides or does | What waits on it |\n|---|---|---|\n| **Print budget** | Raise the budget | K1 |\n")
	p := r.project(m, checkout)
	if status, body := r.do(http.MethodPatch, "/v1/projects/demo", map[string]any{"tracker_ref": "docs/ledger.md", "tracker_config": map[string]any{"layout": "table"}}); status != http.StatusOK {
		t.Fatalf("patch = %d %s", status, body)
	}
	asker, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleCoordinator,
		Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor(ownerLogin),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	views := r.views(ctx, "demo")
	m.serve(t.Context())
	until(t, views, "the ledger's items", func(v work.View) bool { return len(v.Items) == 2 })
	req, err := r.st.CreateRequest(t.Context(), store.NewRequest{ID: r.st.NewID(), AskerLaneID: asker.LaneID, AskerGeneration: asker.Generation,
		ProjectID: p.ID, Item: "print budget", Kind: protocol.RequestDecision, Question: "Raise the print budget?", Options: []string{"Yes", "No"},
		ExpiresAt: r.st.Now().Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	// The commit pokes no stream by itself; a revoked machine does, as an ask through the API would.
	if status, body := r.do(http.MethodPost, "/v1/machines/"+beta.id+"/revoke", nil); status != http.StatusOK {
		t.Fatalf("revoke = %d %s", status, body)
	}
	until(t, views, "the request on the owner item", func(v work.View) bool {
		for _, it := range v.Items {
			if it.ID == "Print-budget" && len(it.Requests) == 1 && it.Requests[0].ID == req.Request.ID {
				return true
			}
		}
		return false
	})
}

// errorCode is the code of a console error answer, "" when the body is not one.
func errorCode(body string) string {
	var got protocol.ErrorBody
	if json.Unmarshal([]byte(body), &got) != nil {
		return ""
	}
	return got.Error.Code
}

// The item's detail is read through the open relay (work.md, "Owner routes"): 409 not_open while none is open, and
// 409 machine_unreachable when the machine's atcd holds the relay open and never answers.
func TestWorkItemDetailRefusals(t *testing.T) {
	r := newRig(t, work.WithTiming(2*time.Second, 500*time.Millisecond, 0))
	m := r.machine("alpha", protocol.FeatureWork)
	checkout := t.TempDir()
	write(t, filepath.Join(checkout, "odd", "tasks", "T1.md"), "# First task\n\nStatus: ready\n")
	r.project(m, checkout)
	const itemPath = "/v1/projects/demo/work/items/T1"

	// Nobody looks at the Work view: no hub, so no relay.
	if status, body := r.do(http.MethodGet, itemPath, nil); status != http.StatusConflict || errorCode(body) != protocol.CodeNotOpen {
		t.Fatalf("an item with no viewer = %d %s, want 409 %s", status, body, protocol.CodeNotOpen)
	}

	// A viewer asks for the relay, and atcd has not opened it yet: the hub exists, its relay is not open.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	views := r.views(ctx, "demo")
	until(t, views, "a view that reads", func(v work.View) bool { return v.Reading })
	if status, body := r.do(http.MethodGet, itemPath, nil); status != http.StatusConflict || errorCode(body) != protocol.CodeNotOpen {
		t.Fatalf("an item before atcd opens the relay = %d %s, want 409 %s", status, body, protocol.CodeNotOpen)
	}

	// atcd opens the relay and reads every frame, answering none: the console waits for its open wait.
	var item protocol.RelayItem
	eventually(t, "a work relay in desired state", func() bool {
		relays := m.workRelays()
		if len(relays) > 0 {
			item = relays[0]
		}
		return len(relays) > 0
	})
	conn, err := m.client.DialRelay(t.Context(), m.epoch, item.RelayID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	go func() {
		for {
			if _, _, err := conn.Read(t.Context()); err != nil {
				return
			}
		}
	}()
	// The relay counts as open a moment after the dial: until then the answer is not_open.
	var status int
	var body string
	eventually(t, "the console to wait for atcd's answer", func() bool {
		status, body = r.do(http.MethodGet, itemPath, nil)
		return errorCode(body) != protocol.CodeNotOpen
	})
	if status != http.StatusConflict || errorCode(body) != protocol.CodeMachineUnreachable {
		t.Fatalf("an item atcd never answers = %d %s, want 409 %s", status, body, protocol.CodeMachineUnreachable)
	}
}

// launchOn starts a worker session on the machine, as the console's launch route records it.
func (r *rig) launchOn(m *atcd, p store.Project) store.Session {
	r.t.Helper()
	s, _, err := r.st.CreateLaunch(r.t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleWorker,
		Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor(ownerLogin),
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// atc_progress refusals (work.md, "atc_progress"): another machine's lane, an ended lane, an item outside the
// tracker's ID shape, and the hourly limit; and the note is redacted as a message body is.
func TestProgressRefusals(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha", protocol.FeatureWork)
	beta := r.machine("beta", protocol.FeatureWork)
	p := r.project(alpha, t.TempDir())
	lane := r.launchOn(alpha, p)
	from := func(laneID string) protocol.SendFrom {
		return protocol.SendFrom{Kind: protocol.FromSession, LaneID: laneID, Generation: 1}
	}
	progress := func(m *atcd, laneID string, body protocol.ProgressBody) (protocol.ProgressReply, error) {
		return m.client.Progress(t.Context(), protocol.ProgressRequest{Epoch: m.epoch, From: from(laneID), ProgressBody: body})
	}

	// A lane of another machine, or none at all, is not the caller's: 403.
	if _, err := progress(beta, lane.LaneID, protocol.ProgressBody{Note: "mine now"}); !protocol.IsCode(err, protocol.CodeForbidden) {
		t.Errorf("another machine's lane = %v, want %s", err, protocol.CodeForbidden)
	}
	if _, err := progress(alpha, r.st.NewID(), protocol.ProgressBody{Note: "no such lane"}); !protocol.IsCode(err, protocol.CodeForbidden) {
		t.Errorf("an unknown lane = %v, want %s", err, protocol.CodeForbidden)
	}
	if got, err := r.st.GetSession(t.Context(), lane.LaneID); err != nil || got.WorkNote != nil {
		t.Fatalf("a refused call wrote to the lane: %+v, %v", got, err)
	}

	// The item is checked against the project's tracker: the files tracker takes a file's stem.
	if _, err := progress(alpha, lane.LaneID, protocol.ProgressBody{Item: "not an id"}); !protocol.IsCode(err, protocol.CodeInvalid) {
		t.Errorf("an item outside the tracker's ID shape = %v, want %s", err, protocol.CodeInvalid)
	}

	// The note is redacted before it is stored.
	key := "sk-ant-" + strings.Repeat("a1B2", 8)
	reply, err := progress(alpha, lane.LaneID, protocol.ProgressBody{Note: "the key is " + key + " today"})
	if err != nil || !reply.Changed {
		t.Fatalf("a note with a key = %+v, %v", reply, err)
	}
	stored, err := r.st.GetSession(t.Context(), lane.LaneID)
	if err != nil || stored.WorkNote == nil {
		t.Fatalf("session = %+v, %v", stored, err)
	}
	if strings.Contains(*stored.WorkNote, "sk-ant") || strings.Contains(reply.Note, "sk-ant") || !strings.Contains(*stored.WorkNote, "[redacted:anthropic_key]") {
		t.Errorf("stored note = %q, reply note = %q", *stored.WorkNote, reply.Note)
	}

	// Calls past the hourly limit are 429 limit_reached, changed or not. The limiter counted two calls of this lane so
	// far (the item and the note): a call refused as another machine's lane never reaches it.
	const counted = 2
	for i := counted; i < work.ProgressPerHour; i++ {
		if _, err := progress(alpha, lane.LaneID, protocol.ProgressBody{Note: "the key is " + key + " today"}); err != nil {
			t.Fatalf("call %d within the limit: %v", i+1, err)
		}
	}
	_, err = progress(alpha, lane.LaneID, protocol.ProgressBody{Note: "one too many"})
	if !protocol.IsCode(err, protocol.CodeLimitReached) {
		t.Fatalf("a call past %d an hour = %v, want %s", work.ProgressPerHour, err, protocol.CodeLimitReached)
	}
	if got, err := r.st.GetSession(t.Context(), lane.LaneID); err != nil || got.WorkNote == nil || *got.WorkNote == "one too many" {
		t.Errorf("a limited call wrote its note: %+v, %v", got, err)
	}

	// An ended lane answers 409 lane_ended, whatever the limit (another lane, so the limiter is not what answers).
	ended := r.launchOn(alpha, p)
	if _, _, err := r.st.EndSession(t.Context(), ended.LaneID, store.EndParams{Reason: store.EndStopped}); err != nil {
		t.Fatal(err)
	}
	if _, err := progress(alpha, ended.LaneID, protocol.ProgressBody{Note: "after the end"}); !protocol.IsCode(err, protocol.CodeLaneEnded) {
		t.Errorf("an ended lane = %v, want %s", err, protocol.CodeLaneEnded)
	}
}

// A change the console commits within SessionsEvery of the view's last read is read when that time is up: the view
// never waits for an unrelated later change to show it (work.md, "Sessions on an item").
func TestAChangeInsideTheReadIntervalShowsAtItsEnd(t *testing.T) {
	r := newRig(t, work.WithTiming(2*time.Second, 500*time.Millisecond, 2*time.Second))
	m := r.machine("alpha", protocol.FeatureWork)
	checkout := t.TempDir()
	write(t, filepath.Join(checkout, "docs", "ledger.md"), "## s1\n\n| Unit | Waits on | State |\n|---|---|---|\n"+
		"| **K1** Print it | the owner: Print budget | blocked |\n\n"+
		"## Waiting on the owner\n\n| Owner item | Decides or does | What waits on it |\n|---|---|---|\n| **Print budget** | Raise the budget | K1 |\n")
	p := r.project(m, checkout)
	if status, body := r.do(http.MethodPatch, "/v1/projects/demo", map[string]any{"tracker_ref": "docs/ledger.md", "tracker_config": map[string]any{"layout": "table"}}); status != http.StatusOK {
		t.Fatalf("patch = %d %s", status, body)
	}
	asker, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleCoordinator,
		Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor(ownerLogin),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	views := r.views(ctx, "demo")
	m.serve(t.Context())
	until(t, views, "the ledger's items", func(v work.View) bool { return len(v.Items) == 2 })
	// The view read the sessions and requests as it opened, moments ago: this change lands inside the interval, and
	// nothing pokes the console after it.
	req, err := r.st.CreateRequest(t.Context(), store.NewRequest{ID: r.st.NewID(), AskerLaneID: asker.LaneID, AskerGeneration: asker.Generation,
		ProjectID: p.ID, Item: "Print budget", Kind: protocol.RequestDecision, Question: "Raise the print budget?", Options: []string{"Yes", "No"},
		ExpiresAt: r.st.Now().Add(time.Hour).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	r.con.Hub().Poke()
	until(t, views, "the request on K1", func(v work.View) bool {
		for _, it := range v.Items {
			if it.ID == "K1" {
				return len(it.Requests) == 1 && it.Requests[0].ID == req.Request.ID
			}
		}
		return false
	})
}

// A change committed while the view is reading, after it read the requests, is read again after that read: the poke
// it makes during the read is never lost (work.md, "Sessions on an item").
func TestAChangeDuringAReadIsReadAfterIt(t *testing.T) {
	var (
		mu      sync.Mutex
		armed   bool
		entered = make(chan struct{})
		release = make(chan struct{})
	)
	hold := func() {
		mu.Lock()
		hit := armed
		armed = false
		mu.Unlock()
		if hit {
			close(entered)
			<-release
		}
	}
	r := newRig(t, work.WithAfterRequestsRead(hold))
	m := r.machine("alpha", protocol.FeatureWork)
	checkout := t.TempDir()
	write(t, filepath.Join(checkout, "docs", "ledger.md"), "## s1\n\n| Unit | Waits on | State |\n|---|---|---|\n"+
		"| **K1** Print it | the owner: Print budget | blocked |\n\n"+
		"## Waiting on the owner\n\n| Owner item | Decides or does | What waits on it |\n|---|---|---|\n| **Print budget** | Raise the budget | K1 |\n")
	p := r.project(m, checkout)
	if status, body := r.do(http.MethodPatch, "/v1/projects/demo", map[string]any{"tracker_ref": "docs/ledger.md", "tracker_config": map[string]any{"layout": "table"}}); status != http.StatusOK {
		t.Fatalf("patch = %d %s", status, body)
	}
	asker, _, err := r.st.CreateLaunch(t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: p.ID, Provider: store.ProviderClaude, Role: store.RoleCoordinator,
		Spec: json.RawMessage(`{"prompt":"x"}`), RequestedBy: store.OwnerActor(ownerLogin),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	views := r.views(ctx, "demo")
	m.serve(t.Context())
	until(t, views, "the ledger's items", func(v work.View) bool { return len(v.Items) == 2 })
	// The next read stops after it read the requests; the request is asked and poked while it is stopped there.
	mu.Lock()
	armed = true
	mu.Unlock()
	r.con.Hub().Poke()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no read began after the poke")
	}
	req, err := r.st.CreateRequest(t.Context(), store.NewRequest{ID: r.st.NewID(), AskerLaneID: asker.LaneID, AskerGeneration: asker.Generation,
		ProjectID: p.ID, Item: "Print budget", Kind: protocol.RequestDecision, Question: "Raise the print budget?", Options: []string{"Yes", "No"},
		ExpiresAt: r.st.Now().Add(time.Hour).UnixMilli()})
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	r.con.Hub().Poke()
	close(release)
	until(t, views, "the request on K1", func(v work.View) bool {
		for _, it := range v.Items {
			if it.ID == "K1" {
				return len(it.Requests) == 1 && it.Requests[0].ID == req.Request.ID
			}
		}
		return false
	})
}
