package console_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

// X166: project_worker_cap_max is a runtime setting of GET and PATCH /v1/settings, an integer from 1 to 1000, 20 by
// default and after a reset (console-api.md, "Settings"). It is not a machine's cap: those keep 0 to 100.
func TestProjectWorkerCapMaxRoute(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()
	var got struct {
		Settings struct {
			ProjectWorkerCapMax int `json:"project_worker_cap_max"`
		} `json:"settings"`
		Set      []string       `json:"set"`
		Defaults map[string]any `json:"defaults"`
	}
	owner.get("/v1/settings").json(t, &got)
	if got.Settings.ProjectWorkerCapMax != 20 || got.Defaults[store.SettingProjectWorkerCapMax] != float64(20) ||
		slices.Contains(got.Set, store.SettingProjectWorkerCapMax) {
		t.Fatalf("GET = %+v", got)
	}
	for _, body := range []string{`0`, `1001`, `-1`, `2.5`, `"50"`, `true`} {
		r := owner.patch("/v1/settings", map[string]json.RawMessage{store.SettingProjectWorkerCapMax: json.RawMessage(body)})
		if r.StatusCode != http.StatusBadRequest || r.code() != "invalid" ||
			!strings.Contains(string(r.Body), "project_worker_cap_max is an integer from 1 to 1000") {
			t.Errorf("%s = %d %s", body, r.StatusCode, r.Body)
		}
	}
	if n := h.countEvents("console.settings_changed"); n != 0 {
		t.Fatalf("a refused value wrote %d events", n)
	}
	for _, n := range []int{1, 1000, 50} {
		r := owner.patch("/v1/settings", map[string]int{store.SettingProjectWorkerCapMax: n})
		r.json(t, &got)
		if r.StatusCode != http.StatusOK || got.Settings.ProjectWorkerCapMax != n || !slices.Contains(got.Set, store.SettingProjectWorkerCapMax) {
			t.Fatalf("%d = %d %s", n, r.StatusCode, r.Body)
		}
	}
	if n := h.countEvents("console.settings_changed"); n != 3 {
		t.Fatalf("events = %d, want 3", n)
	}
	owner.patch("/v1/settings", map[string]any{store.SettingProjectWorkerCapMax: nil}).json(t, &got)
	if got.Settings.ProjectWorkerCapMax != 20 || slices.Contains(got.Set, store.SettingProjectWorkerCapMax) {
		t.Fatalf("after a reset = %+v", got)
	}

	// A machine's cap keeps its own range, whatever the ceiling of a project's.
	owner.patch("/v1/settings", map[string]int{store.SettingProjectWorkerCapMax: 1000})
	alpha := h.joinMachine("alpha")
	if r := owner.send(http.MethodPut, "/v1/machines/"+alpha.machineID+"/worker-cap", json.RawMessage(`{"worker_cap": 101}`)); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("a machine cap of 101 = %d %s", r.StatusCode, r.Body)
	}
	if r := owner.patch("/v1/settings", map[string]int{store.SettingDefaultWorkerCap: 101}); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("a default worker cap of 101 = %d %s", r.StatusCode, r.Body)
	}
}
