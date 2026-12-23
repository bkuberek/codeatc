package protocol_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestValidHandle(t *testing.T) {
	ulid := protocol.NewULID()
	for _, tc := range []struct {
		handle string
		ok     bool
	}{
		{"a", true},
		{"codeatc-worker-12", true},
		{"0-9", true},
		{strings.Repeat("a", 64), true},
		{strings.Repeat("a", 65), false},
		{"", false},
		{"-a", false},
		{"a-", false},
		{"A", false},
		{"a_b", false},
		{"a.b", false},
		{"a b", false},
		{"a:b", false},
		{"é", false},
		{"owner", false},
		{strings.ToLower(ulid), false},
		{ulid, false},
		{"owners", true},
	} {
		if err := protocol.ValidHandle(tc.handle); (err == nil) != tc.ok {
			t.Errorf("ValidHandle(%q) = %v, want ok %v", tc.handle, err, tc.ok)
		}
	}
}

func TestHandleFromName(t *testing.T) {
	ulid := protocol.NewULID()
	for _, tc := range []struct{ name, want string }{
		{"Review Bot", "review-bot"},
		{"  --Fix: the  bug!!  ", "fix-the-bug"},
		{"cfg-42", "cfg-42"},
		{"Café au lait", "caf-au-lait"},
		{strings.Repeat("ab-", 30), strings.TrimRight(strings.Repeat("ab-", 30)[:64], "-")},
		{"!!!", ""},
		{"Owner", ""},
		{ulid, ""},
		{strings.ToLower(ulid), ""},
	} {
		if got := protocol.HandleFromName(tc.name); got != tc.want {
			t.Errorf("HandleFromName(%q) = %q, want %q", tc.name, got, tc.want)
		}
		if got := protocol.HandleFromName(tc.name); got != "" && protocol.ValidHandle(got) != nil {
			t.Errorf("HandleFromName(%q) = %q, which is no handle", tc.name, got)
		}
	}
}

func TestDefaultHandles(t *testing.T) {
	if got := protocol.DefaultHandleN("codeatc", protocol.RoleWorker, 12); got != "codeatc-worker-12" {
		t.Errorf("default = %q", got)
	}
	if got := protocol.HandlePrefix("", "Beta.local"); got != "beta-local" {
		t.Errorf("a project-less prefix = %q", got)
	}
	if got := protocol.HandlePrefix("codeatc", "beta"); got != "codeatc" {
		t.Errorf("a project's prefix = %q", got)
	}
	long := strings.Repeat("x", 30) + "-" + strings.Repeat("y", 40)
	got := protocol.DefaultHandleN(long, protocol.RoleCoordinator, 123)
	if len(got) > protocol.MaxHandle || !strings.HasSuffix(got, "-coordinator-123") || protocol.ValidHandle(got) != nil {
		t.Errorf("a long prefix makes %q (%d)", got, len(got))
	}
	// A cut that ends at a hyphen trims it.
	hyphen := strings.Repeat("x", 54) + "-yyyy"
	if got := protocol.DefaultHandleN(hyphen, protocol.RoleWorker, 1); got != strings.Repeat("x", 54)+"-worker-1" || protocol.ValidHandle(got) != nil {
		t.Errorf("a cut at a hyphen makes %q", got)
	}
	if got := protocol.SuffixedHandle(strings.Repeat("a", 64), 2); got != strings.Repeat("a", 62)+"-2" {
		t.Errorf("suffixed = %q", got)
	}
	if got := protocol.SuffixedHandle("review-bot", 3); got != "review-bot-3" {
		t.Errorf("suffixed = %q", got)
	}
	lane := "01JF2SESS10N0000000000ABC1"
	if got := protocol.TmuxFallbackName("codeatc-worker-3", lane); got != "lab-codeatc-worker-3-00abc1" {
		t.Errorf("fallback = %q", got)
	}
	if protocol.HandleCounterKey("codeatc", "worker") != "codeatc-worker" {
		t.Error("the counter key is <prefix>-<role>")
	}
}

func TestParseLaneRef(t *testing.T) {
	ulid := protocol.NewULID()
	for _, tc := range []struct {
		value string
		want  protocol.LaneRef
		ok    bool
	}{
		{ulid, protocol.LaneRef{LaneID: ulid}, true},
		{strings.ToLower(ulid), protocol.LaneRef{LaneID: ulid}, true},
		{"lane:" + ulid, protocol.LaneRef{LaneID: ulid}, true},
		{"codeatc-worker-2", protocol.LaneRef{Handle: "codeatc-worker-2"}, true},
		{"handle:codeatc-worker-2", protocol.LaneRef{Handle: "codeatc-worker-2"}, true},
		{"lane:codeatc", protocol.LaneRef{}, false},
		{"handle:Bad", protocol.LaneRef{}, false},
		{"owner", protocol.LaneRef{}, false},
		{"", protocol.LaneRef{}, false},
	} {
		got, err := protocol.ParseLaneRef(tc.value)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("ParseLaneRef(%q) = %+v, %v; want %+v ok %v", tc.value, got, err, tc.want, tc.ok)
		}
	}
}

