package schedules

import (
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// A null character in a schedule's name or in its action's text is 400 invalid on create and on change: Postgres
// refuses it in text and in jsonb, and a 500 would have the owner retry a request that cannot succeed (X126).
func TestANullCharacterInASchedulesTextIsInvalid(t *testing.T) {
	r := newRig(t)
	send := func(to, body string) map[string]any {
		return map[string]any{"kind": "send", "to": to, "body": body}
	}
	for name, body := range map[string]map[string]any{
		"a send body": {"name": "nul", "cron": "@daily", "action": send("name:x", "done \x00 here")},
		"a name":      {"name": "nu\x00l", "cron": "@daily", "action": send("name:x", "x")},
		"a target":    {"name": "nul", "cron": "@daily", "action": send("name:x\x00", "x")},
	} {
		if got := r.do(http.MethodPost, protocol.PathSchedules, body); got.status != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
			t.Errorf("create with a NUL in %s = %d %s, want 400 invalid", name, got.status, got.body)
		}
	}
	made := r.create(map[string]any{"name": "ok", "cron": "@daily", "action": send("name:x", "x")})
	got := r.do(http.MethodPatch, protocol.PathSchedules+"/"+made.ID, map[string]any{"action": send("name:x", "a\x00b")})
	if got.status != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
		t.Errorf("change with a NUL in the body = %d %s, want 400 invalid", got.status, got.body)
	}
	got = r.do(http.MethodPatch, protocol.PathSchedules+"/"+made.ID, map[string]any{"name": "a\x00b"})
	if got.status != http.StatusBadRequest || got.code() != protocol.CodeInvalid {
		t.Errorf("rename with a NUL = %d %s, want 400 invalid", got.status, got.body)
	}
}
