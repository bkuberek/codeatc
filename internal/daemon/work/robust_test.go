package work

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/daemon/work/files"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// writeTasks writes task files under dir/odd/tasks and returns a files reader of odd/tasks/*.md.
func writeTasks(t *testing.T, dir string, tasks map[string]string) Reader {
	t.Helper()
	root := filepath.Join(dir, "odd", "tasks")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range tasks {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reader, err := NewReader(protocol.WorkRead{Kind: protocol.TrackerFiles, Ref: "odd/tasks/*.md", CheckoutPath: dir},
		Env{Rules: attachpath.Rules{GOOS: runtime.GOOS}})
	if err != nil {
		t.Fatal(err)
	}
	return reader
}

// oddNames are task file names the wire refuses: a control character, and (where the file system allows it) a name
// that is no UTF-8.
func oddNames() []string {
	names := []string{"T2\x1b.md"}
	if runtime.GOOS == "linux" {
		names = append(names, "T3\xe9.md")
	}
	return names
}

// work.md, "The file reader": a match whose name the wire refuses is skipped like any refused match, so one stray
// file does not hide the project's other items.
func TestAFileNameTheWireRefusesIsSkipped(t *testing.T) {
	tasks := map[string]string{"T1.md": "# First\n\nStatus: ready\n"}
	for _, name := range oddNames() {
		tasks[name] = "# Odd\n\nStatus: todo\n"
	}
	reader := writeTasks(t, t.TempDir(), tasks)
	snap, err := reader.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.items) != 1 || snap.items[0].ID != "T1" {
		t.Fatalf("items = %+v, want T1 alone", snap.items)
	}
	if err := snap.frame(1).Validate(); err != nil {
		t.Fatalf("the snapshot does not validate: %v", err)
	}
}

// When nothing else was read, the refused name is the read's error, file_refused.
func TestOnlyARefusedFileNameIsFileRefused(t *testing.T) {
	reader := writeTasks(t, t.TempDir(), map[string]string{"T2\x1b.md": "# Odd\n"})
	_, err := reader.Snapshot(context.Background())
	if err == nil {
		t.Fatal("the read succeeded, want file_refused")
	}
	if code, message := codeOf(err); code != protocol.WorkErrFileRefused || !strings.Contains(message, "odd/tasks/") {
		t.Fatalf("error = %q %q, want file_refused naming the file", code, message)
	}
	if err := protocol.NewErrorFrame("", protocol.WorkErrFileRefused, errMessage(err)).Validate(); err != nil {
		t.Fatalf("the error frame does not validate: %v", err)
	}
}

func errMessage(err error) string {
	_, message := codeOf(err)
	return message
}

// One task file with a control character in its name must not keep the whole board from the console: atcd sends a
// snapshot without that item.
func TestARelaySendsTheBoardPastOneOddFileName(t *testing.T) {
	reader := writeTasks(t, t.TempDir(), map[string]string{
		"T1.md":     "# First\n\nStatus: ready\n",
		"T2\x1b.md": "# Second\n\nStatus: todo\n",
	})
	c := serveFor(t, reader, false)
	snap, ok := c.next(30 * time.Second).(protocol.WorkSnapshot)
	if !ok || len(snap.Items) != 1 || snap.Items[0].ID != "T1" {
		t.Fatalf("first frame = %#v, want a snapshot of T1", snap)
	}
}

// An item that does not validate is left out of the snapshot and counted in dropped; the rest arrive.
func TestARelayDropsAnItemThatDoesNotValidate(t *testing.T) {
	reader := &fakeReader{}
	bad := todo("B\x1b")
	long := todo("C")
	long.Title = strings.Repeat("x", protocol.MaxWorkTitle+1)
	reader.set([]protocol.WorkItem{todo("A"), bad, long}, nil)
	c := serveFor(t, reader, false)
	snap, ok := c.next(30 * time.Second).(protocol.WorkSnapshot)
	if !ok || len(snap.Items) != 1 || snap.Items[0].ID != "A" || snap.Dropped != 2 {
		t.Fatalf("first frame = %#v, want A with 2 dropped", snap)
	}

	// An item request whose item does not validate is answered with an error, not silence.
	c.send(protocol.NewItemRequest("r1", "C"))
	if e, ok := c.next(30 * time.Second).(protocol.ErrorFrame); !ok || e.ReqID != "r1" || e.Code != protocol.WorkErrParseFailed {
		t.Fatalf("item C = %#v, want parse_failed for r1", e)
	}
}

