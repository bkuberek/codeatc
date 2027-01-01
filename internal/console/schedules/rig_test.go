package schedules

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

const (
	ownerLogin = "owner@example.com"
	baseURL    = "https://console.example.ts.net"
)

var (
	ownerToken = strings.Repeat("ef", 32)
	// t0 is a Monday, 15:00 in Paris.
	t0 = time.Date(2026, time.December, 21, 14, 0, 0, 0, time.UTC)
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// rig is a real console on a real Postgres with the terminal, messaging, coordinators and schedules modules. The
// schedules' timer sleeps on a timer that never fires, so the tests fire schedules through the module itself.
type rig struct {
	t     *testing.T
	st    *store.Store
	clock *storetest.Clock
	srv   *httptest.Server
	con   *console.Console
	sched *Module
	// machines are the machines registered, which a new project gets checkouts on.
	machines []*machine
	owner    *http.Client
	ckie     *http.Cookie
}

func newRig(t *testing.T) *rig {
	t.Helper()
	return newRigTick(t, time.Hour)
}

// newRigTick is a rig whose coordinators' supervisor looks at the coordinators every tick.
func newRigTick(t *testing.T, tick time.Duration) *rig {
	t.Helper()
	clock := storetest.NewClock(t0)
	st := storetest.New(t, store.WithClock(clock.Now))
	storetest.SetTimeZone(t, st, "Europe/Paris")
	vars := map[string]string{
		console.EnvDatabaseURL: "postgres://atc_tower@localhost/atc_tower", console.EnvOwnerTokenHash: protocol.Digest(ownerToken),
		console.EnvOwnerLogin: ownerLogin, console.EnvBaseURL: baseURL, console.EnvDataDir: t.TempDir(),
	}
	cfg, err := console.LoadConfig(func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the console's log:\n%s", logs.String())
		}
	})
	term := terminal.New()
	msgs := messaging.New(messaging.WithAttachmentSweepEvery(0))
	coord := coordinators.New(term, coordinators.WithTick(tick))
	// The tests fire schedules themselves. The timer loop sees no run, so it never fires one beside them: with the
	// store's next run in view, a poke after a change would let it fire a schedule the test has just made due.
	never := make(chan time.Time)
	sched := New(msgs, term, coord, WithTimer(func(time.Duration) <-chan time.Time { return never }))
	sched.timer = noRuns{}
	con, err := console.New(cfg, st, console.WithLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelWarn}))),
		console.WithModules(term, msgs, coord, sched))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(con.Handler())
	t.Cleanup(srv.Close)
	t.Cleanup(con.Close)
	r := &rig{t: t, st: st, clock: clock, srv: srv, con: con, sched: sched, owner: &http.Client{}}
	if got := r.do(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken}); got.status != http.StatusOK {
		t.Fatalf("sign-in = %d %s", got.status, got.body)
	}
	return r
}

type answer struct {
	status int
	body   []byte
}

func (a answer) json(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(a.body, v); err != nil {
		t.Fatalf("answer %d is not JSON: %v\n%s", a.status, err, a.body)
	}
}

func (a answer) code() string {
	var body protocol.ErrorBody
	_ = json.Unmarshal(a.body, &body)
	return body.Error.Code
}

// do calls an owner route from the signed-in browser.
func (r *rig) do(method, path string, body any) answer {
	r.t.Helper()
	got := r.call(method, path, body, true)
	if got.status == http.StatusUnauthorized && got.code() == protocol.CodeSessionRequired && path != "/v1/session" {
		// The test's clock moved past the browser session's 12 hours: sign in again, as the owner would.
		if in := r.call(http.MethodPost, "/v1/session", map[string]string{"token": ownerToken}, false); in.status != http.StatusOK {
			r.t.Fatalf("sign-in = %d %s", in.status, in.body)
		}
		got = r.call(method, path, body, true)
	}
	return got
}

func (r *rig) call(method, path string, body any, signedIn bool) answer {
	r.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(r.t.Context(), method, r.srv.URL+path, reader)
	if err != nil {
		r.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", protocol.MediaJSON)
	}
	req.Header.Set(console.HeaderTailscaleLogin, ownerLogin)
	req.Header.Set("Origin", baseURL)
	if signedIn && r.ckie != nil {
		req.AddCookie(r.ckie)
	}
	resp, err := r.owner.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	for _, c := range resp.Cookies() {
		if c.Name == console.SessionCookie {
			r.ckie = c
		}
	}
	return answer{status: resp.StatusCode, body: raw}
}

