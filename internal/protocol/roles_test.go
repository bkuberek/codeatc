package protocol_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestRoleSlugs(t *testing.T) {
	for _, s := range []string{"planner", "reviewer", "notes-manager", "a", "a1234567890123456789012345678901"} {
		if !protocol.ValidRoleSlug(s) {
			t.Errorf("%q refused", s)
		}
	}
	for _, s := range append([]string{"", "1planner", "Planner", "plan ner", "a12345678901234567890123456789012", "-x"}, protocol.ReservedRoleSlugs...) {
		if protocol.ValidRoleSlug(s) {
			t.Errorf("%q accepted", s)
		}
	}
	if !protocol.ValidSessionRole("coordinator") || !protocol.ValidSessionRole("planner") || protocol.ValidSessionRole("owner") {
		t.Error("session roles: the built-ins and slugs, not reserved words")
	}
}

func TestRoleAddresses(t *testing.T) {
	cases := []struct {
		address       string
		role, project string
		ok            bool
	}{
		{"planner:codeatc", "planner", "codeatc", true},
		{"reviewer:atc-tower", "reviewer", "atc-tower", true},
		{"coordinator:codeatc", "", "", false},
		{"lane:01JF4", "", "", false},
		{"planner:", "", "", false},
		{"Planner:x", "", "", false},
	}
	for _, c := range cases {
		role, project, ok := protocol.SplitRoleAddress(c.address)
		if role != c.role || project != c.project || ok != c.ok {
			t.Errorf("%s: %q %q %v", c.address, role, project, ok)
		}
	}
	for _, a := range []string{"planner:codeatc", "coordinator:codeatc", "handle:x-worker-1"} {
		if !protocol.ValidAddressForm(a) {
			t.Errorf("%s refused", a)
		}
	}
	for _, a := range []string{"owner:codeatc", "planner:a:b", "Planner:x"} {
		if protocol.ValidAddressForm(a) {
			t.Errorf("%s accepted", a)
		}
	}
	if protocol.OtherProvider("claude") != "codex" || protocol.OtherProvider("codex") != "claude" {
		t.Error("other provider")
	}
}

func TestLabLaunchRole(t *testing.T) {
	ok := []protocol.LabLaunch{
		{Role: "reviewer"},
		{Role: "reviewer", ForLane: "codeatc-worker-3", Provider: "codex", Machine: "alpha"},
		{Machine: "alpha", Provider: "claude"},
		// No machine, or auto, asks the console to place the worker (coordinators.md, "Automatic placement").
		{Provider: "claude"},
		{Machine: "auto", Provider: "claude"},
	}
	for _, l := range ok {
		if err := l.Validate(); err != nil {
			t.Errorf("%+v: %v", l, err)
		}
	}
	bad := []protocol.LabLaunch{
		{Role: "owner"},
		{Role: "reviewer", Repository: "web"},
		{Role: "reviewer", IssueRef: "bd-1"},
		{Role: "reviewer", Provider: "gpt"},
		{Machine: "alpha", Provider: "claude", ForLane: "x"},
		{Machine: "any", Provider: "claude"},
	}
	for _, l := range bad {
		if l.Validate() == nil {
			t.Errorf("%+v accepted", l)
		}
	}
}
