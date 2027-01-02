package demo

import (
	"context"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/demo/actor"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// play is one session's script at work: what it shows, the state its row reports, and the calls it makes.
type play struct {
	d   *director
	l   *lane
	ctx context.Context
}

func (p *play) part() Session { return *p.l.part }

// cwd is the working directory the lane's actor last reported. An actor that reconnects says hello again, and the
// director replaces the hello under its lock, so a script reads it under the same lock.
func (p *play) cwd() string {
	p.d.mu.Lock()
	defer p.d.mu.Unlock()
	if p.l.hello == nil {
		return ""
	}
	return p.l.hello.CWD
}

// describe fills the row with what discovery would read of the session: its project, title, model and branch.
func (p *play) describe() {
	part := p.part()
	title := part.Issue
	for _, pr := range Projects {
		if pr.Slug != part.Project {
			continue
		}
		for _, it := range pr.Items {
			if it.ID == part.Issue {
				title = it.Title
			}
		}
	}
	if title == "" {
		title = map[string]string{
			PartCoordinator: "Coordinate " + projectName(part.Project),
			PartPlanner:     "Groom the " + projectName(part.Project) + " backlog",
			PartReviewer:    "Review open pull requests",
			PartOwner:       "Explore the sync queue",
		}[part.Part]
	}
	project := p.d.projectID(part.Project)
	cwd := p.cwd()
	branch := gitBranch(cwd)
	p.l.src.update(p.l.id, func(r *protocol.SessionRow) {
		r.ProjectID, r.Title, r.Model, r.CWD, r.Branch = project, title, modelName(part.Provider, part.Model), cwd, branch
		if part.Provider == protocol.ProviderClaude {
			r.Effort = "high"
		}
	})
}

func projectName(slug string) string {
	for _, p := range Projects {
		if p.Slug == slug {
			return p.Name
		}
	}
	return slug
}

// reported waits until the session's row is in its machine's snapshot, and says false when the script is to end
// first.
func (p *play) reported() bool {
	for p.alive() {
		rows, _ := p.l.src.Snapshot()
		for _, r := range rows {
			if string(r.LaneID) == p.l.id {
				// One heartbeat later atcd's socket knows the row too.
				return p.sleep(300 * time.Millisecond)
			}
		}
		if !p.sleep(100 * time.Millisecond) {
			return false
		}
	}
	return false
}

// alive says whether the script should go on.
func (p *play) alive() bool { return p.ctx.Err() == nil }

// sleep waits d, and says false when the script is to end.
func (p *play) sleep(d time.Duration) bool {
	select {
	case <-p.ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// state sets the state the session's row reports.
func (p *play) state(state, reason string) {
	now := time.Now().UnixMilli()
	p.l.src.update(p.l.id, func(r *protocol.SessionRow) {
		if r.State != state || r.StateReason != reason {
			r.State, r.StateReason, r.StateAt = state, reason, now
			r.StateSource = protocol.SourceTranscript
			if p.part().Provider == protocol.ProviderCodex {
				r.StateSource = protocol.SourceRollout
			}
		}
		r.LastActivityAt = now
	})
}

func (p *play) show(steps ...actor.Step) { p.d.push(p.l.id, steps...) }

func (p *play) user(text string)  { p.show(actor.Step{Op: actor.OpUser, Text: text}) }
func (p *play) say(text string)   { p.show(actor.Step{Op: actor.OpSay, Text: text}) }
func (p *play) print(text string) { p.show(actor.Step{Op: actor.OpPrint, Text: text}) }

func (p *play) tool(title, result string) {
	p.show(actor.Step{Op: actor.OpTool, Title: title, Text: result})
}

func (p *play) diff(file, body string) { p.show(actor.Step{Op: actor.OpDiff, Title: file, Text: body}) }

// work shows the spinner for d while the session works.
func (p *play) work(text string, d time.Duration) bool {
	p.state(protocol.StateWorking, "")
	p.show(actor.Step{Op: actor.OpWork, Text: text, Millis: int(d.Milliseconds())})
	return p.sleep(d + 200*time.Millisecond)
}

// idle ends a turn: the session waits for input.
func (p *play) idle() {
	p.state(protocol.StateIdle, "")
	p.show(actor.Step{Op: actor.OpIdle})
}

// waiting shows a question in the pane and reports the session waiting for input.
func (p *play) waiting(reason, text string) {
	p.state(protocol.StateWaitingForInput, reason)
	p.print(text)
}

// call makes the session call atcd's socket.
func (p *play) call(kind string, body, out any) error {
	return p.d.call(p.ctx, p.l.id, kind, body, out)
}

// input waits up to d for a line typed into the pane or a message the session took.
func (p *play) input(d time.Duration) (string, bool) {
	select {
	case text := <-p.l.input:
		return text, true
	case <-p.ctx.Done():
	case <-time.After(d):
	}
	return "", false
}

// drain forgets what was typed before now.
func (p *play) drain() {
	for {
		select {
		case <-p.l.input:
		default:
			return
		}
	}
}

// progress reports work on the session's item (work.md, "atc_progress").
func (p *play) progress(state, note string) {
	p.report(protocol.ProgressBody{State: state, Note: note})
}

// steps reports work on the session's item with its steps done of a total, which place it on the radar.
func (p *play) steps(state, note string, done, total int) {
	p.report(protocol.ProgressBody{State: state, Note: note, Done: &done, Total: &total})
}

func (p *play) report(body protocol.ProgressBody) {
	if err := p.call(actor.CallProgress, body, nil); err != nil {
		p.d.log.Debug("demo: progress was refused", "lane", p.l.id, "error", err)
	}
}

// send sends a message as the session.
func (p *play) send(to, body, kind string) {
	req := map[string]any{"to": to, "body": body, "kind": kind, "id": protocol.NewULID()}
	if err := p.call(actor.CallSend, req, nil); err != nil {
		p.d.log.Debug("demo: a send was refused", "lane", p.l.id, "error", err)
	}
}

// sendOwner sends the owner a message with files (absolute paths atcd uploads), in the thread of replyTo when it
// names a message, and answers the ID of the message it stored, or "" when the send was refused.
func (p *play) sendOwner(body, replyTo string, files []string) string {
	req := map[string]any{"to": "owner", "body": body, "kind": "notice", "id": protocol.NewULID(), "attach": files}
	if replyTo != "" {
		req["reply_to"] = replyTo
	}
	var reply protocol.SendReply
	if err := p.call(actor.CallSend, req, &reply); err != nil || len(reply.Messages) == 0 {
		p.d.log.Debug("demo: a send to the owner was refused", "lane", p.l.id, "error", err)
		return ""
	}
	return reply.Messages[0].ID
}

// exit ends the session's process.
func (p *play) exit(text string) { p.show(actor.Step{Op: actor.OpExit, Text: text}) }

// gitBranch reads the branch of a checkout or worktree from its HEAD, without running git.
func gitBranch(dir string) string {
	if dir == "" {
		return ""
	}
	head := readGitHead(dir)
	if ref, ok := strings.CutPrefix(head, "ref: refs/heads/"); ok {
		return strings.TrimSpace(ref)
	}
	return ""
}