// badStatesReader answers a snapshot whose states do not validate, which dropping items cannot mend.
type badStatesReader struct{ fakeReader }

func (r *badStatesReader) Snapshot(ctx context.Context) (snapshot, error) {
	s, err := r.fakeReader.Snapshot(ctx)
	s.states = append(s.states, protocol.WorkStateSeen{Label: "odd", State: "nonsense"})
	return s, err
}

// A snapshot that still does not validate is a parse_failed error frame, so the console never waits on silence.
func TestARelaySendsParseFailedWhenTheSnapshotDoesNotValidate(t *testing.T) {
	reader := &badStatesReader{}
	reader.set([]protocol.WorkItem{todo("A")}, nil)
	c := serveFor(t, reader, false)
	if e, ok := c.next(30 * time.Second).(protocol.ErrorFrame); !ok || e.ReqID != "" || e.Code != protocol.WorkErrParseFailed {
		t.Fatalf("first frame = %#v, want parse_failed", e)
	}
}

// work.md, "The file reader": at most 8 MiB a read; more is too_many_files, on every read and not only on a cold
// cache. 33 files of 256 KiB are 8.25 MiB.
func TestTheByteBudgetHoldsOnEveryRead(t *testing.T) {
	tasks := map[string]string{}
	for i := range 33 {
		head := fmt.Sprintf("# T%02d\n\nStatus: todo\n\n", i)
		tasks[fmt.Sprintf("T%02d.md", i)] = head + strings.Repeat("x", files.MaxFileBytes-len(head))
	}
	reader := writeTasks(t, t.TempDir(), tasks)
	for read := 1; read <= 2; read++ {
		snap, err := reader.Snapshot(context.Background())
		code := ""
		if err != nil {
			code, _ = codeOf(err)
		}
		if code != protocol.WorkErrTooManyFiles {
			t.Errorf("read %d: code = %q, %d items; want too_many_files on every read over 8 MiB", read, code, len(snap.items))
		}
	}
}

// At exactly 8 MiB the read succeeds, again from the cache.
func TestTheByteBudgetAdmitsEightMiB(t *testing.T) {
	tasks := map[string]string{}
	for i := range 32 {
		head := fmt.Sprintf("# T%02d\n\nStatus: todo\n\n", i)
		tasks[fmt.Sprintf("T%02d.md", i)] = head + strings.Repeat("x", files.MaxFileBytes-len(head))
	}
	reader := writeTasks(t, t.TempDir(), tasks)
	for read := 1; read <= 2; read++ {
		snap, err := reader.Snapshot(context.Background())
		if err != nil || len(snap.items) != 32 {
			t.Fatalf("read %d: %d items, %v; want 32", read, len(snap.items), err)
		}
	}
}

// A task file refused by the path check, next to good ones, is counted in dropped and its first name reaches the
// log (work.md, "The file reader"), so the owner can find out what happened.
func TestARefusedTaskFileNextToGoodOnesIsCounted(t *testing.T) {
	reader := writeTasks(t, t.TempDir(), map[string]string{
		"T1.md":     "# First\n\nStatus: ready\n",
		"T2\x1b.md": "# Second\n\nStatus: todo\n",
	})
	snap, err := reader.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.items) != 1 || snap.dropped != 1 {
		t.Fatalf("items = %d, dropped = %d, want 1 and 1", len(snap.items), snap.dropped)
	}
	if first := snap.dropInvalid(); first == nil || !strings.Contains(first.Error(), "is refused") {
		t.Fatalf("the first drop = %v, want the refused name", first)
	}
	if snap.dropped != 1 {
		t.Fatalf("dropped = %d after dropInvalid, want 1", snap.dropped)
	}
}
