package youtrack

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func response(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}
func newTestReader(t *testing.T, transport roundTrip) *Reader {
	t.Helper()
	r, err := New("PRJ", Config{URL: "https://tracker.example.com/youtrack", TokenFile: "/config/youtrack.toml"}, transport, func() (string, error) { return "fake-test-token", nil }, func() time.Time { return time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC) })
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func fixture(t *testing.T) []issue {
	t.Helper()
	raw, err := os.ReadFile("testdata/issues.json")
	if err != nil {
		t.Fatal(err)
	}
	var issues []issue
	if err := json.Unmarshal(raw, &issues); err != nil {
		t.Fatal(err)
	}
	return issues
}
func encoded(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
func errorCode(t *testing.T, err error, want string) {
	t.Helper()
	var public *Error
	if !errors.As(err, &public) || public.Code != want {
		t.Fatalf("error=%v, want code %s", err, want)
	}
}

func TestSnapshotPagesMappingAndDetail(t *testing.T) {
	issues := fixture(t)
	requests := 0
	r := newTestReader(t, func(req *http.Request) (*http.Response, error) {
		requests++
		if req.Method != http.MethodGet || req.URL.Host != "tracker.example.com" || req.Header.Get("Authorization") != "Bearer fake-test-token" {
			t.Fatal("unexpected request or missing authorization")
		}
		query := req.URL.Query()
		if strings.HasSuffix(req.URL.Path, "/PRJ-12") {
			if !strings.Contains(query.Get("fields"), "description") {
				t.Fatal("detail lacks description field")
			}
			return response(200, encoded(t, issues[0])), nil
		}
		if strings.Contains(query.Get("fields"), "description") || !strings.Contains(query.Get("fields"), "issues(idReadable,resolved)") || query.Get("$top") != "100" || !strings.Contains(query.Get("query"), "project: {PRJ}") || !strings.Contains(query.Get("query"), "2026-12-11") {
			t.Fatal("incorrect list query")
		}
		switch query.Get("$skip") {
		case "0":
			return response(200, encoded(t, issues[:2])), nil
		case "2":
			return response(200, encoded(t, issues[2:])), nil
		case "3":
			return response(200, "[]"), nil
		}
		t.Fatal("unexpected page offset")
		return nil, nil
	})
	frame, err := r.Snapshot(t.Context())
	items := frame.Items
	if err := frame.Validate(); err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 || requests != 3 {
		t.Fatalf("items=%d requests=%d", len(items), requests)
	}
	first := items[0]
	if first.State != protocol.WorkTodo || first.Ready || first.Body != "" || first.Parent != "PRJ-1" || !reflect.DeepEqual(first.BlockedBy, []string{"OTHER-9"}) || first.Assignee != "worker-alpha" || first.Priority == nil || *first.Priority != 1 || first.Type != "Feature" || !reflect.DeepEqual(first.Labels, []string{"console"}) {
		t.Fatalf("mapped issue=%+v", first)
	}
	if !items[1].Ready || items[2].State != protocol.WorkCanceled {
		t.Fatalf("mapping=%+v", items)
	}
	detail, err := r.Item(t.Context(), "PRJ-12")
	if err != nil || detail.Body == "" {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
	for _, item := range append(items, detail) {
		if err := item.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"OTHER-12", "PRJ-0", "PRJ-12/links", "prj-12", "-PRJ-12"} {
		_, err := r.Item(t.Context(), id)
		errorCode(t, err, protocol.CodeInvalid)
	}
	if requests != 4 {
		t.Fatalf("invalid IDs made requests: %d", requests)
	}
}

func TestStateMapping(t *testing.T) {
	r := newTestReader(t, func(*http.Request) (*http.Response, error) { t.Fatal("no HTTP expected"); return nil, nil })
	cases := []struct {
		name     string
		resolved bool
		state    string
	}{
		{"Submitted", false, protocol.WorkTodo}, {"Open", false, protocol.WorkTodo}, {"In Progress", false, protocol.WorkInProgress}, {"Peer Review", false, protocol.WorkInReview}, {"Verification", false, protocol.WorkInReview}, {"Waiting for owner", false, protocol.WorkBlocked}, {"Blocked", false, protocol.WorkBlocked}, {"Invented", false, protocol.WorkUnknown}, {"Fixed", true, protocol.WorkDone}, {"Duplicate", true, protocol.WorkCanceled}, {"Obsolete", true, protocol.WorkCanceled}, {"Won’t fix", true, protocol.WorkCanceled}, {"Cancelled", true, protocol.WorkCanceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := r.state(fieldValue{Name: tc.name, IsResolved: tc.resolved}); got != tc.state {
				t.Fatalf("state=%s want=%s", got, tc.state)
			}
		})
	}
	r.config.StateMap = map[string]string{"open": protocol.WorkBacklog, "fixed": protocol.WorkInReview}
	if r.state(fieldValue{Name: "Open"}) != protocol.WorkBacklog || r.state(fieldValue{Name: "Fixed", IsResolved: true}) != protocol.WorkInReview {
		t.Fatal("owner overrides must win")
	}
}

func TestSnapshotCapAndRepeatedPages(t *testing.T) {
	t.Run("cap", func(t *testing.T) {
		requests := 0
		r := newTestReader(t, func(req *http.Request) (*http.Response, error) {
			top, _ := strconv.Atoi(req.URL.Query().Get("$top"))
			skip, _ := strconv.Atoi(req.URL.Query().Get("$skip"))
			page := make([]issue, top)
			for i := range page {
				page[i] = fixture(t)[1]
				page[i].ID = fmt.Sprintf("PRJ-%d", skip+i+1)
			}
			requests++
			return response(200, encoded(t, page)), nil
		})
		frame, err := r.Snapshot(t.Context())
		items := frame.Items
		if err != nil || len(items) != 500 || frame.Dropped != 1 || requests != 6 {
			t.Fatalf("count=%d requests=%d err=%v", len(items), requests, err)
		}
	})
	t.Run("repeated", func(t *testing.T) {
		calls := 0
		r := newTestReader(t, func(*http.Request) (*http.Response, error) {
			calls++
			return response(200, encoded(t, fixture(t))), nil
		})
		_, err := r.Snapshot(t.Context())
		errorCode(t, err, protocol.WorkErrParseFailed)
		if calls != 2 {
			t.Fatalf("calls=%d", calls)
		}
	})
}

func TestReadFailuresAreSanitized(t *testing.T) {
	for _, code := range []int{401, 403, 404, 500, 302} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			r := newTestReader(t, func(*http.Request) (*http.Response, error) { return response(code, "private service body"), nil })
			_, err := r.Snapshot(t.Context())
			if err == nil || strings.Contains(err.Error(), "private") {
				t.Fatalf("unsafe failure=%v", err)
			}
		})
	}
	for _, body := range []string{"null", "{", "[] trailing", strings.Repeat(" ", maxResponse+1)} {
		r := newTestReader(t, func(*http.Request) (*http.Response, error) { return response(200, body), nil })
		_, err := r.Snapshot(t.Context())
		errorCode(t, err, protocol.WorkErrParseFailed)
	}
	r := newTestReader(t, func(*http.Request) (*http.Response, error) { return nil, errors.New("private transport detail") })
	_, err := r.Snapshot(t.Context())
	errorCode(t, err, "api_failed")
	if strings.Contains(err.Error(), "private") {
		t.Fatal("transport detail leaked")
	}
}

