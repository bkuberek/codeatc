package jira

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const maxItems = 500
const fields = "summary,status,assignee,parent,labels,issuelinks,issuetype,created,updated,resolutiondate,resolution"

// Reader holds no credential between reads. Its client never follows redirects.
type Reader struct {
	project string
	config  Config
	client  *http.Client
	retryMu sync.Mutex
	retryAt time.Time
}

// New validates settings and makes an independent client; a supplied client permits a local TLS fake in tests.
func New(project string, config Config, client *http.Client) (*Reader, error) {
	if err := config.Validate(project); err != nil {
		return nil, err
	}
	if client == nil {
		client = remote.NewHTTPClient()
	}
	copyClient := *client
	copyClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	copyClient.Timeout = 30 * time.Second
	return &Reader{project: project, config: config, client: &copyClient}, nil
}

type page struct {
	Issues        []issue `json:"issues"`
	NextPageToken string  `json:"nextPageToken"`
	IsLast        bool    `json:"isLast"`
	StartAt       int     `json:"startAt"`
	Total         int     `json:"total"`
}

// List reads a bounded project search, with sequential cursor paging on Cloud.
func (r *Reader) List(ctx context.Context) ([]protocol.WorkItem, error) {
	items, _, _, err := r.list(ctx)
	return items, err
}

func (r *Reader) list(ctx context.Context) ([]protocol.WorkItem, int, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	auth, err := r.remoteClient()
	if err != nil {
		return nil, 0, false, err
	}
	// Open issues first, then the recently resolved ones, in one shared budget: work.md, "The work item".
	open := `project = "` + r.project + `" AND statusCategory != Done ORDER BY key ASC`
	closed := `project = "` + r.project + `" AND statusCategory = Done AND resolved >= -14d ORDER BY resolved DESC, key DESC`
	var items []protocol.WorkItem
	seen := map[string]bool{}
	dropped, lowerBound, err := r.readPass(ctx, auth, open, maxItems, &items, seen)
	if err != nil {
		return nil, 0, false, err
	}
	if lowerBound && r.config.Deployment != "data_center" {
		// Cloud already knows a minimum; the closed issues cannot lower it.
		return items, dropped, lowerBound, nil
	}
	more, moreLower, err := r.readPass(ctx, auth, closed, maxItems-len(items), &items, seen)
	if err != nil {
		return nil, 0, false, err
	}
	return items, dropped + more, lowerBound || moreLower, nil
}

// readPass appends up to budget unseen issues of one JQL query to items and reports how many it left behind. With a
// budget of zero it only probes whether the query has any issue.
func (r *Reader) readPass(ctx context.Context, auth *remote.Client, jql string, budget int, items *[]protocol.WorkItem, seen map[string]bool) (int, bool, error) {
	endpoint := "/rest/api/3/search/jql"
	if r.config.Deployment == "data_center" {
		endpoint = "/rest/api/2/search"
	}
	query := url.Values{"jql": {jql}, "fields": {r.fields()}}
	passSeen, seenTokens := map[string]bool{}, map[string]bool{}
	start, taken := 0, 0
	dropped, lowerBound := 0, false
	if budget <= 0 {
		query.Set("maxResults", "1")
		query.Set("fields", "key")
		if r.config.Deployment == "data_center" {
			query.Set("startAt", "0")
		}
		var p page
		if err := r.get(ctx, auth, endpoint, query, &p); err != nil {
			return 0, false, err
		}
		if p.Issues == nil || len(p.Issues) > 1 {
			return 0, false, failure("parse_failed")
		}
		if len(p.Issues) == 0 {
			return 0, false, nil
		}
		if r.config.Deployment == "data_center" {
			if p.Total < 1 {
				return 0, false, failure("parse_failed")
			}
			return p.Total, false, nil
		}
		return 1, true, nil
	}
	for taken < budget {
		query.Set("maxResults", strconv.Itoa(min(100, budget-taken)))
		if r.config.Deployment == "data_center" {
			query.Set("startAt", strconv.Itoa(start))
		}
		var p page
		if err := r.get(ctx, auth, endpoint, query, &p); err != nil {
			return 0, false, err
		}
		if p.Issues == nil || len(p.Issues) > 100 {
			return 0, false, failure("parse_failed")
		}
		added := 0
		for _, issue := range p.Issues {
			if !r.validIssue(issue.Key) {
				return 0, false, failure("parse_failed")
			}
			if passSeen[issue.Key] {
				continue
			}
			passSeen[issue.Key] = true
			added++
			if seen[issue.Key] {
				continue // an issue that changed state between the two queries
			}
			seen[issue.Key] = true
			*items = append(*items, issue.item(r.config.StateMap, false, r.config.EstimateField))
			taken++
			if taken == budget {
				break
			}
		}
		if len(p.Issues) > 0 && added == 0 {
			return 0, false, failure("parse_failed")
		}
		if r.config.Deployment == "data_center" {
			if p.StartAt != start || p.Total < 0 {
				return 0, false, failure("parse_failed")
			}
			start += len(p.Issues)
			dropped = max(0, p.Total-start)
			if len(p.Issues) == 0 || start >= p.Total {
				break
			}
		} else {
			if p.IsLast || p.NextPageToken == "" {
				dropped, lowerBound = 0, false
				break
			}
			if seenTokens[p.NextPageToken] || len(p.NextPageToken) > 8192 {
				return 0, false, failure("parse_failed")
			}
			seenTokens[p.NextPageToken] = true
			query.Set("nextPageToken", p.NextPageToken)
			dropped, lowerBound = 1, true
		}
		if added == 0 {
			return 0, false, failure("parse_failed")
		}
	}
	return dropped, lowerBound, nil
}

