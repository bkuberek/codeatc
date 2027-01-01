// Package linear reads Linear issues with compiled GraphQL queries. It never mutates issues.
package linear

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
)

const (
	Endpoint = "https://api.linear.app/graphql"
	MaxItems = 500
	pageSize = 25
)

var (
	TeamPattern    = protocol.LinearTeamPattern
	IssuePattern   = protocol.LinearIssuePattern
	ProjectPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// Query executes a read through the shared credential-bound API transport, returning data without its envelope.
type Query func(context.Context, string, map[string]any, any) error

// Config selects a team or projects and optional viewer assignment, with state overrides.
type Config struct {
	Scope        string
	Projects     []string
	AssignedToMe bool
	Team         string
	Project      string
	StateMap     map[string]string
	Now          func() time.Time
}

// Reader reads scoped issues. Its transport owns credentials, deadlines, and rate-limit backoff.
type Reader struct {
	query    Query
	config   Config
	projects map[string]string
	viewer   string
}

func New(query Query, config Config) (*Reader, error) {
	config.Project = strings.ToLower(config.Project)
	config.Projects = slices.Clone(config.Projects)
	teamScope := config.Scope == "" && len(config.Projects) == 0
	if query == nil || (teamScope && config.Team == "") || (config.Team != "" && !TeamPattern.MatchString(config.Team)) {
		return nil, errors.New("invalid Linear reader configuration")
	}
	if (config.Scope != "" && config.Scope != "mine") || len(config.Projects) > 100 || (config.Project != "" && len(config.Projects) > 0) {
		return nil, errors.New("invalid Linear project scope")
	}
	if config.Project != "" && !ProjectPattern.MatchString(config.Project) {
		return nil, errors.New("invalid Linear project")
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	seen := map[string]bool{}
	for i, id := range config.Projects {
		id = strings.ToLower(id)
		if !ProjectPattern.MatchString(id) || seen[id] {
			return nil, errors.New("invalid Linear project")
		}
		seen[id] = true
		config.Projects[i] = id
	}
	config.StateMap = cloneMap(config.StateMap)
	return &Reader{query: query, config: config}, nil
}

func cloneMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

type pageInfo struct {
	HasNextPage bool
	EndCursor   string
}
type state struct{ Name, Type string }
type issueRef struct {
	Identifier string
	State      state
}
type issue struct {
	Identifier, Title, Description string
	State                          state
	Team                           struct{ Key string }
	Project                        *struct{ ID, Name string }
	Assignee                       *struct{ ID, Name string }
	Priority                       int
	Estimate                       *float64
	Parent                         *issueRef
	Labels                         struct{ Nodes []struct{ Name string } }
	InverseRelations               struct {
		Nodes []struct {
			Type  string
			Issue issueRef
		}
		PageInfo pageInfo
	}
	CreatedAt, UpdatedAt, CompletedAt, CanceledAt time.Time
}

const fields = `identifier title state { name type } team { key } project { id name }
assignee { id name } priority estimate parent { identifier }
labels(first: 20) { nodes { name } }
inverseRelations(first: 50) { nodes { type issue { identifier state { name type } } } pageInfo { hasNextPage endCursor } }
createdAt updatedAt completedAt canceledAt`
const listQuery = `query CodeATCLinearIssues($filter: IssueFilter!, $first: Int!, $after: String) {
 issues(filter: $filter, first: $first, after: $after, orderBy: updatedAt) {
 nodes { ` + fields + ` } pageInfo { hasNextPage endCursor }
 }
}`
const detailQuery = `query CodeATCLinearIssue($id: String!) { issue(id: $id) { ` + fields + ` description } }`

// Snapshot reads open issues first, then recently closed issues, up to MaxItems.
func (r *Reader) Snapshot(ctx context.Context) (protocol.WorkSnapshot, error) {
	scoped, err := r.resolveScope(ctx)
	if err != nil {
		return protocol.WorkSnapshot{}, err
	}
	if scoped.projects != nil && len(scoped.projects) == 0 {
		return protocol.NewWorkSnapshot(r.config.Now().UnixMilli(), []protocol.WorkItem{}, 0, nil), nil
	}
	return scoped.snapshot(ctx)
}

func (r *Reader) snapshot(ctx context.Context) (protocol.WorkSnapshot, error) {
	items := []protocol.WorkItem{}
	seen := map[string]bool{}
	dropped := 0
	for _, closed := range []bool{false, true} {
		if len(items) == MaxItems {
			var probe struct{ Issues *struct{ Nodes []issue } }
			if err := r.query(ctx, listQuery, map[string]any{"filter": r.filter(closed), "first": 1, "after": nil}, &probe); err != nil {
				return protocol.WorkSnapshot{}, err
			}
			if probe.Issues == nil {
				return protocol.WorkSnapshot{}, errors.New("invalid Linear issues response")
			}
			if len(probe.Issues.Nodes) > 0 {
				dropped = 1
			}
			break
		}
		more, err := r.readPages(ctx, closed, &items, seen)
		if err != nil {
			return protocol.WorkSnapshot{}, err
		}
		if more {
			dropped = 1
			break
		}
	}
	counts := []protocol.WorkStateSeen{}
	for _, item := range items {
		at := slices.IndexFunc(counts, func(s protocol.WorkStateSeen) bool { return s.Label == item.StateLabel && s.State == item.State })
		if at < 0 {
			if len(counts) == protocol.MaxWorkStatesSeen {
				continue
			}
			counts = append(counts, protocol.WorkStateSeen{Label: item.StateLabel, State: item.State, Count: 1})
		} else {
			counts[at].Count++
		}
	}
	frame := protocol.NewWorkSnapshot(r.config.Now().UnixMilli(), items, dropped, counts)
	frame.DroppedLowerBound = dropped > 0
	return frame, nil
}

func (r *Reader) filter(closed bool) map[string]any {
	filter := map[string]any{}
	if r.projects != nil {
		ids := make([]string, 0, len(r.projects))
		for id := range r.projects {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		filter["project"] = map[string]any{"id": map[string]any{"in": ids}}
	} else {
		filter["team"] = map[string]any{"key": map[string]any{"eq": r.config.Team}}
	}
	if r.config.AssignedToMe {
		filter["assignee"] = map[string]any{"id": map[string]any{"eq": r.viewer}}
	}
	if r.config.Project != "" && r.projects == nil {
		filter["project"] = map[string]any{"id": map[string]any{"eq": r.config.Project}}
	}
	if !closed {
		filter["state"] = map[string]any{"type": map[string]any{"nin": []string{"completed", "canceled"}}}
	} else {
		since := r.config.Now().AddDate(0, 0, -protocol.WorkClosedWindowDays).UTC().Format(time.RFC3339Nano)
		filter["or"] = []any{map[string]any{"completedAt": map[string]any{"gte": since}}, map[string]any{"canceledAt": map[string]any{"gte": since}}}
		filter["state"] = map[string]any{"type": map[string]any{"in": []string{"completed", "canceled"}}}
	}
	return filter
}

func (r *Reader) readPages(ctx context.Context, closed bool, items *[]protocol.WorkItem, seen map[string]bool) (bool, error) {
	var after any
	cursors := map[string]bool{}
	for pages := 0; ; pages++ {
		if pages > MaxItems/pageSize {
			return false, errors.New("linear pagination exceeded read budget")
		}
		var data struct {
			Issues *struct {
				Nodes    []issue
				PageInfo pageInfo
			}
		}
		vars := map[string]any{"filter": r.filter(closed), "first": min(pageSize, MaxItems-len(*items)), "after": after}
		if err := r.query(ctx, listQuery, vars, &data); err != nil {
			return false, err
		}
		if data.Issues == nil || len(data.Issues.Nodes) > pageSize {
			return false, errors.New("invalid Linear issues response")
		}
		added := 0
		for _, node := range data.Issues.Nodes {
			item, err := r.normalize(node, false)
			if err != nil {
				return false, err
			}
			if seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			*items = append(*items, item)
			added++
			if len(*items) == MaxItems {
				return data.Issues.PageInfo.HasNextPage, nil
			}
		}
		page := data.Issues.PageInfo
		if !page.HasNextPage {
			return false, nil
		}
		// A page that promises another and adds no issue would page on without end: fail closed.
		if added == 0 {
			return false, errors.New("invalid Linear pagination: a page added no issue")
		}
		if page.EndCursor == "" || cursors[page.EndCursor] {
			return false, errors.New("invalid Linear pagination cursor")
		}
		cursors[page.EndCursor] = true
		after = page.EndCursor
	}
}

// Item reads one issue, refusing an issue outside the configured team or project.
func (r *Reader) Item(ctx context.Context, id string) (protocol.WorkItem, error) {
	if !IssuePattern.MatchString(id) {
		return protocol.WorkItem{}, errors.New("invalid Linear issue identifier")
	}
	scoped, err := r.resolveScope(ctx)
	if err != nil {
		return protocol.WorkItem{}, err
	}
	if scoped.projects != nil && len(scoped.projects) == 0 {
		return protocol.WorkItem{}, ErrNotFound
	}
	return scoped.item(ctx, id)
}

func (r *Reader) item(ctx context.Context, id string) (protocol.WorkItem, error) {
	var data struct{ Issue *issue }
	if err := r.query(ctx, detailQuery, map[string]any{"id": id}, &data); err != nil {
		return protocol.WorkItem{}, err
	}
	if data.Issue == nil || data.Issue.Identifier != id {
		return protocol.WorkItem{}, ErrNotFound
	}
	return r.normalize(*data.Issue, true)
}

var ErrNotFound = errors.New("linear issue not found in configured team or project")

func (r *Reader) normalize(node issue, body bool) (protocol.WorkItem, error) {
	if r.projects != nil {
		if node.Project == nil {
			return protocol.WorkItem{}, ErrNotFound
		}
		if _, ok := r.projects[node.Project.ID]; !ok {
			return protocol.WorkItem{}, ErrNotFound
		}
	} else if node.Team.Key != r.config.Team || (r.config.Project != "" && (node.Project == nil || node.Project.ID != r.config.Project)) {
		return protocol.WorkItem{}, ErrNotFound
	}
	if r.config.AssignedToMe && (node.Assignee == nil || node.Assignee.ID != r.viewer) {
		return protocol.WorkItem{}, ErrNotFound
	}
	if !IssuePattern.MatchString(node.Identifier) || node.State.Type == "" || node.InverseRelations.PageInfo.HasNextPage {
		return protocol.WorkItem{}, errors.New("incomplete Linear issue response")
	}
	item := protocol.WorkItem{ID: node.Identifier, Title: line(node.Title, protocol.MaxWorkTitle), State: r.category(node.State), StateLabel: line(node.State.Name, 128), CreatedAt: millis(node.CreatedAt), UpdatedAt: millis(node.UpdatedAt), ClosedAt: max(millis(node.CompletedAt), millis(node.CanceledAt))}
	if r.projects != nil && node.Project != nil {
		item.ProjectID = node.Project.ID
		item.ProjectName = line(node.Project.Name, 128)
		if item.ProjectName == "" && r.projects != nil {
			item.ProjectName = r.projects[node.Project.ID]
		}
	}
	if node.Priority >= 1 && node.Priority <= 4 {
		p := node.Priority
		item.Priority = &p
	}
	if node.Estimate != nil && *node.Estimate >= 0 && *node.Estimate <= protocol.MaxWorkEstimate {
		e := *node.Estimate
		item.Estimate = &e
	}
	if node.Assignee != nil {
		item.Assignee = line(node.Assignee.Name, protocol.MaxWorkAssignee)
	}
	if node.Parent != nil && IssuePattern.MatchString(node.Parent.Identifier) {
		item.Parent = node.Parent.Identifier
	}
	for _, label := range node.Labels.Nodes {
		if len(item.Labels) < protocol.MaxWorkLabels {
			item.Labels = append(item.Labels, line(label.Name, protocol.MaxWorkLabel))
		}
	}
	for _, rel := range node.InverseRelations.Nodes {
		if rel.Type != "blocks" || rel.Issue.State.Type == "completed" || rel.Issue.State.Type == "canceled" {
			continue
		}
		if !IssuePattern.MatchString(rel.Issue.Identifier) {
			return protocol.WorkItem{}, errors.New("invalid Linear blocker")
		}
		if !slices.Contains(item.BlockedBy, rel.Issue.Identifier) {
			item.BlockedBy = append(item.BlockedBy, rel.Issue.Identifier)
		}
	}
	item.Ready = item.State == protocol.WorkTodo && len(item.BlockedBy) == 0
	if body {
		item.Body = cut(node.Description, protocol.MaxWorkBody)
	}
	return item, item.Validate()
}

func (r *Reader) category(s state) string {
	if override, ok := r.config.StateMap[protocol.NormalizeStateWord(s.Name)]; ok {
		return override
	}
	switch s.Type {
	case "triage", "backlog":
		return protocol.WorkBacklog
	case "unstarted":
		return protocol.WorkTodo
	case "started":
		if strings.Contains(strings.ToLower(s.Name), "review") {
			return protocol.WorkInReview
		}
		return protocol.WorkInProgress
	case "completed":
		return protocol.WorkDone
	case "canceled":
		return protocol.WorkCanceled
	default:
		return protocol.WorkUnknown
	}
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}
func line(s string, n int) string { return cut(strings.Join(strings.Fields(s), " "), n) }
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
