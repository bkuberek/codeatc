package work

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// bdBinary finds a real bd: ATC_TEST_BD, else bd on the PATH, through mise's shim when it is one, so the test can run
// it with a disposable HOME.
func bdBinary(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("ATC_TEST_BD"); p != "" {
		return p
	}
	p, err := exec.LookPath("bd")
	if err != nil {
		t.Skip("bd is not installed: set ATC_TEST_BD to run the Beads tests")
	}
	if strings.Contains(p, filepath.Join("mise", "shims")) {
		out, err := exec.Command("mise", "which", "bd").Output()
		if err != nil {
			t.Skipf("bd is a mise shim that mise cannot resolve: %v", err)
		}
		p = strings.TrimSpace(string(out))
	}
	return p
}

// beadsWorld is a disposable Beads database in a scratch Git checkout, with its own HOME, never a real project's.
type beadsWorld struct {
	t        *testing.T
	bin      string
	checkout string
	env      []string
}

func newBeadsWorld(t *testing.T) *beadsWorld {
	t.Helper()
	bin := bdBinary(t)
	home := t.TempDir()
	checkout := filepath.Join(home, "demo")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "DO_NOT_TRACK=1", "BD_NON_INTERACTIVE=1",
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com"}
	w := &beadsWorld{t: t, bin: bin, checkout: checkout, env: env}
	w.run("git", "init", "-q")
	w.run("git", "config", "user.name", "Test")
	w.run("git", "config", "user.email", "test@example.com")
	w.bd("init", "--prefix", "tst", "-q")
	return w
}

func (w *beadsWorld) run(name string, args ...string) string {
	w.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env = w.checkout, w.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

func (w *beadsWorld) bd(args ...string) string {
	w.t.Helper()
	return w.run(w.bin, args...)
}

// create makes an issue and answers its ID.
func (w *beadsWorld) create(args ...string) string {
	w.t.Helper()
	var issue struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(w.bd(append([]string{"create", "--json"}, args...)...)), &issue); err != nil || issue.ID == "" {
		w.t.Fatalf("create %v: %v", args, err)
	}
	return issue.ID
}

func (w *beadsWorld) reader() Reader {
	w.t.Helper()
	r, err := NewReader(protocol.WorkRead{Kind: protocol.TrackerBeads, Ref: protocol.BeadsOwnDatabase, CheckoutPath: w.checkout},
		Env{BdPath: func() (string, bool) { return w.bin, true }, Environ: w.env})
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

// A real Beads database: the states, a claim under BEADS_ACTOR, dependencies, a parent, a canceled close, ready, and
// one issue's body. Read-only: bd refuses a write under --readonly.
func TestBeadsReadsARealDatabase(t *testing.T) {
	w := newBeadsWorld(t)
	first := w.create("First task", "-p", "1", "-t", "feature", "--labels", "ui")
	second := w.create("Second task", "-p", "2", "--description", "Body **markdown**")
	w.bd("dep", "add", second, first)
	w.env = append(w.env, "BEADS_ACTOR=demo-worker-1")
	w.bd("update", first, "--claim")
	w.env = w.env[:len(w.env)-1]
	child := w.create("Child", "--parent", first)
	dropped := w.create("Dropped")
	w.bd("close", dropped, "--reason", "won't fix")
	finished := w.create("Finished")
	w.bd("close", finished, "--reason", "PR #4")
	deferred := w.create("Later")
	w.bd("update", deferred, "--status", "deferred")

	r := w.reader()
	snap, err := r.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	frame := snap.frame(time.Now().UnixMilli())
	if err := frame.Validate(); err != nil {
		t.Fatal(err)
	}
	items := map[string]protocol.WorkItem{}
	for _, it := range frame.Items {
		items[it.ID] = it
	}
	if len(items) != 6 {
		t.Fatalf("items = %+v", frame.Items)
	}
	check := func(id, state, label string, ready bool) protocol.WorkItem {
		t.Helper()
		it := items[id]
		if it.State != state || it.StateLabel != label || it.Ready != ready {
			t.Errorf("%s = %+v, want %s (%s), ready %v", id, it, state, label, ready)
		}
		return it
	}
	claimed := check(first, protocol.WorkInProgress, "in_progress", false)
	if claimed.Assignee != "demo-worker-1" || claimed.Priority == nil || *claimed.Priority != 1 || claimed.Type != "feature" || !slices.Equal(claimed.Labels, []string{"ui"}) {
		t.Errorf("the claimed issue = %+v", claimed)
	}
	if it := check(second, protocol.WorkTodo, "open", false); !slices.Equal(it.BlockedBy, []string{first}) {
		t.Errorf("blocked by = %v", it.BlockedBy)
	}
	if it := check(child, protocol.WorkTodo, "open", true); it.Parent != first {
		t.Errorf("parent = %q", it.Parent)
	}
	check(dropped, protocol.WorkCanceled, "closed", false)
	if it := check(finished, protocol.WorkDone, "closed", false); it.ClosedAt == 0 {
		t.Error("closed_at is missing")
	}
	check(deferred, protocol.WorkBacklog, "deferred", false)

	item, err := r.Item(t.Context(), second)
	if err != nil || !strings.Contains(item.Body, "Body **markdown**") || !slices.Equal(item.BlockedBy, []string{first}) {
		t.Errorf("item = %+v, %v", item, err)
	}
	if _, err := r.Item(t.Context(), "tst-none"); err == nil || !strings.Contains(err.Error(), protocol.CodeNotFound) {
		t.Errorf("an unknown issue = %v", err)
	}

	// --readonly refuses a write in this bd.
	cmd := exec.Command(w.bin, "--readonly", "update", second, "--claim")
	cmd.Dir, cmd.Env = w.checkout, w.env
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "read-only") {
		t.Errorf("bd --readonly wrote: %v %s", err, out)
	}
}