// Item reads one issue in this project, including its description.
func (r *Reader) Item(ctx context.Context, id string) (protocol.WorkItem, error) {
	if !r.validIssue(id) {
		return protocol.WorkItem{}, failure("not_found")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	auth, err := r.remoteClient()
	if err != nil {
		return protocol.WorkItem{}, err
	}
	endpoint := "/rest/api/3/issue/"
	if r.config.Deployment == "data_center" {
		endpoint = "/rest/api/2/issue/"
	}
	var issue issue
	err = r.get(ctx, auth, endpoint+id, url.Values{"fields": {r.fields() + ",description"}}, &issue)
	if err != nil {
		return protocol.WorkItem{}, err
	}
	if issue.Key != id {
		return protocol.WorkItem{}, failure("parse_failed")
	}
	return issue.item(r.config.StateMap, true, r.config.EstimateField), nil
}

func (r *Reader) validIssue(id string) bool {
	return len(id) <= 64 && issuePattern.MatchString(id) && strings.HasPrefix(id, r.project+"-")
}

func (r *Reader) remoteClient() (*remote.Client, error) {
	r.retryMu.Lock()
	retryAt := r.retryAt
	r.retryMu.Unlock()
	if time.Now().Before(retryAt) {
		return nil, failure("rate_limited")
	}
	credential, err := remote.ReadCredential(r.config.TokenFile, r.config.URL, "jira")
	if err != nil {
		return nil, safeRemoteError(err)
	}
	if r.config.Deployment == "cloud" && (credential.Username == "" || strings.ContainsAny(credential.Username, ":\r\n\x00")) {
		return nil, failure("credential_refused")
	}
	if r.config.Deployment == "data_center" && credential.Username != "" {
		return nil, failure("credential_refused")
	}
	client, err := remote.NewClient(credential)
	if err != nil {
		return nil, safeRemoteError(err)
	}
	client.HTTP = r.client
	return client, nil
}

func (r *Reader) get(ctx context.Context, client *remote.Client, endpoint string, query url.Values, result any) error {
	// An absolute target preserves a scoped Cloud gateway or Data Center context path.
	_, err := client.JSON(ctx, http.MethodGet, r.config.URL+endpoint+"?"+query.Encode(), nil, result)
	if err == nil {
		return nil
	}
	var re *remote.Error
	if errors.As(err, &re) && re.Code == "rate_limited" {
		r.retryMu.Lock()
		r.retryAt = re.RetryAt
		r.retryMu.Unlock()
	}
	return safeRemoteError(err)
}

func safeRemoteError(err error) error {
	var re *remote.Error
	if !errors.As(err, &re) {
		return failure("parse_failed")
	}
	switch re.Code {
	case "credential_missing":
		return failure(re.Code)
	case "credential_refused":
		return failure(re.Code)
	case "unauthorized", "scope_missing":
		return failure(re.Code)
	case "not_found":
		return failure(re.Code)
	case "rate_limited":
		return failure(re.Code)
	case "unreachable":
		return failure(re.Code)
	default:
		return failure("parse_failed")
	}
}

// Snapshot returns the shared wire model for the relay's API reader adapter.
func (r *Reader) Snapshot(ctx context.Context) (protocol.WorkSnapshot, error) {
	items, dropped, lowerBound, err := r.list(ctx)
	if err != nil {
		return protocol.WorkSnapshot{}, err
	}
	var states []protocol.WorkStateSeen
	positions := map[[2]string]int{}
	for _, item := range items {
		key := [2]string{item.StateLabel, item.State}
		if pos, ok := positions[key]; ok {
			states[pos].Count++
			continue
		}
		if len(states) >= protocol.MaxWorkStatesSeen {
			continue
		}
		positions[key] = len(states)
		states = append(states, protocol.WorkStateSeen{Label: item.StateLabel, State: item.State, Count: 1})
	}
	frame := protocol.NewWorkSnapshot(time.Now().UnixMilli(), items, dropped, states)
	frame.DroppedLowerBound = lowerBound
	return frame, nil
}

// fields are the issue fields a read asks for: the estimate field too when the configuration names one.
func (r *Reader) fields() string {
	if r.config.EstimateField != "" {
		return fields + "," + r.config.EstimateField
	}
	return fields
}
