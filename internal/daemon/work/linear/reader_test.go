package linear

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func now() time.Time { return time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC) }
func reader(t *testing.T, q Query, c Config) *Reader {
	t.Helper()
	if c.Team == "" {
		c.Team = "ENG"
	}
	c.Now = now
	r, err := New(q, c)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRecordedTeam(t *testing.T) {
	calls := 0
	r := reader(t, func(_ context.Context, q string, v map[string]any, out any) error {
		if !strings.HasPrefix(q, "query ") || strings.Contains(q, "description") || strings.Contains(q, "mutation") {
			t.Fatal("snapshot must use fixed read without bodies")
		}
		if v["first"] != 25 || v["after"] != nil {
			t.Fatalf("unexpected variables: %v", v)
		}
		filter := v["filter"].(map[string]any)
		if filter["team"].(map[string]any)["key"].(map[string]any)["eq"] != "ENG" {
			t.Fatal("missing team filter")
		}
		name := "open"
		if calls == 1 {
			name = "closed"
			raw, _ := json.Marshal(filter)
			if !strings.Contains(string(raw), "2026-12-11") {
				t.Fatal("missing close window")
			}
		}
		calls++
		return json.Unmarshal(fixture(t, name), out)
	}, Config{})
	s, err := r.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range s.Items {
		if item.ProjectID != "" || item.ProjectName != "" {
			t.Fatal("legacy snapshot includes project fields")
		}
	}
	if calls != 2 || len(s.Items) != 9 || s.Dropped != 0 {
		t.Fatalf("calls=%d snapshot=%+v", calls, s)
	}
	want := []string{"todo", "in_review", "todo", "backlog", "backlog", "in_progress", "unknown", "done", "canceled"}
	for i, item := range s.Items {
		if item.State != want[i] || item.Body != "" {
			t.Fatalf("item %d: %+v", i, item)
		}
		if err := item.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	if !s.Items[0].Ready || s.Items[0].Priority != nil || s.Items[2].Ready || strings.Join(s.Items[2].BlockedBy, ",") != "OPS-9" {
		t.Fatalf("readiness: %+v", s.Items)
	}
	if s.Items[1].Parent != "ENG-10" || s.Items[1].Assignee != "worker-alpha" || *s.Items[1].Priority != 2 {
		t.Fatalf("metadata: %+v", s.Items[1])
	}
	if s.Items[7].ClosedAt == 0 || s.Items[8].ClosedAt == 0 {
		t.Fatal("missing closed times")
	}
}

func TestDetailScopeAndBody(t *testing.T) {
	for _, tc := range []struct {
		name, team, project string
		wantErr             bool
	}{
		{"team", "ENG", "", false}, {"project", "ENG", "00000000-0000-4000-8000-000000000001", false},
		{"other team", "OPS", "", true}, {"other project", "ENG", "00000000-0000-4000-8000-000000000002", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := reader(t, func(_ context.Context, q string, v map[string]any, out any) error {
				if !strings.Contains(q, "description") || v["id"] != "ENG-1" {
					t.Fatal("invalid detail query")
				}
				return json.Unmarshal(fixture(t, "detail"), out)
			}, Config{Team: tc.team, Project: tc.project})
			item, err := r.Item(context.Background(), "ENG-1")
			if tc.wantErr {
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("got %v", err)
				}
				return
			}
			if err != nil || !strings.Contains(item.Body, "description") {
				t.Fatalf("%+v %v", item, err)
			}
		})
	}
}

func TestStateOverrides(t *testing.T) {
	r := reader(t, func(context.Context, string, map[string]any, any) error { return nil }, Config{StateMap: map[string]string{"building": protocol.WorkBlocked}})
	if got := r.category(state{Name: "Building", Type: "started"}); got != protocol.WorkBlocked {
		t.Fatal(got)
	}
	for _, tc := range []struct{ typ, name, want string }{{"started", "REVIEW", "in_review"}, {"unstarted", "Review later", "todo"}, {"future", "Unknown", "unknown"}} {
		if got := r.category(state{Name: tc.name, Type: tc.typ}); got != tc.want {
			t.Fatal(got)
		}
	}
}

