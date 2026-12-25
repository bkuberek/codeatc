package work

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// headsReader augments cached tracker records with fresh, local-only Git facts.
// Serve serializes its reads and branch updates with the reader's other work.
type headsReader struct {
	Reader
	read     protocol.WorkRead
	branches []protocol.WorkBranch
}

func withHeads(r Reader, read protocol.WorkRead) Reader { return &headsReader{Reader: r, read: read} }

func (r *headsReader) setBranches(branches []protocol.WorkBranch) { r.branches = branches }

func (r *headsReader) Snapshot(ctx context.Context) (snapshot, error) {
	snap, err := r.Reader.Snapshot(ctx)
	if err == nil {
		r.heads(ctx, snap.items)
	}
	return snap, err
}

func (r *headsReader) Item(ctx context.Context, id string) (protocol.WorkItem, error) {
	item, err := r.Reader.Item(ctx, id)
	if err == nil {
		items := []protocol.WorkItem{item}
		r.heads(ctx, items)
		item = items[0]
	}
	return item, err
}

// boundedGitOutput refuses oversized ref lists rather than keeping partial facts.
type boundedGitOutput struct{ bytes.Buffer }

func (b *boundedGitOutput) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 1<<20 {
		return 0, io.ErrShortBuffer
	}
	return b.Buffer.Write(p)
}

func localGit(ctx context.Context, checkout string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-C", checkout}, args...)...)
	var out boundedGitOutput
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

func (r *headsReader) heads(ctx context.Context, items []protocol.WorkItem) {
	hints := map[string]protocol.WorkBranch{}
	for _, b := range r.branches {
		hints[b.ItemID] = b
	}
	repos := map[string]protocol.WorkRepository{}
	for _, repo := range r.read.Repositories {
		repos[repo.Slug] = repo
	}
	refs := map[string]map[string]string{}
	comparisons := map[string]int{}
	budget := 128
	ancestor := func(checkout, base, head string) int {
		key := checkout + "\x00" + base + "\x00" + head
		if result, known := comparisons[key]; known {
			return result
		}
		if budget == 0 {
			return -1
		}
		budget--
		_, err := localGit(ctx, checkout, "merge-base", "--is-ancestor", base, head)
		result := -1
		var exit *exec.ExitError
		if err == nil {
			result = 0
		} else if errors.As(err, &exit) && exit.ExitCode() == 1 {
			result = 1
		}
		comparisons[key] = result
		return result
	}
	for i := range items {
		item := &items[i]
		if item.Kind == protocol.WorkKindOwner {
			item.Head = nil
			continue
		}
		head := protocol.WorkHead{}
		if item.Head != nil {
			head = *item.Head
		}
		// Never carry verification from an earlier read or mutate the parse cache.
		head.Tip, head.BaseTip, head.Stale, head.Reason = "", "", false, ""
		hint := hints[item.ID]
		if head.Branch == "" {
			head.Branch = hint.Branch
		}
		repository := hint.Repository
		if repository == "" {
			repository = r.read.DefaultRepository
		}
		repo, ok := repos[repository]
		if !ok || head.Branch == "" && head.Commit == "" {
			continue
		}
		if head.Base == "" {
			head.Base = repo.DefaultBranch
		}
		rr, loaded := refs[repo.CheckoutPath]
		if !loaded {
			rr = map[string]string{}
			raw, err := localGit(ctx, repo.CheckoutPath, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/", "refs/remotes/origin/")
			if err == nil {
				for _, line := range strings.Split(raw, "\n") {
					ref, sha, found := strings.Cut(line, " ")
					if found && protocol.WorkCommitID(sha) {
						rr[ref] = sha
					}
				}
			}
			refs[repo.CheckoutPath] = rr
		}
		// Session branch tips must be local branches; base refs may use origin's local cache.
		head.Tip = rr["refs/heads/"+head.Branch]
		head.BaseTip = rr["refs/heads/"+head.Base]
		if head.BaseTip == "" {
			head.BaseTip = rr["refs/remotes/origin/"+head.Base]
		}
		if head.Source != "ledger" {
			head.Commit, head.Source = head.Tip, "branch"
		}
		label := protocol.NormalizeStateWord(item.StateLabel)
		review := label == "ready" || label == "approved" || label == "approved on condition"
		if review && head.Commit != "" {
			switch {
			case head.Tip != "" && !strings.HasPrefix(head.Tip, strings.ToLower(head.Commit)):
				head.Stale, head.Reason = true, "The branch tip no longer matches this head."
			case head.BaseTip != "":
				result := ancestor(repo.CheckoutPath, head.BaseTip, head.Commit)
				if result == 1 {
					head.Stale, head.Reason = true, "The base branch has commits outside this head."
					if head.Tip == "" && ancestor(repo.CheckoutPath, head.Commit, head.BaseTip) == 0 {
						head.Reason = "This head is already merged into the base branch; its branch is absent locally."
					}
				}
			}
		}
		if head.Commit != "" || head.Branch != "" {
			item.Head = &head
		}
	}
}
