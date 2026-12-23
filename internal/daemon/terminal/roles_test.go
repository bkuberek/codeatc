package terminal_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// A role session's launch item carries the role's slug (roles.md, "Role launches"): atcd takes it, sets ATC_ROLE to
// it, and names the session for it when the item has no handle.
func TestLaunchOfARoleSession(t *testing.T) {
	r := newRig(t)
	rp := r.newRepo("demo")
	item := r.legacyItem(rp, func(l *protocol.LaunchItem) { l.Role = "reviewer" })
	r.applyLaunch(item)
	r.waitEvent(protocol.EventSessionLaunchStarted, 1)
	rec := r.record()
	if rec.Env["ATC_ROLE"] != "reviewer" {
		t.Errorf("ATC_ROLE = %q, want reviewer", rec.Env["ATC_ROLE"])
	}
	name := "demo-reviewer-" + strings.ToLower(item.LaneID[len(item.LaneID)-6:])
	if !strings.Contains(strings.Join(rec.Args, " "), "--name "+name) {
		t.Errorf("the CLI ran with %q, want the name %s", rec.Args, name)
	}
}
