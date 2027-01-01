package terminal_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestAReadOnlyViewerSeesTheSessionAndCannotTypeIntoIt(t *testing.T) {
	l := startLaunched(t, nil)
	conn, refused := l.owner.dial(attachPath(l.lane, protocol.AttachParams{Cols: 100, Rows: 30, ReadOnly: true}))
	if conn == nil {
		t.Fatalf("attach refused: %d %s", refused.StatusCode, refused.Body)
	}
	tm := &term{t: t, conn: conn}
	if !tm.until("fake claude ready", 10*time.Second) {
		t.Fatalf("a read-only viewer sees nothing: %q", tm.seen.String())
	}
	target := "=lab-" + l.e.session(l.lane).Handle + ":"
	if got := l.machine.tmux("list-clients", "-t", target, "-F", "#{client_readonly}"); got != "1" {
		t.Errorf("client_readonly = %q", got)
	}
	tm.send("typed by a viewer who may only look\r")
	// A second, interactive viewer types something afterwards; once it shows, the first line had its chance.
	other, _ := l.owner.dial(attachPath(l.lane, interactive()))
	if other == nil {
		t.Fatal("the interactive attach was refused")
	}
	tm2 := &term{t: t, conn: other}
	tm2.until("fake claude ready", 10*time.Second)
	tm2.send("typed by the owner\r")
	if !tm.until("echo: typed by the owner", 10*time.Second) {
		t.Fatal("the read-only viewer does not see what the owner typed")
	}
	if strings.Contains(tm.seen.String(), "echo: typed by a viewer") {
		t.Error("a read-only viewer's keystrokes reached the session")
	}
}

func TestAnObservedSessionNeedsConfirmationForAnInteractiveAttachAndInput(t *testing.T) {
	e := newEnv(t, terminal.WithIdleClose(200*time.Millisecond))
	m := e.join("beta", newHome(t))
	m.start(fastTiming())
	owner := e.owner()
	server := newOwnerServer(t, "echo observed-line; cat")
	lane := m.observe(observedRow(7001, server.path, "byhand:@0.%0"))

	// Without the confirmation only the read-only attach goes through.
	if refused := owner.dialRefused("an unconfirmed interactive attach", attachPath(lane, interactive())); refused.code() != protocol.CodeObservedConfirmationRequired || refused.StatusCode != http.StatusForbidden {
		t.Fatalf("an unconfirmed interactive attach: %d %s", refused.StatusCode, refused.Body)
	}
	conn, refused := owner.dial(attachPath(lane, protocol.AttachParams{Cols: 100, Rows: 30, ReadOnly: true}))
	if conn == nil {
		t.Fatalf("the read-only attach was refused: %d %s", refused.StatusCode, refused.Body)
	}
	tm := &term{t: t, conn: conn}
	if !tm.until("observed-line", 10*time.Second) {
		t.Fatalf("the owner's own session is not shown: %q\n%s", tm.seen.String(), e.log.String())
	}
	if got := server.out("list-clients", "-t", "=byhand:", "-F", "#{client_readonly}"); got != "1" {
		t.Errorf("client_readonly = %q", got)
	}

	// Confirmed, the attach is interactive, on the owner's own socket.
	p := interactive()
	p.Confirmed = true
	conn2, refused := owner.dial(attachPath(lane, p))
	if conn2 == nil {
		t.Fatalf("a confirmed attach was refused: %d %s", refused.StatusCode, refused.Body)
	}
	tm2 := &term{t: t, conn: conn2}
	tm2.until("observed-line", 10*time.Second)
	tm2.send("typed into an observed session\r")
	waitFor(t, "the text in the owner's pane", func() bool {
		return strings.Contains(server.out("capture-pane", "-p", "-t", "=byhand:"), "typed into an observed session")
	})

	// The pane view types into it only with the confirmation, too.
	input := map[string]any{"text": "from the pane view", "enter": true}
	if r := owner.post("/v1/panes/"+lane+"/input", input); r.StatusCode != http.StatusForbidden || r.code() != protocol.CodeObservedConfirmationRequired {
		t.Errorf("an unconfirmed input: %d %s", r.StatusCode, r.Body)
	}
	if r := owner.do(http.MethodPost, "/v1/panes/"+lane+"/input?confirm=observed", input); r.StatusCode != http.StatusNoContent {
		t.Errorf("a confirmed input: %d %s", r.StatusCode, r.Body)
	}
	waitFor(t, "the pane view's text", func() bool {
		return strings.Contains(server.out("capture-pane", "-p", "-t", "=byhand:"), "from the pane view")
	})

	// Stopping an observed session needs the owner's confirmation as well, and kills only its process.
	if r := owner.post("/v1/sessions/"+lane+"/stop", map[string]any{}); r.StatusCode != http.StatusForbidden || r.code() != protocol.CodeObservedConfirmationRequired {
		t.Errorf("an unconfirmed stop: %d %s", r.StatusCode, r.Body)
	}
	if got := e.session(lane); got.StopRequestedAt != nil {
		t.Error("an unconfirmed stop was recorded")
	}
}

