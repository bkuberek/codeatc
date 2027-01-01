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

// progressLabd answers atc_progress on a real socket, and keeps what it was sent.
type progressLabd struct {
	mu     sync.Mutex
	bodies []protocol.ProgressBody
	fail   *protocol.Error
	old    bool
}

func startProgressLabd(t *testing.T) *progressLabd {
	t.Helper()
	paths := stateDir(t)
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	f := &progressLabd{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+localapi.PathProgress, func(w http.ResponseWriter, r *http.Request) {
		if f.old {
			http.NotFound(w, r)
			return
		}
		var body protocol.ProgressBody
		if err := protocol.DecodeBody(w, r, &body); err != nil {
			protocol.WriteError(w, err)
			return
		}
		f.mu.Lock()
		f.bodies = append(f.bodies, body)
		fail := f.fail
		f.mu.Unlock()
		if fail != nil {
			protocol.WriteError(w, fail)
			return
		}
		protocol.WriteJSON(w, http.StatusOK, protocol.ProgressReply{LaneID: protocol.NewULID(), Item: body.Item, State: body.State, Note: body.Note,
			Done: body.Done, Total: body.Total, Changed: true})
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return f
}

func TestProgressSaysWhatTheSessionWorksOn(t *testing.T) {
	f := startProgressLabd(t)
	status, stdout, stderr := atc("progress", "--item", "bd-42", "--state", "in_review", "PR", "#41", "open")
	if status != exitOK || stderr != "" || stdout != "bd-42: in review — PR #41 open\n" {
		t.Fatalf("status %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	if got := f.bodies[0]; got != (protocol.ProgressBody{Item: "bd-42", State: "in_review", Note: "PR #41 open"}) {
		t.Errorf("atcd got %+v", got)
	}
	// Steps come together, as whole numbers.
	status, stdout, stderr = atc("progress", "--done", "3", "--total", "7", "tests", "green")
	if status != exitOK || stderr != "" || stdout != "no item: no state (3 of 7) — tests green\n" {
		t.Fatalf("steps: status %d, stdout %q, stderr %q", status, stdout, stderr)
	}
	if got := f.bodies[1]; got.Done == nil || *got.Done != 3 || got.Total == nil || *got.Total != 7 || got.Note != "tests green" {
		t.Errorf("atcd got %+v", got)
	}
	// What is wrong never reaches atcd.
	for _, args := range [][]string{{"progress"}, {"progress", "--state", "todo"}, {"progress", strings.Repeat("x", 201)},
		{"progress", "--done", "3"}, {"progress", "--total", "3"}, {"progress", "--done", "4", "--total", "3"},
		{"progress", "--done", "x", "--total", "3"}, {"progress", "--done", "0", "--total", "0"}} {
		if status, _, stderr := atc(args...); status != exitUsage || !strings.Contains(stderr, "usage: atc progress") {
			t.Errorf("%v: status %d, stderr %q", args, status, stderr)
		}
	}
	if len(f.bodies) != 2 {
		t.Errorf("atcd got %d calls", len(f.bodies))
	}
	f.fail = protocol.NewError(protocol.CodeForbidden, "atc_progress reports a session's own work; the owner changes items in the tracker")
	if status, _, stderr := atc("progress", "note"); status != exitFailure || !strings.Contains(stderr, "own work") {
		t.Errorf("a refusal: status %d, stderr %q", status, stderr)
	}
	f.old = true
	if status, _, stderr := atc("progress", "note"); status != exitFailure || !strings.Contains(stderr, "older than atc progress") {
		t.Errorf("an older atcd: status %d, stderr %q", status, stderr)
	}
}

func TestProgressHelpNamesControlCharacters(t *testing.T) {
	status, stdout, _ := atc("progress", "--help")
	if status != exitOK || !strings.Contains(stdout, "no control character") {
		t.Errorf("atc progress --help = %d %q", status, stdout)
	}
}
