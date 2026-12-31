package work

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// beadsStates is how a Beads status maps to a category (work.md, "Beads"); closed is decided by its close reason.
var beadsStates = map[string]string{
	"open": protocol.WorkTodo, "pinned": protocol.WorkTodo, "in progress": protocol.WorkInProgress, "hooked": protocol.WorkInProgress,
	"blocked": protocol.WorkBlocked, "deferred": protocol.WorkBacklog, "closed": protocol.WorkDone,
}

// beadsReader reads a Beads database with bd, read-only (work.md, "Beads").
type beadsReader struct {
	bin      string
	checkout string
	states   states
	env      []string
	now      func() time.Time
}

// beadsIssue is the part of bd 1.3.4's JSON issue that the item takes.
type beadsIssue struct {
	ID                 string     `json:"id"`
	Title              string     `json:"title"`
	Status             string     `json:"status"`
	Priority           *int       `json:"priority"`
	IssueType          string     `json:"issue_type"`
	Assignee           string     `json:"assignee"`
	Labels             []string   `json:"labels"`
	Parent             string     `json:"parent"`
	CloseReason        string     `json:"close_reason"`
	CreatedAt          string     `json:"created_at"`
	UpdatedAt          string     `json:"updated_at"`
	ClosedAt           string     `json:"closed_at"`
	Description        string     `json:"description"`
	Design             string     `json:"design"`
	AcceptanceCriteria string     `json:"acceptance_criteria"`
	Notes              string     `json:"notes"`
	Dependencies       []beadsDep `json:"dependencies"`
}

// beadsDep is a dependency as bd list writes it (depends_on_id, type) and as bd show writes it (the issue, with
// dependency_type).
type beadsDep struct {
	DependsOnID    string `json:"depends_on_id"`
	Type           string `json:"type"`
	ID             string `json:"id"`
	DependencyType string `json:"dependency_type"`
	// Status and CloseReason are set by bd show, which writes each dependency as the issue it points at.
	Status      string `json:"status"`
	CloseReason string `json:"close_reason"`
}

func (d beadsDep) target() (string, string) {
	if d.DependsOnID != "" {
		return d.DependsOnID, d.Type
	}
	return d.ID, d.DependencyType
}

// run runs bd with a fixed argument vector and no shell: --readonly --json first, in the checkout.
func (b *beadsReader) run(ctx context.Context, args ...string) ([]byte, error) {
	argv := []string{"--readonly", "--json", "-C", b.checkout}
	argv = append(argv, args...)
	cmd := exec.CommandContext(ctx, b.bin, argv...)
	cmd.Dir = b.checkout
	cmd.Env = b.env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), nil
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
		return nil, readErr(protocol.WorkErrBdMissing, "bd is not installed on this machine")
	}
	if ctx.Err() != nil {
		return nil, readErr(protocol.WorkErrBdFailed, "bd took too long")
	}
	detail := firstLine(stderr.String())
	if detail == "" {
		detail = bdJSONError(stdout.Bytes())
	}
	lower := strings.ToLower(detail)
	if strings.Contains(lower, "no beads project") || strings.Contains(lower, "no beads database") || strings.Contains(lower, "not initialized") {
		return nil, readErr(protocol.WorkErrDatabaseNotFound, "no Beads database in the checkout")
	}
	if strings.Contains(lower, "not found") && len(args) > 0 && args[0] == "show" {
		return nil, readErr(protocol.CodeNotFound, "no such issue")
	}
	return nil, readErr(protocol.WorkErrBdFailed, clip("bd failed: "+detail, 200))
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "Error:")); line != "" {
			return line
		}
	}
	return ""
}

func bdJSONError(out []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(out, &e) == nil {
		return e.Error
	}
	return ""
}

// list reads one list command's issues.
func (b *beadsReader) list(ctx context.Context, args ...string) ([]beadsIssue, error) {
	out, err := b.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	var issues []beadsIssue
	if err := json.Unmarshal(out, &issues); err != nil {
		return nil, readErr(protocol.WorkErrBdFailed, "bd wrote JSON this atcd does not read")
	}
	return issues, nil
}

// Snapshot reads the open issues, those closed in the last 14 days, and the ready set.
func (b *beadsReader) Snapshot(ctx context.Context) (snapshot, error) {
	open, err := b.list(ctx, "list", "--flat", "--brief", "--limit", "2000")
	if err != nil {
		return snapshot{}, err
	}
	since := b.now().AddDate(0, 0, -protocol.WorkClosedWindowDays).UTC().Format("2006-01-02")
	closed, err := b.list(ctx, "list", "--flat", "--brief", "--status", "closed", "--closed-after", since, "--limit", "500")
	if err != nil {
		return snapshot{}, err
	}
	ready, err := b.list(ctx, "ready", "--limit", "500")
	if err != nil {
		return snapshot{}, err
	}
	readySet := map[string]bool{}
	for _, r := range ready {
		readySet[r.ID] = true
	}
	var snap snapshot
	seen := map[string]bool{}
	for _, issue := range append(open, closed...) {
		if seen[issue.ID] || !validID(issue.ID) {
			continue
		}
		seen[issue.ID] = true
		item, deps := b.item(issue)
		item.Ready = readySet[issue.ID] && item.State == protocol.WorkTodo
		snap.add(item, deps)
	}
	snap.blockers(false)
	return snap, nil
}

