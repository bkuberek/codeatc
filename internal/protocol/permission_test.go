package protocol_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

var (
	claudeModes = []string{"plan", "dontAsk", "manual", "default", "acceptEdits", "auto", "bypassPermissions"}
	codexModes  = []string{"default", "full_auto", "approve_for_me", "bypass", "read-only:on-request", "read-only:never",
		"workspace-write:on-request", "workspace-write:never", "danger-full-access:on-request", "danger-full-access:never"}
)

// Every pair of modes of a provider, with the modes each project mode holds (terminal.md, "Permission order"),
// outside a read folder and in one.
func TestPermissionModeWithin(t *testing.T) {
	claude := map[string][]string{
		// plan is within only plan, auto and bypassPermissions, and nothing but plan is within plan.
		"plan":              {"plan"},
		"dontAsk":           {"dontAsk"},
		"manual":            {"dontAsk", "manual", "default"},
		"default":           {"dontAsk", "manual", "default"},
		"acceptEdits":       {"dontAsk", "manual", "default", "acceptEdits"},
		"auto":              {"plan", "dontAsk", "manual", "default", "acceptEdits", "auto"},
		"bypassPermissions": claudeModes,
	}
	codex := map[string][]string{
		"default":                       {"default", "read-only:on-request", "workspace-write:on-request"},
		"full_auto":                     {"default", "full_auto", "approve_for_me", "read-only:on-request", "read-only:never", "workspace-write:on-request", "workspace-write:never"},
		"approve_for_me":                {"default", "approve_for_me", "read-only:on-request", "workspace-write:on-request"},
		"bypass":                        codexModes,
		"read-only:on-request":          {"read-only:on-request"},
		"read-only:never":               {"read-only:on-request", "read-only:never"},
		"workspace-write:on-request":    {"default", "read-only:on-request", "workspace-write:on-request"},
		"workspace-write:never":         {"default", "full_auto", "approve_for_me", "read-only:on-request", "read-only:never", "workspace-write:on-request", "workspace-write:never"},
		"danger-full-access:on-request": {"default", "read-only:on-request", "workspace-write:on-request", "danger-full-access:on-request"},
		"danger-full-access:never":      {"default", "full_auto", "approve_for_me", "read-only:on-request", "read-only:never", "workspace-write:on-request", "workspace-write:never", "danger-full-access:on-request", "danger-full-access:never"},
	}
	// In a read folder default, full_auto and the read-only and workspace-write pairs run read-only, with their approval.
	codexRead := map[string][]string{
		"default":                       {"default", "read-only:on-request", "workspace-write:on-request"},
		"full_auto":                     {"default", "full_auto", "read-only:on-request", "read-only:never", "workspace-write:on-request", "workspace-write:never"},
		"approve_for_me":                {"default", "approve_for_me", "read-only:on-request", "workspace-write:on-request"},
		"bypass":                        codexModes,
		"read-only:on-request":          {"default", "read-only:on-request", "workspace-write:on-request"},
		"read-only:never":               {"default", "full_auto", "read-only:on-request", "read-only:never", "workspace-write:on-request", "workspace-write:never"},
		"workspace-write:on-request":    {"default", "read-only:on-request", "workspace-write:on-request"},
		"workspace-write:never":         {"default", "full_auto", "read-only:on-request", "read-only:never", "workspace-write:on-request", "workspace-write:never"},
		"danger-full-access:on-request": {"default", "read-only:on-request", "workspace-write:on-request", "danger-full-access:on-request"},
		"danger-full-access:never":      {"default", "full_auto", "approve_for_me", "read-only:on-request", "read-only:never", "workspace-write:on-request", "workspace-write:never", "danger-full-access:on-request", "danger-full-access:never"},
	}
	for _, tc := range []struct {
		provider   string
		modes      []string
		readFolder bool
		holds      map[string][]string
	}{
		{protocol.ProviderClaude, claudeModes, false, claude},
		{protocol.ProviderClaude, claudeModes, true, claude},
		{protocol.ProviderCodex, codexModes, false, codex},
		{protocol.ProviderCodex, codexModes, true, codexRead},
	} {
		if len(tc.holds) != len(tc.modes) {
			t.Fatalf("%s: the table has %d project modes, not %d", tc.provider, len(tc.holds), len(tc.modes))
		}
		for _, project := range tc.modes {
			for _, requested := range tc.modes {
				want := slices.Contains(tc.holds[project], requested)
				if got := protocol.PermissionModeWithin(tc.provider, requested, project, tc.readFolder); got != want {
					t.Errorf("%s %s within %s (read folder %v) = %v, want %v", tc.provider, requested, project, tc.readFolder, got, want)
				}
			}
		}
	}
	// A mode the provider does not take is within nothing, and holds nothing.
	for _, tc := range []struct{ provider, requested, project string }{
		{protocol.ProviderClaude, "Plan", "bypassPermissions"},
		{protocol.ProviderClaude, "plan", "bypass"},
		{protocol.ProviderCodex, "plan", "bypass"},
		{protocol.ProviderCodex, "read-only:on-request", "bypassPermissions"},
		{protocol.ProviderCodex, "", "bypass"},
		{"gemini", "default", "default"},
	} {
		if protocol.PermissionModeWithin(tc.provider, tc.requested, tc.project, false) {
			t.Errorf("%s %q within %q", tc.provider, tc.requested, tc.project)
		}
	}
}

