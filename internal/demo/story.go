package demo

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/demo/actor"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// story is the live story (demo.md, "Live story"): in each run the harbor coordinator plans, launches two workers,
// and asks a reviewer for one of them; the workers report progress and open pull requests; the reviewer answers;
// and the run ends with the run's sessions exiting. A run takes about RunLength, then the next starts after a pause.
// POST /story/restart on the director's socket ends the run and starts the next at once, so that a recording starts
// from the same point every time.
type story struct {
	mu      sync.Mutex
	run     int
	started time.Time
	cancel  context.CancelFunc
	lanes   []string // the sessions this run launched
	restart chan struct{}
	// begun is closed and replaced at the start of every run, for scripts that act once per run.
	begun chan struct{}
	// approvals holds the approval a run asked for, so that the next run asks again only when it was decided.
	approval string
	owner    *ownerClient
}

// RunLength is how long a run of the story lasts, and RunPause the pause before the next.
const (
	RunLength = 150 * time.Second
	RunPause  = 20 * time.Second
)

func newStory() *story {
	return &story{restart: make(chan struct{}, 1), begun: make(chan struct{})}
}

// begin starts a run and returns its context, which a restart cancels.
func (s *story) begin(parent context.Context) (context.Context, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithCancel(parent)
	s.run++
	s.started, s.cancel, s.lanes = time.Now(), cancel, nil
	close(s.begun)
	s.begun = make(chan struct{})
	return ctx, s.run
}

// runs returns a channel that is closed when the next run begins.
func (s *story) runs() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.begun
}

// add records a session the run launched, which the run's end stops.
func (s *story) add(lane string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lanes = append(s.lanes, lane)
}

// end ends the run's sessions and returns their lanes.
func (s *story) end() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		s.cancel()
	}
	lanes := s.lanes
	s.lanes = nil
	return lanes
}

// wantApproval says whether a new approval should be asked for: none was, or the last was decided.
func (s *story) wantApproval() bool {
	s.mu.Lock()
	id := s.approval
	s.mu.Unlock()
	if id == "" || s.owner == nil {
		return true
	}
	state, err := s.owner.approvalState(context.Background(), id)
	return err != nil || state != "pending"
}

func (d *director) restartStory(w http.ResponseWriter, _ *http.Request) {
	select {
	case d.story.restart <- struct{}{}:
	default:
	}
	reply(w, map[string]any{"restarting": true})
}

func (d *director) storyStatus(w http.ResponseWriter, _ *http.Request) {
	d.story.mu.Lock()
	defer d.story.mu.Unlock()
	reply(w, map[string]any{"run": d.story.run, "started_at": d.story.started.UnixMilli(), "lanes": d.story.lanes})
}

// harborCoordinator plays the story, run after run.
func harborCoordinator(p *play) {
	for p.alive() {
		ctx, _ := p.d.story.begin(p.ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			harborRun(&play{d: p.d, l: p.l, ctx: ctx})
		}()
		timer := time.NewTimer(RunLength)
		restarted := false
		select {
		case <-p.ctx.Done():
		case <-timer.C:
		case <-p.d.story.restart:
			restarted = true
		}
		timer.Stop()
		ended := p.d.story.end()
		for _, lane := range ended {
			p.d.push(lane, actor.Step{Op: actor.OpExit, Text: "\nSession ended by the coordinator."})
		}
		<-done
		// The next run launches the same items on the same branches: the run's worktrees go, as the owner removes them.
		p.d.removeWorktrees(p.ctx, ended)
		p.drain()
		if !p.alive() {
			return
		}
		if restarted {
			// A restart starts the next run at once, so that a recording starts at the run's first step.
			continue
		}
		pause := time.NewTimer(RunPause)
		select {
		case <-p.ctx.Done():
		case <-pause.C:
		case <-p.d.story.restart:
		}
		pause.Stop()
	}
}

