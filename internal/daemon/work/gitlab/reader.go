// Package gitlab reads project issues and optional board label states with REST GETs.
package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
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
const pageSize = 100

// Env holds daemon-local context and an injectable HTTP transport for fake services.
type Env struct {
	Home string
	HTTP *http.Client
	Now  func() time.Time
}

type Reader struct {
	ref     string
	config  protocol.TrackerConfig
	env     Env
	mu      sync.Mutex
	retryAt time.Time
}

func New(ref string, config protocol.TrackerConfig, env Env) (*Reader, error) {
	raw, err := json.Marshal(config)
	if err != nil {
		return nil, &remote.Error{Code: "invalid"}
	}
	if _, err := protocol.ValidateTracker(protocol.TrackerGitLab, ref, raw); err != nil {
		return nil, &remote.Error{Code: "invalid"}
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	if config.URL == "" {
		config.URL = protocol.GitLabAPIBase
	}
	if config.TokenFile == "" && env.Home != "" {
		config.TokenFile = filepath.Join(env.Home, ".config", "atcd", "trackers", "gitlab.toml")
	}
	return &Reader{ref: ref, config: config, env: env}, nil
}

type issue struct {
	IID         int64    `json:"iid"`
	Title       string   `json:"title"`
	State       string   `json:"state"`
	Description string   `json:"description"`
	Labels      []string `json:"labels"`
	Assignees   []struct {
		Username string `json:"username"`
	} `json:"assignees"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	ClosedAt  string `json:"closed_at"`
	IssueType string `json:"issue_type"`
}

type boardList struct {
	ID       int64 `json:"id"`
	Position int   `json:"position"`
	Label    *struct {
		Name string `json:"name"`
	} `json:"label"`
}

func (r *Reader) Snapshot(ctx context.Context) (protocol.WorkSnapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	lists, err := r.lists(ctx)
	if err != nil {
		return protocol.WorkSnapshot{}, err
	}
	items, dropped, lowerBound, err := r.issues(ctx, lists)
	if err != nil {
		return protocol.WorkSnapshot{}, err
	}
	states := []protocol.WorkStateSeen{}
	addState := func(label, state string, count int) {
		at := slices.IndexFunc(states, func(s protocol.WorkStateSeen) bool { return s.Label == label && s.State == state })
		if at >= 0 {
			states[at].Count += count
		} else if len(states) < protocol.MaxWorkStatesSeen {
			states = append(states, protocol.WorkStateSeen{Label: label, State: state, Count: count})
		}
	}
	for _, item := range items {
		addState(item.StateLabel, item.State, 1)
	}
	for _, list := range lists {
		if list.Label != nil {
			addState(clip(list.Label.Name, 64), r.category(list.Label.Name, protocol.WorkTodo), 0)
		}
	}
	frame := protocol.NewWorkSnapshot(r.env.Now().UnixMilli(), items, dropped, states)
	frame.DroppedLowerBound = lowerBound && dropped > 0
	return frame, nil
}

func (r *Reader) issues(ctx context.Context, lists []boardList) ([]protocol.WorkItem, int, bool, error) {
	items := []protocol.WorkItem{}
	seen := map[int64]bool{}
	scanned, dropped := 0, 0
	// lowerBound is set when any part of dropped was a guess: GitLab sends no X-Total for a very large result set.
	lowerBound := false
	for _, state := range []string{"opened", "closed"} {
		streamRead, streamFetched := 0, 0
		for page := 1; ; page++ {
			query := url.Values{"state": {state}, "scope": {"all"}, "order_by": {"updated_at"}, "sort": {"desc"}, "per_page": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
			if state == "closed" {
				query.Set("updated_after", r.env.Now().AddDate(0, 0, -protocol.WorkClosedWindowDays).UTC().Format(time.RFC3339))
			}
			var nodes []issue
			headers, err := r.get(ctx, "/issues", query, &nodes)
			if err != nil {
				return nil, 0, false, err
			}
			if nodes == nil || len(nodes) > pageSize {
				return nil, 0, false, &remote.Error{Code: "invalid_response"}
			}
			// At the scan budget, one count-only page can account for the closed stream.
			if scanned == MaxItems {
				total, _ := strconv.Atoi(headers.Get("X-Total"))
				dropped += max(len(nodes), total)
				lowerBound = lowerBound || headers.Get("X-Total") == ""
				break
			}
			streamFetched += len(nodes)
			for _, node := range nodes {
				if scanned == MaxItems {
					break
				}
				streamRead++
				if node.IID <= 0 || node.IID > 9999999999 || seen[node.IID] || node.State != state {
					return nil, 0, false, &remote.Error{Code: "invalid_response"}
				}
				seen[node.IID] = true
				scanned++
				if state == "closed" && !r.recent(node) {
					continue
				}
				items = append(items, r.item(node, lists))
			}
			next, err := nextPage(headers, page, len(nodes))
			if err != nil {
				return nil, 0, false, err
			}
			if scanned == MaxItems {
				total, _ := strconv.Atoi(headers.Get("X-Total"))
				dropped += max(0, max(total, streamFetched)-streamRead)
				if next && total <= streamRead {
					dropped++
					lowerBound = true
				}
				break
			}
			if !next {
				break
			}
		}
	}
	return items, dropped, lowerBound, nil
}

// nextPage never follows server-provided URLs or unbounded page numbers.
func nextPage(headers http.Header, page, count int) (bool, error) {
	if next := headers.Get("X-Next-Page"); next != "" {
		n, err := strconv.Atoi(next)
		if err != nil || n != page+1 || count == 0 {
			return false, &remote.Error{Code: "invalid_response"}
		}
		return true, nil
	}
	if _, supplied := headers["X-Next-Page"]; supplied {
		return false, nil
	}
	return count == pageSize, nil
}

func (r *Reader) lists(ctx context.Context) ([]boardList, error) {
	if r.config.Board == "" {
		return nil, nil
	}
	lists := []boardList{}
	seen := map[int64]bool{}
	for page := 1; ; page++ {
		var nodes []boardList
		headers, err := r.get(ctx, "/boards/"+r.config.Board+"/lists", url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(pageSize)}}, &nodes)
		if err != nil {
			return nil, err
		}
		if nodes == nil || len(nodes) > pageSize {
			return nil, &remote.Error{Code: "invalid_response"}
		}
		for _, node := range nodes {
			if node.ID <= 0 || seen[node.ID] {
				return nil, &remote.Error{Code: "invalid_response"}
			}
			seen[node.ID] = true
			lists = append(lists, node)
			if len(lists) > protocol.MaxWorkStatesSeen {
				return nil, &remote.Error{Code: "response_too_large"}
			}
		}
		next, err := nextPage(headers, page, len(nodes))
		if err != nil {
			return nil, err
		}
		if !next {
			break
		}
		if len(lists) >= protocol.MaxWorkStatesSeen {
			return nil, &remote.Error{Code: "response_too_large"}
		}
	}
	slices.SortFunc(lists, func(a, b boardList) int {
		if a.Position < b.Position {
			return -1
		}
		if a.Position > b.Position {
			return 1
		}
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return lists, nil
}

func (r *Reader) Item(ctx context.Context, id string) (protocol.WorkItem, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !protocol.GitLabIssuePattern.MatchString(id) {
		return protocol.WorkItem{}, &remote.Error{Code: "not_found"}
	}
	project, iid, _ := strings.Cut(id, "#")
	if project != "" && project != r.ref {
		return protocol.WorkItem{}, &remote.Error{Code: "not_found"}
	}
	lists, err := r.lists(ctx)
	if err != nil {
		return protocol.WorkItem{}, err
	}
	var node issue
	if _, err := r.get(ctx, "/issues/"+iid, nil, &node); err != nil {
		return protocol.WorkItem{}, err
	}
	if strconv.FormatInt(node.IID, 10) != iid || node.State != "opened" && node.State != "closed" {
		return protocol.WorkItem{}, &remote.Error{Code: "invalid_response"}
	}
	item := r.item(node, lists)
	item.Body = trimUTF8(node.Description, protocol.MaxWorkBody)
	return item, nil
}

func (r *Reader) item(node issue, lists []boardList) protocol.WorkItem {
	item := protocol.WorkItem{ID: "#" + strconv.FormatInt(node.IID, 10), Title: clip(node.Title, protocol.MaxWorkTitle), StateLabel: "opened", State: protocol.WorkTodo, Type: clip(node.IssueType, 64), CreatedAt: millis(node.CreatedAt), UpdatedAt: millis(node.UpdatedAt), ClosedAt: millis(node.ClosedAt)}
	if len(node.Assignees) > 0 {
		item.Assignee = clip(node.Assignees[0].Username, protocol.MaxWorkAssignee)
		item.State = protocol.WorkInProgress
		item.StateLabel = "assigned"
	}
	for _, list := range lists {
		if list.Label != nil && slices.Contains(node.Labels, list.Label.Name) {
			item.StateLabel = clip(list.Label.Name, 64)
			item.State = r.category(list.Label.Name, protocol.WorkTodo)
			break
		}
	}
	item.State = r.category(item.StateLabel, item.State)
	if node.State == "closed" {
		item.StateLabel, item.State = "closed", protocol.WorkDone
	}
	for _, label := range node.Labels[:min(len(node.Labels), protocol.MaxWorkLabels)] {
		item.Labels = append(item.Labels, clip(label, protocol.MaxWorkLabel))
	}
	item.Ready = item.State == protocol.WorkTodo
	return item
}

func (r *Reader) category(label, fallback string) string {
	word := protocol.NormalizeStateWord(label)
	if state := r.config.StateMap[word]; state != "" {
		return state
	}
	switch word {
	case "backlog":
		return protocol.WorkBacklog
	case "todo", "ready", "open":
		return protocol.WorkTodo
	case "in progress", "doing":
		return protocol.WorkInProgress
	case "in review", "review":
		return protocol.WorkInReview
	case "blocked", "waiting":
		return protocol.WorkBlocked
	case "done", "closed":
		return protocol.WorkDone
	case "canceled", "cancelled":
		return protocol.WorkCanceled
	default:
		return fallback
	}
}

func (r *Reader) recent(node issue) bool {
	closed, err := time.Parse(time.RFC3339, node.ClosedAt)
	return err == nil && !closed.Before(r.env.Now().AddDate(0, 0, -protocol.WorkClosedWindowDays))
}

func (r *Reader) get(ctx context.Context, suffix string, query url.Values, out any) (http.Header, error) {
	if r.env.Now().Before(r.retryAt) {
		return nil, &remote.Error{Code: "rate_limited", RetryAt: r.retryAt}
	}
	client, err := remote.CredentialClient(r.config.TokenFile, r.config.URL, protocol.TrackerGitLab)
	if err != nil {
		return nil, err
	}
	if r.env.HTTP != nil {
		client.HTTP = r.env.HTTP
	}
	client.Now = r.env.Now
	// An absolute compiled URL preserves the escaped project path under a base prefix.
	target := r.config.URL + "/projects/" + url.PathEscape(r.ref) + suffix
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	headers, err := client.JSON(ctx, http.MethodGet, target, nil, out)
	var failure *remote.Error
	if errors.As(err, &failure) && failure.Code == "rate_limited" {
		r.retryAt = failure.RetryAt
	}
	return headers, err
}

func clip(s string, limit int) string { return trimUTF8(strings.Join(strings.Fields(s), " "), limit) }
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
