package terminal

import (
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Each permission mode gives the provider exactly its flags (terminal.md, "Launch command"), and Codex in a folder it
// may not write gets the read-only sandbox where the mode narrows (folders.md, "Who writes").
func TestExplicitPermissionModes(t *testing.T) {
	claudeBase := []string{"--session-id", "UUID", "--name", "alpha-worker", "--remote-control", "alpha-worker", "--settings", `{"promptSuggestionEnabled":false}`}
	for mode, flags := range map[string][]string{
		"default":           nil,
		"acceptEdits":       {"--permission-mode", "acceptEdits"},
		"auto":              {"--permission-mode", "auto"},
		"manual":            {"--permission-mode", "manual"},
		"dontAsk":           {"--permission-mode", "dontAsk"},
		"plan":              {"--permission-mode", "plan"},
		"bypassPermissions": {"--permission-mode", "bypassPermissions"},
	} {
		for _, folder := range []*protocol.FolderRef{nil, {Slug: "notes", Path: "/home/user/notes"}} {
			item := protocol.LaunchItem{Provider: protocol.ProviderClaude, Name: "alpha-worker", PermissionMode: mode, Folder: folder}
			args, err := launchArguments(item, "UUID", "", "", nil, nil)
			want := append(slices.Clone(claudeBase), flags...)
			if err != nil || !slices.Equal(args, want) {
				t.Errorf("claude %s (folder %v): %q, %v; want %q", mode, folder != nil, args, err, want)
			}
		}
	}

	for _, tc := range []struct {
		mode       string
		flags      []string
		readFolder []string
	}{
		{"default", nil, []string{"--sandbox", "read-only"}},
		{"full_auto", []string{"--sandbox", "workspace-write", "--ask-for-approval", "never"}, []string{"--sandbox", "read-only", "--ask-for-approval", "never"}},
		{"bypass", []string{"--dangerously-bypass-approvals-and-sandbox"}, []string{"--dangerously-bypass-approvals-and-sandbox"}},
		{"approve_for_me", []string{"--approve-for-me"}, []string{"--approve-for-me"}},
		{"read-only:on-request", []string{"--sandbox", "read-only", "--ask-for-approval", "on-request"}, []string{"--sandbox", "read-only", "--ask-for-approval", "on-request"}},
		{"read-only:never", []string{"--sandbox", "read-only", "--ask-for-approval", "never"}, []string{"--sandbox", "read-only", "--ask-for-approval", "never"}},
		{"workspace-write:on-request", []string{"--sandbox", "workspace-write", "--ask-for-approval", "on-request"}, []string{"--sandbox", "read-only", "--ask-for-approval", "on-request"}},
		{"workspace-write:never", []string{"--sandbox", "workspace-write", "--ask-for-approval", "never"}, []string{"--sandbox", "read-only", "--ask-for-approval", "never"}},
		{"danger-full-access:on-request", []string{"--sandbox", "danger-full-access", "--ask-for-approval", "on-request"}, []string{"--sandbox", "danger-full-access", "--ask-for-approval", "on-request"}},
		{"danger-full-access:never", []string{"--sandbox", "danger-full-access", "--ask-for-approval", "never"}, []string{"--sandbox", "danger-full-access", "--ask-for-approval", "never"}},
	} {
		for _, folder := range []struct {
			ref   *protocol.FolderRef
			flags []string
		}{
			{nil, tc.flags},
			{&protocol.FolderRef{Slug: "journal", Path: "/home/user/journal", Write: true}, tc.flags},
			{&protocol.FolderRef{Slug: "notes", Path: "/home/user/notes"}, tc.readFolder},
		} {
			item := protocol.LaunchItem{Provider: protocol.ProviderCodex, PermissionMode: tc.mode, Folder: folder.ref}
			args, err := launchArguments(item, "", "", "", nil, nil)
			want := append([]string{"--no-daemon"}, folder.flags...)
			if err != nil || !slices.Equal(args, want) {
				t.Errorf("codex %s (folder %+v): %q, %v; want %q", tc.mode, folder.ref, args, err, want)
			}
		}
	}
}

// A mode the provider does not take fails the launch, whatever its shape.
func TestPermissionModesRefused(t *testing.T) {
	for _, tc := range []struct{ provider, mode string }{
		{protocol.ProviderClaude, ""},
		{protocol.ProviderClaude, "Plan"},
		{protocol.ProviderClaude, "full_auto"},
		{protocol.ProviderClaude, "read-only:never"},
		{protocol.ProviderClaude, "bypass"},
		{protocol.ProviderCodex, ""},
		{protocol.ProviderCodex, "workspace-write:"},
		{protocol.ProviderCodex, ":never"},
		{protocol.ProviderCodex, "Workspace-Write:never"},
		{protocol.ProviderCodex, "Full_Auto"},
		{protocol.ProviderCodex, "bypassPermissions"},
		{protocol.ProviderCodex, "plan"},
		{protocol.ProviderCodex, "workspace-write:approve-for-me"},
		{protocol.ProviderCodex, "read-only:always"},
		{protocol.ProviderCodex, "workspace-write:never:extra"},
		{protocol.ProviderCodex, "approve-for-me"},
	} {
		if protocol.ValidPermissionMode(tc.provider, tc.mode) {
			t.Errorf("%s %q is valid", tc.provider, tc.mode)
		}
		for _, folder := range []*protocol.FolderRef{nil, {Slug: "notes", Path: "/home/user/notes"}} {
			item := protocol.LaunchItem{Provider: tc.provider, Name: "alpha-worker", PermissionMode: tc.mode, Folder: folder}
			if args, err := launchArguments(item, "UUID", "", "", nil, nil); err == nil {
				t.Errorf("%s %q launched with %q", tc.provider, tc.mode, args)
			}
		}
	}
}
