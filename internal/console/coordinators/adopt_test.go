package coordinators_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// observedRow is what atcd reports of a Claude Code session started by hand in tmux, with a messaging socket: an
// observed session the owner drives.
func (r *rig) observedRow(pid int, projectID string) protocol.SessionRow {
	now := r.clock.Now().UnixMilli()
	started := now - 3600_000 + int64(pid)
	return protocol.SessionRow{
		Generation: 1, Provider: protocol.ProviderClaude, Kind: protocol.KindObserved, PID: pid, ProcessStartedAt: started,
		ProjectID: projectID, CWD: "/Users/user/development/example/lab", Branch: "main", TerminalKind: protocol.TerminalTmux,
		TmuxSocket: "/tmp/tmux-501/default", TmuxTarget: "main:@1.%1", Title: "atc-tower work", Model: "claude-opus",
		State: protocol.StateIdle, StateSource: protocol.SourceRegistry, StateAt: now - 60_000, StartedAt: started,
		Messaging: &protocol.Messaging{SocketPath: "/tmp/cc-socks/" + string(rune('a'+pid%26)) + ".sock"},
	}
}

// beat reports the machine's sessions in a heartbeat snapshot, as atcd does, and answers the lanes the console gave
// the rows that carried none, by process ID.
func (m *machine) beat(rows ...protocol.SessionRow) map[int]string {
	m.r.t.Helper()
	got, err := m.client.Heartbeat(m.r.t.Context(), protocol.HeartbeatRequest{
		Epoch: m.epoch, Protocol: protocol.Version, Nonce: protocol.NewULID(), Snapshot: &protocol.SessionSnapshot{Sessions: rows},
	})
	if err != nil {
		m.r.t.Fatal(err)
	}
	lanes := map[int]string{}
	for _, a := range got.Lanes {
		lanes[a.PID] = a.LaneID
	}
	return lanes
}

type adopted struct {
	Project    coordinators.ProjectView `json:"project"`
	MessageIDs []string                 `json:"message_ids"`
}

