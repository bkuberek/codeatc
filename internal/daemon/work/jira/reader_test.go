package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func newTestReader(t *testing.T, deployment string, handler http.HandlerFunc) (*Reader, string) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "jira.toml")
	data := fmt.Sprintf("kind = \"jira\"\nurl = %q\nusername = \"reader@example.com\"\ntoken = \"EXAMPLE_READ_TOKEN\"\n", server.URL)
	if deployment == "data_center" {
		data = strings.ReplaceAll(data, "username = \"reader@example.com\"\n", "")
	}
	if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := New("PRJ", Config{URL: server.URL, TokenFile: file, Deployment: deployment}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return reader, file
}

func TestCloudPagingAndDetail(t *testing.T) {
	var paths []string
	reader, _ := newTestReader(t, "cloud", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("reader attempted a write")
		}
		username, password, ok := r.BasicAuth()
		if !ok || username != "reader@example.com" || password != "EXAMPLE_READ_TOKEN" {
			t.Error("missing Basic authentication")
		}
		paths = append(paths, r.URL.Path)
		if strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/") {
			_, _ = w.Write(fixture(t, "cloud_detail"))
			return
		}
		query := r.URL.Query()
		if strings.Contains(query.Get("jql"), "statusCategory = Done") {
			_, _ = w.Write([]byte(`{"issues":[],"isLast":true}`))
			return
		}
		if !strings.Contains(query.Get("jql"), `project = "PRJ"`) || !strings.Contains(query.Get("jql"), "statusCategory != Done") || query.Get("startAt") != "" || strings.Contains(query.Get("fields"), "description") {
			t.Error("wrong search query")
		}
		if query.Get("nextPageToken") == "" {
			_, _ = w.Write(fixture(t, "cloud_first"))
		} else {
			if query.Get("nextPageToken") != "second-page" {
				t.Error("wrong cursor")
			}
			_, _ = w.Write(fixture(t, "cloud_last"))
		}
	})
	items, err := reader.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 6 || items[0].Ready || !items[3].Ready {
		t.Fatalf("unexpected ready set: %+v", items)
	}
	detail, err := reader.Item(context.Background(), "PRJ-1")
	if err != nil || !strings.Contains(detail.Body, "Example description") {
		t.Fatalf("detail: %+v %v", detail, err)
	}
	if !reflect.DeepEqual(paths, []string{"/rest/api/3/search/jql", "/rest/api/3/search/jql", "/rest/api/3/search/jql", "/rest/api/3/issue/PRJ-1"}) {
		t.Fatal(paths)
	}
	if _, err := reader.Item(context.Background(), "EXT-1"); err == nil {
		t.Fatal("cross-project detail allowed")
	}
}

func TestDataCenterPaging(t *testing.T) {
	var offsets []string
	reader, _ := newTestReader(t, "data_center", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer EXAMPLE_READ_TOKEN" || r.URL.Path != "/rest/api/2/search" {
			t.Error("wrong Data Center request")
		}
		if strings.Contains(r.URL.Query().Get("jql"), "statusCategory = Done") {
			_, _ = w.Write([]byte(`{"startAt":0,"total":0,"issues":[]}`))
			return
		}
		offset := r.URL.Query().Get("startAt")
		offsets = append(offsets, offset)
		switch offset {
		case "0":
			_, _ = w.Write([]byte(`{"startAt":0,"total":2,"issues":[{"key":"PRJ-1","fields":{"summary":"First","status":{"name":"Open","statusCategory":{"key":"new"}}}}]}`))
		case "1":
			_, _ = w.Write([]byte(`{"startAt":1,"total":2,"issues":[{"key":"PRJ-2","fields":{"summary":"Second","status":{"name":"Closed","statusCategory":{"key":"done"}}}}]}`))
		default:
			t.Error("unexpected offset")
			http.Error(w, "bad", 400)
		}
	})
	items, err := reader.List(context.Background())
	if err != nil || len(items) != 2 || !reflect.DeepEqual(offsets, []string{"0", "1"}) {
		t.Fatalf("items %d offsets %v err %v", len(items), offsets, err)
	}
}