// sse reads the server-sent events of a route, and stops when the test does.
type sse struct {
	events chan sseEvent
	cancel context.CancelFunc
}

type sseEvent struct {
	name, data string
}

// stream opens a route as the owner's browser would and returns its events. A line that starts with ":" is a
// comment, which comes through as an event named "comment".
func (b *browser) stream(path string) (*sse, reply) {
	b.e.t.Helper()
	ctx, cancel := context.WithCancel(b.e.ctx())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.e.srv.URL+path, nil)
	if err != nil {
		b.e.t.Fatal(err)
	}
	req.Header.Set(headerLogin, ownerLogin)
	req.AddCookie(b.cookie)
	resp, err := b.client.Do(req) //nolint:bodyclose // the reader goroutine below closes it, or the refusal path does
	if err != nil {
		cancel()
		b.e.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		defer cancel()
		var body struct{ Error protocol.ErrorDetail }
		_ = json.NewDecoder(resp.Body).Decode(&body)
		raw, _ := json.Marshal(protocol.ErrorBody{Error: body.Error})
		return nil, reply{Response: resp, Body: raw}
	}
	if got := resp.Header.Get("Content-Type"); got != "text/event-stream" {
		b.e.t.Errorf("Content-Type = %q", got)
	}
	s := &sse{events: make(chan sseEvent, 256), cancel: cancel}
	b.e.t.Cleanup(cancel)
	go func() {
		defer close(s.events)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 1<<20), 8<<20)
		var event sseEvent
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case line == "":
				if event.name != "" {
					s.events <- event
				}
				event = sseEvent{}
			case strings.HasPrefix(line, ":"):
				s.events <- sseEvent{name: "comment", data: line}
			case strings.HasPrefix(line, "event: "):
				event.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				event.data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	return s, reply{}
}

const headerLogin = "Tailscale-User-Login"

// next returns the first event the accept function takes, within the limit.
func (s *sse) next(limit time.Duration, accept func(sseEvent) bool) (sseEvent, bool) {
	timeout := time.After(limit)
	for {
		select {
		case ev, ok := <-s.events:
			if !ok {
				return sseEvent{}, false
			}
			if accept(ev) {
				return ev, true
			}
		case <-timeout:
			return sseEvent{}, false
		}
	}
}

func screenWith(text string) func(sseEvent) bool {
	return func(ev sseEvent) bool { return ev.name == "screen" && strings.Contains(ev.data, text) }
}

