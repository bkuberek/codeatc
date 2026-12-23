package terminal_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// reopen opens a new session of the machine's atcd that names the features, as an upgraded atcd does.
func (m *machine) reopen(features ...string) {
	m.e.t.Helper()
	session, err := m.client.OpenSession(m.e.ctx(), protocol.SessionRequest{
		Protocol: protocol.Version, LabdVersion: "0.3.0", Features: features,
		Manifest: protocol.Manifest{Hostname: m.name, OS: "linux", Arch: "amd64", Tmux: protocol.TmuxInfo{Present: true, Path: "/usr/bin/tmux", Version: "3.8"}},
	})
	if err != nil {
		m.e.t.Fatal(err)
	}
	m.epoch = session.Epoch
	m.heartbeat()
}

// upload sends one event of the machine's, as atcd uploads it.
func (m *machine) upload(eventType, laneID string, generation int, data any) {
	m.e.t.Helper()
	m.seq++
	event, err := protocol.NewEvent(m.seq, protocol.NewULID(), eventType, time.Now().UnixMilli(), laneID, generation, data)
	if err != nil {
		m.e.t.Fatal(err)
	}
	reply, err := m.client.Upload(m.e.ctx(), protocol.UploadRequest{Epoch: m.epoch, Events: []protocol.Event{event}})
	if err != nil || len(reply.Rejected) != 0 {
		m.e.t.Fatalf("upload %s: %v %+v", eventType, err, reply.Rejected)
	}
}

// Every owner route with {lane_id} in its path answers a handle as it answers the lane ID, and an unknown handle is
// 404 (terminal.md, "Session handles", Resolving).
func TestEveryLaneRouteTakesAHandle(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	lane, r := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"})
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("launch = %d %s", r.StatusCode, r.Body)
	}
	handle := e.session(lane).Handle
	if handle != "demo-worker-1" {
		t.Fatalf("handle = %q", handle)
	}
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/v1/sessions/%s"},
		{http.MethodGet, "/v1/panes/%s/scrollback?lines=10"},
		{http.MethodPost, "/v1/panes/%s/input"},
		{http.MethodGet, "/v1/sessions/%s/attach?cols=80&rows=24"},
		{http.MethodPost, "/v1/sessions/%s/worktree/remove"},
		{http.MethodPost, "/v1/sessions/%s/rename"},
	} {
		body := map[string]any{"text": "x"}
		if strings.HasSuffix(route.path, "/rename") {
			body = map[string]any{"name": "same name"}
		}
		var statuses []int
		for _, ref := range []string{lane, strings.ToLower(lane), handle, "handle:" + handle} {
			r := owner.do(route.method, fmt.Sprintf(route.path, ref), body)
			statuses = append(statuses, r.StatusCode)
		}
		for _, s := range statuses {
			if s != statuses[0] || s == http.StatusNotFound {
				t.Errorf("%s %s answers %v for the lane ID, in lowercase, the handle and handle:", route.method, route.path, statuses)
				break
			}
		}
		if r := owner.do(route.method, fmt.Sprintf(route.path, "nobody-here"), body); r.StatusCode != http.StatusNotFound || r.code() != protocol.CodeNotFound {
			t.Errorf("%s %s of an unknown handle = %d %s", route.method, route.path, r.StatusCode, r.Body)
		}
	}
	var detail struct {
		Session struct {
			LaneID string `json:"lane_id"`
			Handle string `json:"handle"`
		} `json:"session"`
	}
	owner.get("/v1/sessions/"+handle).json(t, &detail)
	if detail.Session.LaneID != lane || detail.Session.Handle != handle {
		t.Errorf("session by handle = %+v", detail.Session)
	}
	if r := owner.post("/v1/sessions/"+handle+"/stop", map[string]any{}); r.StatusCode != http.StatusOK {
		t.Errorf("stop by handle = %d %s", r.StatusCode, r.Body)
	}
	if s := e.session(lane); s.State != store.StateEnded {
		t.Errorf("the session stopped by its handle is %s", s.State)
	}
}