func TestBeadsWithoutADatabase(t *testing.T) {
	bin := bdBinary(t)
	home := t.TempDir()
	r, err := NewReader(protocol.WorkRead{Kind: protocol.TrackerBeads, Ref: protocol.BeadsOwnDatabase, CheckoutPath: home},
		Env{BdPath: func() (string, bool) { return bin, true }, Environ: []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot(t.Context()); err == nil || !strings.Contains(err.Error(), protocol.WorkErrDatabaseNotFound) {
		t.Errorf("no database = %v", err)
	}
	if _, err := NewReader(protocol.WorkRead{Kind: protocol.TrackerBeads, Ref: ".beads", CheckoutPath: home},
		Env{BdPath: func() (string, bool) { return "", false }}); err == nil || !strings.Contains(err.Error(), protocol.WorkErrBdMissing) {
		t.Errorf("no bd = %v", err)
	}
}

// atcd runs bd with fixed argument vectors that start --readonly --json, in the checkout, with DO_NOT_TRACK=1 and
// without the caller's BEADS_ACTOR: a stand-in bd records how it was run.
func TestBeadsRunsAFixedReadOnlyCommand(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "calls")
	fake := filepath.Join(dir, "bd")
	script := "#!/bin/sh\n{ printf '%s\\n' \"$*\"; env | grep -E '^(DO_NOT_TRACK|BD_NON_INTERACTIVE|BEADS_ACTOR)='; pwd; echo ---; } >> " + record + "\necho '[]'\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	checkout := t.TempDir()
	r, err := NewReader(protocol.WorkRead{Kind: protocol.TrackerBeads, Ref: "widget", CheckoutPath: checkout},
		Env{BdPath: func() (string, bool) { return fake, true }, Environ: []string{"PATH=/usr/bin:/bin", "BEADS_ACTOR=owner", "DO_NOT_TRACK=0"},
			Now: func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSuffix(string(data), "---\n"), "---\n")
	want := []string{
		"--readonly --json -C " + checkout + " list --flat --brief --limit 2000",
		"--readonly --json -C " + checkout + " list --flat --brief --status closed --closed-after 2026-12-08 --limit 500",
		"--readonly --json -C " + checkout + " ready --limit 500",
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %q", calls)
	}
	for i, call := range calls {
		lines := strings.Split(strings.TrimSpace(call), "\n")
		if lines[0] != want[i] {
			t.Errorf("call %d = %q, want %q", i, lines[0], want[i])
		}
		if !slices.Contains(lines, "DO_NOT_TRACK=1") || !slices.Contains(lines, "BD_NON_INTERACTIVE=1") || slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "BEADS_ACTOR=") }) {
			t.Errorf("call %d's environment = %q", i, lines[1:])
		}
		if resolved, _ := filepath.EvalSymlinks(checkout); lines[len(lines)-1] != resolved && lines[len(lines)-1] != checkout {
			t.Errorf("call %d ran in %q", i, lines[len(lines)-1])
		}
	}
}

// work.md, "The work item": blocked_by lists only blockers that are not done or canceled, in the detail as in the
// snapshot. A stand-in bd answers `show` with recorded bd 1.3.4 JSON (each dependency is the issue it points at, with
// its status), so the test needs no real bd.
func TestBeadsDetailListsOnlyOpenBlockers(t *testing.T) {
	const second = `[{"id":"tst-2","title":"Second task","status":"open","issue_type":"task","dependencies":[
		{"id":"tst-1","title":"First task","status":"closed","close_reason":"PR #4","dependency_type":"blocks"}]}]`
	const third = `[{"id":"tst-3","title":"Third task","status":"open","issue_type":"task","dependencies":[
		{"id":"tst-1","status":"closed","close_reason":"PR #4","dependency_type":"blocks"},
		{"id":"tst-4","status":"closed","close_reason":"Won't fix","dependency_type":"blocks"},
		{"id":"tst-2","status":"open","dependency_type":"blocks"},
		{"id":"tst-5","status":"in_progress","dependency_type":"waits-for"},
		{"id":"tst-6","status":"open","dependency_type":"related"}]}]`
	dir := t.TempDir()
	fake := filepath.Join(dir, "bd")
	script := "#!/bin/sh\nfor last; do :; done\ncase \"$last\" in\ntst-2) cat <<'JSON'\n" + second + "\nJSON\n;;\ntst-3) cat <<'JSON'\n" + third + "\nJSON\n;;\n*) echo '[]';;\nesac\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := NewReader(protocol.WorkRead{Kind: protocol.TrackerBeads, Ref: protocol.BeadsOwnDatabase, CheckoutPath: t.TempDir()},
		Env{BdPath: func() (string, bool) { return fake, true }, Environ: []string{"PATH=/usr/bin:/bin"}})
	if err != nil {
		t.Fatal(err)
	}
	item, err := r.Item(t.Context(), "tst-2")
	if err != nil {
		t.Fatal(err)
	}
	if len(item.BlockedBy) != 0 {
		t.Errorf("detail of tst-2: blocked_by = %v, but tst-1 is closed", item.BlockedBy)
	}
	item, err = r.Item(t.Context(), "tst-3")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"tst-2", "tst-5"}; !slices.Equal(item.BlockedBy, want) {
		t.Errorf("detail of tst-3: blocked_by = %v, want %v (closed and canceled blockers left out)", item.BlockedBy, want)
	}
}