func TestThePaneViewStreamsScreensTakesInputAndReadsTheScrollback(t *testing.T) {
	l := startLaunched(t, nil, terminal.WithPaneKeepalive(300*time.Millisecond), terminal.WithIdleClose(400*time.Millisecond))
	stream, refused := l.owner.stream("/v1/panes/" + l.lane)
	if stream == nil {
		t.Fatalf("the pane stream was refused: %d %s", refused.StatusCode, refused.Body)
	}
	first, ok := stream.next(10*time.Second, screenWith("fake claude ready"))
	if !ok {
		t.Fatalf("no screen event\n%s", l.e.log.String())
	}
	var screen protocol.PaneScreen
	if err := json.Unmarshal([]byte(first.data), &screen); err != nil || screen.LaneID != l.lane || screen.Generation != 1 {
		t.Errorf("screen = %+v, %v", screen, err)
	}
	// An unchanged screen sends nothing but the comment that says the stream is alive.
	if _, ok := stream.next(10*time.Second, func(ev sseEvent) bool {
		return ev.name == "comment" && ev.data == strings.TrimSpace(protocol.PaneStillHere)
	}); !ok {
		t.Error("no keepalive comment")
	}

	// Typing from the phone: text and Enter, then a key sequence.
	if r := l.owner.post("/v1/panes/"+l.lane+"/input", map[string]any{"text": "from the pane view", "enter": true}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("input = %d %s", r.StatusCode, r.Body)
	}
	if _, ok := stream.next(10*time.Second, screenWith("echo: from the pane view")); !ok {
		t.Error("the stream did not show what was typed")
	}
	if r := l.owner.post("/v1/panes/"+l.lane+"/input", map[string]any{"key": "a b Enter"}); r.StatusCode != http.StatusNoContent {
		t.Fatalf("keys = %d %s", r.StatusCode, r.Body)
	}
	if _, ok := stream.next(10*time.Second, screenWith("echo: ab")); !ok {
		t.Error("the stream did not show the keys")
	}
	// A coordinator's atc_command types through the same path: the command as text, then Enter.
	if err := l.e.mod.Type(l.e.ctx(), l.lane, protocol.PaneInput{Text: "/compact keep the plan", Enter: true}, false); err != nil {
		t.Fatalf("Type = %v", err)
	}
	if _, ok := stream.next(10*time.Second, screenWith("echo: /compact keep the plan")); !ok {
		t.Error("the stream did not show the typed command")
	}
	for name, body := range map[string]map[string]any{
		"text and keys":    {"text": "x", "key": "Enter"},
		"nothing":          {},
		"a control char":   {"text": "a\x1bb"},
		"a key of no name": {"key": "Hyper-x"},
	} {
		if r := l.owner.post("/v1/panes/"+l.lane+"/input", body); r.StatusCode != http.StatusBadRequest || r.code() != protocol.CodeInvalid {
			t.Errorf("%s: %d %s", name, r.StatusCode, r.Body)
		}
	}

	// Each line takes two rows (the terminal echoes it and the CLI answers), so the screen of 50 rows scrolls into the history.
	for i := range 32 {
		if r := l.owner.post("/v1/panes/"+l.lane+"/input", map[string]any{"text": "line " + string(rune('A'+i%26)), "enter": true}); r.StatusCode != http.StatusNoContent {
			t.Fatalf("input %d = %d %s", i, r.StatusCode, r.Body)
		}
	}
	r := l.owner.get("/v1/panes/" + l.lane + "/scrollback?lines=20")
	var history protocol.PaneScrollback
	if r.StatusCode != http.StatusOK {
		t.Fatalf("scrollback = %d %s", r.StatusCode, r.Body)
	}
	r.json(t, &history)
	if history.LaneID != l.lane || history.Generation != 1 || history.Limit != 50000 || history.Size < 20 || strings.Count(history.Lines, "\n") != 20 {
		t.Errorf("scrollback = lane %s generation %d lines %d size %d limit %d", history.LaneID, history.Generation, strings.Count(history.Lines, "\n"), history.Size, history.Limit)
	}
	if r := l.owner.get("/v1/panes/" + l.lane + "/scrollback?lines=0"); r.StatusCode != http.StatusBadRequest {
		t.Errorf("lines=0: %d %s", r.StatusCode, r.Body)
	}
	if r := l.owner.get("/v1/panes/" + l.lane + "/scrollback?lines=10001"); r.StatusCode != http.StatusBadRequest {
		t.Errorf("lines=10001: %d %s", r.StatusCode, r.Body)
	}

	// All the viewers of a session share one relay, and it closes after the last of them left.
	second, _ := l.owner.stream("/v1/panes/" + l.lane)
	if _, ok := second.next(10*time.Second, screenWith("echo: line")); !ok {
		t.Error("a second viewer is not given the screen at once")
	}
	if got := l.machine.host.dialed(); got != 1 {
		t.Errorf("atcd opened %d relays for two viewers (the input requests included), want 1", got)
	}
	stream.cancel()
	second.cancel()
	// The relay closes once the last viewer has been gone for the idle close; the next viewer opens a new one.
	waitFor(t, "the pane relay to close idle", func() bool { return terminal.OpenPanes(l.e.mod) == 0 })
	third, _ := l.owner.stream("/v1/panes/" + l.lane)
	if _, ok := third.next(10*time.Second, screenWith("echo: line")); !ok {
		t.Error("a viewer after the idle close sees no screen")
	}
	if got := l.machine.host.dialed(); got != 2 {
		t.Errorf("atcd opened %d relays, want a second one after the first closed idle", got)
	}
}

