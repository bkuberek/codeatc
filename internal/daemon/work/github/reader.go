// Package github reads GitHub Issues and Projects v2 through compiled GraphQL queries.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const MaxItems = 500

// Query is injectable; tests replay recorded, invented GraphQL response fixtures.
type Query func(context.Context, string, map[string]any, any) error

// Env is local daemon context; no credential is passed in a relay.
type Env struct {
	Home, Checkout string
	Environ        []string
	GhPath         func() (string, bool)
	Query          Query
	HTTP           *http.Client
	Now            func() time.Time
}

type Reader struct {
	config              protocol.TrackerConfig
	repository, project string
	env                 Env
	mu                  sync.Mutex
	retryAt             time.Time
}

func New(ref string, config protocol.TrackerConfig, env Env) (*Reader, error) {
	raw, _ := json.Marshal(config)
	if _, err := protocol.ValidateTracker(protocol.TrackerGitHub, ref, raw); err != nil {
		return nil, &remote.Error{Code: "invalid"}
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	r := &Reader{repository: ref, project: config.Project, config: config, env: env}
	if strings.Contains(ref, "/projects/") {
		r.repository, r.project = "", ref
	}
	if r.config.URL == "" {
		r.config.URL = protocol.GitHubAPIBase
	}
	if r.config.TokenFile == "" && env.Home != "" {
		r.config.TokenFile = filepath.Join(env.Home, ".config", "atcd", "trackers", "github.toml")
	}
	return r, nil
}

type pageInfo struct {
	HasNextPage bool
	EndCursor   string
}
type issueRef struct {
	Number     int64
	State      string
	Repository struct{ NameWithOwner string }
}
type issue struct {
	TypeName                                                        string `json:"__typename"`
	Number                                                          int64
	Title, State, StateReason, CreatedAt, UpdatedAt, ClosedAt, Body string
	Repository                                                      struct{ NameWithOwner string }
	Assignees                                                       struct{ Nodes []struct{ Login string } }
	Labels                                                          struct{ Nodes []struct{ Name string } }
	Parent                                                          *issueRef
	BlockedBy                                                       struct {
		Nodes    []issueRef
		PageInfo pageInfo
	}
}
type projectItem struct {
	Content          *issue
	FieldValueByName *struct{ Name string }
}
type connection[T any] struct {
	Nodes      []T
	TotalCount int
	IssueCount int
	PageInfo   pageInfo
}

func (r *Reader) Snapshot(ctx context.Context) (protocol.WorkSnapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshot(ctx)
}

func (r *Reader) snapshot(ctx context.Context) (protocol.WorkSnapshot, error) {
	var items []protocol.WorkItem
	var options []string
	dropped := 0
	var err error
	if r.project != "" {
		items, options, dropped, err = r.projectItems(ctx)
	} else {
		items, dropped, err = r.repositoryItems(ctx)
	}
	if err != nil {
		return protocol.WorkSnapshot{}, err
	}
	states := seenStates(items)
	for _, option := range options {
		if !slices.ContainsFunc(states, func(s protocol.WorkStateSeen) bool { return s.Label == option }) && len(states) < protocol.MaxWorkStatesSeen {
			states = append(states, protocol.WorkStateSeen{Label: clip(option, 64), State: r.category(option)})
		}
	}
	return protocol.NewWorkSnapshot(r.env.Now().UnixMilli(), items, dropped, states), nil
}

func (r *Reader) repositoryItems(ctx context.Context) ([]protocol.WorkItem, int, error) {
	items := []protocol.WorkItem{}
	seen := map[string]bool{}
	dropped := 0
	since := r.env.Now().AddDate(0, 0, -protocol.WorkClosedWindowDays).UTC().Format("2006-01-02")
	for _, filter := range []string{"repo:" + r.repository + " is:issue is:open sort:updated-desc", "repo:" + r.repository + " is:issue is:closed closed:>=" + since + " sort:updated-desc"} {
		var cursor any
		cursors := map[string]bool{}
		read := 0
		for {
			var response struct{ Search *connection[issue] }
			limit := min(100, MaxItems-len(items))
			// Fetch only a count when the open issues exhausted the budget.
			if limit == 0 {
				limit = 1
			}
			if err := r.query(ctx, repositoryQuery, map[string]any{"filter": filter, "first": limit, "after": cursor}, &response); err != nil {
				return nil, 0, err
			}
			if response.Search == nil {
				return nil, 0, &remote.Error{Code: "not_found"}
			}
			page := response.Search
			if len(items) == MaxItems {
				dropped += max(0, page.IssueCount)
				break
			}
			for _, node := range page.Nodes {
				read++
				item, ok := r.item(node, "")
				if !ok || seen[item.ID] || !r.recent(node) {
					continue
				}
				if len(items) == MaxItems {
					break
				}
				seen[item.ID] = true
				items = append(items, item)
			}
			if len(items) == MaxItems {
				dropped += max(0, page.IssueCount-read)
				break
			}
			if !page.PageInfo.HasNextPage {
				break
			}
			next, err := nextCursor(page.PageInfo, cursors, len(page.Nodes))
			if err != nil {
				return nil, 0, err
			}
			cursor = next
			// The API must not cause unbounded scans through duplicate or invalid nodes.
			if read >= MaxItems {
				dropped += max(0, page.IssueCount-read)
				break
			}
		}
	}
	return items, dropped, nil
}

func (r *Reader) projectItems(ctx context.Context) ([]protocol.WorkItem, []string, int, error) {
	parts := strings.Split(r.project, "/")
	number, _ := strconv.Atoi(parts[3])
	query := userProjectQuery
	if parts[0] == "orgs" {
		query = orgProjectQuery
	}
	items := []protocol.WorkItem{}
	options := []string{}
	seen := map[string]bool{}
	cursors := map[string]bool{}
	var cursor any
	read, total := 0, 0
	for read < MaxItems {
		var response struct {
			Owner *struct {
				ProjectV2 *struct {
					Field *struct{ Options []struct{ Name string } }
					Items connection[projectItem]
				}
			}
		}
		if err := r.query(ctx, query, map[string]any{"owner": parts[1], "number": number, "first": min(100, MaxItems-read), "after": cursor}, &response); err != nil {
			return nil, nil, 0, err
		}
		if response.Owner == nil || response.Owner.ProjectV2 == nil {
			return nil, nil, 0, &remote.Error{Code: "not_found"}
		}
		project := response.Owner.ProjectV2
		if project.Field != nil && len(options) == 0 {
			for _, option := range project.Field.Options {
				options = append(options, option.Name)
			}
		}
		total = project.Items.TotalCount
		for _, node := range project.Items.Nodes {
			if read >= MaxItems {
				break
			}
			read++
			if node.Content == nil || !r.recent(*node.Content) {
				continue
			}
			label := ""
			if node.FieldValueByName != nil {
				label = node.FieldValueByName.Name
			}
			item, ok := r.item(*node.Content, label)
			if !ok || seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			items = append(items, item)
		}
		if !project.Items.PageInfo.HasNextPage {
			break
		}
		next, err := nextCursor(project.Items.PageInfo, cursors, len(project.Items.Nodes))
		if err != nil {
			return nil, nil, 0, err
		}
		cursor = next
	}
	// Unscanned project items may include drafts or old issues; this is the number
	// not inspected, rather than a claim that all of them are eligible issues.
	return items, options, max(0, total-read), nil
}

func nextCursor(page pageInfo, seen map[string]bool, count int) (string, error) {
	if count == 0 || page.EndCursor == "" || seen[page.EndCursor] {
		return "", &remote.Error{Code: "invalid_response"}
	}
	seen[page.EndCursor] = true
	return page.EndCursor, nil
}

func (r *Reader) Item(ctx context.Context, id string) (protocol.WorkItem, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !protocol.GitHubIssuePattern.MatchString(id) {
		return protocol.WorkItem{}, &remote.Error{Code: "not_found"}
	}
	repository, numberText, _ := strings.Cut(id, "#")
	if repository == "" {
		repository = r.repository
	}
	if repository == "" || r.project == "" && !strings.EqualFold(repository, r.repository) {
		return protocol.WorkItem{}, &remote.Error{Code: "not_found"}
	}
	label := ""
	if r.project != "" {
		snapshot, err := r.snapshot(ctx)
		if err != nil {
			return protocol.WorkItem{}, err
		}
		at := slices.IndexFunc(snapshot.Items, func(item protocol.WorkItem) bool { return strings.EqualFold(item.ID, r.id(repository, numberText)) })
		if at < 0 {
			return protocol.WorkItem{}, &remote.Error{Code: "not_found"}
		}
		label = snapshot.Items[at].StateLabel
	}
	parts := strings.Split(repository, "/")
	number, _ := strconv.ParseInt(numberText, 10, 64)
	if number > 2147483647 {
		return protocol.WorkItem{}, &remote.Error{Code: "not_found"}
	}
	var response struct{ Repository *struct{ Issue *issue } }
	if err := r.query(ctx, detailQuery, map[string]any{"owner": parts[0], "repo": parts[1], "number": number}, &response); err != nil {
		return protocol.WorkItem{}, err
	}
	if response.Repository == nil || response.Repository.Issue == nil {
		return protocol.WorkItem{}, &remote.Error{Code: "not_found"}
	}
	item, ok := r.item(*response.Repository.Issue, label)
	if !ok || !strings.EqualFold(item.ID, r.id(repository, strconv.FormatInt(number, 10))) {
		return protocol.WorkItem{}, &remote.Error{Code: "not_found"}
	}
	item.Body = clipBody(response.Repository.Issue.Body)
	return item, nil
}

func (r *Reader) id(repository, number string) string {
	if strings.EqualFold(repository, r.repository) {
		return "#" + number
	}
	return repository + "#" + number
}
func (r *Reader) recent(node issue) bool {
	if node.State != "CLOSED" {
		return true
	}
	closed, err := time.Parse(time.RFC3339, node.ClosedAt)
	return err == nil && !closed.Before(r.env.Now().AddDate(0, 0, -protocol.WorkClosedWindowDays))
}
func (r *Reader) item(node issue, label string) (protocol.WorkItem, bool) {
	id := r.id(node.Repository.NameWithOwner, strconv.FormatInt(node.Number, 10))
	if node.TypeName != "Issue" || !protocol.GitHubIssuePattern.MatchString(id) {
		return protocol.WorkItem{}, false
	}
	item := protocol.WorkItem{ID: id, Title: clip(node.Title, protocol.MaxWorkTitle), StateLabel: clip(label, 64), CreatedAt: millis(node.CreatedAt), UpdatedAt: millis(node.UpdatedAt), ClosedAt: millis(node.ClosedAt)}
	if r.project != "" {
		item.State = r.category(label)
		if item.StateLabel == "" {
			item.StateLabel = "Todo"
		}
	} else {
		item.State, item.StateLabel = protocol.WorkTodo, "open"
		if len(node.Assignees.Nodes) > 0 {
			item.State = protocol.WorkInProgress
		}
		if state := r.config.StateMap[item.StateLabel]; state != "" {
			item.State = state
		}
	}
	if node.State == "CLOSED" {
		item.State, item.StateLabel = protocol.WorkDone, "closed"
		if node.StateReason == "NOT_PLANNED" || node.StateReason == "DUPLICATE" {
			item.State = protocol.WorkCanceled
		}
	}
	if len(node.Assignees.Nodes) > 0 {
		item.Assignee = clip(node.Assignees.Nodes[0].Login, protocol.MaxWorkAssignee)
	}
	for _, label := range node.Labels.Nodes {
		if len(item.Labels) < protocol.MaxWorkLabels {
			item.Labels = append(item.Labels, clip(label.Name, protocol.MaxWorkLabel))
		}
	}
	if node.Parent != nil {
		item.Parent = r.id(node.Parent.Repository.NameWithOwner, strconv.FormatInt(node.Parent.Number, 10))
	}
	for _, blocker := range node.BlockedBy.Nodes {
		if blocker.State == "CLOSED" {
			continue
		}
		id := r.id(blocker.Repository.NameWithOwner, strconv.FormatInt(blocker.Number, 10))
		if protocol.GitHubIssuePattern.MatchString(id) && len(item.BlockedBy) < protocol.MaxWorkBlockers {
			item.BlockedBy = append(item.BlockedBy, id)
		}
	}
	item.Ready = item.State == protocol.WorkTodo && len(item.BlockedBy) == 0 && !node.BlockedBy.PageInfo.HasNextPage
	return item, true
}
func (r *Reader) category(label string) string {
	word := protocol.NormalizeStateWord(label)
	if state := r.config.StateMap[word]; state != "" {
		return state
	}
	switch word {
	case "in progress":
		return protocol.WorkInProgress
	case "in review":
		return protocol.WorkInReview
	case "done":
		return protocol.WorkDone
	default:
		return protocol.WorkTodo
	}
}
func seenStates(items []protocol.WorkItem) []protocol.WorkStateSeen {
	states := []protocol.WorkStateSeen{}
	for _, item := range items {
		at := slices.IndexFunc(states, func(state protocol.WorkStateSeen) bool {
			return state.Label == item.StateLabel && state.State == item.State
		})
		if at >= 0 {
			states[at].Count++
		} else if len(states) < protocol.MaxWorkStatesSeen {
			states = append(states, protocol.WorkStateSeen{Label: item.StateLabel, State: item.State, Count: 1})
		}
	}
	return states
}
func clip(s string, limit int) string { return trimUTF8(strings.Join(strings.Fields(s), " "), limit) }
func clipBody(s string) string        { return trimUTF8(s, protocol.MaxWorkBody) }
func trimUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
func millis(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

func (r *Reader) query(ctx context.Context, query string, vars map[string]any, out any) error {
	if r.env.Now().Before(r.retryAt) {
		return &remote.Error{Code: "rate_limited", RetryAt: r.retryAt}
	}
	var err error
	if r.env.Query != nil {
		err = r.env.Query(ctx, query, vars, out)
	} else {
		err = r.authenticatedQuery(ctx, query, vars, out)
	}
	var failure *remote.Error
	if errors.As(err, &failure) {
		if failure.Code == "rate_limited" {
			r.retryAt = failure.RetryAt
			if !r.retryAt.After(r.env.Now()) {
				r.retryAt = r.env.Now().Add(time.Minute)
			}
		}
		return failure
	}
	if err != nil {
		return &remote.Error{Code: "unreachable"}
	}
	return nil
}
