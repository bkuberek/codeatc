package protocol_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestWorktreeRootValidationAndExpansion(t *testing.T) {
	for _, value := range []string{"", "/", "~/", "relative", "~/a/../b", "/a//b", "/a/./b", "/a/", "/a\nb"} {
		if protocol.ValidateWorktreeRoot(value) == nil {
			t.Errorf("accepted %q", value)
		}
	}
	for _, value := range []string{"~/worktrees", "/srv/worktrees"} {
		if err := protocol.ValidateWorktreeRoot(value); err != nil {
			t.Error(err)
		}
	}
	if got := protocol.WorktreeRoot("/home/user", "~/worktrees"); got != "/home/user/worktrees" {
		t.Fatal(got)
	}
	if got := protocol.WorktreeRoot("", "~/worktrees"); got != "" {
		t.Fatal(got)
	}
	if got := protocol.WorktreeRoot("", "/srv/worktrees"); got != "/srv/worktrees" {
		t.Fatal(got)
	}
}