// machine is a registered machine with its session open, a healthy report, and the launch options feature.
type machine struct {
	r      *rig
	name   string
	id     string
	client *link.Client
	epoch  int64
}

func (r *rig) machine(name string, features ...string) *machine {
	r.t.Helper()
	made := r.do(http.MethodPost, protocol.PathJoinTokens, protocol.CreateJoinToken{MachineName: name})
	var created protocol.JoinTokenCreated
	made.json(r.t, &created)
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
	m := &machine{r: r, name: name, id: got.MachineID, client: anonymous.WithIdentity(got.MachineID, got.Credential)}
	if features == nil {
		features = []string{protocol.FeatureHandles, protocol.FeatureLaunchOptions, protocol.FeatureOwnerOverride}
	}
	opened, err := m.client.OpenSession(r.t.Context(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.3.0", Features: features,
		Manifest: protocol.Manifest{Hostname: name, OS: "linux", Arch: "amd64"},
	})
	if err != nil {
		r.t.Fatal(err)
	}
	m.epoch = opened.Epoch
	r.machines = append(r.machines, m)
	return m
}

// healthy sends a report of a machine with room for a launch, which marks it reachable: the owner's launch routes
// refuse a machine that is unreachable even with override (terminal.md, "Owner override").
func (m *machine) healthy() {
	m.r.t.Helper()
	if _, err := m.client.Heartbeat(m.r.t.Context(), protocol.HeartbeatRequest{
		Epoch: m.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(),
		Report: &protocol.ResourceReport{
			IntervalMs: 10000,
			Machine: protocol.MachineReport{
				Cores:       8,
				MachineLoad: protocol.MachineLoad{Load1: 1, MemoryTotalBytes: 64 << 30, MemoryAvailableBytes: 40 << 30, MemoryPressure: protocol.PressureNormal},
			},
			Capacity: protocol.Capacity{Available: true, Reasons: []string{}},
		},
	}); err != nil {
		m.r.t.Fatal(err)
	}
}

// project creates a project through the owner's route; settings are added to the body.
func (r *rig) project(slug string, settings map[string]any) store.Project {
	r.t.Helper()
	body := map[string]any{"slug": slug, "name": slug, "repositories": []map[string]any{{"repo_url": "https://github.com/example/" + slug}},
		"autonomy": "autonomous", "max_workers": 6, "launches_per_hour": 100}
	for k, v := range settings {
		body[k] = v
	}
	if got := r.do(http.MethodPost, coordinators.PathProjects, body); got.status != http.StatusCreated {
		r.t.Fatalf("create project = %d %s", got.status, got.body)
	}
	for _, m := range r.machines {
		if got := r.do(http.MethodPut, "/v1/projects/"+slug+"/repositories/"+slug+"/checkouts/"+m.name,
			map[string]string{"path": "/home/" + m.name + "/src/" + slug}); got.status != http.StatusOK {
			r.t.Fatalf("set checkout = %d %s", got.status, got.body)
		}
	}
	p, err := r.st.GetProjectBySlug(r.t.Context(), slug)
	if err != nil {
		r.t.Fatal(err)
	}
	return p
}

var nextPID atomic.Int32