// The owner makes a session that runs by hand on any machine the project's coordinator, instead of the console
// starting one: it routes as coordinator:<project>, acts as one, keeps its role whatever its machine reports, gets
// the brief as the owner's message, and goes back to its role when released.
func TestAdoptAnObservedSessionAsCoordinator(t *testing.T) {
	r := newRig(t)
	r.machine("alpha")
	gamma := r.machine("gamma")
	p := r.project(map[string]any{
		"slug": "lab", "name": "Lab", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lab"}},
		"autonomy": "supervised", "coordinator_provider": "claude",
	})
	other := r.project(map[string]any{"slug": "other", "name": "Other", "autonomy": "supervised"})

	row := r.observedRow(100, p.ID)
	lane := gamma.beat(row)[100]
	if lane == "" {
		t.Fatal("the observed session got no lane")
	}
	row.LaneID = protocol.NullString(lane)

	// Refusals: a session of another project, an ended one, one that coordinates another project.
	if got := r.do(http.MethodPut, "/v1/projects/other/coordinator", map[string]string{"lane_id": lane}); got.status != http.StatusBadRequest {
		t.Errorf("adopt into another project = %d %s", got.status, got.body)
	}
	endedRow := r.observedRow(101, p.ID)
	ended := gamma.beat(row, endedRow)[101]
	if _, _, err := r.st.EndSession(t.Context(), ended, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPut, "/v1/projects/lab/coordinator", map[string]string{"lane_id": ended}); got.status != http.StatusConflict ||
		!strings.Contains(string(got.body), protocol.CodeLaneEnded) {
		t.Errorf("adopt an ended session = %d %s", got.status, got.body)
	}
	elsewhereRow := r.observedRow(102, p.ID)
	elsewhere := gamma.beat(row, elsewhereRow)[102]
	if err := r.st.SetProjectCoordinator(t.Context(), other.ID, elsewhere, true, store.SystemActor); err != nil {
		t.Fatal(err)
	}
	if got := r.do(http.MethodPut, "/v1/projects/lab/coordinator", map[string]string{"lane_id": elsewhere}); got.status != http.StatusBadRequest ||
		!strings.Contains(string(got.body), "coordinator of other") {
		t.Errorf("adopt the coordinator of another project = %d %s", got.status, got.body)
	}

	// The brief it will get names where it runs, not alpha and the home checkout.
	var preview struct {
		Brief string `json:"brief"`
	}
	r.do(http.MethodGet, "/v1/projects/lab/brief?lane="+lane, nil).json(t, &preview)

	if !strings.Contains(preview.Brief, "The owner made this session the coordinator of the project Lab") ||
		!strings.Contains(preview.Brief, "You run on gamma, in /Users/user/development/example/lab on the branch main") ||
		strings.Contains(preview.Brief, "You run on alpha") {
		t.Errorf("brief preview = %q", preview.Brief)
	}

	// The owner sends the brief as edited; the console sends what the owner gave, as the owner's instruction. The brief
	// sent is short and fixed, so the rendered brief's growth never splits it: TestSplitBrief covers the splitting.
	edited := "You coordinate the project Lab from gamma.\n\nStart with the open pull requests."
	got := r.do(http.MethodPut, "/v1/projects/lab/coordinator", map[string]string{"lane_id": lane, "brief": edited})
	if got.status != http.StatusOK {
		t.Fatalf("adopt = %d %s", got.status, got.body)
	}
	var out adopted
	got.json(t, &out)
	if deref(out.Project.CoordinatorLaneID) != lane || !out.Project.CoordinatorAdopted || len(out.MessageIDs) == 0 {
		t.Fatalf("adopted = %+v", out)
	}
	s, _ := r.st.GetSession(t.Context(), lane)
	if s.Role != store.RoleCoordinator {
		t.Errorf("role = %s", s.Role)
	}
	// A brief longer than one message goes in parts, in order (sendBrief); together they are what the owner gave.
	var bodies []string
	for _, id := range out.MessageIDs {
		msg, err := r.st.GetMessage(t.Context(), id)
		if err != nil || msg.FromKind != store.FromOwner || msg.Kind != store.MsgInstruction || deref(msg.ToLaneID) != lane {
			t.Errorf("brief message = %+v, %v", msg, err)
		}
		bodies = append(bodies, msg.Body)
	}
	// Without their part headers, the parts rejoined are the edited brief, up to the newlines splitBrief trims at each
	// cut: nothing dropped, repeated or reordered.
	rest := edited
	for i, body := range bodies {
		if len(bodies) > 1 {
			header := fmt.Sprintf("(Coordinator brief, part %d of %d.)\n\n", i+1, len(bodies))
			if !strings.HasPrefix(body, header) {
				t.Fatalf("part %d has no header %q: %q", i+1, header, body)
			}
			body = strings.TrimPrefix(body, header)
		}
		rest = strings.TrimLeft(rest, "\n")
		if body == "" || !strings.HasPrefix(rest, body) {
			t.Fatalf("part %d is not the next piece of the brief:\npart: %q\nrest: %q", i+1, body, rest)
		}
		rest = rest[len(body):]
	}
	if strings.TrimLeft(rest, "\n") != "" {
		t.Errorf("the parts leave out the end of the brief: %q", rest)
	}

	// atcd keeps reporting the session as it sees it, here in another project's directory: the role and the
	// project are the console's.
	row.ProjectID = other.ID
	row.Title = "renamed"
	gamma.beat(row)
	if s, _ := r.st.GetSession(t.Context(), lane); s.Role != store.RoleCoordinator || deref(s.ProjectID) != p.ID || deref(s.Title) != "renamed" {
		t.Errorf("after a row: role %s project %v title %v", s.Role, s.ProjectID, s.Title)
	}

	// coordinator:lab reaches it, and it acts as the coordinator: its launch waits for the owner's approval.
	sent := r.do(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{To: "coordinator:lab", Body: "status?"})
	var reply protocol.SendReply
	sent.json(t, &reply)
	if sent.status != http.StatusCreated && sent.status != http.StatusOK || len(reply.Messages) != 1 || reply.Messages[0].LaneID != lane {
		t.Errorf("send to coordinator:lab = %d %s", sent.status, sent.body)
	}
	launched, err := gamma.launch(lane, protocol.LabLaunch{Machine: "alpha", Provider: "claude", BeadsIssue: "lab-1"})
	if err != nil || launched.Status != protocol.LabAwaitingApproval {
		t.Errorf("the adopted coordinator's launch = %+v, %v", launched, err)
	}

	// Saving the settings starts nothing.
	r.do(http.MethodPatch, "/v1/projects/lab", map[string]any{"coordinator_provider": "codex"})
	r.sweeps(4)
	if all, _ := r.st.ListSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, Kind: store.KindManaged, Live: true}); len(all) != 0 {
		t.Errorf("a session was launched: %+v", all)
	}

	// Release: the project has no coordinator, the session runs on as the owner's, and is told.
	released := r.do(http.MethodDelete, "/v1/projects/lab/coordinator", nil)
	var after struct {
		Project coordinators.ProjectView `json:"project"`
	}
	released.json(t, &after)
	if released.status != http.StatusOK || after.Project.CoordinatorLaneID != nil || after.Project.CoordinatorAdopted {
		t.Fatalf("release = %d %s", released.status, released.body)
	}
	if s, _ := r.st.GetSession(t.Context(), lane); s.Role != store.RoleDriven || !s.Live() {
		t.Errorf("released session = role %s state %s", s.Role, s.State)
	}
	open, _ := r.st.ListOpenMessages(t.Context(), lane)
	told := false
	for _, m := range open {
		told = told || strings.Contains(m.Body, "released you as the coordinator of lab")
	}
	if !told {
		t.Errorf("the released session was not told: %+v", open)
	}
}

