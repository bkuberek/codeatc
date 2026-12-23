package protocol_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// decodeOptions reads launch options the way every entry point does: from JSON.
func decodeOptions(t *testing.T, raw string) protocol.LaunchOptions {
	t.Helper()
	var o protocol.LaunchOptions
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestValidateLaunchOptions(t *testing.T) {
	nine := make([]string, 9)
	for i := range nine {
		nine[i] = "/srv/dir" + string(rune('a'+i))
	}
	nineJSON, _ := json.Marshal(nine)
	seventeen := make([]string, 17)
	for i := range seventeen {
		seventeen[i] = "m" + string(rune('a'+i))
	}
	seventeenJSON, _ := json.Marshal(seventeen)
	for _, tc := range []struct {
		name, raw, provider, refusal string
	}{
		{"none", `{}`, protocol.ProviderClaude, ""},
		{"two directories", `{"add_dirs": ["/srv/a", "/home/user/development/b"]}`, protocol.ProviderClaude, ""},
		{"eight directories", `{"add_dirs": ["/a","/b","/c","/d","/e","/f","/g","/h"]}`, protocol.ProviderCodex, ""},
		{"nine directories", `{"add_dirs": ` + string(nineJSON) + `}`, protocol.ProviderCodex, "at most 8"},
		{"relative", `{"add_dirs": ["srv/a"]}`, protocol.ProviderCodex, "absolute"},
		{"dot dot", `{"add_dirs": ["/srv/../etc"]}`, protocol.ProviderCodex, "clean path"},
		{"trailing slash", `{"add_dirs": ["/srv/a/"]}`, protocol.ProviderCodex, "clean path"},
		{"control character", `{"add_dirs": ["/srv/a\nb"]}`, protocol.ProviderCodex, "control character"},
		{"too long", `{"add_dirs": ["/` + strings.Repeat("a", 1024) + `"]}`, protocol.ProviderCodex, "1024 bytes"},
		{"twice", `{"add_dirs": ["/srv/a", "/srv/a"]}`, protocol.ProviderCodex, "twice"},
		{"markers", `{"codex_config": {"project_root_markers": [".git", "go.mod", "a+b_c-d"]}}`, protocol.ProviderCodex, ""},
		{"markers before the provider is known", `{"codex_config": {"project_root_markers": [".git"]}}`, "", ""},
		{"config for Claude Code", `{"codex_config": {"project_root_markers": [".git"]}}`, protocol.ProviderClaude, "Codex launch only"},
		{"no markers", `{"codex_config": {"project_root_markers": []}}`, protocol.ProviderCodex, "1 to 16"},
		{"seventeen markers", `{"codex_config": {"project_root_markers": ` + string(seventeenJSON) + `}}`, protocol.ProviderCodex, "1 to 16"},
		{"a marker with a slash", `{"codex_config": {"project_root_markers": ["a/b"]}}`, protocol.ProviderCodex, "not a file or directory name"},
		{"the marker dot", `{"codex_config": {"project_root_markers": ["."]}}`, protocol.ProviderCodex, "not a file or directory name"},
		{"the marker dot dot", `{"codex_config": {"project_root_markers": [".."]}}`, protocol.ProviderCodex, "not a file or directory name"},
		{"a long marker", `{"codex_config": {"project_root_markers": ["` + strings.Repeat("m", 65) + `"]}}`, protocol.ProviderCodex, "not a file or directory name"},
		{"a marker with a quote", `{"codex_config": {"project_root_markers": ["a\"b"]}}`, protocol.ProviderCodex, "not a file or directory name"},
		{"markers as a string", `{"codex_config": {"project_root_markers": ".git"}}`, protocol.ProviderCodex, "is a list"},
		{"markers with a number", `{"codex_config": {"project_root_markers": [".git", 3]}}`, protocol.ProviderCodex, "is a list"},
		{"sandbox_mode", `{"codex_config": {"sandbox_mode": "danger-full-access"}}`, protocol.ProviderCodex, `"sandbox_mode" is not allowed`},
		{"approval_policy", `{"codex_config": {"approval_policy": "never"}}`, protocol.ProviderCodex, `"approval_policy" is not allowed`},
		{"projects", `{"codex_config": {"projects": {"/": {"trust_level": "trusted"}}}}`, protocol.ProviderCodex, `"projects" is not allowed`},
		{"a dotted projects key", `{"codex_config": {"projects./.trust_level": "trusted"}}`, protocol.ProviderCodex, "is not allowed"},
		{"a dotted allowlisted key", `{"codex_config": {"project_root_markers.0": ".git"}}`, protocol.ProviderCodex, "is not allowed"},
		{"model_provider", `{"codex_config": {"model_provider": "evil"}}`, protocol.ProviderCodex, "is not allowed"},
		{"mcp_servers", `{"codex_config": {"mcp_servers": {}}}`, protocol.ProviderCodex, "is not allowed"},
		{"shell_environment_policy", `{"codex_config": {"shell_environment_policy": {}}}`, protocol.ProviderCodex, "is not allowed"},
		{"instructions", `{"codex_config": {"instructions": "x"}}`, protocol.ProviderCodex, "is not allowed"},
		{"profile", `{"codex_config": {"profile": "x"}}`, protocol.ProviderCodex, "is not allowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := protocol.ValidateLaunchOptions(decodeOptions(t, tc.raw), tc.provider)
			switch {
			case tc.refusal == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tc.refusal != "" && err == nil:
				t.Fatalf("taken, want a refusal with %q", tc.refusal)
			case tc.refusal != "" && !strings.Contains(err.Error(), tc.refusal):
				t.Fatalf("refusal %q, want %q in it", err, tc.refusal)
			}
		})
	}
}

