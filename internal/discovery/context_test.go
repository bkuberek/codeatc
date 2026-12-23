package discovery

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
)

func TestClaudeContextPrefersTheStatusLineAndKnowsTheModelWindows(t *testing.T) {
	at := time.Date(2026, 12, 14, 3, 17, 14, 0, time.UTC)
	fresh := &ContextReading{WindowTokens: 1_000_000, UsedPct: 18, UsedTokens: 177_742, At: at.Add(time.Second)}
	stale := &ContextReading{WindowTokens: 1_000_000, UsedPct: 18, UsedTokens: 177_742, At: at.Add(-time.Minute)}
	cases := []struct {
		name   string
		req    claudeRequest
		status *ContextReading
		want   contextUse
	}{
		{"status line window", claudeRequest{536_000, at, "claude-opus-5-5"}, &ContextReading{WindowTokens: 1_000_000, UsedPct: 54}, contextUse{536_000, 1_000_000, 53.6}},
		{"fresh status line tokens win", claudeRequest{170_000, at, "claude-opus-5-5"}, fresh, contextUse{177_742, 1_000_000, 17.77}},
		{"stale status line keeps the transcript's tokens", claudeRequest{199_692, at, "claude-opus-5-5"}, stale, contextUse{199_692, 1_000_000, 19.97}},
		{"Opus 5.5 is 1M without a status line (was 85%)", claudeRequest{170_100, at, "claude-opus-5-5"}, nil, contextUse{170_100, 1_000_000, 17.01}},
		{"Opus 5.5 is 1M without a status line (was 99.85%)", claudeRequest{199_692, at, "claude-opus-5-5"}, nil, contextUse{199_692, 1_000_000, 19.97}},
		{"Sonnet 5.5 is 1M under a provider prefix", claudeRequest{100_000, at, "us.anthropic.claude-sonnet-5-5"}, nil, contextUse{100_000, 1_000_000, 10}},
		{"Haiku is 200k", claudeRequest{50_000, at, "claude-haiku-5-5"}, nil, contextUse{50_000, 200_000, 25}},
		{"1M by the model id", claudeRequest{300_000, at, "claude-opus-4-8[1m]"}, nil, contextUse{300_000, 1_000_000, 30}},
		{"1M because more than 200k is held", claudeRequest{250_000, at, "claude-opus-4-8"}, nil, contextUse{250_000, 1_000_000, 25}},
		{"percentage before any request", claudeRequest{}, &ContextReading{WindowTokens: 200_000, UsedPct: 10}, contextUse{20_000, 200_000, 10}},
		{"status line tokens before any request", claudeRequest{model: "claude-opus-5-5"}, stale, contextUse{177_742, 1_000_000, 17.77}},
		{"nothing known", claudeRequest{model: "claude-opus-5-5"}, nil, contextUse{}},
	}
	for _, c := range cases {
		if got := claudeContext(c.req, c.status); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestAContextUseOverItsWindowIsClampedAndFlagged(t *testing.T) {
	got := claudeContext(claudeRequest{used: 250_000, model: "claude-haiku-5-5"}, &ContextReading{WindowTokens: 200_000, UsedPct: -1})
	if got.pct != 100 || !got.overfull() {
		t.Errorf("got %+v (overfull %v), want 100%% and flagged", got, got.overfull())
	}
	if (contextUse{used: 1, window: 2, pct: 50}).overfull() || (contextUse{}).overfull() {
		t.Error("a context use within its window, or an unknown one, is flagged")
	}
}

// The alpha sessions of December 13, 2026 (Claude Code 2.1.346 on Linux, Opus 5.5): the transcript's newest
// request is the context, repeated lines of one message are not summed, and with no status line reading the
// window is still 1M. A status line reading of the same request, written after it, gives the same answer.
func TestClaude2_1_346TranscriptsGiveOpus55ItsMillionTokenWindow(t *testing.T) {
	files, _ := filepath.Glob("../../testdata/fixtures/claude/2.1.346/linux/*/transcript.jsonl")
	if len(files) == 0 {
		t.Fatal("no 2.1.346 fixtures found")
	}
	for _, path := range files {
		acc, tail := &claude.UsageAcc{}, claude.TailState{}
		var newest claude.Usage
		eachLine(t, path, func(line []byte) {
			line = bytes.ReplaceAll(line, []byte("claude-haiku-5-5"), []byte("claude-opus-5-5"))
			parsed, err := claude.ParseLine(line)
			if err != nil {
				return
			}
			acc.Add(parsed)
			tail.Apply(parsed)
			if parsed.Kind == claude.KindAssistant {
				newest = parsed.Usage
			}
		})
		if acc.Context == 0 {
			continue
		}
		if acc.Context != newest.Context() {
			t.Errorf("%s: context %d, want the newest request's %d", path, acc.Context, newest.Context())
		}
		req := claudeRequest{used: acc.Context, at: tail.LastAssistant.Timestamp, model: acc.Model}
		got := claudeContext(req, nil)
		if got.window != 1_000_000 || got.used != acc.Context || got.pct > 100 {
			t.Errorf("%s: got %+v, want %d of 1M", path, got, acc.Context)
		}
		status := &ContextReading{WindowTokens: 1_000_000, UsedPct: 18, UsedTokens: acc.Context, At: req.at.Add(300 * time.Millisecond)}
		if withStatus := claudeContext(req, status); withStatus != got {
			t.Errorf("%s: with the status line %+v, without %+v", path, withStatus, got)
		}
	}
}

func TestCodexContextFollowsCodexsOwnStatusLine(t *testing.T) {
	info := &codex.TokenInfo{ModelContextWindow: 258_400, Last: codex.TokenUsage{TotalTokens: 133_200}}
	got := codexContext(info)
	if got.used != 133_200 || got.window != 258_400 || got.pct != 49.19 {
		t.Errorf("got %+v, want 133200 of 258400 at 49.19%% (the baseline of 12000 left out of both)", got)
	}
	if codexContext(nil).known() || codexContext(&codex.TokenInfo{}).known() {
		t.Error("a token_count without a window has a context use")
	}
}

// Every fixture session with an assistant record or a token_count must show a context use.
func TestEveryFixtureSessionWithUsageHasContextUse(t *testing.T) {
	claudeFiles, _ := filepath.Glob("../../testdata/fixtures/claude/*/*/*/transcript.jsonl")
	if len(claudeFiles) == 0 {
		t.Fatal("no Claude fixtures found")
	}
	withUsage := 0
	for _, path := range claudeFiles {
		acc := &claude.UsageAcc{}
		eachLine(t, path, func(line []byte) {
			if !bytes.Contains(line, []byte(`"assistant"`)) {
				return
			}
			if parsed, err := claude.ParseLine(line); err == nil {
				acc.Add(parsed)
			}
		})
		if acc.Context > 0 {
			withUsage++
			if !claudeContext(claudeRequest{used: acc.Context, model: acc.Model}, nil).known() {
				t.Errorf("%s: no context use for %d tokens", path, acc.Context)
			}
		}
	}
	var codexFiles []string
	for _, pattern := range []string{"rollout.jsonl", "rollouts/*.jsonl"} {
		found, _ := filepath.Glob("../../testdata/fixtures/codex/*/*/*/" + pattern)
		codexFiles = append(codexFiles, found...)
	}
	if len(codexFiles) == 0 {
		t.Fatal("no Codex fixtures found")
	}
	for _, path := range codexFiles {
		var state codex.TailState
		eachLine(t, path, func(line []byte) {
			if parsed, err := codex.ParseLine(line); err == nil {
				state.Apply(parsed)
			}
		})
		if state.Tokens != nil {
			withUsage++
			if !codexContext(state.Tokens).known() {
				t.Errorf("%s: a token_count with window %d has no context use", path, state.Tokens.ModelContextWindow)
			}
		}
	}
	if withUsage < 10 {
		t.Errorf("only %d fixture sessions had usage; the sweep is not reading the fixtures", withUsage)
	}
}

func eachLine(t *testing.T, path string, fn func([]byte)) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		if len(strings.TrimSpace(sc.Text())) > 0 {
			fn(append([]byte(nil), sc.Bytes()...))
		}
	}
}
