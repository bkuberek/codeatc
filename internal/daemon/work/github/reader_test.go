package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/work/github"
	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
	"github.com/bkuberek/codeatc/internal/protocol"
)

var now = time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func replay(t *testing.T, query string, vars map[string]any, out any) error {
	t.Helper()
	if strings.Contains(query, "mutation") {
		t.Fatal("reader attempted mutation")
	}
	name := "repository-open"
	switch {
	case strings.Contains(query, "CodeATCIssue("):
		name = "detail"
	case strings.Contains(query, "CodeATCProject"):
		name = "project"
	case strings.Contains(fmt.Sprint(vars["filter"]), "is:closed"):
		if !strings.Contains(fmt.Sprint(vars["filter"]), "closed:>=2026-12-11") {
			t.Fatal("missing 14-day window")
		}
		name = "repository-closed"
	}
	return remote.DecodeGraphQL(fixture(t, name), nil, now, out)
}
func reader(t *testing.T, ref string, c protocol.TrackerConfig, q github.Query) *github.Reader {
	t.Helper()
	r, err := github.New(ref, c, github.Env{Now: func() time.Time { return now }, Query: q})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func errorCode(t *testing.T, err error) string {
	t.Helper()
	var e *remote.Error
	if !errors.As(err, &e) {
		t.Fatalf("expected safe error: %v", err)
	}
	return e.Code
}

func TestRepositoryRecordedGraphQL(t *testing.T) {
	r := reader(t, "example/repo", protocol.TrackerConfig{}, func(_ context.Context, q string, v map[string]any, out any) error {
		if strings.Contains(q, " body ") {
			t.Fatal("snapshot requests body")
		}
		return replay(t, q, v, out)
	})
	snap, err := r.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Items) != 6 {
		t.Fatalf("items: %d", len(snap.Items))
	}
	byID := map[string]protocol.WorkItem{}
	for _, item := range snap.Items {
		byID[item.ID] = item
		if item.Body != "" {
			t.Fatal("snapshot body leaked")
		}
	}
	if !byID["#1"].Ready || byID["#2"].State != "in_progress" || !slices.Equal(byID["#2"].BlockedBy, []string{"example/other#9"}) || byID["#3"].Ready || byID["#3"].Parent != "#1" {
		t.Fatalf("mapping wrong: %+v", byID)
	}
	if byID["#4"].State != "done" || byID["#5"].State != "canceled" || byID["#6"].State != "canceled" {
		t.Fatal("closed mapping wrong")
	}
	if err := snap.Validate(); err != nil {
		t.Fatal(err)
	}
}
func TestRepositoryStateOverridesControlReadiness(t *testing.T) {
	for _, state := range []string{protocol.WorkBacklog, protocol.WorkBlocked, protocol.WorkTodo} {
		t.Run(state, func(t *testing.T) {
			r := reader(t, "example/repo", protocol.TrackerConfig{StateMap: map[string]string{"open": state, "closed": protocol.WorkTodo}}, func(_ context.Context, q string, v map[string]any, out any) error {
				return replay(t, q, v, out)
			})
			snap, err := r.Snapshot(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range snap.Items {
				if item.StateLabel == "open" && item.State != state {
					t.Fatalf("%s: state=%s, want %s", item.ID, item.State, state)
				}
				if item.ID == "#1" && item.Ready != (state == protocol.WorkTodo) {
					t.Fatalf("%s: ready=%v for state %s", item.ID, item.Ready, state)
				}
				if item.StateLabel == "closed" && !protocol.Closed(item.State) {
					t.Fatalf("closed issue reopened by override: %s", item.ID)
				}
			}
		})
	}
}

func TestProjectsMappingOptionsAndQualifiedIDs(t *testing.T) {
	for _, ref := range []string{"example/repo", "orgs/example/projects/1", "users/example/projects/1"} {
		config := protocol.TrackerConfig{StateMap: map[string]string{"waiting": "blocked", "done": "todo"}}
		if ref == "example/repo" {
			config.Project = "orgs/example/projects/1"
		}
		r := reader(t, ref, config, func(_ context.Context, q string, v map[string]any, out any) error { return replay(t, q, v, out) })
		snap, err := r.Snapshot(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(snap.Items) != 5 {
			t.Fatalf("project items: %d", len(snap.Items))
		}
		if snap.Items[0].State != "blocked" || snap.Items[1].State != "in_review" || snap.Items[2].State != "done" || snap.Items[3].State != "canceled" {
			t.Fatalf("project mapping wrong: %+v", snap.Items)
		}
		if snap.Items[4].ID != "example/other#1" || snap.Items[4].State != "todo" || !snap.Items[4].Ready {
			t.Fatal("qualified item mapping wrong")
		}
		if !slices.ContainsFunc(snap.States, func(s protocol.WorkStateSeen) bool { return s.Label == "Unused" && s.Count == 0 }) {
			t.Fatal("unused Status option missing")
		}
		if ref != "example/repo" && snap.Items[0].ID != "example/repo#1" {
			t.Fatal("project-only ID is unqualified")
		}
	}
}
func TestDetailsScopeAndBody(t *testing.T) {
	calls := 0
	r := reader(t, "example/repo", protocol.TrackerConfig{}, func(_ context.Context, q string, v map[string]any, out any) error {
		calls++
		return replay(t, q, v, out)
	})
	item, err := r.Item(t.Context(), "#1")
	if err != nil || !strings.Contains(item.Body, "Untrusted **body**") {
		t.Fatalf("detail: %+v %v", item, err)
	}
	for _, id := range []string{"example/other#1", "--bad", "#0", "#9999999999"} {
		if _, err := r.Item(t.Context(), id); errorCode(t, err) != "not_found" {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Fatal("out-of-scope detail called API")
	}
	r = reader(t, "example/repo", protocol.TrackerConfig{Project: "orgs/example/projects/1"}, func(_ context.Context, q string, v map[string]any, out any) error { return replay(t, q, v, out) })
	if _, err := r.Item(t.Context(), "#999"); errorCode(t, err) != "not_found" {
		t.Fatal(err)
	}
	if item, err := r.Item(t.Context(), "#1"); err != nil || item.Body == "" {
		t.Fatal(err)
	}
}
func TestFiveHundredItemBudgetAndCursors(t *testing.T) {
	calls := 0
	r := reader(t, "example/repo", protocol.TrackerConfig{}, func(_ context.Context, _ string, v map[string]any, out any) error {
		calls++
		total := 550
		count := v["first"].(int)
		offset := 0
		if v["after"] != nil {
			_, _ = fmt.Sscan(v["after"].(string), &offset)
		}
		nodes := []map[string]any{}
		if strings.Contains(v["filter"].(string), "is:closed") {
			total = 2
			count = 1
		}
		for i := range count {
			nodes = append(nodes, map[string]any{"__typename": "Issue", "number": offset + i + 1, "title": "Item", "state": "OPEN", "repository": map[string]any{"nameWithOwner": "example/repo"}})
		}
		data, _ := json.Marshal(map[string]any{"search": map[string]any{"issueCount": total, "nodes": nodes, "pageInfo": map[string]any{"hasNextPage": true, "endCursor": fmt.Sprint(offset + count)}}})
		return json.Unmarshal(data, out)
	})
	snap, err := r.Snapshot(t.Context())
	if err != nil || len(snap.Items) != 500 || snap.Dropped != 52 || calls != 6 {
		t.Fatalf("budget: items %d dropped %d calls %d err %v", len(snap.Items), snap.Dropped, calls, err)
	}
	r = reader(t, "example/repo", protocol.TrackerConfig{}, func(_ context.Context, _ string, _ map[string]any, out any) error {
		return json.Unmarshal([]byte(`{"search":{"issueCount":100,"nodes":[{"__typename":"Issue","number":1,"repository":{"nameWithOwner":"example/repo"}}],"pageInfo":{"hasNextPage":true,"endCursor":"same"}}}`), out)
	})
	if _, err := r.Snapshot(t.Context()); errorCode(t, err) != "invalid_response" {
		t.Fatal(err)
	}
}
func TestRateLimitStopsRefreshAndDetailUntilRetry(t *testing.T) {
	clock := now
	calls := 0
	r, err := github.New("example/repo", protocol.TrackerConfig{}, github.Env{Now: func() time.Time { return clock }, Query: func(context.Context, string, map[string]any, any) error {
		calls++
		return &remote.Error{Code: "rate_limited", RetryAt: clock.Add(10 * time.Second)}
	}})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = r.Snapshot(t.Context())
	_, _ = r.Snapshot(t.Context())
	_, _ = r.Item(t.Context(), "#1")
	if calls != 1 {
		t.Fatal("rate-limited refresh/detail reached API")
	}
	clock = clock.Add(11 * time.Second)
	_, _ = r.Snapshot(t.Context())
	if calls != 2 {
		t.Fatal("did not retry after delay")
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestCredentialFallbackUsesSharedClientWithoutNetwork(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "github.toml")
	if err := os.WriteFile(path, []byte("kind='github'\nurl='https://api.github.com'\ntoken='test-placeholder'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	client := &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != "https://api.github.com/graphql" || req.Header.Get("Authorization") != "Bearer test-placeholder" {
			t.Fatal("incorrect host/auth")
		}
		var payload struct {
			Query     string
			Variables map[string]any
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		name := "repository-open"
		if strings.Contains(fmt.Sprint(payload.Variables["filter"]), "is:closed") {
			name = "repository-closed"
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(fixture(t, name))))}, nil
	})}
	r, err := github.New("example/repo", protocol.TrackerConfig{TokenFile: path}, github.Env{Now: func() time.Time { return now }, GhPath: func() (string, bool) { return "", false }, HTTP: client})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot(t.Context()); err != nil || calls != 2 {
		t.Fatal("fallback failed:", err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot(t.Context()); errorCode(t, err) != "credential_refused" {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal("invalid rotated credential reached API")
	}
}
func TestLoggedInGhIsPreferredAndUsesFixedArguments(t *testing.T) {
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	bin := filepath.Join(dir, "gh")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + args + "'\nprintf 'test-placeholder\\n'\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	calls := 0
	client := &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != "https://api.github.com/graphql" || req.Header.Get("Authorization") != "Bearer test-placeholder" {
			t.Fatal("incorrect host or authorization")
		}
		var payload struct{ Query string }
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(payload.Query, "CodeATCIssue") {
			t.Fatal("missing compiled query")
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(fixture(t, "detail"))))}, nil
	})}
	r, err := github.New("example/repo", protocol.TrackerConfig{TokenFile: filepath.Join(dir, "does-not-exist")}, github.Env{Home: dir, Checkout: dir, HTTP: client, Environ: []string{"HOME=" + dir, "PATH=/usr/bin:/bin", "GH_DEBUG=api"}, GhPath: func() (string, bool) { return bin, true }, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Item(t.Context(), "#1"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(args)
	if err != nil || string(got) != "auth\ntoken\n--hostname\ngithub.com\n" {
		t.Fatal("credential lookup arguments differ from fixed command")
	}
	if calls != 1 {
		t.Fatalf("API calls=%d, want 1", calls)
	}
}

func TestProjectScanBudgetAndTruncatedBlockers(t *testing.T) {
	calls := 0
	r := reader(t, "orgs/example/projects/1", protocol.TrackerConfig{}, func(_ context.Context, _ string, v map[string]any, out any) error {
		calls++
		nodes := make([]map[string]any, 100)
		for i := range nodes {
			nodes[i] = map[string]any{"content": map[string]any{"__typename": "Issue", "number": i + 1, "title": "Old issue", "state": "CLOSED", "closedAt": "2026-11-01T00:00:00Z", "repository": map[string]any{"nameWithOwner": "example/repo"}}}
		}
		data, _ := json.Marshal(map[string]any{"owner": map[string]any{"projectV2": map[string]any{"items": map[string]any{"nodes": nodes, "totalCount": 550, "pageInfo": map[string]any{"hasNextPage": true, "endCursor": fmt.Sprint(calls)}}}}})
		if v["first"] != 100 {
			t.Fatal("page exceeded limit")
		}
		return json.Unmarshal(data, out)
	})
	snap, err := r.Snapshot(t.Context())
	if err != nil || calls != 5 || len(snap.Items) != 0 || snap.Dropped != 50 {
		t.Fatalf("project cap: %d %d %d %v", calls, len(snap.Items), snap.Dropped, err)
	}
	r = reader(t, "example/repo", protocol.TrackerConfig{}, func(_ context.Context, _ string, v map[string]any, out any) error {
		if strings.Contains(v["filter"].(string), "is:closed") {
			return json.Unmarshal([]byte(`{"search":{"nodes":[],"issueCount":0}}`), out)
		}
		return json.Unmarshal([]byte(`{"search":{"nodes":[{"__typename":"Issue","number":1,"state":"OPEN","title":"Blocked","repository":{"nameWithOwner":"example/repo"},"blockedBy":{"nodes":[],"pageInfo":{"hasNextPage":true}}}],"issueCount":1}}`), out)
	})
	snap, err = r.Snapshot(t.Context())
	if err != nil || snap.Items[0].Ready {
		t.Fatal("incomplete blockers claimed ready")
	}
}