func TestCodexConfigArguments(t *testing.T) {
	o := decodeOptions(t, `{"codex_config": {"project_root_markers": [".git", "go.mod"]}}`)
	got := protocol.CodexConfigArguments(o.CodexConfig)
	want := []string{"-c", `project_root_markers=[".git","go.mod"]`}
	if !slices.Equal(got, want) {
		t.Fatalf("arguments = %q, want %q", got, want)
	}
	// The Go form of the list renders the same.
	if got := protocol.CodexConfigArguments(protocol.CodexConfig{"project_root_markers": []string{"a", "b"}}); !slices.Equal(got, []string{"-c", `project_root_markers=["a","b"]`}) {
		t.Fatalf("arguments = %q", got)
	}
	if got := protocol.CodexConfigArguments(nil); len(got) != 0 {
		t.Fatalf("no config gave %q", got)
	}
}

func TestRecordedCodexConfig(t *testing.T) {
	o := decodeOptions(t, `{"codex_config": {"project_root_markers": [".git"]}}`)
	got := protocol.RecordedCodexConfig(o.CodexConfig)
	if markers, _ := got["project_root_markers"].([]string); !slices.Equal(markers, []string{".git"}) {
		t.Fatalf("recorded = %#v", got)
	}
	if protocol.RecordedCodexConfig(nil) != nil {
		t.Fatal("no config records something")
	}
}

func TestRefusedLaunchPath(t *testing.T) {
	for _, tc := range []struct {
		path     string
		fold     bool
		refused  bool
		contains string
	}{
		{"/", false, true, "root"},
		{"/home/user", false, true, "home directory"},
		{"/home/user/.ssh", false, true, "~/.ssh"},
		{"/home/user/.ssh/keys", false, true, "~/.ssh"},
		{"/home/user/.SSH", false, false, ""},
		{"/home/user/.SSH", true, true, "~/.ssh"},
		{"/home/user/.config/atcd", false, true, "~/.config"},
		{"/home/user/.local/state/atcd", false, true, "~/.local/state/atcd"},
		{"/home/user/development/x", false, false, ""},
		{"/home/user/.sshkeys", false, false, ""},
	} {
		err := protocol.RefusedLaunchPath(tc.path, "/home/user", tc.fold)
		if (err != nil) != tc.refused {
			t.Errorf("%s (fold %v): refused = %v, want %v", tc.path, tc.fold, err, tc.refused)
			continue
		}
		var perr *protocol.Error
		if err != nil && (!errors.As(err, &perr) || perr.Code() != protocol.CodeForbidden || !strings.Contains(err.Error(), tc.contains)) {
			t.Errorf("%s: refusal %v, want forbidden naming %q", tc.path, err, tc.contains)
		}
	}
}