// harborRun is one run of the story, as the harbor coordinator sees it.
func harborRun(p *play) {
	s := p.part()
	p.show(actor.Step{Op: actor.OpClear})
	p.user("Run the next cycle: pick the ready work in Beads and staff it.")
	if !p.work("Reading the backlog", 4*time.Second) {
		return
	}
	p.tool(shellTool(s, "bd ready --json | jq -r '.[] | [.id, .priority, .title] | @tsv'"),
		"hb-118\t1\tRate-limit the public order endpoints\nhb-119\t2\tPaginate GET /v1/orders with cursors\nhb-121\t3\tExport orders as CSV from the admin")
	if !p.work("Checking the fleet", 3*time.Second) {
		return
	}
	p.tool("atc_hosts", "vega    claude ✓ codex ✓   1/6 workers   load 0.41\natlas   claude ✓ codex ✓   2/8 workers   load 0.33\nkepler  claude ✓ codex ✓   2/2 workers   full")
	p.say("Plan for this cycle:\n  • hb-118 (P1) → Claude Code on vega, in a worktree\n  • hb-119 (P2) → Codex on atlas, in a worktree\n  • hb-121 waits: P3, and kepler is full.")
	lanes := map[string]string{}
	for _, w := range StoryWorkers {
		var reply protocol.LabLaunchReply
		err := p.call(actor.CallLaunch, protocol.LabLaunch{
			Machine: w.Machine, Provider: w.Provider, Project: w.Project, Stream: w.Stream, IssueRef: w.Issue, Model: w.Model,
			Prompt: "Work on " + w.Issue + ". Keep atc_progress current, open a PR when the tests pass, and message me when it is ready for review.",
		}, &reply)
		if err != nil {
			p.tool("atc_launch", "refused: "+err.Error())
			continue
		}
		p.tool("atc_launch("+w.Machine+", "+w.Provider+", "+w.Issue+")", "Launched "+reply.Handle+" on "+w.Machine)
		if reply.LaneID != "" {
			lanes[w.Issue] = reply.LaneID
			p.d.story.add(reply.LaneID)
			p.d.assign(reply.LaneID, w)
		}
		if !p.sleep(1500 * time.Millisecond) {
			return
		}
	}
	p.idle()
	// The first worker's message that its pull request is ready.
	if _, ok := p.input(70 * time.Second); !ok && !p.alive() {
		return
	}
	if !p.work("Reading the pull request", 4*time.Second) {
		return
	}
	p.tool(shellTool(s, "gh pr view 214 --json title,additions,deletions"), "{\"title\":\"Rate-limit the public order endpoints\",\"additions\":186,\"deletions\":12}")
	p.say("hb-118 is ready. Asking a reviewer of the other provider.")
	if lane := lanes["hb-118"]; lane != "" {
		var reply protocol.LabLaunchReply
		err := p.call(actor.CallLaunch, protocol.LabLaunch{
			Machine: "atlas", Provider: protocol.ProviderCodex, Project: "harbor", Role: "reviewer", ForLane: lane,
			Prompt: "Review PR #214 (hb-118): correctness of the token bucket, the 429 answer, and the tests.",
		}, &reply)
		if err == nil && reply.LaneID != "" {
			p.tool("atc_launch(reviewer, for "+reply.Handle+")", "Launched "+reply.Handle+" on atlas")
			p.d.story.add(reply.LaneID)
			p.d.assign(reply.LaneID, Session{Key: "story-reviewer", Project: "harbor", Part: PartReviewer, Machine: "atlas", Provider: "codex", Model: "gpt-5.5", Script: "story-reviewer"})
		} else if err != nil {
			p.tool("atc_launch(reviewer)", "refused: "+err.Error())
		}
	}
	p.idle()
	// The reviewer's verdict.
	if _, ok := p.input(60 * time.Second); !ok && !p.alive() {
		return
	}
	if !p.work("Merging", 4*time.Second) {
		return
	}
	p.tool(shellTool(s, "gh pr merge 214 --squash --delete-branch"), "✓ Squashed and merged pull request #214 (Rate-limit the public order endpoints)")
	p.tool(shellTool(s, "bd close hb-118 --reason merged"), "✓ Closed hb-118")
	p.say("Cycle done: hb-118 merged, hb-119 in review next. I will pick up hb-121 when kepler frees up.")
	p.idle()
}

