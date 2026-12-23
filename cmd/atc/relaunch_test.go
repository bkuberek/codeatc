package main

import (
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/localapi"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// relaunchLabd is an atcd's local socket that answers launches and relaunches, or 404 for a relaunch when old.
type relaunchLabd struct {
	mu         sync.Mutex
	launches   []protocol.LabLaunch
	relaunches []protocol.LabRelaunch
}

func startRelaunchLabd(t *testing.T, old bool) *relaunchLabd {
	t.Helper()
	paths := stateDir(t)
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	f := &relaunchLabd{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+localapi.PathLaunch, func(w http.ResponseWriter, r *http.Request) {
		var in protocol.LabLaunch
		if err := protocol.DecodeBody(w, r, &in); err != nil {
			protocol.WriteError(w, err)
			return
		}
		f.mu.Lock()
		f.launches = append(f.launches, in)
		f.mu.Unlock()
		protocol.WriteJSON(w, http.StatusCreated, protocol.LabLaunchReply{Status: protocol.LabLaunched, LaunchID: in.LaunchID, LaneID: protocol.NewULID(), Created: true})
	})
	if !old {
		mux.HandleFunc("POST "+localapi.PathRelaunch, func(w http.ResponseWriter, r *http.Request) {
			var in protocol.LabRelaunch
			if err := protocol.DecodeBody(w, r, &in); err != nil {
				protocol.WriteError(w, err)
				return
			}
			f.mu.Lock()
			f.relaunches = append(f.relaunches, in)
			f.mu.Unlock()
			protocol.WriteJSON(w, http.StatusCreated, protocol.LabLaunchReply{Status: protocol.LabLaunched, LaunchID: in.LaunchID, LaneID: protocol.NewULID(),
				Handle: in.LaneID, Generation: 2, State: "pending", Created: true})
		})
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

// atc launch builds the typed options from --add-dir and --codex-config, and refuses bad ones before it asks.
func TestLabLaunchOptionFlags(t *testing.T) {
	f := startRelaunchLabd(t, false)
	status, stdout, stderr := atc("launch", "-machine", "beta", "-provider", "codex", "--add-dir", "/srv/a", "--add-dir", "/srv/b",
		"--codex-config", "project_root_markers=.git,go.mod", "Fix it.")
	if status != exitOK || !strings.HasPrefix(stdout, "launched lane:") {
		t.Fatalf("atc launch = %d %q %q", status, stdout, stderr)
	}
	f.mu.Lock()
	got := f.launches[0]
	f.mu.Unlock()
	if len(got.AddDirs) != 2 || got.AddDirs[1] != "/srv/b" ||
		protocol.CodexConfigArguments(got.CodexConfig)[1] != `project_root_markers=[".git","go.mod"]` {
		t.Errorf("atcd got %+v", got)
	}
	for name, args := range map[string][]string{
		"a refused key":             {"--codex-config", "sandbox_mode=danger-full-access"},
		"a pair with no value":      {"--codex-config", "project_root_markers"},
		"codex_config for Claude":   {"--codex-config", "project_root_markers=.git", "-provider", "claude"},
		"a relative directory":      {"--add-dir", "src"},
		"a marker with a slash":     {"--codex-config", "project_root_markers=a/b"},
		"a directory with a dotdot": {"--add-dir", "/srv/../etc"},
	} {
		full := append([]string{"launch", "-machine", "beta", "-provider", "codex"}, args...)
		if status, _, stderr := atc(append(full, "x")...); status != exitUsage {
			t.Errorf("%s: %d %q", name, status, stderr)
		}
	}
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_launch","arguments":{"machine":"beta","provider":"codex","prompt":"x","codex_config":{"approval_policy":"never"}}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_launch","arguments":{"machine":"beta","provider":"codex","prompt":"x","add_dirs":["/"],"codex_config":{"project_root_markers":[".git"]}}}}`)
	if text, isError := toolText(t, answers[0]); !isError || !strings.Contains(text, "approval_policy") {
		t.Errorf("atc_launch with a refused key = %v %q", isError, text)
	}
	if _, isError := toolText(t, answers[1]); isError {
		t.Error("atc_launch with options did not reach atcd")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.launches) != 2 {
		t.Errorf("launches that reached atcd: %d, want the two good ones", len(f.launches))
	}
}

// atc relaunch and atc_relaunch send the session, resume and the prompt, and an atcd without the route says to
// upgrade it.
func TestLabRelaunchAndTheTool(t *testing.T) {
	f := startRelaunchLabd(t, false)
	status, stdout, stderr := atc("relaunch", "--resume", "codeatc-worker-3")
	if status != exitOK || !strings.HasPrefix(stdout, "relaunched codeatc-worker-3 (lane:") || !strings.Contains(stdout, "generation 2") {
		t.Fatalf("atc relaunch = %d %q %q", status, stdout, stderr)
	}
	if status, _, stderr := atc("relaunch", "lane:"+protocol.NewULID(), "carry", "on"); status != exitOK {
		t.Fatalf("atc relaunch with a prompt = %d %q", status, stderr)
	}
	if status, _, _ := atc("relaunch"); status != exitUsage {
		t.Errorf("atc relaunch with no session = %d", status)
	}
	if status, _, _ := atc("relaunch", "--launch-id", "nope", "w-1"); status != exitUsage {
		t.Errorf("a bad launch ID = %d", status)
	}
	answers := mcpRun(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atc_relaunch","arguments":{"lane_id":"handle:codeatc-worker-4","resume":true,"prompt":""}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"atc_relaunch","arguments":{"lane_id":""}}}`)
	if text, isError := toolText(t, answers[0]); isError || !strings.HasPrefix(text, "relaunched codeatc-worker-4") {
		t.Errorf("atc_relaunch = %v %q", isError, text)
	}
	if _, isError := toolText(t, answers[1]); !isError {
		t.Error("atc_relaunch with no lane passed")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.relaunches) != 3 || !f.relaunches[0].Resume || f.relaunches[0].Prompt != nil || f.relaunches[0].LaneID != "codeatc-worker-3" ||
		f.relaunches[1].Prompt == nil || *f.relaunches[1].Prompt != "carry on" || f.relaunches[1].Resume ||
		f.relaunches[2].LaneID != "codeatc-worker-4" || f.relaunches[2].Prompt == nil || *f.relaunches[2].Prompt != "" ||
		!protocol.ValidULID(f.relaunches[0].LaunchID) {
		t.Errorf("atcd got %+v", f.relaunches)
	}
}

func TestLabRelaunchAgainstAnOlderLabd(t *testing.T) {
	startRelaunchLabd(t, true)
	status, _, stderr := atc("relaunch", "w-1")
	if status != exitFailure || !strings.Contains(stderr, "upgrade atcd") {
		t.Errorf("atc relaunch = %d %q", status, stderr)
	}
}