// The owner renames a session's handle, its name, or both; both checks pass before either changes.
func TestTheOwnerRenamesAHandle(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	lane, _ := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "codex", "mode": "checkout"})
	other, _ := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "codex", "mode": "checkout", "name": "Other"})
	if e.session(other).Handle != "other" {
		t.Fatalf("a named launch's handle = %q", e.session(other).Handle)
	}
	before, _ := e.st.GetMachine(e.ctx(), m.id)

	r := owner.post(renamePath(lane), map[string]any{"handle": "review-bot", "name": "Review bot"})
	var renamed struct {
		LaneID string `json:"lane_id"`
		Name   string `json:"name"`
		Handle string `json:"handle"`
	}
	r.json(t, &renamed)
	if r.StatusCode != http.StatusOK || renamed.Handle != "review-bot" || renamed.Name != "Review bot" || renamed.LaneID != lane {
		t.Fatalf("rename = %d %s", r.StatusCode, r.Body)
	}
	after, _ := e.st.GetMachine(e.ctx(), m.id)
	if after.DesiredRev <= before.DesiredRev {
		t.Error("a live managed session's new handle does not raise its machine's revision")
	}
	evs, err := e.st.EventsForSubject(e.ctx(), store.Subject{Kind: store.SubjectSession, ID: lane}, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range evs {
		if ev.Type == protocol.EventSessionHandleChanged && ev.ActorKind == store.ActorOwner &&
			strings.Contains(string(ev.Data), `"to": "review-bot"`) && strings.Contains(string(ev.Data), `"from": "demo-worker-1"`) {
			found = true
		}
	}
	if !found {
		t.Errorf("no session.handle_changed among %+v", evs)
	}
	// The new handle names the session at once.
	if r := owner.get("/v1/sessions/review-bot"); r.StatusCode != http.StatusOK {
		t.Errorf("the new handle = %d", r.StatusCode)
	}
	for _, tc := range []struct {
		body   map[string]any
		status int
		code   string
	}{
		{map[string]any{"handle": "other"}, http.StatusConflict, protocol.CodeHandleTaken},
		{map[string]any{"handle": "Not A Handle"}, http.StatusBadRequest, protocol.CodeInvalid},
		{map[string]any{"handle": "owner"}, http.StatusBadRequest, protocol.CodeInvalid},
		{map[string]any{"handle": strings.ToLower(protocol.NewULID())}, http.StatusBadRequest, protocol.CodeInvalid},
		{map[string]any{"handle": "other", "name": "Changed"}, http.StatusConflict, protocol.CodeHandleTaken},
		{map[string]any{}, http.StatusBadRequest, protocol.CodeInvalid},
	} {
		r := owner.post(renamePath(lane), tc.body)
		if r.StatusCode != tc.status || r.code() != tc.code {
			t.Errorf("rename %v = %d %s, want %d %s", tc.body, r.StatusCode, r.Body, tc.status, tc.code)
		}
	}
	if s := e.session(lane); s.Handle != "review-bot" || deref(s.Title) != "Review bot" {
		t.Errorf("a refused rename changed the session: %q %q", s.Handle, deref(s.Title))
	}
	// An ended session's handle can be renamed, which frees it; its name cannot.
	if r := owner.post("/v1/sessions/review-bot/stop", map[string]any{}); r.StatusCode != http.StatusOK {
		t.Fatalf("stop = %d %s", r.StatusCode, r.Body)
	}
	if r := owner.post(renamePath(lane), map[string]any{"name": "late"}); r.code() != protocol.CodeLaneEnded {
		t.Errorf("renaming an ended session's name = %d %s", r.StatusCode, r.Body)
	}
	if r := owner.post(renamePath(lane), map[string]any{"handle": "old-review-bot"}); r.StatusCode != http.StatusOK {
		t.Errorf("renaming an ended session's handle = %d %s", r.StatusCode, r.Body)
	}
	if r := owner.post(renamePath(other), map[string]any{"handle": "review-bot"}); r.StatusCode != http.StatusOK {
		t.Errorf("taking a freed handle = %d %s", r.StatusCode, r.Body)
	}
}

