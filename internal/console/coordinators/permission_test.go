package coordinators_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/console/coordinators"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// permissionProject is an autonomous project whose limits leave room for every launch of a test.
func permissionProject(r *rig, claude, codex string) coordinators.ProjectView {
	r.t.Helper()
	return r.project(map[string]any{"slug": "lyra", "name": "Lyra", "repositories": []map[string]any{{"repo_url": "https://github.com/example/lyra"}},
		"autonomy": "autonomous", "max_workers": 20, "launches_per_hour": 0, "claude_permission_mode": claude, "codex_permission_mode": codex})
}

// setModes changes the project's permission modes as the owner.
func (r *rig) setModes(body map[string]any) {
	r.t.Helper()
	if got := r.do(http.MethodPatch, "/v1/projects/lyra", body); got.status != http.StatusOK {
		r.t.Fatalf("project = %d %s", got.status, got.body)
	}
}

// statusOf is the HTTP status a refusal came with.
func statusOf(err error) int {
	var refused *protocol.Error
	if errors.As(err, &refused) {
		return refused.Status
	}
	return 0
}

// A coordinator's launch takes the project's permission mode or a narrower one, compared as atcd runs both in the
// folder the launch runs in; a wider or an incomparable one is refused 403, naming both. The owner takes any.
func TestCoordinatorPermissionModeNarrowsOnly(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureFolders, protocol.FeatureAllPermissionModes)
	p := permissionProject(r, "manual", "workspace-write:on-request")
	r.folder("/v1/projects/lyra/folders", map[string]any{"slug": "notes", "name": "Notes", "paths": map[string]string{"alpha": alpha.home() + "/notes"}}, http.StatusCreated)
	coord := r.coordinator(alpha, p.ID)

	accept := func(provider, mode, folder string) {
		t.Helper()
		in := protocol.LabLaunch{Machine: "alpha", Provider: provider, PermissionMode: mode, Folder: folder, Prompt: "go"}
		if folder == "" {
			in.Mode = protocol.ModeCheckout
		}
		reply, err := alpha.launch(coord.LaneID, in)
		if err != nil {
			t.Fatalf("%s %s (folder %q) refused: %v", provider, mode, folder, err)
		}
		if item := r.specOf(reply.LaneID); mode != "" && item.PermissionMode != mode {
			t.Fatalf("%s %s: the item runs %q", provider, mode, item.PermissionMode)
		}
		r.end(reply.LaneID)
	}
	refuse := func(provider, mode, folder, projectMode string) {
		t.Helper()
		in := protocol.LabLaunch{Machine: "alpha", Provider: provider, PermissionMode: mode, Folder: folder, Prompt: "go"}
		if folder == "" {
			in.Mode = protocol.ModeCheckout
		}
		_, err := alpha.launch(coord.LaneID, in)
		if codeOf(err) != protocol.CodeForbidden || statusOf(err) != http.StatusForbidden ||
			!strings.Contains(err.Error(), "permission_mode "+mode+" ") || !strings.Contains(err.Error(), ", "+projectMode) {
			t.Fatalf("%s %s over %s (folder %q): %v, want 403 naming both", provider, mode, projectMode, folder, err)
		}
	}

	// plan also runs what the auto classifier approves, so it is no narrower than manual.
	for _, mode := range []string{"bypassPermissions", "auto", "acceptEdits", "plan"} {
		refuse("claude", mode, "", "manual")
	}
	for _, mode := range []string{"manual", "default", "dontAsk", ""} {
		accept("claude", mode, "")
	}
	r.setModes(map[string]any{"claude_permission_mode": "plan"})
	refuse("claude", "dontAsk", "", "plan")
	refuse("claude", "manual", "", "plan")
	accept("claude", "plan", "")
	r.setModes(map[string]any{"claude_permission_mode": "auto"})
	accept("claude", "plan", "")

	r.setModes(map[string]any{"codex_permission_mode": "default"})
	refuse("codex", "bypass", "", "default")
	refuse("codex", "danger-full-access:never", "", "default")
	accept("codex", "workspace-write:on-request", "")
	r.setModes(map[string]any{"codex_permission_mode": "workspace-write:on-request"})
	for _, mode := range []string{"workspace-write:never", "approve_for_me", "read-only:never", "full_auto", "danger-full-access:on-request"} {
		refuse("codex", mode, "", "workspace-write:on-request")
	}
	for _, mode := range []string{"workspace-write:on-request", "default", "read-only:on-request"} {
		accept("codex", mode, "")
	}

	// In a read folder default, full_auto and the workspace-write pairs run read-only; approve_for_me and
	// danger-full-access cannot, so there they allow more than a workspace-write project.
	r.setModes(map[string]any{"codex_permission_mode": "workspace-write:never"})
	accept("codex", "approve_for_me", "")
	refuse("codex", "danger-full-access:on-request", "", "workspace-write:never")
	refuse("codex", "approve_for_me", "notes", "workspace-write:never")
	refuse("codex", "danger-full-access:on-request", "notes", "workspace-write:never")
	refuse("codex", "danger-full-access:never", "notes", "workspace-write:never")
	accept("codex", "full_auto", "notes")
	accept("codex", "read-only:never", "notes")

	// The launch queue is held to the same rule.
	_, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Mode: protocol.ModeCheckout, PermissionMode: "bypass", Queue: true, TTL: "30m"})
	if codeOf(err) != protocol.CodeForbidden || !strings.Contains(err.Error(), "permission_mode bypass") {
		t.Errorf("a queued launch with bypass: %v", err)
	}

	// The owner, at a shell or from the browser, launches with any mode the provider takes.
	owner, err := alpha.client.LabLaunch(t.Context(), protocol.LabLaunchRequest{Epoch: alpha.epoch, From: protocol.SendFrom{Kind: protocol.FromOwner},
		LabLaunch: protocol.LabLaunch{Project: "lyra", Machine: "alpha", Provider: "codex", Mode: protocol.ModeCheckout, PermissionMode: "bypass"}})
	if err != nil || r.specOf(owner.LaneID).PermissionMode != "bypass" {
		t.Fatalf("the owner's bypass at a shell = %+v, %v", owner, err)
	}
	r.end(owner.LaneID)
	got := r.do(http.MethodPost, "/v1/launches", map[string]any{"machine": "alpha", "project": "lyra", "provider": "claude", "mode": "checkout", "permission_mode": "bypassPermissions"})
	if got.status != http.StatusCreated {
		t.Fatalf("the owner's bypassPermissions = %d %s", got.status, got.body)
	}
}