func TestRefusedPlaces(t *testing.T) {
	const home = "/home/user"
	for _, tc := range []struct {
		path    string
		fold    bool
		refused bool
	}{
		{"/", false, true},
		{"/home/user", false, true},
		{"/home/user/", false, true},
		{"/home/user/development", false, false},
		{"/home/user/development/.ssh", false, false},
		{"/tmp", false, false},
		{"/home/user/.sshkeys", false, false},
		{"/home/user/.local/state", false, false},
		{"/home/user/.local/state/atcd", false, true},
		{"/home/user/.local/state/atcd/credential", false, true},
		{"/home/user/Library/Keychains/login.keychain-db", false, true},
		{"/home/user/.SSH", false, false},
		{"/home/user/.SSH", true, true},
		{"/home/user/.Config/gh", true, true},
	} {
		_, refused := protocol.RefusedPlace(tc.path, home, tc.fold)
		if refused != tc.refused {
			t.Errorf("RefusedPlace(%q, fold %v) = %v, want %v", tc.path, tc.fold, refused, tc.refused)
		}
	}
	for _, dir := range protocol.RefusedDirectories {
		for _, p := range []string{home + "/" + dir, home + "/" + dir + "/below/it"} {
			if rule, refused := protocol.RefusedPlace(p, home, false); !refused || !strings.Contains(rule, dir) {
				t.Errorf("RefusedPlace(%q) = %q, %v", p, rule, refused)
			}
		}
	}
	// On macOS the home directory itself compares ignoring case too.
	if _, refused := protocol.RefusedPlace("/users/user", "/Users/user", true); !refused {
		t.Error("the home in another case is not refused on macOS")
	}
	if _, refused := protocol.RefusedPlace("/users/user", "/Users/user", false); refused {
		t.Error("the home in another case is refused on Linux")
	}
	if _, refused := protocol.RefusedPlace("/home/user/.ssh", "", false); refused {
		t.Error("with no home, only the root is refused")
	}
	if !protocol.FoldsCase("darwin") || protocol.FoldsCase("linux") {
		t.Error("only macOS folds case")
	}
}

func TestFeatures(t *testing.T) {
	got := protocol.KnownFeaturesOf([]string{"tmux_rename", "warp_drive", "handles", "handles"})
	if strings.Join(got, ",") != "handles,tmux_rename" {
		t.Errorf("known features = %v", got)
	}
	var req protocol.SessionRequest
	if err := json.Unmarshal([]byte(`{"protocol":1,"labd_version":"0.3.0","manifest":{"hostname":"h","os":"linux","arch":"amd64","tmux":{},"providers":[]},"features":["handles"]}`), &req); err != nil {
		t.Fatal(err)
	}
	if err := req.Validate(); err != nil || !protocol.HasFeature(req.Features, protocol.FeatureHandles) {
		t.Errorf("a session open with features: %v %v", err, req.Features)
	}
	req.Features = make([]string, protocol.MaxFeatures+1)
	if req.Validate() == nil {
		t.Error("too many features pass")
	}
}

func TestTmuxRenameItemAndLaunchNaming(t *testing.T) {
	lane := protocol.NewULID()
	ok := protocol.TmuxRenameItem{LaneID: lane, Generation: 1, Name: "lab-codeatc-worker-1", RequestedAt: 1765690000000}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []protocol.TmuxRenameItem{
		{LaneID: "x", Generation: 1, Name: "lab-a"},
		{LaneID: lane, Generation: 0, Name: "lab-a"},
		{LaneID: lane, Generation: 1, Name: "lab-a:1"},
		{LaneID: lane, Generation: 1, Name: ""},
		{LaneID: lane, Generation: 1, Name: "lab-a"},
	} {
		if bad.Validate() == nil {
			t.Errorf("%+v passes", bad)
		}
	}
	state, dropped := protocol.DesiredState{TmuxRenames: []protocol.TmuxRenameItem{ok, {LaneID: lane}}}.Sanitize()
	if len(state.TmuxRenames) != 1 || len(dropped) != 1 {
		t.Errorf("sanitize kept %v, dropped %v", state.TmuxRenames, dropped)
	}
	item := protocol.LaunchItem{LaneID: lane}
	if item.TmuxSessionOf() != "lab-"+strings.ToLower(lane) {
		t.Errorf("a launch stored before handles names %q", item.TmuxSessionOf())
	}
	item.TmuxSession = "lab-codeatc-worker-1"
	if item.TmuxSessionOf() != "lab-codeatc-worker-1" {
		t.Errorf("a launch names %q", item.TmuxSessionOf())
	}
}
