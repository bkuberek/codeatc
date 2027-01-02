package console_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

// X172: approvals_in_inbox is a runtime setting of GET and PATCH /v1/settings, a boolean, off by default and after a
// reset (console-api.md, "Settings").
func TestApprovalsInInboxRoute(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()
	var got struct {
		Settings struct {
			ApprovalsInInbox bool `json:"approvals_in_inbox"`
		} `json:"settings"`
		Set      []string       `json:"set"`
		Defaults map[string]any `json:"defaults"`
	}
	owner.get("/v1/settings").json(t, &got)
	if got.Settings.ApprovalsInInbox || got.Defaults[store.SettingApprovalsInInbox] != false || slices.Contains(got.Set, store.SettingApprovalsInInbox) {
		t.Fatalf("GET = %+v", got)
	}
	for _, body := range []string{`1`, `"true"`, `"yes"`, `{}`} {
		r := owner.patch("/v1/settings", map[string]json.RawMessage{store.SettingApprovalsInInbox: json.RawMessage(body)})
		if r.StatusCode != http.StatusBadRequest || r.code() != "invalid" || !strings.Contains(string(r.Body), "approvals_in_inbox is true or false") {
			t.Errorf("%s = %d %s", body, r.StatusCode, r.Body)
		}
	}
	r := owner.patch("/v1/settings", map[string]bool{store.SettingApprovalsInInbox: true})
	r.json(t, &got)
	if r.StatusCode != http.StatusOK || !got.Settings.ApprovalsInInbox || !slices.Contains(got.Set, store.SettingApprovalsInInbox) {
		t.Fatalf("on = %d %s", r.StatusCode, r.Body)
	}
	if n := h.countEvents("console.settings_changed"); n != 1 {
		t.Fatalf("events = %d, want 1", n)
	}
	owner.patch("/v1/settings", map[string]any{store.SettingApprovalsInInbox: nil}).json(t, &got)
	if got.Settings.ApprovalsInInbox || slices.Contains(got.Set, store.SettingApprovalsInInbox) {
		t.Fatalf("after a reset = %+v", got)
	}
}