// storyWorker118 implements the rate limits, opens #214, and tells the coordinator.
func storyWorker118(p *play) {
	storyWorker(p, "214", "rate limits on /v1/orders: token bucket per key, 429 with Retry-After")
}

// storyWorker119 implements the cursors and opens #215.
func storyWorker119(p *play) { storyWorker(p, "215", "cursor pagination for GET /v1/orders") }

func storyWorker(p *play, pr, summary string) {
	s := p.part()
	p.steps("in_progress", "Picked up "+s.Issue, 0, 4)
	if !p.work("Reading the handlers", 4*time.Second) {
		return
	}
	p.tool(readTool(s, "internal/orders/handler.go"), "Read 41 lines")
	p.tool(readTool(s, "internal/orders/page.go"), "Read 27 lines")
	if !p.work("Writing the change", 7*time.Second) {
		return
	}
	if s.Issue == "hb-118" {
		p.diff("internal/ratelimit/bucket.go", "@@ -0,0 +1,14 @@\n+// Bucket refills at rate tokens a second up to burst.\n+type Bucket struct {\n+\trate, burst float64\n+\ttokens      float64\n+\tlast        time.Time\n+}\n+\n+func (b *Bucket) Take(now time.Time) (ok bool, wait time.Duration) {\n+\tb.tokens = min(b.burst, b.tokens+now.Sub(b.last).Seconds()*b.rate)\n+\tb.last = now\n+\tif b.tokens >= 1 {\n+\t\tb.tokens--\n+\t\treturn true, 0\n+\t}")
	} else {
		p.diff("internal/orders/page.go", "@@ -9,7 +9,9 @@ type Page struct {\n \tLimit int\n-\tOffset int\n+\t// After is the cursor: the (created_at, id) of the last order of the previous page.\n+\tAfter Cursor\n }")
	}
	p.steps("", "Change written; running the tests", 2, 4)
	if !p.work("Running the tests", 6*time.Second) {
		return
	}
	p.tool(shellTool(s, "go test ./internal/orders/... ./internal/ratelimit/..."), "ok  \texample.com/harbor-api/internal/orders\t0.388s\nok  \texample.com/harbor-api/internal/ratelimit\t0.102s")
	if !p.work("Opening the pull request", 4*time.Second) {
		return
	}
	p.tool(shellTool(s, "gh pr create --fill --base main"), "https://github.com/example/harbor-api/pull/"+pr)
	p.steps("in_review", "PR #"+pr+" open: "+summary, 3, 4)
	p.send("coordinator:harbor", "PR #"+pr+" is ready for review: "+summary+". Tests green.", "")
	p.send("owner", "PR #"+pr+" is ready for review: "+summary+". Tests green; the coordinator has the review.", "notice")
	p.say("PR #" + pr + " is open and the coordinator knows. Waiting for the review.")
	p.idle()
	for p.alive() {
		text, ok := p.input(5 * time.Minute)
		if !ok {
			return
		}
		if !p.work("Addressing the review", 5*time.Second) {
			return
		}
		p.say("Applied: " + firstLineOf(text))
		p.idle()
	}
}

// storyReviewer reviews the pull request of the lane it serves and answers the coordinator.
func storyReviewer(p *play) {
	s := p.part()
	if !p.work("Fetching the pull request", 3*time.Second) {
		return
	}
	p.tool(shellTool(s, "gh pr diff 214"), "internal/ratelimit/bucket.go      | 58 ++++\ninternal/ratelimit/bucket_test.go | 74 +++++\ninternal/orders/handler.go        | 16 ++-")
	if !p.work("Reviewing", 8*time.Second) {
		return
	}
	p.say("Two nits, nothing blocking:\n  1. Retry-After rounds down; round up so clients never retry early.\n  2. The bucket's clock should be injected for the tests.")
	p.tool(shellTool(s, "gh pr review 214 --approve"), "✓ Approved pull request #214")
	p.send("coordinator:harbor", "Approved PR #214 with two nits: round Retry-After up, inject the clock. Safe to merge.", "")
	p.idle()
	<-p.ctx.Done()
}

