package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func testReader(t *testing.T, config protocol.TrackerConfig, handler http.HandlerFunc) (*Reader, string) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	dir := filepath.Join(t.TempDir(), "trackers")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(dir, "gitlab.toml")
	config.URL, config.TokenFile = server.URL+"/prefix/api/v4", filename
	data := fmt.Sprintf("kind = %q\nurl = %q\ntoken = %q\n", "gitlab", config.URL, "fixture-token")
	if err := os.WriteFile(filename, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := New("example/group/repo", config, Env{HTTP: server.Client(), Now: func() time.Time { return time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	return r, filename
}

func TestProjectIssuesBoardAndDetail(t *testing.T) {
	opened, closed, lists := fixture(t, "opened"), fixture(t, "closed"), fixture(t, "lists")
	calls := 0
	r, filename := testReader(t, protocol.TrackerConfig{Board: "1", StateMap: map[string]string{"unused": "backlog", "review": "blocked", "closed": "todo"}}, func(w http.ResponseWriter, req *http.Request) {
		calls++
		if req.Method != "GET" || req.Header.Get("Authorization") != "Bearer fixture-token" || !strings.HasPrefix(req.URL.EscapedPath(), "/prefix/api/v4/projects/example%2Fgroup%2Frepo/") {
			t.Error("wrong method, authentication, or escaped project path")
		}
		switch {
		case strings.HasSuffix(req.URL.Path, "/lists"):
			_, _ = w.Write(lists)
		case strings.HasSuffix(req.URL.Path, "/issues/1"):
			_, _ = w.Write([]byte(`{"iid":1,"title":"Add retry support","state":"opened","labels":["Ready"],"description":"# Detail\n\n- [ ] Exercise retries"}`))
		case req.URL.Query().Get("state") == "opened":
			if req.URL.Query().Get("scope") != "all" || req.URL.Query().Get("per_page") != "100" {
				t.Error("missing project query bounds")
			}
			_, _ = w.Write(opened)
		case req.URL.Query().Get("state") == "closed":
			if req.URL.Query().Get("updated_after") != "2026-12-11T00:00:00Z" {
				t.Error("closed window missing")
			}
			_, _ = w.Write(closed)
		default:
			t.Error("unexpected path")
			http.NotFound(w, req)
		}
	})
	snapshot, err := r.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Items) != 4 || !snapshot.Items[0].Ready || snapshot.Items[1].State != "in_progress" || snapshot.Items[2].State != "blocked" || snapshot.Items[3].State != "done" {
		t.Fatalf("wrong mapping: %+v", snapshot.Items)
	}
	for _, item := range snapshot.Items {
		if item.Body != "" {
			t.Fatal("body leaked into snapshot")
		}
	}
	if !slices.ContainsFunc(snapshot.States, func(s protocol.WorkStateSeen) bool {
		return s.Label == "Unused" && s.State == "backlog" && s.Count == 0
	}) {
		t.Fatal("unused board state missing")
	}
	detail, err := r.Item(t.Context(), "example/group/repo#1")
	if err != nil || !strings.HasPrefix(detail.Body, "# Detail") || detail.ID != "#1" {
		t.Fatalf("detail: %+v %v", detail, err)
	}
	before := calls
	for _, id := range []string{"example/other#1", "#0", "#1/../../2"} {
		if _, err := r.Item(t.Context(), id); err == nil {
			t.Fatal("invalid detail accepted")
		}
	}
	if calls != before {
		t.Fatal("invalid detail reached service")
	}
	if err := os.Chmod(filename, 0644); err != nil {
		t.Fatal(err)
	}
	_, err = r.Snapshot(t.Context())
	requireCode(t, err, "credential_refused")
	if calls != before {
		t.Fatal("credential was not reloaded")
	}
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var failure *remote.Error
	if !errors.As(err, &failure) || failure.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func TestRateLimitBackoffAndSafeErrors(t *testing.T) {
	for _, status := range []int{301, 401, 403, 404, 429, 500} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			calls := 0
			r, _ := testReader(t, protocol.TrackerConfig{}, func(w http.ResponseWriter, _ *http.Request) {
				calls++
				w.Header().Set("Retry-After", "120")
				w.Header().Set("Location", "https://other.example.com/")
				w.WriteHeader(status)
				_, _ = w.Write([]byte("private upstream fixture text"))
			})
			_, err := r.Snapshot(t.Context())
			want := map[int]string{301: "unreachable", 401: "unauthorized", 403: "rate_limited", 404: "not_found", 429: "rate_limited", 500: "unreachable"}[status]
			requireCode(t, err, want)
			if strings.Contains(err.Error(), "private") {
				t.Fatal("unsafe error")
			}
			if want == "rate_limited" {
				_, err = r.Item(t.Context(), "#1")
				requireCode(t, err, want)
				_, err = r.Snapshot(t.Context())
				requireCode(t, err, want)
				if calls != 1 {
					t.Fatal("backoff made another request")
				}
				now := r.env.Now().Add(121 * time.Second)
				r.env.Now = func() time.Time { return now }
				_, _ = r.Snapshot(t.Context())
				if calls != 2 {
					t.Fatal("backoff did not expire")
				}
			}
		})
	}
}