// Desired state carries a tmux_renames item for a live managed session on the console's socket whose tmux session is
// neither atc-<handle> nor its fallback, only to an atcd that names tmux_rename, and drops it once discovery reports
// the new target. A launch names its session atc-<handle>.
func TestTmuxRenamesFollowTheHandle(t *testing.T) {
	e := newEnv(t)
	m := e.join("beta", newHome(t))
	m.project("demo")
	owner := e.owner()
	lane, _ := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout"})
	s := e.session(lane)
	legacy := "lab-" + strings.ToLower(lane)
	m.upload(protocol.EventSessionLaunchStarted, lane, 1, protocol.LaunchStarted{
		LaunchID: deref(s.LaunchID), PID: 4100, ProcessStartedAt: time.Now().UnixMilli(), TmuxSocket: "/tmp/tmux-1000/codeatc",
		TmuxConsole: true, TmuxTarget: legacy + ":@1.%1", CWD: "/home/user/demo",
	})
	if got := m.desired().TmuxRenames; len(got) != 0 {
		t.Fatalf("an atcd that names no tmux_rename got %+v", got)
	}
	m.reopen(protocol.FeatureHandles, protocol.FeatureTmuxRename, "warp_drive")
	machine, _ := e.st.GetMachine(e.ctx(), m.id)
	if got := protocol.ManifestFeatures(machine.Manifest); strings.Join(got, ",") != "handles,tmux_rename" {
		t.Errorf("the manifest keeps the features %v", got)
	}
	want := protocol.TmuxRenameItem{LaneID: lane, Generation: 1, Name: "lab-demo-worker-1", RequestedAt: e.session(lane).HandleSetAt}
	if got := m.desired().TmuxRenames; len(got) != 1 || got[0] != want {
		t.Fatalf("tmux_renames = %+v, want %+v", got, want)
	}
	// The owner renames the handle, back and forth: each rename is a new request, whose requested_at only grows, so
	// atcd applies the newest one even when it names a name an earlier request named.
	for _, handle := range []string{"review-bot", "demo-worker-1", "review-bot"} {
		if r := owner.post(renamePath(lane), map[string]any{"handle": handle}); r.StatusCode != http.StatusOK {
			t.Fatalf("rename = %d %s", r.StatusCode, r.Body)
		}
		got := m.desired().TmuxRenames
		if handle == "demo-worker-1" {
			// The session's tmux name is the legacy one, so even its first handle is a rename.
			if len(got) != 1 || got[0].Name != "lab-demo-worker-1" || got[0].RequestedAt <= want.RequestedAt {
				t.Fatalf("tmux_renames after renaming back = %+v (before %+v)", got, want)
			}
		} else if len(got) != 1 || got[0].Name != "lab-"+handle || got[0].RequestedAt <= want.RequestedAt {
			t.Fatalf("tmux_renames after a rename to %s = %+v (before %+v)", handle, got, want)
		}
		want = got[0]
	}
	// Discovery reports the new target, or the fallback: the item leaves.
	for _, target := range []string{"lab-review-bot:@1.%1", protocol.TmuxFallbackName("review-bot", lane) + ":@1.%1"} {
		if _, err := e.st.UpdateSession(e.ctx(), lane, store.SessionUpdate{TmuxTarget: &target}); err != nil {
			t.Fatal(err)
		}
		if got := m.desired().TmuxRenames; len(got) != 0 {
			t.Errorf("with the target %s, tmux_renames = %+v", target, got)
		}
	}
	// A launch item names its session by the handle.
	next, _ := e.launch(owner, map[string]any{"machine": "beta", "project": "demo", "provider": "claude", "mode": "checkout", "name": "fix it"})
	for _, l := range m.desired().Launches {
		if l.LaneID == next && (l.Handle != "fix-it" || l.TmuxSession != "lab-fix-it" || l.Name != "fix it") {
			t.Errorf("launch item = %+v", l)
		}
	}
}

func renamePath(ref string) string { return strings.Replace(terminal.PathRename, "{lane_id}", ref, 1) }