func TestThePaneViewRefusesWhatAttachRefuses(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	pending, _ := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"})

	for path, want := range map[string]string{
		"/v1/panes/" + pending:            protocol.CodeNoPane,
		"/v1/panes/" + protocol.NewULID(): protocol.CodeNotFound,
	} {
		stream, refused := owner.stream(path)
		if stream != nil {
			t.Fatalf("%s opened a stream", path)
		}
		if refused.code() != want {
			t.Errorf("%s: %d %s, want %s", path, refused.StatusCode, refused.Body, want)
		}
	}
	if r := owner.post("/v1/panes/"+pending+"/input", map[string]any{"text": "x"}); r.code() != protocol.CodeNoPane {
		t.Errorf("input to a session with no pane: %d %s", r.StatusCode, r.Body)
	}
	if r := owner.get("/v1/panes/" + pending + "/scrollback"); r.code() != protocol.CodeNoPane {
		t.Errorf("scrollback of a session with no pane: %d %s", r.StatusCode, r.Body)
	}
	if r := owner.post("/v1/sessions/"+pending+"/stop", map[string]any{}); r.StatusCode != http.StatusOK {
		t.Fatalf("stop = %d", r.StatusCode)
	}
	if stream, refused := owner.stream("/v1/panes/" + pending); stream != nil || refused.code() != protocol.CodeLaneEnded {
		t.Errorf("an ended session: %d %s", refused.StatusCode, refused.Body)
	}
}

func TestAPaneViewWhoseMachineNeverOpensTheRelayIsUnreachable(t *testing.T) {
	e := newEnv(t, terminal.WithOpenWait(300*time.Millisecond))
	m := e.join("beta", newHome(t))
	owner := e.owner()
	lane := observedLane(t, m, 4242)
	stream, refused := owner.stream("/v1/panes/" + lane)
	if stream != nil || refused.StatusCode != http.StatusConflict || refused.code() != protocol.CodeMachineUnreachable {
		t.Errorf("answer = %d %s", refused.StatusCode, refused.Body)
	}
	if r := owner.post("/v1/panes/"+lane+"/input?confirm=observed", map[string]any{"text": "x"}); r.StatusCode != http.StatusConflict || r.code() != protocol.CodeMachineUnreachable {
		t.Errorf("input: %d %s", r.StatusCode, r.Body)
	}
}

func TestALaunchIsIdempotentOnItsLaunchID(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	launchID := protocol.NewULID()
	body := func(mutate func(map[string]any)) map[string]any {
		b := map[string]any{
			"launch_id": launchID, "machine": "beta", "project": "demo", "provider": "claude", "prompt": "do it", "beads_issue": "cfg-1",
		}
		if mutate != nil {
			mutate(b)
		}
		return b
	}

	first := owner.post(terminal.PathLaunches, body(nil))
	if first.StatusCode != http.StatusCreated {
		t.Fatalf("first launch = %d %s", first.StatusCode, first.Body)
	}
	var made struct {
		LaneID    string `json:"lane_id"`
		LaunchID  string `json:"launch_id"`
		State     string `json:"state"`
		Created   bool   `json:"created"`
		MachineID string `json:"machine_id"`
	}
	first.json(t, &made)
	if made.LaunchID != launchID || made.State != store.StatePending || !made.Created || made.MachineID != m.id {
		t.Errorf("launch answer = %+v", made)
	}

	// The same request again is the same session, answered 200.
	again := owner.post(terminal.PathLaunches, body(nil))
	var repeat struct {
		LaneID  string `json:"lane_id"`
		Created bool   `json:"created"`
	}
	again.json(t, &repeat)
	if again.StatusCode != http.StatusOK || repeat.LaneID != made.LaneID || repeat.Created {
		t.Errorf("repeat = %d %+v", again.StatusCode, repeat)
	}
	// A different request under the same launch ID is a conflict, whatever differs.
	for name, mutate := range map[string]func(map[string]any){
		"prompt":   func(b map[string]any) { b["prompt"] = "do something else" },
		"provider": func(b map[string]any) { b["provider"] = "codex" },
		"issue":    func(b map[string]any) { b["beads_issue"] = "cfg-2" },
		"mode":     func(b map[string]any) { b["mode"] = "checkout" },
		"model":    func(b map[string]any) { b["model"] = "opus" },
	} {
		if r := owner.post(terminal.PathLaunches, body(mutate)); r.StatusCode != http.StatusConflict || r.code() != protocol.CodeLaunchIDConflict {
			t.Errorf("%s: %d %s", name, r.StatusCode, r.Body)
		}
	}
	other := e.join("alpha", newHome(t))
	if r := owner.post(terminal.PathLaunches, body(func(b map[string]any) { b["machine"] = other.id })); r.code() != protocol.CodeLaunchIDConflict {
		t.Errorf("another machine: %d %s", r.StatusCode, r.Body)
	}

	// One session, and one launch_requested event, however often it was asked.
	sessions, err := e.st.ListSessions(e.ctx(), store.SessionFilter{MachineID: m.id, Limit: 10})
	if err != nil || len(sessions) != 1 {
		t.Errorf("sessions = %+v, %v", sessions, err)
	}
	events, err := e.st.EventsOfType(e.ctx(), protocol.EventSessionLaunchRequested, 0, 10)
	if err != nil || len(events) != 1 {
		t.Errorf("%d launch_requested events, %v", len(events), err)
	}

	// The item atcd reads is the one the console computed: the checkout on that machine, a worktree below its home,
	// the branch from the issue, and the base from the project's default branch.
	desired := m.desired()
	if len(desired.Launches) != 1 {
		t.Fatalf("desired launches = %+v", desired.Launches)
	}
	item := desired.Launches[0]
	wantWorktree := filepath.Join(m.home, "development", ".worktrees", "demo", "demo", made.LaneID)
	if item.IssueRef != "cfg-1" || item.BeadsIssue != item.IssueRef || item.LaunchID != launchID || item.LaneID != made.LaneID || item.Generation != 1 || item.Mode != protocol.ModeWorktree ||
		item.Worktree == nil || item.Worktree.Path != wantWorktree || item.Worktree.Branch != "lab/cfg-1" || item.Worktree.BaseRef != "origin/main" ||
		item.Prompt != "do it" || item.PermissionMode != "default" || item.Role != protocol.RoleWorker {
		t.Errorf("launch item = %+v worktree %+v", item, item.Worktree)
	}
}