func TestPagingRefusesLoops(t *testing.T) {
	for _, test := range []struct{ name, body string }{
		{"repeat", `{"issues":[{"key":"PRJ-1","fields":{}}],"nextPageToken":"same"}`},
		{"duplicate", `{"issues":[{"key":"PRJ-1","fields":{}}],"nextPageToken":"%d"}`},
		{"missing issues", `{"isLast":true}`},
		{"wrong project", `{"issues":[{"key":"EXT-1","fields":{}}],"isLast":true}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := 0
			reader, _ := newTestReader(t, "cloud", func(w http.ResponseWriter, _ *http.Request) {
				requests++
				body := test.body
				if test.name == "duplicate" {
					body = fmt.Sprintf(body, requests)
				}
				_, _ = w.Write([]byte(body))
			})
			items, err := reader.List(context.Background())
			var re *Error
			if items != nil || !errors.As(err, &re) || re.Code != "parse_failed" || requests > 2 {
				t.Fatalf("items %v err %v requests %d", items, err, requests)
			}
		})
	}
}

func TestCloudCap(t *testing.T) {
	requests := 0
	reader, _ := newTestReader(t, "cloud", func(w http.ResponseWriter, _ *http.Request) {
		requests++
		var issues []map[string]any
		for n := 0; n < 100; n++ {
			issues = append(issues, map[string]any{"key": fmt.Sprintf("PRJ-%d", (requests-1)*100+n+1), "fields": map[string]any{}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issues": issues, "nextPageToken": fmt.Sprint(requests)})
	})
	items, err := reader.List(context.Background())
	if err != nil || len(items) != 500 || requests != 5 {
		t.Fatalf("items %d requests %d err %v", len(items), requests, err)
	}
}

func TestErrorsAreSanitized(t *testing.T) {
	for _, code := range []int{400, 401, 403, 404, 429, 500, 302} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var calls atomic.Int32
			reader, _ := newTestReader(t, "cloud", func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Retry-After", "0")
				w.Header().Set("Location", "https://example.com/EXAMPLE_READ_TOKEN")
				w.WriteHeader(code)
				_, _ = w.Write([]byte("EXAMPLE_READ_TOKEN private response"))
			})
			_, err := reader.List(context.Background())
			if err == nil || strings.Contains(err.Error(), "EXAMPLE_READ_TOKEN") || strings.Contains(err.Error(), "private response") {
				t.Fatalf("unsafe error %v", err)
			}
			want := int32(1)

			if calls.Load() != want {
				t.Fatalf("calls %d", calls.Load())
			}
		})
	}
}

func TestCredentialRereadAndRefusal(t *testing.T) {
	calls := 0
	reader, file := newTestReader(t, "cloud", func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"issues":[],"isLast":true}`))
	})
	if _, err := reader.List(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.List(context.Background()); err == nil || calls != 2 {
		t.Fatalf("unsafe file used: %v calls %d", err, calls)
	}
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(strings.Replace(string(data), reader.config.URL, "https://example.com", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.List(context.Background()); err == nil || calls != 2 {
		t.Fatal("host binding ignored")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", file); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.List(context.Background()); err == nil || calls != 2 {
		t.Fatal("symlink accepted")
	}
}

func TestCanceledBackoff(t *testing.T) {
	reader, _ := newTestReader(t, "cloud", func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Retry-After", "60"); w.WriteHeader(429) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := reader.List(ctx); err == nil {
		t.Fatal("canceled read succeeded")
	}
}

func TestRateLimitSuppressesRefresh(t *testing.T) {
	calls := 0
	reader, _ := newTestReader(t, "cloud", func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	for range 2 {
		if _, err := reader.List(t.Context()); err == nil {
			t.Fatal("rate limited read succeeded")
		}
	}
	if calls != 1 {
		t.Fatalf("refresh ignored backoff: %d requests", calls)
	}
	if _, err := reader.Item(t.Context(), "PRJ-1"); err == nil || calls != 1 {
		t.Fatal("detail ignored backoff")
	}
}