// A supervised coordinator's mode is checked before approval and stored for the Approvals card, with copies off.
func TestSupervisedApprovalShowsPermissionMode(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureAllPermissionModes)
	p := permissionProject(r, "manual", "workspace-write:on-request")
	r.setModes(map[string]any{"autonomy": "supervised"})
	coord := r.coordinator(alpha, p.ID)

	for _, tc := range []struct {
		mode, code string
	}{
		{"plan", protocol.CodeInvalid},
		{"Workspace-Write:never", protocol.CodeInvalid},
		{"workspace-write:never", protocol.CodeForbidden},
		{"bypass", protocol.CodeForbidden},
	} {
		_, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Mode: protocol.ModeCheckout, PermissionMode: tc.mode})
		if codeOf(err) != tc.code {
			t.Errorf("%s: %v, want %s", tc.mode, err, tc.code)
		}
	}
	if n := r.countEvents(protocol.EventApprovalRequested); n != 0 {
		t.Fatalf("%d approvals made for refused modes", n)
	}

	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Mode: protocol.ModeCheckout, PermissionMode: "read-only:on-request"})
	if err != nil || reply.Status != protocol.LabAwaitingApproval {
		t.Fatalf("supervised launch = %+v, %v", reply, err)
	}
	a, err := r.st.GetApproval(t.Context(), reply.ApprovalID)
	var asked protocol.LabLaunch
	if err != nil || json.Unmarshal(a.Request, &asked) != nil || asked.PermissionMode != "read-only:on-request" {
		t.Fatalf("approval = %s, %v", a.Request, err)
	}
	plain, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "claude", Mode: protocol.ModeCheckout})
	if err != nil {
		t.Fatal(err)
	}
	a, err = r.st.GetApproval(t.Context(), plain.ApprovalID)
	asked = protocol.LabLaunch{}
	if err != nil || json.Unmarshal(a.Request, &asked) != nil || asked.PermissionMode != "" {
		t.Fatalf("plain approval = %s, %v", a.Request, err)
	}
	got := r.do(http.MethodPost, "/v1/approvals/"+reply.ApprovalID+"/approve", nil)
	var decided struct {
		LaneID string `json:"lane_id"`
	}
	got.json(t, &decided)
	if got.status != http.StatusOK || r.specOf(decided.LaneID).PermissionMode != "read-only:on-request" {
		t.Fatalf("approve = %d %s", got.status, got.body)
	}
}

// A coordinator's relaunch carries the lane's mode, which must still be within the project's as it is now; at the
// supervised level it is refused before an approval is made.
func TestCoordinatorRelaunchKeepsWithinThePermissionMode(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureAllPermissionModes)
	p := permissionProject(r, "manual", "workspace-write:never")
	coord := r.coordinator(alpha, p.ID)
	reply, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "alpha", Provider: "codex", Mode: protocol.ModeCheckout, Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	worker := r.endWith(reply, "")
	r.setModes(map[string]any{"codex_permission_mode": "workspace-write:on-request"})
	_, err = alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: worker.LaneID})
	if codeOf(err) != protocol.CodeForbidden || !strings.Contains(err.Error(), "workspace-write:never") || !strings.Contains(err.Error(), "workspace-write:on-request") {
		t.Fatalf("relaunch with a mode wider than the project's = %v", err)
	}
	r.setModes(map[string]any{"autonomy": "supervised"})
	if _, err := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: worker.LaneID}); codeOf(err) != protocol.CodeForbidden {
		t.Fatalf("supervised relaunch = %v", err)
	}
	if n := r.countEvents(protocol.EventApprovalRequested); n != 0 {
		t.Fatalf("%d approvals made", n)
	}
	r.setModes(map[string]any{"autonomy": "autonomous", "codex_permission_mode": "full_auto"})
	again, err := alpha.relaunch(coord.LaneID, protocol.LabRelaunch{LaneID: worker.LaneID})
	if err != nil || r.specOf(again.LaneID).PermissionMode != "workspace-write:never" {
		t.Fatalf("relaunch within the project's mode = %+v, %v", again, err)
	}
}

