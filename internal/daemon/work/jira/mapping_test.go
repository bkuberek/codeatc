package jira

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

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

func TestRecordedMapping(t *testing.T) {
	for _, name := range []string{"cloud_first", "cloud_last", "data_center"} {
		t.Run(name, func(t *testing.T) {
			var p page
			if err := json.Unmarshal(fixture(t, name), &p); err != nil {
				t.Fatal(err)
			}
			var states []string
			for _, issue := range p.Issues {
				item := issue.item(nil, false, "")
				if err := item.Validate(); err != nil {
					t.Fatal(err)
				}
				states = append(states, item.State)
				if item.Body != "" {
					t.Fatal("snapshot contains a body")
				}
			}
			want := map[string][]string{"cloud_first": {"todo", "in_review", "blocked"}, "cloud_last": {"todo", "canceled", "backlog"}, "data_center": {"todo", "done"}}[name]
			if !reflect.DeepEqual(states, want) {
				t.Fatalf("states %v, want %v", states, want)
			}
			first := p.Issues[0].item(nil, false, "")
			if name == "cloud_last" {
				if !first.Ready || len(first.BlockedBy) != 0 {
					t.Fatalf("closed and outward links blocked readiness: %+v", first)
				}
			} else if first.Ready || !reflect.DeepEqual(first.BlockedBy, []string{"EXT-2"}) {
				t.Fatalf("outside blocker lost: %+v", first)
			}
			if name == "cloud_first" && (first.Parent != "PRJ-9" || first.Assignee != "Example reader" || first.CreatedAt == 0 || first.UpdatedAt == 0) {
				t.Fatalf("metadata lost: %+v", first)
			}
		})
	}
}

func TestStateOverridesAndUnknown(t *testing.T) {
	var i issue
	i.Fields.Status.Name = "Custom Review"
	i.Fields.Status.Category.Key = "indeterminate"
	if got := i.state(map[string]string{"custom review": protocol.WorkBlocked}); got != protocol.WorkBlocked {
		t.Fatal(got)
	}
	i.Fields.Status.Category.Key = "future"
	if got := i.state(nil); got != protocol.WorkUnknown {
		t.Fatal(got)
	}
	for _, resolution := range []string{"Won't Do", "Duplicate", "Cannot Reproduce"} {
		i.Fields.Status.Category.Key = "done"
		i.Fields.Resolution = &struct {
			Name string `json:"name"`
		}{resolution}
		if got := i.state(nil); got != protocol.WorkCanceled {
			t.Fatal(got)
		}
	}
}

func TestDescriptionAndLimits(t *testing.T) {
	var i issue
	if err := json.Unmarshal(fixture(t, "cloud_detail"), &i); err != nil {
		t.Fatal(err)
	}
	if body := i.item(nil, true, "").Body; body != "Example description\nSecond line\nThird line" {
		t.Fatalf("body %q", body)
	}
	var p page
	if err := json.Unmarshal(fixture(t, "data_center"), &p); err != nil {
		t.Fatal(err)
	}
	if body := p.Issues[0].item(nil, true, "").Body; body != "Example description\nSecond line" {
		t.Fatalf("body %q", body)
	}
	i.Key = "PRJ-1"
	i.Fields.Summary = strings.Repeat("世", 200)
	i.Fields.Description = json.RawMessage(`"` + strings.Repeat("a", protocol.MaxWorkBody+1) + `"`)
	item := i.item(nil, true, "")
	if err := item.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(item.Body) != protocol.MaxWorkBody || len(item.Title) > protocol.MaxWorkTitle {
		t.Fatal("limits not enforced")
	}
}

// The Jira field estimate_field names is the item's estimate; without one, or with no number in it, the item has
// none (work.md, "Jira").
func TestTheEstimateField(t *testing.T) {
	var i issue
	if err := json.Unmarshal([]byte(`{"key":"PRJ-1","fields":{"summary":"x","status":{"name":"To Do","statusCategory":{"key":"new"}},"customfield_10016":3.5,"customfield_2":"big"}}`), &i); err != nil {
		t.Fatal(err)
	}
	if e := i.item(nil, false, "customfield_10016").Estimate; e == nil || *e != 3.5 {
		t.Fatalf("estimate = %v", e)
	}
	for _, field := range []string{"", "customfield_2", "customfield_9"} {
		if e := i.item(nil, false, field).Estimate; e != nil {
			t.Errorf("%q: estimate %v, want none", field, *e)
		}
	}
	// Jira sends an unset custom field as null: no estimate, not 0.
	var unset issue
	if err := json.Unmarshal([]byte(`{"key":"PRJ-2","fields":{"summary":"x","status":{"name":"To Do","statusCategory":{"key":"new"}},"customfield_10016":null}}`), &unset); err != nil {
		t.Fatal(err)
	}
	if e := unset.item(nil, false, "customfield_10016").Estimate; e != nil {
		t.Errorf("a null estimate field = %v, want none", *e)
	}
	if _, err := ParseConfig("PRJ", json.RawMessage(`{"url":"https://jira.example.com","token_file":"/home/user/token","deployment":"cloud","estimate_field":"summary"}`)); err == nil {
		t.Error("an estimate_field that is no custom field was taken")
	}
	r, err := New("PRJ", Config{URL: "https://jira.example.com", TokenFile: "/home/user/token", Deployment: "cloud", EstimateField: "customfield_10016"}, nil)
	if err != nil || !strings.HasSuffix(r.fields(), ",customfield_10016") {
		t.Fatalf("fields = %v, %v", r, err)
	}
}