func TestALaunchCarriesTheNameItWasGiven(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	// Three launches stay pending on beta, past the default cap of 2 workers (terminal.md, "Owner override").
	if r := owner.do(http.MethodPut, "/v1/machines/"+m.id+"/worker-cap", map[string]any{"worker_cap": 3}); r.StatusCode != http.StatusOK {
		t.Fatalf("worker cap = %d %s", r.StatusCode, r.Body)
	}
	for _, tc := range []struct{ name, stored, title, handle string }{
		{"  fix the login  ", "fix the login", "fix the login", "fix-the-login"},
		// A launch that names none takes its handle as its name (terminal.md, "Session names").
		{"   ", "", "demo-worker-1", "demo-worker-1"},
		{"", "", "demo-worker-2", "demo-worker-2"},
	} {
		r := owner.post(terminal.PathLaunches, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout", "name": tc.name})
		var made struct {
			LaneID string `json:"lane_id"`
			Handle string `json:"handle"`
		}
		r.json(t, &made)
		s, err := e.st.GetSession(e.ctx(), made.LaneID)
		if err != nil || r.StatusCode != http.StatusCreated {
			t.Fatalf("launch named %q = %d %s, %v", tc.name, r.StatusCode, r.Body, err)
		}
		var item protocol.LaunchItem
		if err := json.Unmarshal(s.LaunchSpec, &item); err != nil || item.Name != tc.stored || s.Title == nil || *s.Title != tc.title ||
			s.Handle != tc.handle || made.Handle != tc.handle {
			t.Errorf("launch named %q stored the name %q, the title %v and the handle %q (answered %q), want %q, %q, %q (%v)",
				tc.name, item.Name, deref(s.Title), s.Handle, made.Handle, tc.stored, tc.title, tc.handle, err)
		}
	}
	// Desired state names each launch's session by its handle, and gives the handle as the name of one that named none.
	desired := m.desired()
	byHandle := map[string]protocol.LaunchItem{}
	for _, l := range desired.Launches {
		byHandle[l.Handle] = l
	}
	for handle, name := range map[string]string{"fix-the-login": "fix the login", "demo-worker-1": "demo-worker-1"} {
		l, ok := byHandle[handle]
		if !ok || l.Name != name || l.TmuxSession != "lab-"+handle {
			t.Errorf("desired launch %s = %+v (found %v)", handle, l, ok)
		}
	}
}

func TestALaunchRequestIsCheckedBeforeItIsAccepted(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	good := func(mutate func(map[string]any)) map[string]any {
		b := map[string]any{"machine": "beta", "project": "demo", "provider": "claude"}
		if mutate != nil {
			mutate(b)
		}
		return b
	}
	tests := []struct {
		name   string
		body   map[string]any
		status int
		code   string
	}{
		{"an unknown machine", good(func(b map[string]any) { b["machine"] = "nowhere" }), http.StatusNotFound, protocol.CodeNotFound},
		{"an unknown project", good(func(b map[string]any) { b["project"] = "nothing" }), http.StatusNotFound, protocol.CodeNotFound},
		{"no provider", good(func(b map[string]any) { delete(b, "provider") }), http.StatusBadRequest, protocol.CodeInvalid},
		{"another provider", good(func(b map[string]any) { b["provider"] = "gemini" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a relative directory", good(func(b map[string]any) { b["directory"] = "development/x" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a directory that is not clean", good(func(b map[string]any) { b["directory"] = "/home/user/../y" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a directory with a branch", good(func(b map[string]any) { b["directory"] = "/home/user/y"; b["branch"] = "feat" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a directory launch without its directory", good(func(b map[string]any) { b["mode"] = "directory" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a directory with the mode worktree", good(func(b map[string]any) { b["directory"] = "/home/user/y"; b["mode"] = "worktree" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a permission mode of the other provider", good(func(b map[string]any) { b["permission_mode"] = "full_auto" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a role of an observed session", good(func(b map[string]any) { b["role"] = "driven" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a mode that is none", good(func(b map[string]any) { b["mode"] = "clone" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a branch that climbs", good(func(b map[string]any) { b["branch"] = "a/../b" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a branch that is an option", good(func(b map[string]any) { b["branch"] = "-x" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"conflicting issue names", good(func(b map[string]any) { b["issue_ref"] = "a"; b["beads_issue"] = "b" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"an issue with a space", good(func(b map[string]any) { b["beads_issue"] = "cfg 1" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a model that is an option", good(func(b map[string]any) { b["model"] = "--dangerous" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a prompt that is too long", good(func(b map[string]any) { b["prompt"] = strings.Repeat("x", terminal.MaxPromptBytes+1) }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a launch ID that is no ULID", good(func(b map[string]any) { b["launch_id"] = "mine" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"an expiry past a day", good(func(b map[string]any) { b["expires_in_ms"] = 25 * 3600 * 1000 }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a coordinator lane that is no ULID", good(func(b map[string]any) { b["coordinator_lane_id"] = "x" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a name that is an option", good(func(b map[string]any) { b["name"] = "-x" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a name with a control character", good(func(b map[string]any) { b["name"] = "a\nb" }), http.StatusBadRequest, protocol.CodeInvalid},
		{"a name that is too long", good(func(b map[string]any) { b["name"] = strings.Repeat("n", protocol.MaxSessionName+1) }), http.StatusBadRequest, protocol.CodeInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := owner.post(terminal.PathLaunches, tc.body)
			if r.StatusCode != tc.status || r.code() != tc.code {
				t.Errorf("answer = %d %s, want %d %s", r.StatusCode, r.Body, tc.status, tc.code)
			}
		})
	}
	if sessions, _ := e.st.ListSessions(e.ctx(), store.SessionFilter{Limit: 10}); len(sessions) != 0 {
		t.Errorf("refused launches left sessions: %+v", sessions)
	}

	if r := owner.post(terminal.PathLaunches, map[string]any{"machine": "beta", "project": "demo", "provider": "codex", "mode": "checkout"}); r.StatusCode != http.StatusCreated {
		t.Errorf("a checkout launch: %d %s", r.StatusCode, r.Body)
	}
	// The browser's gate applies: no cookie, no launch.
	anonymous := &browser{e: e, client: owner.client}
	if r := anonymous.post(terminal.PathLaunches, good(nil)); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("without a session: %d %s", r.StatusCode, r.Body)
	}
	if r := owner.do(http.MethodPost, terminal.PathLaunches, good(nil), func(req *http.Request) { req.Header.Del("Origin") }); r.StatusCode != http.StatusForbidden {
		t.Errorf("without an origin: %d %s", r.StatusCode, r.Body)
	}
}

func TestAStopOfAPendingLaunchEndsItAtOnceAndAskingAgainChangesNothing(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	lane, _ := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"})

	r := owner.post("/v1/sessions/"+lane+"/stop", map[string]any{"mode": "kill"})
	var got struct {
		State, EndReason string
		Changed          bool
	}
	var raw map[string]any
	r.json(t, &raw)
	got.State, _ = raw["state"].(string)
	got.EndReason, _ = raw["end_reason"].(string)
	got.Changed, _ = raw["changed"].(bool)
	if r.StatusCode != http.StatusOK || got.State != store.StateEnded || got.EndReason != store.EndStopped || !got.Changed {
		t.Errorf("stop = %d %v", r.StatusCode, raw)
	}
	again := owner.post("/v1/sessions/"+lane+"/stop", map[string]any{})
	var raw2 map[string]any
	again.json(t, &raw2)
	if again.StatusCode != http.StatusOK || raw2["changed"] != false {
		t.Errorf("a second stop = %d %v", again.StatusCode, raw2)
	}
	if r := owner.post("/v1/sessions/"+lane+"/stop", map[string]any{"mode": "later"}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("a stop mode that is none: %d %s", r.StatusCode, r.Body)
	}
	if r := owner.post("/v1/sessions/"+protocol.NewULID()+"/stop", map[string]any{}); r.StatusCode != http.StatusNotFound {
		t.Errorf("an unknown session: %d %s", r.StatusCode, r.Body)
	}
	// The ended launch is no longer in desired state, and its stop never was.
	if d := m.desired(); len(d.Launches)+len(d.Stops) != 0 {
		t.Errorf("desired state = %+v", d)
	}
}

func TestAKillStopEscalatesAGracefulOneAndReachesLabdAsAnItem(t *testing.T) {
	l := startLaunched(t, nil)
	// The atcd of this machine is busy: a stop of 10 seconds' grace is outstanding and the owner loses patience.
	if r := l.owner.post("/v1/sessions/"+l.lane+"/stop", map[string]any{"mode": "graceful"}); r.StatusCode != http.StatusOK {
		t.Fatalf("stop = %d %s", r.StatusCode, r.Body)
	}
	if r := l.owner.post("/v1/sessions/"+l.lane+"/stop", map[string]any{"mode": "kill"}); r.StatusCode != http.StatusOK {
		t.Fatalf("stop = %d %s", r.StatusCode, r.Body)
	}
	ended := l.e.waitSession(l.lane, "the lane to end", func(s store.Session) bool { return s.State == store.StateEnded })
	if r := deref(ended.EndReason); r != protocol.EndStopped && r != protocol.EndKilled {
		t.Errorf("end_reason = %q", r)
	}
	if got := deref(ended.StopMode); got != protocol.StopKill {
		t.Errorf("stop_mode = %q: the kill did not escalate the request", got)
	}
}

func TestTheOwnerRemovesAKeptWorktreeThroughTheConsole(t *testing.T) {
	l := startLaunched(t, map[string]any{"mode": "worktree", "branch": "lab/keep"})
	s := l.e.session(l.lane)
	worktree := deref(s.WorktreePath)
	// The owner is mid-edit: the stop must keep the worktree.
	if err := os.WriteFile(filepath.Join(worktree, "notes.md"), []byte("unsaved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A live session has nothing to clean up yet.
	if r := l.owner.post("/v1/sessions/"+l.lane+"/worktree/remove", map[string]any{}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("remove of a live session's worktree: %d %s", r.StatusCode, r.Body)
	}
	if r := l.owner.post("/v1/sessions/"+l.lane+"/stop", map[string]any{}); r.StatusCode != http.StatusOK {
		t.Fatalf("stop = %d %s", r.StatusCode, r.Body)
	}
	l.e.waitSession(l.lane, "the worktree to be kept", func(s store.Session) bool { return s.WorktreeState == store.WorktreeKept })
	events, err := l.e.st.EventsOfType(l.e.ctx(), protocol.EventSessionWorktreeKept, 0, 10)
	if err != nil || len(events) != 1 || !strings.Contains(string(events[0].Data), `"uncommitted"`) {
		t.Fatalf("worktree_kept events = %+v, %v", events, err)
	}
	if _, err := os.Stat(worktree); err != nil {
		t.Fatalf("a kept worktree is gone: %v", err)
	}

	// Asked again without force, atcd runs the checks again and keeps it; the request leaves desired state with its answer.
	r := l.owner.post("/v1/sessions/"+l.lane+"/worktree/remove", map[string]any{"force": false})
	if r.StatusCode != http.StatusAccepted {
		t.Fatalf("remove = %d %s", r.StatusCode, r.Body)
	}
	waitFor(t, "atcd's second answer", func() bool {
		events, _ := l.e.st.EventsOfType(l.e.ctx(), protocol.EventSessionWorktreeKept, 0, 10)
		return len(events) == 2
	})
	waitFor(t, "the request to leave desired state", func() bool { return len(l.machine.desired().WorktreeRemovals) == 0 })
	if _, err := os.Stat(worktree); err != nil {
		t.Fatalf("an unforced removal removed a dirty worktree: %v", err)
	}

	// After the owner confirms, a forced removal takes it, and keeps the branch.
	if r := l.owner.post("/v1/sessions/"+l.lane+"/worktree/remove", map[string]any{"force": true}); r.StatusCode != http.StatusAccepted {
		t.Fatalf("forced remove = %d %s", r.StatusCode, r.Body)
	}
	l.e.waitSession(l.lane, "the worktree to be removed", func(s store.Session) bool { return s.WorktreeState == store.WorktreeRemoved })
	if _, err := os.Stat(worktree); !os.IsNotExist(err) {
		t.Errorf("the worktree is still there: %v", err)
	}
	repo, err := l.e.st.HomeRepository(l.e.ctx(), l.project)
	if err != nil {
		t.Fatal(err)
	}
	checkout, _, err := l.e.st.RepositoryCheckoutPath(l.e.ctx(), repo, l.machine.id, "")
	if err != nil {
		t.Fatal(err)
	}
	if out := git(t, checkout, "branch", "--list", "lab/keep"); out == "" {
		t.Error("a forced removal deleted the branch")
	}
	// Once removed there is nothing left to ask for.
	if r := l.owner.post("/v1/sessions/"+l.lane+"/worktree/remove", map[string]any{}); r.StatusCode != http.StatusBadRequest {
		t.Errorf("remove of a removed worktree: %d %s", r.StatusCode, r.Body)
	}
	if rejected := l.machine.host.rejected(); len(rejected) != 0 {
		t.Errorf("the console rejected events of atcd: %+v", rejected)
	}
}

func TestACliThatExitsAtStartEndsTheLaunchAsFailedWithItsScreen(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	m.fakeMode = "exit"
	m.start(exitWatchTiming())
	owner := e.owner()
	lane, r := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("launch = %d %s", r.StatusCode, r.Body)
	}
	ended := e.waitSession(lane, "the launch to fail", func(s store.Session) bool { return s.State == store.StateEnded })
	if deref(ended.EndReason) != store.EndLaunchFailed {
		t.Errorf("end_reason = %q, want launch_failed", deref(ended.EndReason))
	}
	events, err := e.st.EventsOfType(e.ctx(), protocol.EventSessionLaunchFailed, 0, 10)
	if err != nil || len(events) != 1 {
		t.Fatalf("launch_failed events = %d, %v", len(events), err)
	}
	var failed protocol.LaunchFailed
	if err := json.Unmarshal(events[0].Data, &failed); err != nil || failed.Code != protocol.LaunchExitedAtStart ||
		failed.ExitCode == nil || *failed.ExitCode != 3 || !strings.Contains(failed.ScreenTail, "boom") {
		t.Errorf("launch_failed = %+v, %v", failed, err)
	}
	// The dead pane stays readable for the owner, which the pane view cannot show once the lane ended: the lane ended.
	if _, refused := owner.stream("/v1/panes/" + lane); refused.code() != protocol.CodeLaneEnded {
		t.Errorf("the pane of an ended lane: %d %s", refused.StatusCode, refused.Body)
	}
}

func TestTheRelayRouteIsClosedToAnOwnerWithoutTheMachinesCredential(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	owner := e.owner()
	conn, resp, err := websocket.Dial(e.ctx(), "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/v1/machines/"+m.id+"/relays/"+protocol.NewULID(), &websocket.DialOptions{
		HTTPHeader:   http.Header{headerLogin: {ownerLogin}, "Cookie": {"lab_session=" + owner.cookie.Value}, "Origin": {baseURL}},
		Subprotocols: []string{protocol.SubprotocolRelay},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err == nil {
		_ = conn.CloseNow()
		t.Fatal("the owner's session opened a machine's relay route")
	}
}

func TestTheProjectsWorkerPromptGoesBeforeAWorkersPrompt(t *testing.T) {
	p := store.Project{WorkerPrompt: " Run make test. \n"}
	for _, c := range []struct{ role, prompt, want string }{
		{"", "Fix the parser.", "Run make test.\n\nFix the parser."},
		{protocol.RoleWorker, "", "Run make test."},
		{protocol.RoleCoordinator, "Coordinate.", "Coordinate."},
	} {
		if got := terminal.WorkerPrompt(p, c.role, c.prompt); got != c.want {
			t.Errorf("WorkerPrompt(%q, %q) = %q, want %q", c.role, c.prompt, got, c.want)
		}
	}
	if got := terminal.WorkerPrompt(store.Project{}, protocol.RoleWorker, "As is."); got != "As is." {
		t.Errorf("no worker prompt: %q", got)
	}
}

// A launch that names its directory runs there as it is: the mode directory, no worktree, and a relaunch keeps it.
func TestALaunchRunsInTheDirectoryItNames(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	r := owner.post(terminal.PathLaunches, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "directory": "/home/user/development/ws/feature-x"})
	var made struct {
		LaneID string `json:"lane_id"`
	}
	r.json(t, &made)
	s, err := e.st.GetSession(e.ctx(), made.LaneID)
	if err != nil || r.StatusCode != http.StatusCreated {
		t.Fatalf("launch = %d %s, %v", r.StatusCode, r.Body, err)
	}
	var item protocol.LaunchItem
	if err := json.Unmarshal(s.LaunchSpec, &item); err != nil || item.Mode != protocol.ModeDirectory ||
		item.Directory != "/home/user/development/ws/feature-x" || item.Worktree != nil {
		t.Fatalf("launch item = %+v, %v", item, err)
	}
}