// An atcd that does not name all_permission_modes is sent only the modes every atcd takes: any other, named or the
// project's, is refused 409 permission_mode_unsupported for the owner and coordinators alike, before an approval.
func TestOlderAtcdRefusesNewPermissionModes(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureAllPermissionModes)
	r.machine("beta")
	p := permissionProject(r, "default", "default")
	coord := r.coordinator(alpha, p.ID)
	owner := func(machine, provider, mode string) answer {
		t.Helper()
		body := map[string]any{"machine": machine, "project": "lyra", "provider": provider, "mode": "checkout"}
		if mode != "" {
			body["permission_mode"] = mode
		}
		got := r.do(http.MethodPost, "/v1/launches", body)
		if got.status == http.StatusCreated {
			var launched struct {
				LaneID string `json:"lane_id"`
			}
			got.json(t, &launched)
			r.end(launched.LaneID)
		}
		return got
	}
	unsupported := func(got answer) bool {
		var refused protocol.ErrorBody
		got.json(t, &refused)
		return got.status == http.StatusConflict && refused.Error.Code == protocol.CodePermissionModeUnsupported &&
			strings.Contains(refused.Error.Message, "beta")
	}

	for _, tc := range []struct{ provider, mode string }{
		{"claude", "auto"}, {"claude", "manual"}, {"claude", "dontAsk"},
		{"codex", "approve_for_me"}, {"codex", "workspace-write:never"}, {"codex", "read-only:on-request"},
	} {
		if got := owner("beta", tc.provider, tc.mode); !unsupported(got) {
			t.Errorf("the owner's %s %s on beta = %d %s", tc.provider, tc.mode, got.status, got.body)
		}
		if got := owner("alpha", tc.provider, tc.mode); got.status != http.StatusCreated {
			t.Errorf("the owner's %s %s on alpha = %d %s", tc.provider, tc.mode, got.status, got.body)
		}
	}
	for _, tc := range []struct{ provider, mode string }{
		{"claude", "default"}, {"claude", "acceptEdits"}, {"claude", "plan"}, {"claude", "bypassPermissions"},
		{"codex", "default"}, {"codex", "full_auto"}, {"codex", "bypass"},
	} {
		if got := owner("beta", tc.provider, tc.mode); got.status != http.StatusCreated {
			t.Errorf("the owner's %s %s on beta = %d %s", tc.provider, tc.mode, got.status, got.body)
		}
	}

	// The project's own mode is held to it too, on every path.
	r.setModes(map[string]any{"codex_permission_mode": "read-only:never"})
	if got := owner("beta", "codex", ""); !unsupported(got) {
		t.Errorf("the project's read-only:never on beta = %d %s", got.status, got.body)
	}
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", Mode: protocol.ModeCheckout}); codeOf(err) != protocol.CodePermissionModeUnsupported {
		t.Errorf("a coordinator's launch on beta = %v", err)
	}
	r.setModes(map[string]any{"autonomy": "supervised"})
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", Mode: protocol.ModeCheckout, PermissionMode: "read-only:on-request"}); codeOf(err) != protocol.CodePermissionModeUnsupported {
		t.Errorf("a supervised coordinator's launch on beta = %v", err)
	}
	if n := r.countEvents(protocol.EventApprovalRequested); n != 0 {
		t.Errorf("%d approvals made", n)
	}
	r.setModes(map[string]any{"autonomy": "autonomous", "codex_permission_mode": "full_auto"})
	if _, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Machine: "beta", Provider: "codex", Mode: protocol.ModeCheckout, PermissionMode: "default"}); err != nil {
		t.Errorf("a coordinator's default on beta = %v", err)
	}
}

// permission_mode beside role is refused: a role's session runs with the project's mode.
func TestRoleLaunchTakesNoPermissionMode(t *testing.T) {
	r := newRig(t, coordinators.WithTick(time.Hour))
	alpha := r.machine("alpha", protocol.FeatureRoles, protocol.FeatureAllPermissionModes)
	p := permissionProject(r, "default", "default")
	coord := r.coordinator(alpha, p.ID)
	_, err := alpha.launch(coord.LaneID, protocol.LabLaunch{Role: "reviewer", PermissionMode: "plan"})
	if codeOf(err) != protocol.CodeInvalid || statusOf(err) != http.StatusBadRequest || !strings.Contains(err.Error(), "permission_mode") {
		t.Fatalf("role with permission_mode = %v", err)
	}
}
