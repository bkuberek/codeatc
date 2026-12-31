package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestTheKeptDetailIsRedactedBeforeItIsCut(t *testing.T) {
	token := "ghp_" + strings.Repeat("a", 36)
	// The token starts a few bytes before the limit: cut first, it would leave a prefix no pattern matches.
	text := strings.Repeat("x", stderrLimit-8) + " " + token + " and more"
	got := keptDetail(text)
	if strings.Contains(got, "ghp_") {
		t.Errorf("the detail keeps the start of the credential: ...%q", got[len(got)-24:])
	}
	if len(got) > stderrLimit {
		t.Errorf("the detail is %d bytes", len(got))
	}
	if got := keptDetail("a short note"); got != "a short note" {
		t.Errorf("keptDetail changed a plain text to %q", got)
	}
}

// rootHost is a host whose worktree root the owner changed.
type rootHost struct {
	daemon.HandlerHost
	root string
}

func (h rootHost) WorktreeRoot() string { return h.root }

func TestTheWorktreeRootGate(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "development", ".worktrees")
	oldRoot := filepath.Join(home, "old-root")
	sibling := root + "-sibling"
	outside := filepath.Join(home, "elsewhere")
	// The gate looks at worktrees that exist: each path below is a directory.
	for _, dir := range []string{
		filepath.Join(root, "demo", "repo", "lane"), filepath.Join(oldRoot, "demo", "lane"),
		filepath.Join(sibling, "lane"), filepath.Join(outside, "lane"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A link below the root to a directory outside it, and a link outside the root to a directory below it.
	escape := filepath.Join(root, "demo", "escape")
	if err := os.Symlink(outside, escape); err != nil {
		t.Fatal(err)
	}
	inward := filepath.Join(home, "inward")
	if err := os.Symlink(filepath.Join(root, "demo"), inward); err != nil {
		t.Fatal(err)
	}

	h := &Handler{cfg: Config{Home: home}}
	cases := []struct {
		name string
		path string
		want bool
	}{
		{"a lane below the root", filepath.Join(root, "demo", "repo", "lane"), true},
		{"the root itself", root, false},
		{"the home", home, false},
		{"a sibling that starts with the root's name", filepath.Join(sibling, "lane"), false},
		{"a path that climbs out of the root", root + "/demo/../../elsewhere/lane", false},
		{"a link below the root to a directory outside it", filepath.Join(escape, "lane"), false},
		{"a link outside the root to a directory below it", filepath.Join(inward, "repo", "lane"), true},
		{"a lane of another root", filepath.Join(oldRoot, "demo", "lane"), false},
		{"a path that is not there", filepath.Join(root, "demo", "repo", "gone"), false},
	}
	for _, tc := range cases {
		if got := h.ownedWorktreePath(tc.path); got != tc.want {
			t.Errorf("%s: ownedWorktreePath(%q) = %v, want %v", tc.name, tc.path, got, tc.want)
		}
	}

	// The owner moves the root: the lanes of the old one are no longer under it.
	h.host = rootHost{root: oldRoot}
	if !h.ownedWorktreePath(filepath.Join(oldRoot, "demo", "lane")) || h.ownedWorktreePath(filepath.Join(root, "demo", "repo", "lane")) {
		t.Error("after the root changed, the old root still counts")
	}
}

func TestOneLockForEachWorktreePath(t *testing.T) {
	dir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Fatal(err)
	}
	h := &Handler{}
	path := filepath.Join(dir, "lane")

	// Holders of one path take turns, whatever the spelling of its directory: a count that each reads, yields on and
	// writes back loses updates, and trips the race detector, unless the lock keeps them apart.
	const holders = 8
	count := 0
	var wg sync.WaitGroup
	for i := range holders {
		spelling := path
		if i%2 == 1 {
			spelling = filepath.Join(alias, "lane")
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock := h.lockWorktreePath(spelling)
			defer unlock()
			seen := count
			runtime.Gosched()
			count = seen + 1
		}()
	}
	wg.Wait()
	if count != holders {
		t.Errorf("%d of %d holders counted: they overlapped", count, holders)
	}

	// Another path does not wait for the first, and no lock is kept once all are given back.
	unlock := h.lockWorktreePath(path)
	other := h.lockWorktreePath(filepath.Join(dir, "other"))
	other()
	unlock()
	if n := len(h.worktreePaths.held); n != 0 {
		t.Errorf("%d locks are kept after every holder let go", n)
	}
}

