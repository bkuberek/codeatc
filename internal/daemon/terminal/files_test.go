package terminal_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/terminal"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestQuotePathTypesAPathAsAShellReadsIt(t *testing.T) {
	for in, want := range map[string]string{
		"/home/user/.local/state/atcd/uploads/01JG/shot.png": "/home/user/.local/state/atcd/uploads/01JG/shot.png",
		"/tmp/a_b-c+d=e@f%g:h,i.txt":                         "/tmp/a_b-c+d=e@f%g:h,i.txt",
		"/tmp/my shot.png":                                   "'/tmp/my shot.png'",
		"/tmp/it's.png":                                      `'/tmp/it'\''s.png'`,
		"/tmp/$(rm -rf).png":                                 "'/tmp/$(rm -rf).png'",
		"/tmp/фото.png":                                      "'/tmp/фото.png'",
	} {
		if got := terminal.QuotePath(in); got != want {
			t.Errorf("QuotePath(%q) = %q, want %q", in, got, want)
		}
	}
	if got := terminal.TypedPaths([]string{"/a/x.png", "/a/y z.md"}); got != "/a/x.png '/a/y z.md' " {
		t.Errorf("TypedPaths = %q", got)
	}
}

// file is a file the stand-in console serves, as a delivery names it.
func file(r *rig, name string, data []byte) protocol.Attachment {
	sum := sha256.Sum256(data)
	media, _ := protocol.MediaTypeOf(data, name)
	a := protocol.Attachment{ID: protocol.NewULID(), Filename: name, MediaType: media, SizeBytes: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
	r.host.serve(a.ID, data)
	return a
}

var png = append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), bytes.Repeat([]byte{7}, 64)...)

// A file delivery to a machine terminal: atcd fetches the files into uploads/<delivery id>/, privately, types their
// paths at the shell's prompt without Enter, and reports it once with no name in the event (terminal.md, "Files from
// the browser").
func TestAFileDeliveryIsFetchedAndItsPathsTypedAtThePrompt(t *testing.T) {
	r, _ := shellRigWith(t, terminal.Timing{FilesRetry: 10 * time.Millisecond})
	item := shellItem()
	r.apply(protocol.DesiredState{Terminals: []protocol.TerminalItem{item}})
	opened := decode[protocol.TerminalOpened](t, r.waitEvent(protocol.EventTerminalOpened, 1))
	name, _, _ := strings.Cut(opened.TmuxTarget, ":")
	waitFor(t, "login", func() bool { return r.screenHas(name, "ready-testbox-") })

	shot, notes := file(r, "shot.png", png), file(r, "my notes.md", []byte("# Notes\n"))
	same := file(r, "shot.png", png[:40])
	delivery := protocol.FileDeliveryItem{DeliveryID: protocol.NewULID(), TerminalID: item.TerminalID, TmuxConsole: true,
		TmuxSocket: "codeatc", Files: []protocol.Attachment{shot, notes, same}, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	r.apply(protocol.DesiredState{FileDeliveries: []protocol.FileDeliveryItem{delivery}})
	ev := r.waitEvent(protocol.EventTerminalFilesDelivered, 1)
	got := decode[protocol.TerminalFilesDelivered](t, ev)
	if got.DeliveryID != delivery.DeliveryID || got.TerminalID != item.TerminalID || got.FileCount != 3 ||
		got.TotalBytes != shot.SizeBytes+notes.SizeBytes+same.SizeBytes || ev.LaneID != "" {
		t.Errorf("delivered = %+v (lane %q)", got, ev.LaneID)
	}
	if strings.Contains(string(ev.Data), "shot") || strings.Contains(string(ev.Data), "uploads") {
		t.Errorf("the event names a file: %s", ev.Data)
	}
	dir := filepath.Join(r.state, "uploads", delivery.DeliveryID)
	want := []string{filepath.Join(dir, "shot.png"), filepath.Join(dir, "my notes.md"), filepath.Join(dir, "2-shot.png")}
	for i, data := range [][]byte{png, []byte("# Notes\n"), png[:40]} {
		info, err := os.Stat(want[i])
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", want[i], info, err)
		}
		if b, _ := os.ReadFile(want[i]); !bytes.Equal(b, data) {
			t.Errorf("%s holds other bytes", want[i])
		}
	}
	for _, d := range []string{dir, filepath.Dir(dir)} {
		if info, err := os.Stat(d); err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v %v", d, info, err)
		}
	}
	// The paths sit at the prompt, typed and not run: the shell has not answered them.
	typed := want[0] + " '" + want[1] + "' " + want[2] + " "
	// The pane wraps a long line: the screen is read with its lines joined.
	ok := false
	for deadline := time.Now().Add(5 * time.Second); !ok && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		screen, _ := r.console.Capture(t.Context(), name)
		ok = strings.Contains(strings.ReplaceAll(screen, "\n", ""), strings.TrimSpace(typed))
	}
	if !ok {
		screen, _ := r.console.Capture(t.Context(), name)
		t.Fatalf("the screen does not show %q:\n%s", typed, screen)
	}
	time.Sleep(300 * time.Millisecond)
	if r.screenHas(name, "not found") || r.screenHas(name, "Permission denied") {
		t.Fatal("the shell ran the typed paths: Enter was pressed")
	}
	if r.host.outcome("files:"+delivery.DeliveryID) != "delivered" {
		t.Errorf("journal = %q", r.host.outcome("files:"+delivery.DeliveryID))
	}

	// Applied once: the same snapshot again fetches and types nothing.
	r.apply(protocol.DesiredState{FileDeliveries: []protocol.FileDeliveryItem{delivery}})
	time.Sleep(200 * time.Millisecond)
	if n := len(r.events.ofType(protocol.EventTerminalFilesDelivered)); n != 1 || r.host.fetched(shot.ID) != 1 {
		t.Errorf("a repeat: %d events, %d fetches", n, r.host.fetched(shot.ID))
	}
}