func TestPagingRejectsRepeatedAndMissingCursors(t *testing.T) {
	for _, cursor := range []string{"", "same"} {
		t.Run(fmt.Sprintf("cursor=%s", cursor), func(t *testing.T) {
			calls := 0
			r := reader(t, func(_ context.Context, _ string, _ map[string]any, out any) error {
				calls++
				return json.Unmarshal([]byte(fmt.Sprintf(`{"issues":{"nodes":[],"pageInfo":{"hasNextPage":true,"endCursor":%q}}}`, cursor)), out)
			}, Config{})
			_, err := r.Snapshot(context.Background())
			if err == nil || calls > 2 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestProjectFilterAndCap(t *testing.T) {
	calls := 0
	project := "00000000-0000-4000-8000-000000000001"
	r := reader(t, func(_ context.Context, _ string, v map[string]any, out any) error {
		f := v["filter"].(map[string]any)
		if f["project"].(map[string]any)["id"].(map[string]any)["eq"] != project {
			t.Fatal("missing project filter")
		}
		var nodes []map[string]any
		for range 25 {
			calls++
			nodes = append(nodes, map[string]any{"identifier": fmt.Sprintf("ENG-%d", calls), "team": map[string]any{"key": "ENG"}, "project": map[string]any{"id": project}, "state": map[string]any{"name": "Todo", "type": "unstarted"}})
		}
		data, _ := json.Marshal(map[string]any{"issues": map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": true, "endCursor": fmt.Sprint(calls)}}})
		return json.Unmarshal(data, out)
	}, Config{Project: project})
	s, err := r.Snapshot(context.Background())
	if err != nil || len(s.Items) != 500 || s.Dropped != 1 || !s.DroppedLowerBound || calls != 500 {
		t.Fatalf("items=%d dropped=%d calls=%d err=%v", len(s.Items), s.Dropped, calls, err)
	}
}

func TestIncompleteRelationsFailClosed(t *testing.T) {
	r := reader(t, func(context.Context, string, map[string]any, any) error { return nil }, Config{})
	var data struct{ Issue issue }
	if err := json.Unmarshal(fixture(t, "detail"), &data); err != nil {
		t.Fatal(err)
	}
	data.Issue.InverseRelations.PageInfo.HasNextPage = true
	if _, err := r.normalize(data.Issue, false); err == nil {
		t.Fatal("truncated blockers must fail")
	}
}

func TestPatternsAndInvalidConfig(t *testing.T) {
	for _, id := range []string{"ENG-1", "A0-9999999999"} {
		if !IssuePattern.MatchString(id) {
			t.Fatal(id)
		}
	}
	for _, id := range []string{"eng-1", "ENG-0", "ENG-01", "ENG-1;query", "ENG-12345678901"} {
		if IssuePattern.MatchString(id) {
			t.Fatal(id)
		}
	}
	for _, c := range []Config{{Team: "eng"}, {Team: "ENG", Project: "query"}} {
		if _, err := New(func(context.Context, string, map[string]any, any) error { return nil }, c); err == nil {
			t.Fatal("invalid config accepted")
		}
	}
}

// Linear's estimate is the item's estimate; the query asks for it (work.md, "Linear").
func TestTheEstimate(t *testing.T) {
	r := reader(t, func(_ context.Context, q string, _ map[string]any, out any) error {
		if !strings.Contains(q, " estimate ") {
			t.Fatalf("the query does not ask for the estimate: %s", q)
		}
		var detail map[string]any
		if err := json.Unmarshal(fixture(t, "detail"), &detail); err != nil {
			t.Fatal(err)
		}
		detail["issue"].(map[string]any)["estimate"] = 5
		raw, _ := json.Marshal(detail)
		return json.Unmarshal(raw, out)
	}, Config{Team: "ENG"})
	item, err := r.Item(context.Background(), "ENG-1")
	if err != nil || item.Estimate == nil || *item.Estimate != 5 {
		t.Fatalf("estimate = %v, %v", item.Estimate, err)
	}
}