// launched records a managed session of the role, live in a pane, as a launch the console made.
func (r *rig) launched(m *machine, projectID, role, name string) store.Session {
	r.t.Helper()
	s, _, err := r.st.CreateLaunch(r.t.Context(), store.LaunchRequest{
		LaunchID: r.st.NewID(), MachineID: m.id, ProjectID: projectID, Provider: store.ProviderClaude, Role: role,
		Spec: json.RawMessage(`{"prompt":"hi","mode":"checkout","name":"` + name + `"}`), RequestedBy: store.OwnerActor(ownerLogin),
		Handle: store.HandleSource{Name: name}, Title: name,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return r.start(s)
}

// start moves a pending launch to a live idle session.
func (r *rig) start(s store.Session) store.Session {
	r.t.Helper()
	if _, _, err := r.st.ApplyLaunchStarted(r.t.Context(), store.LaunchStarted{
		LaunchID: deref(s.LaunchID), PID: 4000 + int(nextPID.Add(1)), ProcessStartedAt: r.clock.Now().UnixMilli(),
		TmuxSocket: "/tmp/tmux-1000/codeatc", TmuxConsole: true, TmuxTarget: "lab-" + strings.ToLower(s.LaneID) + ":@1.%1",
	}); err != nil {
		r.t.Fatal(err)
	}
	for _, c := range []store.StateChange{{To: store.StateWorking, Source: store.StateSourceProcess}, {To: store.StateIdle, Source: store.StateSourceProcess}} {
		if _, _, err := r.st.SetSessionState(r.t.Context(), s.LaneID, c); err != nil {
			r.t.Fatal(err)
		}
	}
	return r.session(s.LaneID)
}

// end ends a live session, binding a provider session ID first when one is given.
func (r *rig) end(s store.Session, providerSessionID string) store.Session {
	r.t.Helper()
	if providerSessionID != "" {
		if _, err := r.st.BindProviderSession(r.t.Context(), s.LaneID, s.Generation, providerSessionID); err != nil {
			r.t.Fatal(err)
		}
	}
	out, _, err := r.st.EndSession(r.t.Context(), s.LaneID, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor})
	if err != nil {
		r.t.Fatal(err)
	}
	return out
}

func (r *rig) session(lane string) store.Session {
	r.t.Helper()
	s, err := r.st.GetSession(r.t.Context(), lane)
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// create makes a schedule through the owner's route and answers its view.
func (r *rig) create(body map[string]any) scheduleView {
	r.t.Helper()
	got := r.do(http.MethodPost, protocol.PathSchedules, body)
	if got.status != http.StatusCreated {
		r.t.Fatalf("create schedule = %d %s", got.status, got.body)
	}
	var out struct {
		Schedule scheduleView `json:"schedule"`
	}
	got.json(r.t, &out)
	return out.Schedule
}

func (r *rig) schedule(id string) store.Schedule {
	r.t.Helper()
	s, err := r.st.GetSchedule(r.t.Context(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// fire fires a schedule as the timer would once its next run has come.
func (r *rig) fire(id string) error {
	r.t.Helper()
	return r.sched.fireSchedule(r.t.Context(), r.schedule(id))
}

// mustFire fires a schedule and answers its newest runs.
func (r *rig) mustFire(id string) []store.ScheduleRun {
	r.t.Helper()
	if err := r.fire(id); err != nil {
		r.t.Fatalf("fire: %v", err)
	}
	return r.runs(id)
}

func (r *rig) runs(id string) []store.ScheduleRun {
	r.t.Helper()
	runs, err := r.st.ScheduleRuns(r.t.Context(), id, 5000, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	return runs
}

// events lists a subject's events of a type, with their data.
func (r *rig) events(kind, id, typ string) []store.Event {
	r.t.Helper()
	all, err := r.st.EventsForSubject(r.t.Context(), store.Subject{Kind: kind, ID: id}, 0, 5000)
	if err != nil {
		r.t.Fatal(err)
	}
	var out []store.Event
	for _, e := range all {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func (r *rig) fired(id string) []protocol.ScheduleFired {
	r.t.Helper()
	var out []protocol.ScheduleFired
	for _, e := range r.events(store.SubjectSchedule, id, protocol.EventScheduleFired) {
		var f protocol.ScheduleFired
		if err := json.Unmarshal(e.Data, &f); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, f)
	}
	return out
}

// notices counts the console's notices in the owner's inbox that contain text.
func (r *rig) notices(text string) int {
	r.t.Helper()
	inbox, err := r.st.ListInbox(r.t.Context(), 1000)
	if err != nil {
		r.t.Fatal(err)
	}
	n := 0
	for _, msg := range inbox {
		if msg.FromKind == store.FromSystem && strings.Contains(msg.Body, text) {
			n++
		}
	}
	return n
}

// at sets the clock to a local time in Paris.
func (r *rig) at(local string) time.Time {
	r.t.Helper()
	t := paris(r.t, local)
	r.clock.Set(t)
	return t
}

// paris is a local time in Paris.
func paris(t *testing.T, local string) time.Time {
	t.Helper()
	loc, _ := time.LoadLocation("Europe/Paris")
	at, err := time.ParseInLocation("2006-01-02T15:04", local, loc)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func ptr[T any](v T) *T { return &v }

func reasonOf(run store.ScheduleRun) string { return deref(run.Reason) }

// noRuns is a timer store with no schedule to run, for a rig whose tests fire schedules themselves.
type noRuns struct{}

func (noRuns) EarliestScheduleRun(context.Context) (int64, bool, error) { return 0, false, nil }

func (noRuns) DueSchedules(context.Context, int64, int) ([]store.Schedule, error) { return nil, nil }

// byName is the ID of the schedule with a name.
func (r *rig) byName(name string) string {
	r.t.Helper()
	s, err := r.st.GetSchedule(r.t.Context(), name)
	if err != nil {
		r.t.Fatal(err)
	}
	return s.ID
}