func TestRateLimitBackoff(t *testing.T) {
	for _, header := range []string{"120", "Fri, 25 Dec 2026 00:02:00 GMT", "invalid"} {
		t.Run(header, func(t *testing.T) {
			calls := 0
			r := newTestReader(t, func(*http.Request) (*http.Response, error) {
				calls++
				res := response(429, "private")
				res.Header.Set("Retry-After", header)
				if calls > 1 {
					return response(200, "[]"), nil
				}
				return res, nil
			})
			now := r.now()
			r.now = func() time.Time { return now }
			for range 2 {
				_, err := r.Snapshot(t.Context())
				errorCode(t, err, "rate_limited")
			}
			if calls != 1 {
				t.Fatal("backoff made HTTP request")
			}
			now = now.Add(2 * time.Minute)
			if _, err := r.Snapshot(t.Context()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDetailRejectsCrossProjectResponse(t *testing.T) {
	source := fixture(t)[0]
	source.Project.ShortName = "OTHER"
	r := newTestReader(t, func(*http.Request) (*http.Response, error) { return response(200, encoded(t, source)), nil })
	_, err := r.Item(t.Context(), "PRJ-12")
	errorCode(t, err, protocol.WorkErrParseFailed)
}

func TestConfigValidation(t *testing.T) {
	for _, raw := range []string{"http://tracker.example.com", "https://owner@tracker.example.com", "https://tracker.example.com/?token=private", "https://tracker.example.com/#part", "https://tracker.example.com/a/../b", "https://tracker.example.com/%2e%2e/b"} {
		c := Config{URL: raw, TokenFile: "/config/token.toml"}
		if c.Validate("PRJ") == nil {
			t.Errorf("accepted URL %q", raw)
		}
	}
	c := Config{URL: "https://tracker.example.com/youtrack", TokenFile: "/config/token.toml"}
	if err := c.Validate("PRJ"); err != nil {
		t.Fatal(err)
	}
	for _, project := range []string{"prj", "PRJ or Other", "PRJ-12", ""} {
		if c.Validate(project) == nil {
			t.Errorf("accepted project %q", project)
		}
	}
	for _, path := range []string{"relative", "/config/../token", "/config/token\n"} {
		c.TokenFile = path
		if c.Validate("PRJ") == nil {
			t.Errorf("accepted path %q", path)
		}
	}
}

func TestSnapshotTruncationAndCachedDroppedCount(t *testing.T) {
	for _, count := range []int{500, 501} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			calls := 0
			base := fixture(t)[1]
			r := newTestReader(t, func(req *http.Request) (*http.Response, error) {
				calls++
				skip, _ := strconv.Atoi(req.URL.Query().Get("$skip"))
				top, _ := strconv.Atoi(req.URL.Query().Get("$top"))
				page := []issue{}
				for i := skip; i < min(skip+top, count); i++ {
					node := base
					node.ID = fmt.Sprintf("PRJ-%d", i+1)
					page = append(page, node)
				}
				return response(200, encoded(t, page)), nil
			})
			for range 2 {
				frame, err := r.Snapshot(t.Context())
				if err != nil || len(frame.Items) != 500 || frame.Dropped != count-500 || frame.DroppedLowerBound != (count > 500) {
					t.Fatalf("count=%d items=%d dropped=%d err=%v", count, len(frame.Items), frame.Dropped, err)
				}
			}
			if calls != 6 {
				t.Fatalf("calls=%d, want five pages and one probe, with cached reread", calls)
			}
		})
	}
}