// Item reads one issue with its body.
func (b *beadsReader) Item(ctx context.Context, id string) (protocol.WorkItem, error) {
	if !validID(id) {
		return protocol.WorkItem{}, readErr(protocol.CodeNotFound, "no such issue")
	}
	out, err := b.run(ctx, "show", id)
	if err != nil {
		return protocol.WorkItem{}, err
	}
	var issues []beadsIssue
	if err := json.Unmarshal(out, &issues); err != nil || len(issues) == 0 {
		var one beadsIssue
		if err := json.Unmarshal(out, &one); err != nil || one.ID == "" {
			return protocol.WorkItem{}, readErr(protocol.CodeNotFound, "no such issue")
		}
		issues = []beadsIssue{one}
	}
	item, _ := b.item(issues[0])
	// blocked_by lists the blockers that are not done or canceled, as in the snapshot: bd show says each one's status.
	for _, d := range issues[0].Dependencies {
		target, kind := d.target()
		if (kind != "blocks" && kind != "waits-for") || target == "" || len(item.BlockedBy) >= protocol.MaxWorkBlockers || slices.Contains(item.BlockedBy, target) {
			continue
		}
		if d.Status != "" && protocol.Closed(b.stateOf(d.Status, d.CloseReason)) {
			continue
		}
		item.BlockedBy = append(item.BlockedBy, target)
	}
	var body strings.Builder
	body.WriteString(issues[0].Description)
	for _, part := range []struct{ name, text string }{{"Design", issues[0].Design}, {"Acceptance criteria", issues[0].AcceptanceCriteria}, {"Notes", issues[0].Notes}} {
		if strings.TrimSpace(part.text) != "" {
			fmt.Fprintf(&body, "\n\n## %s\n\n%s", part.name, part.text)
		}
	}
	item.Body = clipBody(strings.TrimSpace(body.String()))
	return item, nil
}

// item maps one issue, with its blocking dependencies.
func (b *beadsReader) item(issue beadsIssue) (protocol.WorkItem, []dep) {
	item := protocol.WorkItem{
		ID: issue.ID, Title: clip(issue.Title, protocol.MaxWorkTitle), StateLabel: clip(issue.Status, protocol.MaxWorkLabel),
		Type: clip(issue.IssueType, protocol.MaxWorkLabel), Assignee: clip(issue.Assignee, protocol.MaxWorkAssignee),
		Parent: clip(issue.Parent, 128), CreatedAt: millis(issue.CreatedAt), UpdatedAt: millis(issue.UpdatedAt), ClosedAt: millis(issue.ClosedAt),
	}
	item.State = b.stateOf(issue.Status, issue.CloseReason)
	if issue.Priority != nil && *issue.Priority >= 0 && *issue.Priority <= 4 {
		p := *issue.Priority
		item.Priority = &p
	}
	for _, l := range issue.Labels {
		if len(item.Labels) < protocol.MaxWorkLabels {
			item.Labels = append(item.Labels, clip(l, protocol.MaxWorkLabel))
		}
	}
	var deps []dep
	for _, d := range issue.Dependencies {
		target, kind := d.target()
		switch kind {
		case "blocks", "waits-for":
			if target != "" {
				deps = append(deps, dep{id: target})
			}
		case "parent-child":
			if item.Parent == "" {
				item.Parent = clip(target, 128)
			}
		}
	}
	return item, deps
}

// stateOf maps a Beads status and close reason to a work state.
func (b *beadsReader) stateOf(status, closeReason string) string {
	state := b.states.category(status)
	if status == "closed" && b.states.owner[protocol.NormalizeStateWord(status)] == "" && canceledReason(closeReason) {
		state = protocol.WorkCanceled
	}
	return state
}

// canceledReason says whether a close reason means the issue was not done: won't fix, a duplicate, superseded.
func canceledReason(reason string) bool {
	r := strings.ToLower(strings.TrimSpace(reason))
	return strings.HasPrefix(r, "won't") || strings.HasPrefix(r, "wont") || strings.HasPrefix(r, "won’t") ||
		strings.HasPrefix(r, "duplicate") || strings.Contains(r, "superseded")
}

// millis reads an RFC 3339 time as epoch milliseconds, 0 when absent.
func millis(s string) int64 {
	if s == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// validID is an ID that may reach a command line: never a flag.
func validID(id string) bool { return protocol.ItemPattern.MatchString(id) }