func TestAnAddFailureNamesAnEndedLaneOfThisAtcdAndNoOther(t *testing.T) {
	const (
		self  = "01J00000000000000000000001"
		other = "01J00000000000000000000002"
	)
	held := func(path string) error {
		return &gitError{args: []string{"worktree"}, detail: fmt.Sprintf("Preparing worktree (checking out 'lab/x')\nfatal: 'lab/x' is already checked out at '%s'", path)}
	}
	cases := []struct {
		name    string
		err     error
		entries []entry
		ended   string // the lane the failure must name, or "" for Git's own error
	}{
		{"an ended lane holds it", held("/w/other"), []entry{{LaneID: other, State: stateClosed, Worktree: worktreeKept, WorktreePath: "/w/other"}}, other},
		{"a dead lane holds it", held("/w/other"), []entry{{LaneID: other, State: stateDead, Worktree: worktreePresent, WorktreePath: "/w/other"}}, other},
		{"a path with a quote and a space", held("/w/it's here"), []entry{{LaneID: other, State: stateClosed, Worktree: worktreeKept, WorktreePath: "/w/it's here"}}, other},
		{"newer Git words the same line differently",
			&gitError{args: []string{"worktree"}, detail: "fatal: 'lab/x' is already used by worktree at '/w/other'"},
			[]entry{{LaneID: other, State: stateClosed, Worktree: worktreeKept, WorktreePath: "/w/other"}}, other},
		{"the lane being launched never blocks itself", held("/w/self"), []entry{{LaneID: self, State: stateClosed, Worktree: worktreeKept, WorktreePath: "/w/self"}}, ""},
		{"a live lane holds it", held("/w/other"), []entry{{LaneID: other, State: stateLive, Worktree: worktreePresent, WorktreePath: "/w/other"}}, ""},
		{"the ledger has no worktree for the lane", held("/w/other"), []entry{{LaneID: other, State: stateClosed, WorktreePath: "/w/other"}}, ""},
		{"no lane has that path", held("/w/unknown"), []entry{{LaneID: other, State: stateClosed, Worktree: worktreeKept, WorktreePath: "/w/other"}}, ""},
		{"another kind of Git failure", &gitError{args: []string{"worktree"}, detail: "fatal: invalid reference: lab/x"},
			[]entry{{LaneID: other, State: stateClosed, Worktree: worktreeKept, WorktreePath: "/w/other"}}, ""},
		{"not a Git failure", fmt.Errorf("it did not finish"), []entry{{LaneID: other, State: stateClosed, Worktree: worktreeKept, WorktreePath: "/w/other"}}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := &ledger{entries: map[string]*entry{}}
			for _, e := range tc.entries {
				l.entries[e.LaneID] = &e
			}
			h := &Handler{ledger: l}
			item := protocol.LaunchItem{LaneID: self, Worktree: &protocol.WorktreeSpec{Path: "/w/self", Branch: "lab/x"}}
			failed := h.addFailure(item, tc.err)
			if failed.code != protocol.LaunchWorktreeFailed {
				t.Errorf("code = %s", failed.code)
			}
			if tc.ended == "" {
				if want := tc.err.Error(); !strings.Contains(failed.detail, want) || strings.Contains(failed.detail, "ended lane") {
					t.Errorf("detail = %q, want Git's own %q", failed.detail, want)
				}
				return
			}
			for _, want := range []string{tc.ended, "ended lane", "git worktree remove", "git worktree prune"} {
				if !strings.Contains(failed.detail, want) {
					t.Errorf("detail %q does not hold %q", failed.detail, want)
				}
			}
		})
	}
}

func TestLsofHoldersNamesTheProcessesInsideTheWorktree(t *testing.T) {
	out := "p40\ncsleep\nn/home/user/development/.worktrees/example/repo/L1\n" +
		"p12\nctmux\nn/home/user/development/.worktrees/example/repo/L1/internal/tmux\n" +
		"p13\nczsh\nn/home/user/development/.worktrees/example/repo/L10\n" +
		"p14\ncnode\nn/home/user\n"
	want := "/home/user/development/.worktrees/example/repo/L1"
	inside := func(cwd string) bool { return cwd == want || strings.HasPrefix(cwd, want+"/") }
	got := lsofHolders(out, inside)
	if len(got) != 2 || got[0] != (cwdHolder{pid: 12, command: "tmux"}) || got[1] != (cwdHolder{pid: 40, command: "sleep"}) {
		t.Errorf("holders = %+v", got)
	}
}

func TestInUseDetailNamesAtMostFiveProcesses(t *testing.T) {
	if got, want := inUseDetail([]cwdHolder{{pid: 1340, command: "tmux"}}), "a process has its working directory in the worktree: tmux (pid 1340)"; got != want {
		t.Errorf("detail = %q, want %q", got, want)
	}
	var many []cwdHolder
	for pid := 1; pid <= 7; pid++ {
		many = append(many, cwdHolder{pid: pid, command: "sleep"})
	}
	many[0].command = ""
	want := "processes have their working directory in the worktree: a process (pid 1), sleep (pid 2), sleep (pid 3), sleep (pid 4), sleep (pid 5), and 2 more"
	if got := inUseDetail(many); got != want {
		t.Errorf("detail = %q, want %q", got, want)
	}
}