// An adopted coordinator that ends is not relaunched: the project is left with no coordinator and the owner is told.
func TestAnAdoptedCoordinatorThatEndsIsNotRelaunched(t *testing.T) {
	r := newRig(t)
	r.machine("alpha")
	beta := r.machine("beta")
	p := r.project(map[string]any{
		"slug": "zeta", "name": "Zeta", "repositories": []map[string]any{{"repo_url": "https://github.com/example/zeta"}},
		"autonomy": "autonomous", "coordinator_provider": "claude",
	})
	lane := beta.beat(r.observedRow(200, p.ID))[200]
	// Without a brief the console sends the session nothing.
	put := r.do(http.MethodPut, "/v1/projects/zeta/coordinator", map[string]string{"lane_id": lane})
	if put.status != http.StatusOK {
		t.Fatalf("adopt = %d %s", put.status, put.body)
	}
	var out adopted
	put.json(t, &out)
	if len(out.MessageIDs) != 0 {
		t.Errorf("an adoption without a brief sent %v", out.MessageIDs)
	}
	if _, _, err := r.st.EndSession(t.Context(), lane, store.EndParams{Reason: store.EndExited, Actor: store.SystemActor}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the owner to be told", func() bool {
		inbox, err := r.st.ListInbox(t.Context(), 10)
		return err == nil && len(inbox) > 0 && strings.Contains(inbox[0].Body, "does not restart it")
	})
	got, _ := r.st.GetProject(t.Context(), p.ID)
	s, _ := r.st.GetSession(t.Context(), lane)
	if got.CoordinatorLaneID != nil || got.CoordinatorAdopted || s.State != store.StateEnded || s.Generation != 1 || s.Role != store.RoleDriven {
		t.Errorf("after the end: project lane %v adopted %v, session %s generation %d role %s",
			got.CoordinatorLaneID, got.CoordinatorAdopted, s.State, s.Generation, s.Role)
	}
	r.sweeps(4)
	if managed, _ := r.st.ListSessions(t.Context(), store.SessionFilter{ProjectID: p.ID, Kind: store.KindManaged}); len(managed) != 0 {
		t.Errorf("the console launched a coordinator: %+v", managed)
	}
	if inbox, _ := r.st.ListInbox(t.Context(), 10); len(inbox) != 1 {
		t.Errorf("the owner was told %d times", len(inbox))
	}
}
