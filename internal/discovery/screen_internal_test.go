package discovery

import (
	"os"
	"path/filepath"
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
	claudeIdle := capture("claude-2.1.353-default-idle-empty.ansi")
	codexIdle := capture("codex-0.172.0-real-idle-placeholder.ansi")
	dialog := "Do you want to proceed?\n❯ 1. Yes\n  2. No\nEsc to cancel\n"
	for _, tc := range []struct {
		name, view   string
		idle, dialog bool
	}{
		{"captured Claude idle", claudeIdle, true, false},
		{"captured Codex idle", codexIdle, true, false},
		{"captured Claude busy", capture("claude-2.1.353-default-busy-empty.ansi"), false, false},
		{"captured Claude spinner", capture("claude-2.1.353-empty.ansi"), false, false},
		{"captured Codex slash menu", capture("codex-0.172.0-real-slash-popup.ansi"), false, false},
		{"captured folder trust", capture("live-codex-trust.ansi"), false, true},
		{"synthetic background confirmation", dialog, false, true},
		{"synthetic dialog over busy", "✻ Working\n" + dialog, false, true},
		{"quoted confirmation above idle composer", dialog + claudeIdle, true, false},
		{"quoted confirmation above Codex composer", dialog + codexIdle, true, false},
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