// removeWorktrees waits for each lane to end, then asks its machine to remove its worktree.
func (d *director) removeWorktrees(ctx context.Context, lanes []string) {
	if d.owner == nil {
		return
	}
	for _, lane := range lanes {
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) && ctx.Err() == nil {
			var view struct {
				Session struct {
					State string `json:"state"`
				} `json:"session"`
			}
			if raw, err := d.owner.get(ctx, "/v1/sessions/"+lane); err == nil && json.Unmarshal(raw, &view) == nil && view.Session.State == protocol.StateEnded {
				if err := d.owner.call(ctx, http.MethodPost, "/v1/sessions/"+lane+"/worktree/remove", map[string]bool{"force": true}, nil); err != nil {
					d.log.Info("demo: a worktree was not removed", "lane", lane, "error", err)
				}
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
}

// escalate makes a project's coordinator hand a worker's request to the owner, as its brief tells it to for a
// question it cannot answer.
func (d *director) escalate(ctx context.Context, project, request string) {
	if request == "" {
		return
	}
	coord := d.laneOf(project, PartCoordinator)
	if coord == "" {
		return
	}
	time.Sleep(4 * time.Second)
	d.push(coord, actor.Step{Op: actor.OpSay, Text: "A worker asks which way to go; that is the owner's decision. Escalating."})
	body := actor.Escalate{Request: request, Note: "Storage cost against how far back we can replay a rollup bug: the owner's call."}
	if err := d.call(ctx, coord, actor.CallEscalate, body, nil); err != nil {
		d.log.Info("demo: the escalation was refused", "error", err)
	}
	d.push(coord, actor.Step{Op: actor.OpIdle})
}

// laneOf finds the live lane of a project's part.
func (d *director) laneOf(project, part string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	for id, l := range d.lanes {
		if l.part != nil && l.part.Project == project && l.part.Part == part && l.playing {
			return id
		}
	}
	return ""
}

// watchLaunch remembers the part of a launch that waits for an approval, so that its lane plays it once the
// owner approves. The lane is matched by its item.
func (d *director) watchLaunch(reply protocol.LabLaunchReply, part Session) {
	d.mu.Lock()
	d.watched[part.Issue] = part
	d.mu.Unlock()
	d.story.mu.Lock()
	d.story.approval = reply.ApprovalID
	d.story.mu.Unlock()
}

// partOf finds the part of a lane the director was not told of: a launch an approval let through, or one the owner
// made in the browser, which plays a generic worker.
func (d *director) partOf(ctx context.Context, id string) *Session {
	if d.owner == nil {
		return nil
	}
	var view struct {
		Session struct {
			IssueRef  string `json:"issue_ref"`
			Provider  string `json:"provider"`
			Machine   string `json:"machine_name"`
			ProjectID string `json:"project_id"`
			Role      string `json:"role"`
		} `json:"session"`
	}
	raw, err := d.owner.get(ctx, "/v1/sessions/"+id)
	if err != nil || json.Unmarshal(raw, &view) != nil {
		return nil
	}
	v := view.Session
	d.mu.Lock()
	defer d.mu.Unlock()
	if part, ok := d.watched[v.IssueRef]; ok && v.IssueRef != "" {
		delete(d.watched, v.IssueRef)
		return &part
	}
	return &Session{Key: "adhoc", Project: d.projects[v.ProjectID], Part: PartWorker, Machine: v.Machine, Provider: v.Provider, Issue: v.IssueRef, Script: "worker-busy"}
}
