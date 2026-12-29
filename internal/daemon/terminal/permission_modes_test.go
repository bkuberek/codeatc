package terminal

import (
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestExplicitPermissionModes(t *testing.T) {
	for mode, flags := range map[string][]string{
		"default":   nil,
		"full_auto": {"--sandbox", "workspace-write", "--ask-for-approval", "never"},
		"bypass":    {"--dangerously-bypass-approvals-and-sandbox"},
	} {
		args, err := launchArguments(protocol.LaunchItem{Provider: "codex", PermissionMode: mode}, "", "", "", nil, nil)
		want := append([]string{"--no-daemon"}, flags...)
		if err != nil || !slices.Equal(args, want) {
			t.Fatalf("alias %s: %v, %v", mode, args, err)
		}
	}

	for _, mode := range []string{"acceptEdits", "auto", "manual", "dontAsk", "plan", "bypassPermissions"} {
		item := protocol.LaunchItem{Provider: "claude", PermissionMode: mode}
		args, err := launchArguments(item, "UUID", "", "", nil, nil)
		if err != nil || !slices.Contains(args, mode) {
			t.Fatalf("%s: %v, %v", mode, args, err)
		}
	}
	for _, sandbox := range []string{"read-only", "workspace-write", "danger-full-access"} {
		for _, approval := range []string{"on-request", "never"} {
			mode := sandbox + ":" + approval
			for _, read := range []bool{false, true} {
				item := protocol.LaunchItem{Provider: "codex", PermissionMode: mode}
				if read {
					item.Folder = &protocol.FolderRef{Write: false}
				}
				args, err := launchArguments(item, "", "", "", nil, nil)
				wantSandbox := sandbox
				if read && sandbox == "workspace-write" {
					wantSandbox = "read-only"
				}
				want := []string{"--no-daemon", "--sandbox", wantSandbox, "--ask-for-approval", approval}
				if err != nil || !slices.Equal(args, want) {
					t.Fatalf("%s read=%v: %v, %v", mode, read, args, err)
				}
			}
		}
	}
	for _, read := range []bool{false, true} {
		item := protocol.LaunchItem{Provider: "codex", PermissionMode: "approve_for_me"}
		if read {
			item.Folder = &protocol.FolderRef{Write: false}
		}
		args, err := launchArguments(item, "", "", "", nil, nil)
		if err != nil || !slices.Equal(args, []string{"--no-daemon", "--approve-for-me"}) {
			t.Fatalf("automatic review: %v, %v", args, err)
		}
	}
	for _, mode := range []string{"workspace-write:approve-for-me", "read-only:always", "workspace-write:never:extra", "approve-for-me", "plan"} {
		if protocol.ValidPermissionMode("codex", mode) {
			t.Errorf("accepted %s", mode)
		}
		if _, err := launchArguments(protocol.LaunchItem{Provider: "codex", PermissionMode: mode}, "", "", "", nil, nil); err == nil {
			t.Errorf("launched %s", mode)
		}
	}
}
