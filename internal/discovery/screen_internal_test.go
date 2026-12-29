package discovery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScreenRecognition(t *testing.T) {
	capture := func(name string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "tmux", "testdata", "command-prompts", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	// above inserts rows directly above the lowest composer row of a capture.
	above := func(view, rows string) string {
		t.Helper()
		lines := strings.Split(view, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			plain := strings.TrimSpace(screenANSI.ReplaceAllString(lines[i], ""))
			if strings.HasPrefix(plain, "›") {
				return strings.Join(lines[:i], "\n") + "\n" + rows + "\n" + strings.Join(lines[i:], "\n")
			}
		}
		t.Fatal("no composer in capture")
		return ""
	}
	claudeIdle := capture("claude-2.1.353-default-idle-empty.ansi")
	codexIdle := capture("codex-0.172.0-real-idle-placeholder.ansi")
	claudeEdit := capture("claude-2.1.353-real-dialog-edit.ansi")
	dialog := "Do you want to proceed?\n❯ 1. Yes\n  2. No\nEsc to cancel\n"
	for _, tc := range []struct {
		name, view   string
		idle, dialog bool
	}{
		{"captured Claude idle", claudeIdle, true, false},
		{"captured Codex idle", codexIdle, true, false},
		{"real Claude idle after a turn", capture("claude-2.1.353-real-idle-after-turn.ansi"), true, false},
		{"real Codex idle after a turn", capture("codex-0.172.0-real-idle-after-turn.ansi"), true, false},
		{"captured Claude busy", capture("claude-2.1.353-default-busy-empty.ansi"), false, false},
		{"captured Claude spinner", capture("claude-2.1.353-empty.ansi"), false, false},
		{"real Claude busy with a tip under the spinner", capture("claude-2.1.353-real-busy-tip.ansi"), false, false},
		{"real narrow Claude busy without the interrupt hint", capture("claude-2.1.353-real-busy-tip-narrow.ansi"), false, false},
		{"real Claude main prompt free while a background agent runs", capture("claude-2.1.353-real-background-agent.ansi"), false, false},
		{"real Codex busy with an empty composer", capture("codex-0.172.0-real-busy-empty.ansi"), false, false},
		{"real Codex busy with a draft", capture("codex-0.172.0-real-busy-draft.ansi"), false, false},
		{"real Codex busy running a command", capture("codex-0.172.0-real-busy-command.ansi"), false, false},
		{"real narrow Codex busy with a truncated hint", capture("codex-0.172.0-real-busy-narrow.ansi"), false, false},
		{"derived Codex working status above the idle composer", above(codexIdle, "• Working (1m 05s • esc to interrupt)"), false, false},
		{"derived Codex working status above a tool line", above(codexIdle, "• Working (1m 05s • esc to interrupt)\n  └ running 12 tests"), false, false},
		{"derived Codex reasoning header status", above(codexIdle, "◦ Planning the change (12s • esc to interrupt)"), false, false},
		{"derived Codex finished answer above the composer", above(codexIdle, "• Done.\n  Worked for 12s • 10:18 PM"), true, false},
		{"captured Codex slash menu", capture("codex-0.172.0-real-slash-popup.ansi"), false, false},
		{"captured folder trust", capture("live-codex-trust.ansi"), false, true},
		{"real Claude create dialog", capture("claude-2.1.353-real-dialog-create.ansi"), false, true},
		{"real Claude edit dialog", claudeEdit, false, true},
		{"real Claude Bash dialog", capture("claude-2.1.353-real-dialog-bash.ansi"), false, true},
		{"real narrow Claude Bash dialog with wrapped choices", capture("claude-2.1.353-real-dialog-bash-narrow.ansi"), false, true},
		{"real Codex edits dialog", capture("codex-0.172.0-real-dialog-edits.ansi"), false, true},
		{"real Codex command dialog", capture("codex-0.172.0-real-dialog-command.ansi"), false, true},
		{"derived boxed Claude dialog", "╭──────────────────────────╮\n│ Bash command             │\n│ Do you want to proceed?  │\n│ ❯ 1. Yes                 │\n│   2. No                  │\n╰──────────────────────────╯\n  Esc to cancel", false, true},
		{"synthetic background confirmation", dialog, false, true},
		{"synthetic dialog over busy", "✻ Working\n" + dialog, false, true},
		{"quoted confirmation above idle composer", dialog + claudeIdle, true, false},
		{"quoted confirmation above Codex composer", dialog + codexIdle, true, false},
		{"derived transcript view quoting a dialog", strings.TrimRight(claudeEdit, "\n") + "\n  Showing detailed transcript · ctrl+o to toggle", false, false},
		{"derived Codex transcript view quoting a dialog", "Would you like to run the following command?\n› 1. Yes, proceed (y)\n  2. No (esc)\n\n  ↑/↓ to scroll   q to quit", false, false},
		{"assistant list after an Allow sentence", "Allow me to list them:\n1. alpha\n2. beta", false, false},
		{"numbered draft under a quoted dialog", "Do you want to proceed?\n  1. Yes\n  2. No\n› 2. fix this", false, false},
		{"numbered draft and footer under a quoted dialog", "Do you want to proceed?\n  1. Yes\n  2. No\n› 2. fix this\n  ? for shortcuts", false, false},
		{"numbered draft in Claude's framed input", "Do you want to proceed?\n  1. Yes\n────────\n❯ 2. fix this\n────────", false, false},
		{"two selection markers", "Do you want to proceed?\n❯ 1. Yes\n› 2. No", false, false},
		{"choices out of order", "Do you want to proceed?\n  2. No\n  1. Yes", false, false},
		{"question without choices", "Do you want to proceed?", false, false},
		{"choices without question", "❯ 1. Yes\n  2. No", false, false},
		{"unknown screen", "Waiting for a tool", false, false},
		{"synthetic bare prompt", "❯ ", false, false},
		{"synthetic queued Codex", "› \n tab to queue message · ? for shortcuts", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := idleScreen(tc.view); got != tc.idle {
				t.Errorf("idle=%v, want %v", got, tc.idle)
			}
			if got := permissionDialog(tc.view); got != tc.dialog {
				t.Errorf("dialog=%v, want %v", got, tc.dialog)
			}
		})
	}
}

func TestMonitorPermissionDialog(t *testing.T) {
	raw, err := os.ReadFile("../tmux/testdata/command-prompts/claude-2.1.353-monitor-dialog.txt")
	if err != nil {
		t.Fatal(err)
	}
	view := string(raw)
	if !permissionDialog(view) {
		t.Fatal("live Monitor permission dialog rejected")
	}
	for _, suffix := range []string{"\n❯ \n? for shortcuts", "\nTranscript view", "\nordinary output"} {
		if permissionDialog(view + suffix) {
			t.Fatalf("historical dialog accepted with suffix %q", suffix)
		}
	}
}
