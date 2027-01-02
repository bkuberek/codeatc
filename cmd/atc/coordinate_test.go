package main

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// coordLabd is an atcd's local socket that answers the coordinator routes, over a real Unix socket.
type coordLabd struct {
	commandFailure *protocol.Error
	mu             sync.Mutex
	launches       []protocol.LabLaunch
	switches       []protocol.LabSwitch
	commands       []protocol.LabCommand
	answers        []protocol.LabAnswer
	stops          []protocol.LabStop
	screens        []protocol.LabScreen
}

// handleLane is the lane every handle resolves to in the fake: the console resolves a handle, and the fake stands in.
const handleLane = "01JFAHANDLE00000000000000"

// resolvedLane is the lane a console would resolve the value to: a lane ID is itself, a handle is handleLane.
func resolvedLane(ref string) string {
	if protocol.LooksLikeULID(ref) {
		return ref
	}
	return handleLane
}

// handleOf is the handle of a command's reply: the value when it was a handle, as the console's reply names it.
func handleOf(ref string) string {
	if protocol.LooksLikeULID(ref) {
		return ""
	}
	return ref
}

func startCoordLabd(t *testing.T) *coordLabd {
	t.Helper()
	paths := stateDir(t)
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	f := &coordLabd{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+localapi.PathHosts, func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, protocol.Hosts{Hosts: []protocol.Host{{
			Name: "beta", Status: "reachable", Workers: 1, WorkerCap: 3, Blocked: []string{},
			Providers: []protocol.HostCLI{{Provider: "codex", SignIn: protocol.SignedIn, Windows: []protocol.HostWindow{}}},
		}}})
	})
	mux.HandleFunc("POST "+localapi.PathLaunch, func(w http.ResponseWriter, r *http.Request) {
		var in protocol.LabLaunch
		if err := protocol.DecodeBody(w, r, &in); err != nil {
			protocol.WriteError(w, err)
			return
		}
		f.mu.Lock()
		f.launches = append(f.launches, in)
		f.mu.Unlock()
		if in.Machine == "gamma" {
			protocol.WriteError(w, protocol.NewError(protocol.CodeLimitReached, "orion: gamma takes no worker now"))
			return
		}
		protocol.WriteJSON(w, http.StatusCreated, protocol.LabLaunchReply{
			Status: protocol.LabLaunched, LaunchID: in.LaunchID, LaneID: protocol.NewULID(), Machine: in.Machine,
			Project: "orion", State: "pending", Generation: 1, Created: true,
		})
	})
	mux.HandleFunc("POST "+localapi.PathStop, func(w http.ResponseWriter, r *http.Request) {
		var in protocol.LabStop
		if err := protocol.DecodeBody(w, r, &in); err != nil {
			protocol.WriteError(w, err)
			return
		}
		f.mu.Lock()
		f.stops = append(f.stops, in)
		f.mu.Unlock()
		protocol.WriteJSON(w, http.StatusOK, protocol.LabStopReply{LaneID: resolvedLane(in.LaneID), State: "working", StopMode: protocol.StopGraceful, Changed: true})
	})
	mux.HandleFunc("POST "+localapi.PathScreen, func(w http.ResponseWriter, r *http.Request) {
		var in protocol.LabScreen
		if err := protocol.DecodeBody(w, r, &in); err != nil {
			protocol.WriteError(w, err)
			return
		}
		f.mu.Lock()
		f.screens = append(f.screens, in)
		f.mu.Unlock()
		protocol.WriteJSON(w, http.StatusOK, protocol.LabScreenReply{
			LaneID: in.LaneID, Generation: 2, State: "waiting_for_input", StateReason: protocol.StateReasonAwaitingPermission,
			Lines: "Do you want to proceed?\n> 1. Yes\n  2. No",
		})
	})
	mux.HandleFunc("POST "+localapi.PathAnswer, func(w http.ResponseWriter, r *http.Request) {
		var in protocol.LabAnswer
		if err := protocol.DecodeBody(w, r, &in); err != nil {
			protocol.WriteError(w, err)
			return
		}
		f.mu.Lock()
		f.answers = append(f.answers, in)
		f.mu.Unlock()
		protocol.WriteJSON(w, http.StatusOK, protocol.LabAnswerReply{LaneID: in.LaneID, Generation: 2})
	})
	mux.HandleFunc("POST "+localapi.PathCommand, func(w http.ResponseWriter, r *http.Request) {
		var in protocol.LabCommand
		if err := protocol.DecodeBody(w, r, &in); err != nil {
			protocol.WriteError(w, err)
			return
		}
		f.mu.Lock()
		f.commands = append(f.commands, in)
		failure := f.commandFailure
		f.mu.Unlock()
		if failure != nil {
			protocol.WriteError(w, failure)
			return
		}
		if in.WhenIdle {
			protocol.WriteJSON(w, http.StatusAccepted, protocol.LabCommandReply{
				LaneID: resolvedLane(in.LaneID), Handle: handleOf(in.LaneID), Command: in.Command, Generation: 2, Queued: true, CommandID: "01JFACMD000000000000000000",
				ExpiresAt:         time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC).UnixMilli(),
				ReplacedCommandID: "01JFACMD000000000000000001", ReplacedCommand: "/clear",
			})
			return
		}
		if in.Command == protocol.CommandClear {
			protocol.WriteError(w, protocol.NewError(protocol.CodeBusy, "lane:%s is working, not at its prompt: try once the worker is idle", in.LaneID))
			return
		}
		protocol.WriteJSON(w, http.StatusOK, protocol.LabCommandReply{LaneID: resolvedLane(in.LaneID), Handle: handleOf(in.LaneID), Command: in.Command, Generation: 2, Clear: in.Clear, Cleared: "old draft"})
	})
	mux.HandleFunc("POST "+localapi.PathSwitch, func(w http.ResponseWriter, r *http.Request) {
		var in protocol.LabSwitch
		if err := protocol.DecodeBody(w, r, &in); err != nil {
			protocol.WriteError(w, err)
			return
		}
		f.mu.Lock()
		f.switches = append(f.switches, in)
		f.mu.Unlock()
		if in.Switch == protocol.SwitchResume || (in.Switch == protocol.SwitchHandsOff && !*in.On) {
			// What the console answers and atcd passes on (decision A13).
			protocol.WriteError(w, protocol.NewError(protocol.CodeForbidden, "resuming a project and turning hands-off off are done in the console's page, not through atc: "+
				"an agent can pass for the owner here, and a kill switch it could undo protects nothing"))
			return
		}
		protocol.WriteJSON(w, http.StatusOK, protocol.Switches{HandsOff: in.On != nil && *in.On, Projects: []protocol.ProjectSwitch{{Slug: "orion"}}})
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

func TestMCPCoordinatorTools(t *testing.T) {
	f := startCoordLabd(t)
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_hosts","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atc_launch","arguments":{"machine":"beta","provider":"codex","beads_issue":"al-3","effort":"high","branch":"al-3-fix","prompt":"Fix it."}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"atc_launch","arguments":{"machine":"gamma","provider":"claude","prompt":"Fix it."}}}`)
	if len(answers) != 4 {
		t.Fatalf("answers = %v", answers)
	}
	if text, isError := toolText(t, answers[1]); isError || !strings.Contains(text, `"name": "beta"`) {
		t.Errorf("atc_hosts = %v %q", isError, text)
	}
	text, isError := toolText(t, answers[2])
	if isError || !strings.HasPrefix(text, "launched lane:") || !strings.Contains(text, "on beta") {
		t.Errorf("atc_launch = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[3]); !isError || !strings.Contains(text, "limit_reached") {
		t.Errorf("a refused atc_launch = %v %q", isError, text)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.launches) != 2 || f.launches[0].IssueRef != "al-3" || f.launches[0].Effort != "high" || f.launches[0].BeadsIssue != "al-3" || !protocol.ValidULID(f.launches[0].LaunchID) || f.launches[0].Project != "" {
		t.Errorf("atcd got %+v", f.launches)
	}
}

// atc launch passes -model, -name and the other flags to atcd as the launch.
func TestLabLaunchFlags(t *testing.T) {
	f := startCoordLabd(t)
	status, stdout, stderr := atc("launch", "-machine", "beta", "-provider", "codex", "-model", "gpt-5.2", "--effort", "xhigh", "--permission-mode", "read-only:never", "-name", "alpha-app-reader", "--tier", "light", "--tier-reason", "a doc fix", "Fix it.")
	if status != exitOK || !strings.HasPrefix(stdout, "launched lane:") {
		t.Fatalf("atc launch = %d %q %q", status, stdout, stderr)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.launches) != 1 || f.launches[0].Model != "gpt-5.2" || f.launches[0].Effort != "xhigh" || f.launches[0].PermissionMode != "read-only:never" || f.launches[0].Name != "alpha-app-reader" || f.launches[0].Provider != "codex" ||
		f.launches[0].Tier != "light" || f.launches[0].TierReason != "a doc fix" {
		t.Errorf("atcd got %+v", f.launches)
	}
}

// atc screen and atc answer, and their tools, read a worker's dialog and type the answer, and refuse a bad answer
// before they ask.
func TestLabScreenAndLabAnswerAndTheirTools(t *testing.T) {
	f := startCoordLabd(t)
	lane := protocol.NewULID()
	status, stdout, stderr := atc("screen", "lane:"+lane, "-lines", "20")
	if status != exitOK || !strings.HasPrefix(stdout, "Do you want to proceed?\n") {
		t.Fatalf("atc screen = %d %q %q", status, stdout, stderr)
	}
	if status, _, _ := atc("screen", lane, "-lines", "301"); status != exitUsage {
		t.Errorf("atc screen -lines 301 = %d", status)
	}
	if status, stdout, stderr := atc("answer", lane, "-key", "Down"); status != exitOK || stdout != "typed keys Down at lane:"+lane+" (generation 2)\n" {
		t.Errorf("atc answer -key = %d %q %q", status, stdout, stderr)
	}
	if status, _, _ := atc("answer", lane, "-key", "1", "also", "text"); status != exitUsage {
		t.Errorf("atc answer with a key and text = %d", status)
	}
	if status, _, _ := atc("answer", lane); status != exitUsage {
		t.Errorf("atc answer with nothing to type = %d", status)
	}
	if status, _, _ := atc("answer", lane, "-enter", "yes", "please"); status != exitOK {
		t.Errorf("atc answer text = %d", status)
	}

	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_screen","arguments":{"lane_id":"`+lane+`"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_answer","arguments":{"lane_id":"`+lane+`","key":"1"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atc_answer","arguments":{"lane_id":"`+lane+`","text":"x","key":"1"}}}`)
	if text, isError := toolText(t, answers[0]); isError || !strings.Contains(text, "waiting_for_input (awaiting_permission)") || !strings.Contains(text, "2. No") {
		t.Errorf("atc_screen = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[1]); isError || text != "typed keys 1 at lane:"+lane+" (generation 2)" {
		t.Errorf("atc_answer = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[2]); !isError || !strings.Contains(text, "text or presses keys, not both") {
		t.Errorf("atc_answer with text and key = %v %q", isError, text)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.answers) != 3 || f.answers[0].Key != "Down" || f.answers[1].Text != "yes please" || !f.answers[1].Enter || f.answers[2].Key != "1" {
		t.Errorf("atcd got %+v", f.answers)
	}
}

// atc command and atc_command send a command of the list to atcd, with the words after it as its instructions, and
// refuse anything else before they ask.
func TestLabCommandAndTheTool(t *testing.T) {
	f := startCoordLabd(t)
	lane := protocol.NewULID()
	status, stdout, stderr := atc("command", "lane:"+lane, "/compact", "keep", "the", "plan")
	if status != exitOK || stdout != "typed /compact at the prompt of lane:"+lane+" (generation 2)\n" {
		t.Fatalf("atc command = %d %q %q", status, stdout, stderr)
	}
	if status, _, stderr := atc("command", lane, "/model", "opus"); status != exitUsage || !strings.Contains(stderr, "/compact (with optional instructions), /clear and /rename") {
		t.Errorf("atc command /model = %d %q", status, stderr)
	}
	if status, _, stderr := atc("command", lane, "/clear"); status != exitFailure || !strings.Contains(stderr, "busy") {
		t.Errorf("a refused atc command = %d %q", status, stderr)
	}

	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_command","arguments":{"lane_id":"`+lane+`","command":"/new"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_command","arguments":{"lane_id":"`+lane+`","command":"/clear","instructions":"x"}}}`)
	if text, isError := toolText(t, answers[0]); isError || text != "typed /new at the prompt of lane:"+lane+" (generation 2)" {
		t.Errorf("atc_command = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[1]); !isError || !strings.Contains(text, "only /compact and /rename take instructions") {
		t.Errorf("atc_command with instructions to /clear = %v %q", isError, text)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.commands) != 3 || f.commands[0].LaneID != lane || f.commands[0].Instructions != "keep the plan" || f.commands[2].Command != "/new" {
		t.Errorf("atcd got %+v", f.commands)
	}
}

// atc command --when-idle and atc_command's when_idle queue the command with its timeout, and say what it replaced;
// a timeout without when_idle, or out of its range, is refused before atcd is asked.
func TestLabCommandWhenIdle(t *testing.T) {
	f := startCoordLabd(t)
	lane := protocol.NewULID()
	status, stdout, stderr := atc("command", "--when-idle", "--timeout", "45m", lane, "/compact", "keep", "it")
	if status != exitOK || !strings.Contains(stdout, "queued /compact for lane:"+lane) || !strings.Contains(stdout, time.Date(2026, time.December, 21, 12, 0, 0, 0, time.UTC).Local().Format(time.RFC3339)) ||
		!strings.Contains(stdout, "it replaced /clear (command 01JFACMD000000000000000001)") {
		t.Fatalf("atc command --when-idle = %d %q %q", status, stdout, stderr)
	}
	for _, args := range [][]string{
		{"command", "--timeout", "45m", lane, "/compact"},
		{"command", "--when-idle", "--timeout", "30s", lane, "/compact"},
		{"command", "--when-idle", "--timeout", "25h", lane, "/compact"},
		{"command", "--when-idle", lane, "/rename", "x"},
	} {
		if status, _, stderr := atc(args...); status != exitUsage {
			t.Errorf("atc %v = %d %q, want a usage error", args, status, stderr)
		}
	}
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_command","arguments":{"lane_id":"`+lane+`","command":"/clear","when_idle":true,"timeout":"2h"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_command","arguments":{"lane_id":"`+lane+`","command":"/clear","when_idle":true,"timeout":"soon"}}}`)
	if text, isError := toolText(t, answers[0]); isError || !strings.HasPrefix(text, "queued /clear for lane:"+lane) {
		t.Errorf("atc_command when_idle = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[1]); !isError || !strings.Contains(text, "not a duration") {
		t.Errorf("atc_command with a bad timeout = %v %q", isError, text)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.commands) != 2 || !f.commands[0].WhenIdle || f.commands[0].TimeoutMs != (45*time.Minute).Milliseconds() ||
		f.commands[0].Instructions != "keep it" || !f.commands[1].WhenIdle || f.commands[1].TimeoutMs != (2*time.Hour).Milliseconds() {
		t.Errorf("atcd got %+v", f.commands)
	}
}

func TestHandsOffCommand(t *testing.T) {
	f := startCoordLabd(t)
	status, stdout, stderr := atc("hands-off", "on")
	if status != exitOK || !strings.Contains(stdout, "hands-off  on") {
		t.Fatalf("atc hands-off on = %d %q %q", status, stdout, stderr)
	}
	if len(f.switches) != 1 || f.switches[0].Switch != protocol.SwitchHandsOff || !*f.switches[0].On {
		t.Errorf("atcd got %+v", f.switches)
	}
	if status, _, _ := atc("hands-off", "maybe"); status != exitUsage {
		t.Errorf("atc hands-off maybe = %d, want usage", status)
	}
}

// atc resume and atc hands-off off are still sent, so a caller learns where to go: the console refuses them, and
// atc prints its message (decision A13).
func TestSwitchesThatLetThingsRunAgainPrintTheConsolesRefusal(t *testing.T) {
	f := startCoordLabd(t)
	for _, args := range [][]string{{"resume", "orion"}, {"hands-off", "off"}} {
		status, stdout, stderr := atc(args...)
		if status != exitFailure || stdout != "" || !strings.Contains(stderr, "forbidden: resuming a project and turning hands-off off are done in the console's page") {
			t.Errorf("atc %v = %d %q %q", args, status, stdout, stderr)
		}
	}
	if status, stdout, _ := atc("pause", "orion"); status != exitOK || !strings.Contains(stdout, "orion") {
		t.Errorf("atc pause orion = %d %q", status, stdout)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.switches) != 3 || f.switches[0].Switch != protocol.SwitchResume || f.switches[1].Switch != protocol.SwitchHandsOff {
		t.Errorf("atcd got %+v", f.switches)
	}
}

// Each command and tool that takes a lane takes a handle: atc stop, atc command (at once and with --when-idle),
// atc screen and atc answer send a handle, handle:<h> or lane:<id> to atcd as the bare handle or the lane ID, which the
// console resolves, and their replies name the lane (and, for a command, the handle).
func TestLabCommandsTakeAHandle(t *testing.T) {
	f := startCoordLabd(t)
	lane := protocol.NewULID()
	const handle = "codeatc-worker-3"
	for _, ref := range []string{handle, "handle:" + handle} {
		for _, args := range [][]string{
			{"stop", ref}, {"stop", "--kill", ref},
			{"command", ref, "/compact", "keep", "it"}, {"command", "--when-idle", ref, "/compact"},
			{"screen", ref, "-lines", "20"},
			{"answer", ref, "-key", "Down"},
		} {
			if status, stdout, stderr := atc(args...); status != exitOK {
				t.Errorf("atc %v = %d %q %q", args, status, stdout, stderr)
			}
		}
	}
	f.mu.Lock()
	for name, got := range map[string][]string{
		"stop":    {f.stops[0].LaneID, f.stops[1].LaneID, f.stops[2].LaneID, f.stops[3].LaneID},
		"command": {f.commands[0].LaneID, f.commands[1].LaneID, f.commands[2].LaneID, f.commands[3].LaneID},
		"screen":  {f.screens[0].LaneID, f.screens[1].LaneID},
		"answer":  {f.answers[0].LaneID, f.answers[1].LaneID},
	} {
		for _, id := range got {
			if id != handle {
				t.Errorf("atcd got %s for %s, want the bare handle %s", id, name, handle)
			}
		}
	}
	f.mu.Unlock()

	// The reply of a command names the handle beside the lane, typed at once or queued.
	status, stdout, _ := atc("command", handle, "/compact")
	if want := "typed /compact at the prompt of lane:" + handleLane + " (handle " + handle + ", generation 2)\n"; status != exitOK || stdout != want {
		t.Errorf("atc command <handle> = %d %q, want %q", status, stdout, want)
	}
	status, stdout, _ = atc("command", "--when-idle", "handle:"+handle, "/compact")
	if status != exitOK || !strings.Contains(stdout, "queued /compact for lane:"+handleLane+" (handle "+handle+", generation 2) as command") {
		t.Errorf("atc command --when-idle <handle> = %d %q", status, stdout)
	}
	// A lane ID, in either case, with or without lane:, still goes as the ID (upper case), and says no handle.
	for _, ref := range []string{lane, "lane:" + lane, strings.ToLower(lane)} {
		status, stdout, _ = atc("command", ref, "/compact")
		if status != exitOK || stdout != "typed /compact at the prompt of lane:"+lane+" (generation 2)\n" {
			t.Errorf("atc command %s = %d %q", ref, status, stdout)
		}
	}
	if status, stdout, _ := atc("stop", "lane:"+lane); status != exitOK || stdout != "lane:"+lane+" is stopping (graceful)\n" {
		t.Errorf("atc stop lane:<id> = %d %q", status, stdout)
	}
	if status, stdout, _ := atc("stop", "--json", handle); status != exitOK || !strings.Contains(stdout, `"lane_id": "`+handleLane+`"`) {
		t.Errorf("atc stop --json <handle> = %d %q", status, stdout)
	}
	// What names no session is refused before atcd is asked.
	f.mu.Lock()
	asked := len(f.stops) + len(f.commands) + len(f.screens) + len(f.answers)
	f.mu.Unlock()
	for _, args := range [][]string{
		{"stop", "Not A Handle"}, {"stop", "lane:worker-3"}, {"stop", "owner"}, {"screen", "handle:"},
		{"command", "UPPER", "/compact"}, {"answer", "a:b", "-key", "1"},
	} {
		if status, _, stderr := atc(args...); status != exitUsage || !strings.Contains(stderr, "usage:") {
			t.Errorf("atc %v = %d %q, want a usage error", args, status, stderr)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if after := len(f.stops) + len(f.commands) + len(f.screens) + len(f.answers); after != asked {
		t.Errorf("atcd was asked %d times about a session that is named wrong", after-asked)
	}
}

// The atc commands' help names the handle.
func TestLabCommandHelpNamesTheHandle(t *testing.T) {
	status, stdout, _ := atc("stop", "--help")
	if status != exitOK || !strings.Contains(stdout, "<session>") || !strings.Contains(stdout, "handle:codeatc-worker-3") {
		t.Errorf("atc stop --help = %d %q", status, stdout)
	}
}

// The MCP tools atc_stop, atc_command, atc_screen and atc_answer take a handle in lane_id, say so in their schemas, and
// atc_command's answer names the handle; atc_sessions lists it.
func TestMCPToolsTakeAHandle(t *testing.T) {
	f := startCoordLabd(t)
	const handle = "codeatc-worker-3"
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_stop","arguments":{"lane_id":"`+handle+`","mode":"kill"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"atc_command","arguments":{"lane_id":"handle:`+handle+`","command":"/compact"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"atc_command","arguments":{"lane_id":"`+handle+`","command":"/compact","when_idle":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"atc_screen","arguments":{"lane_id":"`+handle+`"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"atc_answer","arguments":{"lane_id":"handle:`+handle+`","key":"1"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"atc_stop","arguments":{"lane_id":"Not A Handle"}}}`)
	if len(answers) != 7 {
		t.Fatalf("answers = %v", answers)
	}
	for _, tool := range answers[0]["result"].(map[string]any)["tools"].([]any) {
		tool := tool.(map[string]any)
		name := tool["name"].(string)
		schema, _ := json.Marshal(tool["inputSchema"])
		switch name {
		case "atc_stop", "atc_command", "atc_screen", "atc_answer":
			if !strings.Contains(string(schema), "its handle") {
				t.Errorf("%s: lane_id does not say it takes a handle: %s", name, schema)
			}
			if !strings.Contains(tool["description"].(string), "handle") && name != "atc_command" {
				t.Errorf("%s: the description does not name the handle", name)
			}
		case "atc_send":
			if !strings.Contains(string(schema), `handle:\u003chandle\u003e`) || !strings.Contains(string(schema), "bare handle") {
				t.Errorf("atc_send: to does not name handle addresses: %s", schema)
			}
		case "atc_sessions":
			if !strings.Contains(tool["description"].(string), "handle") {
				t.Errorf("atc_sessions does not say it lists the handle: %v", tool["description"])
			}
		}
	}
	if text, isError := toolText(t, answers[1]); isError || !strings.Contains(text, "lane:"+handleLane) {
		t.Errorf("atc_stop <handle> = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[2]); isError || text != "typed /compact at the prompt of lane:"+handleLane+" (handle "+handle+", generation 2)" {
		t.Errorf("atc_command handle:<h> = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[3]); isError || !strings.Contains(text, "queued /compact for lane:"+handleLane+" (handle "+handle+", generation 2) as command") {
		t.Errorf("atc_command when_idle <handle> = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[4]); isError || !strings.Contains(text, "2. No") {
		t.Errorf("atc_screen <handle> = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[5]); isError || !strings.HasPrefix(text, "typed keys 1 at lane:") {
		t.Errorf("atc_answer handle:<h> = %v %q", isError, text)
	}
	if text, isError := toolText(t, answers[6]); !isError || !strings.Contains(text, "handle") {
		t.Errorf("atc_stop with a bad name = %v %q", isError, text)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.stops) != 1 || f.stops[0].LaneID != handle || f.stops[0].Mode != protocol.StopKill ||
		len(f.commands) != 2 || f.commands[0].LaneID != handle || f.commands[1].LaneID != handle || !f.commands[1].WhenIdle ||
		len(f.screens) != 1 || f.screens[0].LaneID != handle || len(f.answers) != 1 || f.answers[0].LaneID != handle {
		t.Errorf("atcd got stops %+v commands %+v screens %+v answers %+v", f.stops, f.commands, f.screens, f.answers)
	}
}

// A coordinator that asks for its own /compact again learns that the first one is still waiting, and why.
func TestCommandTextOfARepeatedCommandForYourself(t *testing.T) {
	first := commandText(protocol.LabCommandReply{LaneID: "L", Command: "/compact", Queued: true})
	if !strings.Contains(first, "queued /compact for yourself") || strings.Contains(first, "replaced") {
		t.Errorf("first = %q", first)
	}
	again := commandText(protocol.LabCommandReply{LaneID: "L", Command: "/compact", Queued: true, ReplacedCommand: "/compact"})
	if !strings.Contains(again, "it replaced your /compact") || !strings.Contains(again, "you are told") {
		t.Errorf("again = %q", again)
	}
}

// atc project prints each repository's checkout paths under it.
func TestProjectTextListsTheCheckouts(t *testing.T) {
	text := projectText(protocol.ProjectSettings{Slug: "lyra", Name: "Lyra", Autonomy: "manual", Repositories: []protocol.ProjectRepository{
		{Slug: "lyra", RepoURL: "git@github.com:example/lyra.git", DefaultBranch: "main", Home: true, Checkouts: []protocol.ProjectCheckout{}},
		{Slug: "site", RepoURL: "git@github.com:example/site.git", DefaultBranch: "main", Checkouts: []protocol.ProjectCheckout{{Machine: "beta", Path: "/srv/site"}}},
	}})
	if !strings.Contains(text, "repository   site: git@github.com:example/site.git (main)\n  checkout   beta: /srv/site\n") {
		t.Errorf("text:\n%s", text)
	}
	if strings.Count(text, "checkout ") != 1 {
		t.Errorf("a repository with no checkout printed one:\n%s", text)
	}
}

// atc hosts shows a subscription by its name, which is the account's email unless the owner renamed it.
func TestHostsTextNamesTheSubscription(t *testing.T) {
	text := hostsText(protocol.Hosts{Hosts: []protocol.Host{{
		Name: "alpha", Status: "reachable", Workers: 1, WorkerCap: 3, Blocked: []string{},
		Providers: []protocol.HostCLI{
			{Provider: "claude", SignIn: protocol.SignedIn, SubscriptionName: "alice@example.com", Windows: []protocol.HostWindow{}},
			{Provider: "codex", SignIn: protocol.SignedIn, Windows: []protocol.HostWindow{}},
		},
	}}})
	if !strings.Contains(text, "claude signed_in [alice@example.com]; codex signed_in") {
		t.Errorf("text:\n%s", text)
	}
}

func TestProjectTextShowsReviewPolicy(t *testing.T) {
	for _, policy := range []string{"reviewer_role", "coordinator_chooses", "other_provider"} {
		text := projectText(protocol.ProjectSettings{Slug: "example", Name: "Example", ReviewPolicy: policy, MergePolicy: "coordinator_after_review"})
		if !strings.Contains(text, "review       "+policy+"\n") {
			t.Fatalf("review policy missing:\n%s", text)
		}
	}
}

func TestClearWorkerInputCLI(t *testing.T) {
	f := startCoordLabd(t)
	status, stdout, stderr := atc("command", "alpha-worker-1", "--clear")
	if status != 0 || !strings.Contains(stdout, "old draft") {
		t.Fatalf("status=%d out=%s err=%s", status, stdout, stderr)
	}
	answers := mcpRun(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_command","arguments":{"lane_id":"alpha-worker-1","clear":true}}}`)
	if text, isError := toolText(t, answers[0]); isError || !strings.Contains(text, "old draft") {
		t.Fatalf("MCP clear: %v %q", isError, text)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.commands) != 2 || !f.commands[0].Clear || f.commands[0].Command != "" {
		t.Fatalf("commands=%+v", f.commands)
	}
	for _, args := range [][]string{{"command", "alpha-worker-1", "--clear", "/compact"}, {"command", "alpha-worker-1", "--clear", "--when-idle"}} {
		if status, _, _ := atc(args...); status != exitUsage {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestCommandPrintsAmbiguousSubmissionWarning(t *testing.T) {
	f := startCoordLabd(t)
	message := "the command may already have been submitted. Check with atc screen, then use atc answer -key Enter only if the command text is still there"
	f.mu.Lock()
	f.commandFailure = protocol.NewError(protocol.CodeCommandUnconfirmed, "%s", message)
	f.mu.Unlock()
	status, stdout, stderr := atc("command", "01JFA000000000000000000000", "/compact")
	if status != exitFailure || stdout != "" || !strings.Contains(stderr, protocol.CodeCommandUnconfirmed) || !strings.Contains(stderr, message) {
		t.Fatalf("atc command: %d stdout=%q stderr=%q", status, stdout, stderr)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.commands) != 1 {
		t.Fatalf("ambiguous command retried %d times", len(f.commands))
	}
}

func TestLaunchTextIncludesComputedWorktreePath(t *testing.T) {
	reply := protocol.LabLaunchReply{LaneID: "lane", Machine: "alpha", Project: "demo", WorktreePath: "/srv/trees/demo/repo/lane", Created: true}
	if text := launchText(reply); !strings.Contains(text, reply.WorktreePath) {
		t.Fatalf("launch text omits path: %s", text)
	}
}

// atc launch prints where the console placed a launch that named no machine, and why; atc hosts names a machine over
// its fair share (coordinators.md, "Automatic placement").
func TestPlacementAndFairShareText(t *testing.T) {
	placement := "placed on beta: 1 of 4 workers, 21.8 GiB free; then alpha: 3 of 4 workers, 10.1 GiB free"
	text := launchText(protocol.LabLaunchReply{LaneID: "lane", Machine: "beta", Project: "demo", Created: true, Placement: placement})
	if !strings.HasPrefix(text, "launched lane:lane on beta") || !strings.HasSuffix(text, "\n"+placement+"\n") {
		t.Fatalf("launch text:\n%s", text)
	}
	if text := launchText(protocol.LabLaunchReply{LaneID: "lane", Machine: "beta", Project: "demo", Created: true}); strings.Contains(text, "placed") {
		t.Fatalf("an explicit launch printed a placement:\n%s", text)
	}
	text = hostsText(protocol.Hosts{Hosts: []protocol.Host{
		{Name: "alpha", Status: "reachable", Workers: 8, WorkerCap: 8, CapCounted: 8, FairShare: 2, OverFairShare: true, Blocked: []string{}, Providers: []protocol.HostCLI{}},
		{Name: "beta", Status: "reachable", Workers: 0, WorkerCap: 8, FairShare: 2, Blocked: []string{}, Providers: []protocol.HostCLI{}},
	}})
	if !strings.Contains(text, "alpha is over its fair share: 8 sessions against a share of 2.0; launch with --machine auto\n") || strings.Contains(text, "beta is over") {
		t.Fatalf("hosts text:\n%s", text)
	}
}

// atc hosts shows how many worktrees each machine keeps and their size, so stale ones are seen early.
func TestHostsTextShowsTheWorktrees(t *testing.T) {
	text := hostsText(protocol.Hosts{Hosts: []protocol.Host{
		{Name: "alpha", Status: "reachable", Blocked: []string{}, Providers: []protocol.HostCLI{}, Worktrees: &protocol.WorktreeUsage{Count: 5, Bytes: 3 << 30}},
		{Name: "beta", Status: "reachable", Blocked: []string{}, Providers: []protocol.HostCLI{}, Worktrees: &protocol.WorktreeUsage{Count: 2, Bytes: 1 << 29, Partial: true}},
		{Name: "gamma", Status: "unreachable", Blocked: []string{}, Providers: []protocol.HostCLI{}},
	}})
	for _, want := range []string{"WORKTREES", "5, 3.0 GiB", "at least 2, 0.5 GiB"} {
		if !strings.Contains(text, want) {
			t.Errorf("text has no %q:\n%s", want, text)
		}
	}
	if line := strings.Split(text, "\n")[3]; !strings.Contains(line, " - ") {
		t.Errorf("a machine with no count shows %q", line)
	}
}

// atc project shows the tiers, how a launch's tier is chosen and the order of work (coordinators.md, "Tiers").
func TestProjectTextShowsTheTiers(t *testing.T) {
	text := projectText(protocol.ProjectSettings{Slug: "example", Name: "Example", Tiers: protocol.ProjectTiers{
		Tiers:      map[string]map[string]protocol.TierEntry{"deep": {"claude": {Model: "opus", Effort: "high"}}, "coordinator": {"codex": {Effort: "low"}}},
		TierChoice: "coordinator", DefaultTier: "standard", RiskLabels: map[string]string{"security": "deep", "ui": "standard"},
		BugsFirst: true, BugLabels: []string{"bug", "regression"},
	}, Roles: []protocol.ProjectRole{{Slug: "planner", Address: "planner:example", Name: "Planner", Lifecycle: "on_demand", Provider: "claude", Tier: "deep"}}})
	for _, want := range []string{
		"tier         deep: claude opus/high, codex default/default\n",
		"tier         coordinator: claude default/default, codex default/low\n",
		"tiers        choice coordinator, default standard; risk labels security deep, ui standard\n",
		"order        bugs (bug, regression) first, then priority, then oldest\n",
		", tier deep, model",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("atc project does not show %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "reviews ") {
		t.Errorf("review sizing off shows a reviews line:\n%s", text)
	}
	sized := projectText(protocol.ProjectSettings{Slug: "example", Name: "Example", Tiers: protocol.ProjectTiers{ReviewSizing: true}})
	if !strings.Contains(sized, "reviews      sized to the work") {
		t.Errorf("review sizing on is not shown:\n%s", sized)
	}
	if status, _, stderr := atc("launch", "-machine", "beta", "-provider", "codex", "--tier", "huge", "Fix it."); status != exitUsage || !strings.Contains(stderr, "tier is light, standard or deep") {
		t.Errorf("atc launch --tier huge = %d %q", status, stderr)
	}
}

// atc project names a running coordinator's model only when it is known: one that ran the CLI's default is unknown,
// and one not started yet runs the CLI's default when its tier names no model.
func TestProjectTextShowsAnUnknownCoordinatorModel(t *testing.T) {
	for _, tc := range []struct {
		coordinator protocol.ProjectCoordinator
		want        string
	}{
		{protocol.ProjectCoordinator{Provider: "claude", Model: "sonnet", Effort: "medium", LaneID: "01JF3"}, "coordinator  claude sonnet, effort medium"},
		{protocol.ProjectCoordinator{Provider: "claude", LaneID: "01JF3"}, "coordinator  claude unknown, effort -"},
		{protocol.ProjectCoordinator{Provider: "codex", Effort: "low"}, "coordinator  codex (the CLI's default), effort low"},
	} {
		if text := projectText(protocol.ProjectSettings{Slug: "example", Name: "Example", Coordinator: tc.coordinator}); !strings.Contains(text, tc.want) {
			t.Errorf("%+v: atc project does not show %q:\n%s", tc.coordinator, tc.want, text)
		}
	}
}

// atc launch --escalates and --findings-file, and atc_launch's escalates and findings, reach atcd; findings without
// escalates, or over 3 KB, are refused before the call (coordinators.md, "Escalation").
func TestLaunchEscalationFlagsAndTool(t *testing.T) {
	f := startCoordLabd(t)
	findings := filepath.Join(t.TempDir(), "findings.md")
	if err := os.WriteFile(findings, []byte("Tried the cache; the race stays.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	status, stdout, stderr := atc("launch", "-machine", "beta", "-provider", "codex", "--tier", "deep", "--escalates", "example-worker-1", "--findings-file", findings, "Fix it.")
	if status != exitOK || !strings.HasPrefix(stdout, "launched lane:") {
		t.Fatalf("atc launch --escalates = %d %q %q", status, stdout, stderr)
	}
	big := filepath.Join(t.TempDir(), "big.md")
	if err := os.WriteFile(big, []byte(strings.Repeat("x", protocol.MaxFindings+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--findings-file", findings},
		{"--escalates", "example-worker-1", "--findings-file", big},
		{"--escalates", "example-worker-1", "--findings-file", filepath.Join(t.TempDir(), "missing.md")},
	} {
		if status, _, _ := atc(append([]string{"launch", "-machine", "beta", "-provider", "codex"}, append(args, "Fix it.")...)...); status != exitUsage {
			t.Errorf("atc launch %v = %d, want usage", args, status)
		}
	}
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_launch","arguments":{"machine":"beta","provider":"codex","prompt":"x","tier":"deep","escalates":"example-worker-2","findings":"It failed."}}}`)
	for _, tool := range answers[0]["result"].(map[string]any)["tools"].([]any) {
		tool := tool.(map[string]any)
		if tool["name"] != "atc_launch" {
			continue
		}
		props := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		if _, ok := props["escalates"]; !ok {
			t.Errorf("atc_launch has no escalates")
		}
		if fp, ok := props["findings"].(map[string]any); !ok || fp["maxLength"] != float64(protocol.MaxFindings) {
			t.Errorf("atc_launch findings = %v", props["findings"])
		}
	}
	if _, isError := toolText(t, answers[1]); isError {
		t.Errorf("atc_launch with escalates = %v", answers[1])
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.launches) != 2 || f.launches[0].Escalates != "example-worker-1" || f.launches[0].Findings != "Tried the cache; the race stays.\n" ||
		f.launches[1].Escalates != "example-worker-2" || f.launches[1].Findings != "It failed." {
		t.Errorf("atcd got %+v", f.launches)
	}
}

// atc sessions shows an escalation beside its tier (coordinators.md, "Escalation").
func TestSessionsShowAnEscalation(t *testing.T) {
	out := directoryText(protocol.Directory{Sessions: []protocol.DirectorySession{
		{LaneID: "L1", Handle: "example-worker-2", Provider: "claude", Machine: "alpha", Project: "example", Role: "worker", State: "working", Tier: "deep", EscalatedFrom: "example-worker-1"},
	}})
	if !strings.Contains(out, "deep, escalated from example-worker-1") {
		t.Errorf("atc sessions:\n%s", out)
	}
}