func TestBoundedPaginationAndRepeatedPages(t *testing.T) {
	for _, repeated := range []bool{false, true} {
		t.Run(strconv.FormatBool(repeated), func(t *testing.T) {
			calls := 0
			r, _ := testReader(t, protocol.TrackerConfig{}, func(w http.ResponseWriter, req *http.Request) {
				calls++
				if req.URL.Query().Get("state") == "closed" {
					_, _ = w.Write([]byte(`[]`))
					return
				}
				page, _ := strconv.Atoi(req.URL.Query().Get("page"))
				w.Header().Set("X-Total", "650")
				w.Header().Set("X-Next-Page", strconv.Itoa(page+1))
				nodes := []issue{}
				for i := 1; i <= 100; i++ {
					iid := (page-1)*100 + i
					if repeated {
						iid = i
					}
					nodes = append(nodes, issue{IID: int64(iid), State: "opened", Title: "Example issue"})
				}
				_ = json.NewEncoder(w).Encode(nodes)
			})
			snapshot, err := r.Snapshot(t.Context())
			if repeated {
				requireCode(t, err, "invalid_response")
				if calls != 2 {
					t.Fatal("repeated page not stopped")
				}
				return
			}
			if err != nil || len(snapshot.Items) != 500 || snapshot.Dropped != 150 || calls != 6 {
				t.Fatalf("bounds: %d/%d, calls %d: %v", len(snapshot.Items), snapshot.Dropped, calls, err)
			}
		})
	}
}

func TestNoBoardDefaultMappingAndBounds(t *testing.T) {
	r, _ := testReader(t, protocol.TrackerConfig{}, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get("state") == "closed" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write(fixture(t, "opened"))
	})
	snapshot, err := r.Snapshot(t.Context())
	if err != nil || snapshot.Items[0].State != "todo" || snapshot.Items[1].State != "in_progress" {
		t.Fatalf("default states: %+v %v", snapshot, err)
	}
	node := issue{IID: 1, State: "opened", Title: strings.Repeat("é", 300), Description: strings.Repeat("é", protocol.MaxWorkBody), Assignees: []struct {
		Username string `json:"username"`
	}{{Username: strings.Repeat("a", 200)}}}
	item := r.item(node, nil)
	if len(item.Title) > protocol.MaxWorkTitle || len(item.Assignee) > protocol.MaxWorkAssignee {
		t.Fatal("wire limits exceeded")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = r.Snapshot(canceled)
	requireCode(t, err, "unreachable")
}

