package youtrack

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const fields = "idReadable,summary,created,updated,resolved,project(shortName),customFields(name,value(name,login,isResolved)),tags(name),links(direction,linkType(sourceToTarget,targetToSource,directed),issues(idReadable,resolved))"
const maxItems = 500
const maxResponse = 8 << 20

// Reader owns a single project's HTTP reads and rate-limit backoff.
type Reader struct {
	config      Config
	project     string
	client      *http.Client
	now         func() time.Time
	mu          sync.Mutex
	retryAt     time.Time
	snapshotMu  sync.Mutex
	lastAt      time.Time
	lastItems   []protocol.WorkItem
	lastDropped int
	lastErr     error
	hasRead     bool
	token       func() (string, error)
}

// New makes a bounded HTTP reader. Production leaves transport and token nil to
// use the shared HTTPS client and host-bound credential loader. Tests inject both.
func New(project string, config Config, transport http.RoundTripper, token func() (string, error), now func() time.Time) (*Reader, error) {
	if err := config.Validate(project); err != nil {
		return nil, err
	}
	if token == nil {
		token = func() (string, error) {
			credential, err := remote.ReadCredential(config.TokenFile, config.URL, protocol.TrackerYouTrack)
			if err != nil {
				return "", refused()
			}
			if credential.Kind != protocol.TrackerYouTrack || strings.TrimRight(credential.URL, "/") != strings.TrimRight(config.URL, "/") {
				return "", refused()
			}
			return credential.Token, nil
		}
	}
	client := remote.NewHTTPClient()
	if transport != nil {
		client.Transport = transport
	}

	if now == nil {
		now = time.Now
	}
	return &Reader{config: config, token: token, project: project, now: now, client: client}, nil
}

// Snapshot reads a paged issue list without descriptions.
func (r *Reader) Snapshot(ctx context.Context) (protocol.WorkSnapshot, error) {
	items, dropped, err := r.readItems(ctx)
	if err != nil {
		return protocol.WorkSnapshot{}, err
	}
	seen := map[[2]string]int{}
	states := []protocol.WorkStateSeen{}
	for _, item := range items {
		key := [2]string{item.StateLabel, item.State}
		if index, ok := seen[key]; ok {
			states[index].Count++
		} else if len(states) < protocol.MaxWorkStatesSeen {
			seen[key] = len(states)
			states = append(states, protocol.WorkStateSeen{Label: item.StateLabel, State: item.State, Count: 1})
		}
	}
	frame := protocol.NewWorkSnapshot(r.now().UnixMilli(), items, dropped, states)
	frame.DroppedLowerBound = dropped > 0
	return frame, nil
}

func (r *Reader) readItems(ctx context.Context) (result []protocol.WorkItem, dropped int, failure error) {
	r.snapshotMu.Lock()
	defer r.snapshotMu.Unlock()
	if r.hasRead && r.now().Sub(r.lastAt) < time.Minute {
		return slices.Clone(r.lastItems), r.lastDropped, r.lastErr
	}
	defer func() {
		r.lastAt = r.now()
		r.hasRead = true
		r.lastItems = slices.Clone(result)
		r.lastDropped = dropped
		r.lastErr = failure
	}()

	items := []protocol.WorkItem{}
	seen := map[string]bool{}
	query := "project: {" + r.project + "} (#Unresolved or resolved date: " + r.now().AddDate(0, 0, -protocol.WorkClosedWindowDays).UTC().Format("2006-01-02") + " .. *) sort by: updated desc"
	for skip := 0; len(items) <= maxItems; {
		params := url.Values{"fields": {fields}, "query": {query}, "$top": {strconv.Itoa(min(100, maxItems+1-len(items)))}, "$skip": {strconv.Itoa(skip)}}
		var page []issue
		if err := r.get(ctx, "/api/issues", params, &page); err != nil {
			return nil, 0, err
		}
		if page == nil || len(page) > min(100, maxItems+1-len(items)) {
			return nil, 0, parseError()
		}
		if len(page) == 0 {
			break
		}
		for _, source := range page {
			if !r.ownIssue(source) || seen[source.ID] {
				return nil, 0, parseError()
			}
			seen[source.ID] = true
			items = append(items, r.mapIssue(source, false))
			if len(items) > maxItems {
				return items[:maxItems], 1, nil
			}
		}
		skip += len(page)
	}
	return items, 0, nil
}

// Item reads a detail only for an identifier in this project.
func (r *Reader) Item(ctx context.Context, id string) (protocol.WorkItem, error) {
	if !IssuePattern.MatchString(id) || !strings.HasPrefix(id, r.project+"-") {
		return protocol.WorkItem{}, &Error{Code: protocol.CodeInvalid}
	}
	var source issue
	if err := r.get(ctx, "/api/issues/"+id, url.Values{"fields": {fields + ",description"}}, &source); err != nil {
		return protocol.WorkItem{}, err
	}
	if source.ID != id || !r.ownIssue(source) {
		return protocol.WorkItem{}, parseError()
	}
	return r.mapIssue(source, true), nil
}

func (r *Reader) ownIssue(source issue) bool {
	return IssuePattern.MatchString(source.ID) && strings.HasPrefix(source.ID, r.project+"-") && source.Project.ShortName == r.project
}
func parseError() error {
	return &Error{Code: protocol.WorkErrParseFailed}
}

func (r *Reader) get(ctx context.Context, endpoint string, params url.Values, out any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.now().Before(r.retryAt) {
		return &Error{Code: "rate_limited"}
	}
	token, err := r.token()
	if err != nil {
		return refused()
	}
	client := remote.Client{BaseURL: r.config.URL, Token: token, HTTP: r.client, Now: r.now}
	err = client.GetJSON(ctx, strings.TrimRight(r.config.URL, "/")+endpoint, params, out)
	if err == nil {
		return nil
	}
	var upstream *remote.Error
	if errors.As(err, &upstream) {
		switch upstream.Code {
		case "rate_limited":
			r.retryAt = upstream.RetryAt
			return &Error{Code: "rate_limited"}
		case "unauthorized", "scope_missing", "credential_refused", "credential_missing":
			return refused()
		case "invalid_response", "response_too_large":
			return parseError()
		}
	}
	return &Error{Code: "api_failed"}
}