// What stops a delivery: its time passed, a file the console does not answer (after the tries), a file whose bytes
// are not the ones named, and a pane that is gone. Each is reported once with its code.
func TestAFileDeliveryFailsWithItsCode(t *testing.T) {
	r, _ := shellRigWith(t, terminal.Timing{FilesRetry: 5 * time.Millisecond})
	item := shellItem()
	r.apply(protocol.DesiredState{Terminals: []protocol.TerminalItem{item}})
	r.waitEvent(protocol.EventTerminalOpened, 1)
	good := file(r, "a.png", png)
	missing := good
	missing.ID = protocol.NewULID()
	corrupt := file(r, "b.png", png)
	corrupt.SHA256 = strings.Repeat("0", 64)
	cases := []struct {
		code  string
		item  protocol.FileDeliveryItem
		tries int
	}{
		{protocol.DeliveryExpired, protocol.FileDeliveryItem{TerminalID: item.TerminalID, Files: []protocol.Attachment{good}, ExpiresAt: 1}, 0},
		{protocol.DeliveryFetchFailed, protocol.FileDeliveryItem{TerminalID: item.TerminalID, Files: []protocol.Attachment{missing}}, 5},
		{protocol.DeliveryFetchFailed, protocol.FileDeliveryItem{TerminalID: item.TerminalID, Files: []protocol.Attachment{corrupt}}, 5},
		{protocol.DeliveryNoPane, protocol.FileDeliveryItem{TerminalID: protocol.NewULID(), Files: []protocol.Attachment{good}}, -1},
	}
	for i, c := range cases {
		c.item.DeliveryID, c.item.TmuxConsole, c.item.TmuxSocket = protocol.NewULID(), true, "codeatc"
		if c.item.ExpiresAt == 0 {
			c.item.ExpiresAt = time.Now().Add(time.Minute).UnixMilli()
		}
		r.apply(protocol.DesiredState{FileDeliveries: []protocol.FileDeliveryItem{c.item}})
		got := decode[protocol.TerminalFilesFailed](t, r.waitEvent(protocol.EventTerminalFilesFailed, i+1))
		if got.DeliveryID != c.item.DeliveryID || got.Code != c.code || strings.Contains(got.Detail, "/") {
			t.Errorf("case %d: %+v, want %s", i, got, c.code)
		}
		if c.tries >= 0 && r.host.fetched(c.item.Files[0].ID) != c.tries && c.item.Files[0].ID != good.ID {
			t.Errorf("case %d: fetched %d times, want %d", i, r.host.fetched(c.item.Files[0].ID), c.tries)
		}
	}
}

// A file delivery to a session's pane: the managed session is found by its lane, and its CLI reads the paths at its
// prompt as typed, not submitted.
func TestAFileDeliveryTypesIntoASessionsPane(t *testing.T) {
	r := newRig(t, fastStart())
	item := r.launchItem(r.newRepo("demo"))
	r.applyLaunch(item)
	started := decode[protocol.LaunchStarted](t, r.waitEvent(protocol.EventSessionLaunchStarted, 1))
	waitFor(t, "the CLI", func() bool { return r.screenHas(session(item.LaneID), "fake claude ready") })
	shot := file(r, "shot.png", png)
	delivery := protocol.FileDeliveryItem{DeliveryID: protocol.NewULID(), LaneID: item.LaneID, Generation: 1, TmuxConsole: true,
		TmuxSocket: started.TmuxSocket, TmuxTarget: started.TmuxTarget, Files: []protocol.Attachment{shot},
		ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	r.apply(protocol.DesiredState{FileDeliveries: []protocol.FileDeliveryItem{delivery}})
	ev := r.waitEvent(protocol.EventTerminalFilesDelivered, 1)
	if string(ev.LaneID) != item.LaneID || ev.Generation != 1 {
		t.Errorf("the event's lane = %q %d", ev.LaneID, ev.Generation)
	}
	path := filepath.Join(r.state, "uploads", delivery.DeliveryID, "shot.png")
	waitFor(t, "the path at the CLI's prompt", func() bool { return r.screenHas(session(item.LaneID), path) })
	if r.screenHas(session(item.LaneID), "echo: "+path) {
		t.Error("the CLI read the path as a submitted line: Enter was pressed")
	}
}
