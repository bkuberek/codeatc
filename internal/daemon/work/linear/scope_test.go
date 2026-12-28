package linear

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"strings"
	"testing"
)

const alphaProject = "00000000-0000-4000-8000-000000000001"
const viewerID = "00000000-0000-4000-8000-000000000099"

func TestRecordedMineScopeAcrossTeamsAndLeaving(t *testing.T) {
	left := false
	projects, issues, details := 0, 0, 0
	r := reader(t, func(_ context.Context, q string, v map[string]any, out any) error {
		name := ""
		switch q {
		case viewerQuery:
			name = "viewer"
		case projectsQuery:
			projects++
			raw, _ := json.Marshal(v["filter"])
			for _, want := range []string{`"lead"`, `"members"`, `"some"`, viewerID} {
				if !strings.Contains(string(raw), want) {
					t.Fatalf("missing membership filter %s: %s", want, raw)
				}
			}
			if v["first"] != 25 {
				t.Fatal("unbounded project page")
			}
			if left {
				name = "projects-empty"
			} else if v["after"] == nil {
				name = "projects-first"
			} else {
				if v["after"] != "project-page-2" {
					t.Fatal(v)
				}
				name = "projects-last"
			}
		case listQuery:
			issues++
			filter := v["filter"].(map[string]any)
			if _, ok := filter["team"]; ok {
				t.Fatal("mine must not filter a team")
			}
			ids := filter["project"].(map[string]any)["id"].(map[string]any)["in"].([]string)
			if len(ids) != 2 {
				t.Fatalf("project scope: %v", ids)
			}
			if filter["assignee"].(map[string]any)["id"].(map[string]any)["eq"] != viewerID {
				t.Fatal("missing assignee filter")
			}
			if issues%2 == 1 {
				name = "mine-issues"
			} else {
				return json.Unmarshal([]byte(`{"issues":{"nodes":[],"pageInfo":{"hasNextPage":false}}}`), out)
			}
		case detailQuery:
			details++
			name = "mine-detail"
		default:
			t.Fatal("unexpected query")
		}
		return json.Unmarshal(fixture(t, name), out)
	}, Config{Scope: "mine", AssignedToMe: true})
	snapshot, err := r.Snapshot(t.Context())
	if err != nil || len(snapshot.Items) != 2 || snapshot.Items[1].ID != "OPS-1" || snapshot.Items[0].ProjectName != "Alpha service" {
		t.Fatalf("snapshot=%+v err=%v", snapshot, err)
	}
	if _, err = r.Item(t.Context(), "ENG-1"); err != nil {
		t.Fatal(err)
	}
	left = true
	snapshot, err = r.Snapshot(t.Context())
	if err != nil || len(snapshot.Items) != 0 {
		t.Fatalf("left scope: %+v %v", snapshot, err)
	}
	if _, err = r.Item(t.Context(), "ENG-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("detail after leaving: %v", err)
	}
	if details != 1 || issues != 2 || projects != 6 {
		t.Fatalf("projects=%d issues=%d details=%d", projects, issues, details)
	}
}

func TestMineDetailRefusesOutsideProjectOrAssignee(t *testing.T) {
	for _, outside := range []string{"project", "assignee"} {
		t.Run(outside, func(t *testing.T) {
			r := reader(t, func(_ context.Context, q string, _ map[string]any, out any) error {
				name := "viewer"
				switch q {
				case projectsQuery:
					name = "projects-first"
				case detailQuery:
					name = "mine-detail"
				}
				raw := fixture(t, name)
				if q == projectsQuery {
					raw = []byte(strings.ReplaceAll(string(raw), `"hasNextPage": true`, `"hasNextPage": false`))
				}
				if q == detailQuery {
					old := alphaProject
					if outside == "assignee" {
						old = viewerID
					}
					raw = []byte(strings.ReplaceAll(string(raw), old, "00000000-0000-4000-8000-000000000098"))
				}
				return json.Unmarshal(raw, out)
			}, Config{Scope: "mine", AssignedToMe: true})
			if _, err := r.Item(t.Context(), "ENG-1"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("outside %s: %v", outside, err)
			}
		})
	}
}

func TestProjectScopePaginationFailsClosed(t *testing.T) {
	for _, mode := range []string{"missing", "repeated", "duplicate", "budget", "nil"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			r := reader(t, func(_ context.Context, q string, _ map[string]any, out any) error {
				if q == viewerQuery {
					return json.Unmarshal(fixture(t, "viewer"), out)
				}
				if q != projectsQuery {
					t.Fatal("must not read issues after invalid projects")
				}
				calls++
				nodes := []map[string]string{}
				cursor := "same"
				switch mode {
				case "missing":
					cursor = ""
				case "duplicate":
					nodes = append(nodes, map[string]string{"id": alphaProject})
				case "budget":
					cursor = fmt.Sprintf("page-%d", calls)
					for i := range 25 {
						nodes = append(nodes, map[string]string{"id": fmtProject(calls*25 + i)})
					}
				case "nil":
					return json.Unmarshal([]byte(`{}`), out)
				}
				raw, _ := json.Marshal(map[string]any{"projects": map[string]any{"nodes": nodes, "pageInfo": map[string]any{"hasNextPage": true, "endCursor": cursor}}})
				return json.Unmarshal(raw, out)
			}, Config{Scope: "mine"})
			if _, err := r.Snapshot(t.Context()); err == nil || calls > 4 {
				t.Fatalf("calls=%d err=%v", calls, err)
			} else if mode == "budget" && err.Error() != "more than 100 Linear projects match; narrow with projects" {
				t.Fatal(err)
			}
		})
	}
}

func fmtProject(n int) string {
	return "00000000-0000-4000-8000-" + strings.Repeat("0", 8) + fmt.Sprintf("%04d", n)
}

func TestExplicitProjectsIntersectMine(t *testing.T) {
	for _, scope := range []string{"", "mine"} {
		t.Run(scope, func(t *testing.T) {
			r := reader(t, func(_ context.Context, q string, v map[string]any, out any) error {
				if q == viewerQuery {
					return json.Unmarshal(fixture(t, "viewer"), out)
				}
				if q != projectsQuery {
					t.Fatal("unexpected issue query for empty project selection")
				}
				filter := v["filter"].(map[string]any)
				ids := filter["id"].(map[string]any)["in"].([]string)
				if len(ids) != 1 || ids[0] != alphaProject {
					t.Fatal(filter)
				}
				_, mine := filter["or"]
				if mine != (scope == "mine") {
					t.Fatal(filter)
				}
				return json.Unmarshal(fixture(t, "projects-empty"), out)
			}, Config{Scope: scope, Projects: []string{alphaProject}})
			if s, err := r.Snapshot(t.Context()); err != nil || len(s.Items) != 0 {
				t.Fatalf("%+v %v", s, err)
			}
		})
	}
}

func TestProjectConfigUUIDCaseDoesNotChangeScope(t *testing.T) {
	upper := "AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"
	ids := []string{upper}
	r, err := New(func(context.Context, string, map[string]any, any) error { return nil }, Config{Projects: ids})
	if err != nil {
		t.Fatal(err)
	}
	if r.config.Projects[0] != strings.ToLower(upper) || ids[0] != upper {
		t.Fatal("UUID normalization changed caller data or missed canonical case")
	}
	r, err = New(r.query, Config{Team: "ENG", Project: upper})
	if err != nil || r.config.Project != strings.ToLower(upper) {
		t.Fatalf("legacy project case: %+v %v", r, err)
	}
}