func TestCredentialBindingAndRotation(t *testing.T) {
	calls := 0
	r, filename := testReader(t, protocol.TrackerConfig{}, func(w http.ResponseWriter, req *http.Request) {
		calls++
		if req.Header.Get("Authorization") != "Bearer rotated-fixture" {
			t.Error("did not reload rotated credential")
		}
		_, _ = w.Write([]byte(`[]`))
	})
	for _, tc := range []struct{ kind, base string }{{"github", r.config.URL}, {"gitlab", r.config.URL + "/other"}, {"gitlab", "https://other.example.com/api/v4"}} {
		data := fmt.Sprintf("kind = %q\nurl = %q\ntoken = %q\n", tc.kind, tc.base, "fixture-token")
		if err := os.WriteFile(filename, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := r.Snapshot(t.Context())
		requireCode(t, err, "credential_refused")
	}
	if calls != 0 {
		t.Fatal("wrong credential reached service")
	}
	if err := os.WriteFile(filename, []byte(fmt.Sprintf("kind = %q\nurl = %q\ntoken = %q\n", "gitlab", r.config.URL, "rotated-fixture")), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal("rotated credential did not read both issue streams")
	}
}

func TestInvalidPaginationAndResponse(t *testing.T) {
	for _, tc := range []struct{ name, body, next string }{{"repeated page", `[{"iid":1,"state":"opened"}]`, "1"}, {"skipped page", `[{"iid":1,"state":"opened"}]`, "3"}, {"empty next", `[]`, "2"}, {"wrong state", `[{"iid":1,"state":"closed"}]`, ""}, {"invalid json", `{`, ""}, {"null list", `null`, ""}, {"invalid iid", `[{"iid":0,"state":"opened"}]`, ""}} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := testReader(t, protocol.TrackerConfig{}, func(w http.ResponseWriter, _ *http.Request) {
				if tc.next != "" {
					w.Header().Set("X-Next-Page", tc.next)
				}
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := r.Snapshot(t.Context())
			requireCode(t, err, "invalid_response")
		})
	}
}

func TestBoardPaginationIsBounded(t *testing.T) {
	calls := 0
	r, _ := testReader(t, protocol.TrackerConfig{Board: "1"}, func(w http.ResponseWriter, req *http.Request) {
		calls++
		page, _ := strconv.Atoi(req.URL.Query().Get("page"))
		w.Header().Set("X-Next-Page", strconv.Itoa(page+1))
		nodes := []boardList{}
		for i := 1; i <= 100; i++ {
			nodes = append(nodes, boardList{ID: int64((page-1)*100 + i)})
		}
		_ = json.NewEncoder(w).Encode(nodes)
	})
	_, err := r.Snapshot(t.Context())
	requireCode(t, err, "response_too_large")
	if calls != 2 {
		t.Fatal("board list paging exceeded limit")
	}
}

func TestShortPagesUseActualCountsAtBudget(t *testing.T) {
	r, _ := testReader(t, protocol.TrackerConfig{}, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get("state") == "closed" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		page, _ := strconv.Atoi(req.URL.Query().Get("page"))
		w.Header().Set("X-Total", "650")
		w.Header().Set("X-Next-Page", strconv.Itoa(page+1))
		nodes := []issue{}
		for i := 1; i <= 50; i++ {
			nodes = append(nodes, issue{IID: int64((page-1)*50 + i), State: "opened", Title: "Example issue"})
		}
		_ = json.NewEncoder(w).Encode(nodes)
	})
	snapshot, err := r.Snapshot(t.Context())
	if err != nil || len(snapshot.Items) != 500 || snapshot.Dropped != 150 {
		t.Fatalf("short-page bounds: %d/%d: %v", len(snapshot.Items), snapshot.Dropped, err)
	}
}

func TestDefaultCredentialFileMissing(t *testing.T) {
	home := t.TempDir()
	r, err := New("example/repo", protocol.TrackerConfig{}, Env{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	if r.config.URL != protocol.GitLabAPIBase || r.config.TokenFile != filepath.Join(home, ".config", "atcd", "trackers", "gitlab.toml") {
		t.Fatal("wrong credential defaults")
	}
	_, err = r.Snapshot(t.Context())
	requireCode(t, err, "credential_missing")
}
