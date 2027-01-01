package discovery_test

import (
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/protocol"
)

const claudePromptRaised = "claude/2.1.353/linux/waiting-permission"

// fallbackRig lays out the Claude Code 2.1.353 session that waits on a permission prompt, and rejects its registry
// file, so the transcript decides (session-discovery.md, "Format drift"). Claude Code 2.1.353 writes the assistant
// tool_use record that raises a prompt only after the prompt is answered, so the transcript of the open prompt ends
// at the user record of the turn, as the one of a turn that thinks does.
func fallbackRig(t *testing.T, screen *screenSource) *rig {
	t.Helper()
	c := caseNamed(t, claudePromptRaised)
	r := newRigWith(t, c, func(cfg *discovery.Config) {
		if screen != nil {
			screen.Source, cfg.Tmux = cfg.Tmux, screen
		}
	})
	reg := filepath.Join(r.home, ".claude", "sessions", strconv.Itoa(3704088)+".json")
	mustWrite(t, reg, `{"pid":"3704088","sessionId":"bfbacc1c-7433-4487-8a2d-cc98f9d33070"}`)
	// The process table says where the process runs: the folder whose newest transcript decides.
	r.procs.CwdOf[3704088] = "/tmp/p766256/p1802b4/p3624f7/p457140/p582815/p1641ec"
	return r
}

// A transcript cannot tell an open permission prompt from a turn that is still thinking, so a session read without
// its registry reads the prompt from its screen.
func TestClaudePermissionPromptWithoutRegistryIsReadFromTheScreen(t *testing.T) {
	screen := &screenSource{view: promptCapture(t, "claude-2.1.353-real-dialog-bash.ansi")}
	r := fallbackRig(t, screen)
	r.step(0)
	row := onlyRow(t, r)
	if row.State != protocol.StateWaitingForInput || row.StateReason != protocol.StateReasonAwaitingPermission || row.StateSource != protocol.SourceProcess {
		t.Fatalf("open prompt=%+v", row)
	}
	if !slices.Contains(row.Warnings, "registry_invalid") {
		t.Fatalf("warnings=%v", row.Warnings)
	}
}

// With no screen to read, the transcript's user record reads as a running turn, and the row says where it got that.
func TestClaudePermissionPromptWithoutRegistryOrScreenReadsAsWorkingFromTheTranscript(t *testing.T) {
	r := fallbackRig(t, nil)
	r.step(0)
	row := onlyRow(t, r)
	if row.State != protocol.StateWorking || row.StateSource != protocol.SourceTranscript {
		t.Fatalf("no screen=%+v", row)
	}
	if !slices.Contains(row.Warnings, "registry_invalid") {
		t.Fatalf("warnings=%v", row.Warnings)
	}
}