// Every mode of both providers is valid for its own provider only, and shapes near them are refused.
func TestPermissionModesByProvider(t *testing.T) {
	for _, mode := range claudeModes {
		if !protocol.ValidPermissionMode(protocol.ProviderClaude, mode) {
			t.Errorf("claude %s refused", mode)
		}
	}
	for _, mode := range codexModes {
		if !protocol.ValidPermissionMode(protocol.ProviderCodex, mode) {
			t.Errorf("codex %s refused", mode)
		}
	}
	for _, tc := range []struct{ provider, mode string }{
		{protocol.ProviderClaude, ""},
		{protocol.ProviderClaude, "Plan"},
		{protocol.ProviderClaude, "DONTASK"},
		{protocol.ProviderClaude, "full_auto"},
		{protocol.ProviderClaude, "read-only:never"},
		{protocol.ProviderClaude, "bypass"},
		{protocol.ProviderCodex, ""},
		{protocol.ProviderCodex, "workspace-write:"},
		{protocol.ProviderCodex, ":never"},
		{protocol.ProviderCodex, ":"},
		{protocol.ProviderCodex, "Workspace-Write:never"},
		{protocol.ProviderCodex, "workspace-write:Never"},
		{protocol.ProviderCodex, "Full_Auto"},
		{protocol.ProviderCodex, "bypassPermissions"},
		{protocol.ProviderCodex, "plan"},
		{protocol.ProviderCodex, "workspace-write:approve-for-me"},
		{protocol.ProviderCodex, "read-only:untrusted"},
		{protocol.ProviderCodex, "workspace-write:never:extra"},
		{protocol.ProviderCodex, " workspace-write:never"},
		{"gemini", "default"},
	} {
		if protocol.ValidPermissionMode(tc.provider, tc.mode) {
			t.Errorf("%s %q accepted", tc.provider, tc.mode)
		}
	}
}

// A read folder narrows the modes with a sandbox that can be read-only, and atcd keeps the writable roots of the
// workspace-write ones off the read folders.
func TestCodexSandboxOfAMode(t *testing.T) {
	narrows := []string{"default", "full_auto", "read-only:on-request", "read-only:never", "workspace-write:on-request", "workspace-write:never"}
	workspace := []string{"default", "full_auto", "approve_for_me", "workspace-write:on-request", "workspace-write:never"}
	for _, mode := range append(slices.Clone(codexModes), "plan", "") {
		if got := protocol.CodexNarrowsToReadOnly(mode); got != slices.Contains(narrows, mode) {
			t.Errorf("CodexNarrowsToReadOnly(%q) = %v", mode, got)
		}
		if got := protocol.CodexWorkspaceWrite(mode); got != slices.Contains(workspace, mode) {
			t.Errorf("CodexWorkspaceWrite(%q) = %v", mode, got)
		}
	}
}

// The seven modes every atcd takes need no feature; every other does.
func TestPermissionModeNeedsFeature(t *testing.T) {
	basic := map[string][]string{
		protocol.ProviderClaude: {"default", "acceptEdits", "plan", "bypassPermissions"},
		protocol.ProviderCodex:  {"default", "full_auto", "bypass"},
	}
	for provider, modes := range map[string][]string{protocol.ProviderClaude: claudeModes, protocol.ProviderCodex: codexModes} {
		for _, mode := range modes {
			if got := protocol.PermissionModeNeedsFeature(provider, mode); got == slices.Contains(basic[provider], mode) {
				t.Errorf("PermissionModeNeedsFeature(%s, %s) = %v", provider, mode, got)
			}
		}
	}
	if !slices.Contains(protocol.KnownFeatures, protocol.FeatureAllPermissionModes) {
		t.Error("all_permission_modes is not a known feature")
	}
	if protocol.StatusOf(protocol.CodePermissionModeUnsupported) != 409 {
		t.Errorf("permission_mode_unsupported is %d", protocol.StatusOf(protocol.CodePermissionModeUnsupported))
	}
}

// atc_launch takes a permission mode of its provider, and none with a role, whose session runs with the project's.
func TestLabLaunchPermissionMode(t *testing.T) {
	ok := protocol.LabLaunch{Machine: "alpha", Provider: protocol.ProviderCodex, PermissionMode: "read-only:never"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("a Codex pair: %v", err)
	}
	for _, tc := range []struct {
		launch protocol.LabLaunch
		want   string
	}{
		{protocol.LabLaunch{Machine: "alpha", Provider: protocol.ProviderCodex, PermissionMode: "bypassPermissions"}, "not one codex takes"},
		{protocol.LabLaunch{Machine: "alpha", Provider: protocol.ProviderClaude, PermissionMode: "full_auto"}, "not one claude takes"},
		{protocol.LabLaunch{Role: "reviewer", PermissionMode: "plan"}, "name no permission_mode with role"},
		{protocol.LabLaunch{Role: "reviewer", Provider: protocol.ProviderClaude, PermissionMode: "plan"}, "name no permission_mode with role"},
	} {
		if err := tc.launch.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v, want %q", tc.launch, err, tc.want)
		}
	}
}

// Codex 0.180.0's `codex --help` takes -a with on-request and never only: untrusted, and on-failure before it, are
// gone, so a pair that names one would fail the launch in the CLI. Every sandbox pairs with the two it takes.
func TestCodexApprovalPoliciesAreTheOnesTheCLITakes(t *testing.T) {
	for _, sandbox := range []string{"read-only", "workspace-write", "danger-full-access"} {
		for approval, want := range map[string]bool{"on-request": true, "never": true, "untrusted": false, "on-failure": false} {
			mode := sandbox + ":" + approval
			if got := protocol.ValidPermissionMode(protocol.ProviderCodex, mode); got != want {
				t.Errorf("codex %s valid=%v, want %v", mode, got, want)
			}
		}
	}
}
