package delivery

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

func strs(lines [][]byte) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = string(l)
	}
	return out
}

func equal(a, b []string) bool { return strings.Join(a, "\x00") == strings.Join(b, "\x00") }

// The tail reads what was appended, whole lines only, and goes on from where it stopped.
func TestTailReadsAppendedLinesWholeAndOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	tl := &tail{path: path}

	if lines, err := tl.read(); err != nil || lines != nil {
		t.Fatalf("a file that is not there: %v %v", lines, err)
	}
	write(t, path, "one\ntwo\npart")
	lines, err := tl.read()
	if err != nil || !equal(strs(lines), []string{"one", "two"}) {
		t.Fatalf("first read = %v, %v", strs(lines), err)
	}
	if lines, _ := tl.read(); lines != nil {
		t.Fatalf("nothing was appended, and read %v", strs(lines))
	}
	appendTo(t, path, "ial\nthree\n")
	if lines, _ := tl.read(); !equal(strs(lines), []string{"partial", "three"}) {
		t.Fatalf("second read = %v", strs(lines))
	}
	// A file replaced by a shorter one is read from its start.
	write(t, path, "new\n")
	if lines, _ := tl.read(); !equal(strs(lines), []string{"new"}) {
		t.Fatalf("a replaced file = %v", strs(lines))
	}
}

// A poll reads a bounded amount, and a line longer than that is skipped, so that the tail cannot stand still on it.
func TestTailIsBoundedAndPassesAnEnormousLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	write(t, path, strings.Repeat("x", maxScan+10)+"\nafter\n")
	tl := &tail{path: path}
	var got []string
	for range 5 {
		lines, err := tl.read()
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range lines {
			// What is left of the line that was skipped is read as a line of its own, and holds no record.
			if string(l) == "after" {
				got = append(got, string(l))
			}
		}
	}
	if !equal(got, []string{"after"}) {
		t.Fatalf("lines after the enormous one = %v", got)
	}
}

// The transcript of a Claude Code session is found where its working directory puts it, or in any project folder.
func TestTranscriptPath(t *testing.T) {
	home := t.TempDir()
	const sid, cwd = "827c4ad6-ce54-4ea7-8d91-7715231a0439", "/home/user/my repo"
	if got := transcriptPath(home, cwd, sid); got != "" {
		t.Fatalf("no transcript, found %q", got)
	}
	moved := filepath.Join(home, ".claude", "projects", "-elsewhere", sid+".jsonl")
	write(t, moved, "{}\n")
	if got := transcriptPath(home, cwd, sid); got != moved {
		t.Fatalf("a transcript in another project folder = %q", got)
	}
	exact := filepath.Join(home, ".claude", "projects", claude.EncodeProjectDir(cwd), sid+".jsonl")
	write(t, exact, "{}\n")
	if got := transcriptPath(home, cwd, sid); got != exact {
		t.Fatalf("the transcript of the working directory = %q", got)
	}
	if got := transcriptPath(home, cwd, ""); got != "" {
		t.Fatalf("a session with no ID = %q", got)
	}
}

// The rollout of a Codex thread is found in the dated directories, the newest first.
func TestRolloutPath(t *testing.T) {
	home := t.TempDir()
	const thread = "a8d7cd14-d0ad-4ed8-8116-0ec3ff612ca0"
	if got := rolloutPath(home, thread); got != "" {
		t.Fatalf("no rollout, found %q", got)
	}
	old := filepath.Join(home, ".codex", "sessions", "2026", "11", "30", "rollout-2026-11-30T10-00-00-"+thread+".jsonl")
	write(t, old, "{}\n")
	write(t, filepath.Join(home, ".codex", "sessions", "2026", "12", "01", "rollout-2026-12-01T10-00-00-b8d7cd14-d0ad-4ed8-8116-0ec3ff612ca0.jsonl"), "{}\n")
	if got := rolloutPath(home, thread); got != old {
		t.Fatalf("rollout = %q, want %q", got, old)
	}
	if got := rolloutPath(home, "not-a-thread"); got != "" {
		t.Fatalf("a thread that is no ID = %q", got)
	}
	// A directory that is no date is not walked.
	write(t, filepath.Join(home, ".codex", "sessions", "archive", "x", "y", "rollout-1-"+thread+".jsonl"), "{}\n")
	if got := rolloutPath(home, thread); got != old {
		t.Fatalf("rollout = %q", got)
	}
}