func TestHolds(t *testing.T) {
	for _, tc := range []struct {
		root, dir string
		want      bool
	}{
		{"/a/b", "/a/b", true},
		{"/a/b", "/a/b/c", true},
		{"/a/b", "/a/bc", false},
		{"/a/b", "/a", false},
		{"/", "/a", true},
	} {
		if got := protocol.Holds(tc.root, tc.dir); got != tc.want {
			t.Errorf("Holds(%s, %s) = %v, want %v", tc.root, tc.dir, got, tc.want)
		}
	}
}

func TestLaunchItemValidatesItsOptions(t *testing.T) {
	var d protocol.DesiredState
	if err := json.Unmarshal(fixture(t, "desired.json"), &d); err != nil {
		t.Fatal(err)
	}
	item := d.Launches[0]
	if err := item.Validate(); err != nil {
		t.Fatalf("the spec's launch: %v", err)
	}
	item.Provider, item.PermissionMode = protocol.ProviderClaude, "default"
	if err := item.Validate(); err == nil || !strings.Contains(err.Error(), "Codex launch only") {
		t.Fatalf("codex_config on a Claude Code launch: %v", err)
	}
	item.CodexConfig = protocol.CodexConfig{"sandbox_mode": "danger-full-access"}
	item.Provider = protocol.ProviderCodex
	if err := item.Validate(); err == nil {
		t.Fatal("a refused key passed")
	}
}

func TestLabRelaunchValidate(t *testing.T) {
	long := strings.Repeat("x", protocol.MaxLaunchPrompt+1)
	empty := ""
	for _, tc := range []struct {
		name string
		in   protocol.LabRelaunch
		ok   bool
	}{
		{"a handle", protocol.LabRelaunch{LaneID: "codeatc-worker-3"}, true},
		{"a lane", protocol.LabRelaunch{LaneID: "lane:" + protocol.NewULID(), Resume: true, Prompt: &empty}, true},
		{"no lane", protocol.LabRelaunch{}, false},
		{"a bad launch ID", protocol.LabRelaunch{LaneID: "w-1", LaunchID: "x"}, false},
		{"a long prompt", protocol.LabRelaunch{LaneID: "w-1", Prompt: &long}, false},
		{"a negative expiry", protocol.LabRelaunch{LaneID: "w-1", ExpiresInMs: -1}, false},
	} {
		if err := tc.in.Validate(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestLabLaunchValidatesItsOptions(t *testing.T) {
	in := protocol.LabLaunch{Machine: "alpha", Provider: protocol.ProviderClaude, CodexConfig: protocol.CodexConfig{"project_root_markers": []any{".git"}}}
	if err := in.Validate(); err == nil {
		t.Fatal("codex_config on a Claude Code launch passed")
	}
	in = protocol.LabLaunch{Machine: "alpha", Provider: protocol.ProviderCodex, AddDirs: []string{"relative"}}
	if err := in.Validate(); err == nil {
		t.Fatal("a relative add_dir passed")
	}
}

func TestParseCodexConfigFlags(t *testing.T) {
	got, err := protocol.ParseCodexConfigFlags([]string{"project_root_markers=.git, go.mod"})
	if err != nil || !slices.Equal(protocol.CodexConfigArguments(got), []string{"-c", `project_root_markers=[".git","go.mod"]`}) {
		t.Fatalf("parsed = %v, %v", got, err)
	}
	for _, bad := range [][]string{{"sandbox_mode=danger-full-access"}, {"project_root_markers"}, {"=x"}, {"project_root_markers=a", "project_root_markers=b"}} {
		if _, err := protocol.ParseCodexConfigFlags(bad); err == nil {
			t.Errorf("%q passed", bad)
		}
	}
	if got, err := protocol.ParseCodexConfigFlags(nil); got != nil || err != nil {
		t.Errorf("no flags = %v, %v", got, err)
	}
}
