package work

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func fixtureGit(t *testing.T, checkout string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", checkout, "-c", "user.name=Example", "-c", "user.email=owner@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func headFixture(t *testing.T) (string, string, *headsReader) {
	t.Helper()
	checkout := t.TempDir()
	fixtureGit(t, checkout, "init", "-b", "main")
	fixtureGit(t, checkout, "commit", "--allow-empty", "-m", "Base")
	fixtureGit(t, checkout, "checkout", "-b", "task")
	fixtureGit(t, checkout, "commit", "--allow-empty", "-m", "Task")
	head := fixtureGit(t, checkout, "rev-parse", "HEAD")
	fixtureGit(t, checkout, "checkout", "main")
	ledger := "| ID | Title | State | Head |\n|---|---|---|---|\n| T1 | First task | approved | `task@" + head[:12] + "` |\n"
	if err := os.WriteFile(filepath.Join(checkout, "ledger.md"), []byte(ledger), 0o600); err != nil {
		t.Fatal(err)
	}
	read := protocol.WorkRead{Kind: "files", Ref: "ledger.md", Config: []byte(`{"layout":"table"}`), CheckoutPath: checkout,
		DefaultRepository: "demo", Repositories: []protocol.WorkRepository{{Slug: "demo", CheckoutPath: checkout, DefaultBranch: "main"}}}
	reader, err := NewReader(read, Env{Rules: attachpath.Rules{}})
	if err != nil {
		t.Fatal(err)
	}
	return checkout, head, reader.(*headsReader)
}

func snapshotHead(t *testing.T, reader *headsReader) protocol.WorkHead {
	t.Helper()
	snap, err := reader.Snapshot(t.Context())
	if err != nil || len(snap.items) != 1 || snap.items[0].Head == nil {
		t.Fatalf("snapshot=%+v err=%v", snap, err)
	}
	if err := snap.items[0].Validate(); err != nil {
		t.Fatal(err)
	}
	return *snap.items[0].Head
}

func TestLedgerHeadTracksBranchAndBaseWithoutTrackerEdits(t *testing.T) {
	checkout, commit, reader := headFixture(t)
	head := snapshotHead(t, reader)
	if head.Commit != commit[:12] || head.Source != "ledger" || head.Stale || head.Tip != commit || head.BaseTip == "" {
		t.Fatalf("fresh=%+v", head)
	}
	fixtureGit(t, checkout, "checkout", "task")
	fixtureGit(t, checkout, "commit", "--allow-empty", "-m", "Branch advanced")
	head = snapshotHead(t, reader)
	if !head.Stale || !strings.Contains(head.Reason, "branch tip") || head.Commit != commit[:12] {
		t.Fatalf("branch moved=%+v", head)
	}
	// Detail carries the same evidence as the snapshot.
	detail, err := reader.Item(t.Context(), "T1")
	if err != nil || detail.Head == nil || !detail.Head.Stale || detail.Body == "" {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	fixtureGit(t, checkout, "checkout", "main")
	fixtureGit(t, checkout, "branch", "-f", "task", commit)
	fixtureGit(t, checkout, "commit", "--allow-empty", "-m", "Base advanced")
	head = snapshotHead(t, reader)
	if !head.Stale || !strings.Contains(head.Reason, "base branch") || head.Tip != commit {
		t.Fatalf("base moved=%+v", head)
	}
	// Neither the cached parse nor the underlying ledger was rewritten.
	data, err := os.ReadFile(filepath.Join(checkout, "ledger.md"))
	if err != nil || !strings.Contains(string(data), commit[:12]) {
		t.Fatal("ledger changed", err)
	}
}

func TestSessionBranchHeadAndReviewStates(t *testing.T) {
	checkout, commit, reader := headFixture(t)
	for _, label := range []string{"ready", "approved", "approved on condition", "in progress", "in review", "done"} {
		t.Run(label, func(t *testing.T) {
			text := "| ID | Title | State |\n|---|---|---|\n| T1 | First task | " + label + " |\n"
			if err := os.WriteFile(filepath.Join(checkout, "ledger.md"), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			// Discard the file parse cache; Git facts never use that cache.
			reader.Reader.(*filesReader).cache = nil
			reader.setBranches([]protocol.WorkBranch{{ItemID: "T1", Branch: "task", Repository: "demo"}})
			head := snapshotHead(t, reader)
			if head.Commit != commit || head.Source != "branch" {
				t.Fatalf("fallback=%+v", head)
			}
			fixtureGit(t, checkout, "commit", "--allow-empty", "-m", "Advance base for "+label)
			head = snapshotHead(t, reader)
			want := label == "ready" || label == "approved" || label == "approved on condition"
			if head.Stale != want {
				t.Fatalf("head=%+v want stale=%v", head, want)
			}
		})
	}
}

func TestHeadMissingRefsAndMalformedValuesAreUnknown(t *testing.T) {
	checkout, _, reader := headFixture(t)
	fixtureGit(t, checkout, "branch", "-D", "task")
	head := snapshotHead(t, reader)
	if head.Tip != "" || head.Stale {
		t.Fatalf("missing refs=%+v", head)
	}
	for _, value := range []string{"main^{tree}", "--help", "$(touch unwanted)", "task@nope"} {
		rows := parseTable([]byte("| ID | State | Head |\n|---|---|---|\n| T1 | approved | "+value+" |\n"), protocol.TrackerColumns{}, fileStates)
		if len(rows) != 1 || rows[0].item.Head != nil {
			t.Fatalf("malformed %q: %+v", value, rows)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := localGit(ctx, checkout, "for-each-ref"); err == nil {
		t.Fatal("canceled Git read succeeded")
	}
}

func TestLedgerHeadWinsSessionHint(t *testing.T) {
	_, commit, reader := headFixture(t)
	reader.setBranches([]protocol.WorkBranch{{ItemID: "T1", Branch: "main", Repository: "demo"}})
	head := snapshotHead(t, reader)
	if head.Source != "ledger" || head.Commit != commit[:12] || head.Branch != "task" {
		t.Fatalf("precedence=%+v", head)
	}
}

func TestHeadUsesCachedOriginBaseWhenLocalBaseIsAbsent(t *testing.T) {
	checkout, _, reader := headFixture(t)
	base := fixtureGit(t, checkout, "rev-parse", "main")
	fixtureGit(t, checkout, "checkout", "task")
	fixtureGit(t, checkout, "update-ref", "refs/remotes/origin/main", base)
	fixtureGit(t, checkout, "branch", "-D", "main")
	head := snapshotHead(t, reader)
	if head.BaseTip != base || head.Stale {
		t.Fatalf("fallback base=%+v", head)
	}
	fixtureGit(t, checkout, "checkout", "-b", "next-base", base)
	fixtureGit(t, checkout, "commit", "--allow-empty", "-m", "New base")
	next := fixtureGit(t, checkout, "rev-parse", "HEAD")
	fixtureGit(t, checkout, "update-ref", "refs/remotes/origin/main", next)
	head = snapshotHead(t, reader)
	if head.BaseTip != next || !head.Stale {
		t.Fatalf("moved cached base=%+v", head)
	}
}

func TestNonGitCheckoutKeepsLedgerHeadWithoutVerification(t *testing.T) {
	checkout, commit, reader := headFixture(t)
	if err := os.Rename(filepath.Join(checkout, ".git"), filepath.Join(checkout, ".git-disabled")); err != nil {
		t.Fatal(err)
	}
	head := snapshotHead(t, reader)
	if head.Commit != commit[:12] || head.Tip != "" || head.BaseTip != "" || head.Stale {
		t.Fatalf("unknown=%+v", head)
	}
}

func TestMergedHeadWithDeletedBranchHasSpecificExplanation(t *testing.T) {
	checkout, commit, reader := headFixture(t)
	fixtureGit(t, checkout, "merge", "--ff-only", "task")
	fixtureGit(t, checkout, "commit", "--allow-empty", "-m", "Later base work")
	fixtureGit(t, checkout, "branch", "-d", "task")
	head := snapshotHead(t, reader)
	if !head.Stale || head.Tip != "" || head.Commit != commit[:12] || !strings.Contains(head.Reason, "already merged") || !strings.Contains(head.Reason, "absent locally") {
		t.Fatalf("head=%+v", head)
	}
}
