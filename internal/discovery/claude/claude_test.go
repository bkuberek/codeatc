package claude_test

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
)

func fixture(t *testing.T, parts ...string) string {
	t.Helper()
	return filepath.Join(append([]string{"..", "..", "..", "testdata", "fixtures", "claude"}, parts...)...)
}

func TestParseRegistryOfTheCapturedFixtures(t *testing.T) {
	files, err := filepath.Glob(fixture(t, "*", "*", "*", "registry.json"))
	if err != nil || len(files) < 8 {
		t.Fatalf("registry fixtures = %v, %v", files, err)
	}
	for _, f := range files {
		if strings.Contains(f, "/registry-invalid/") {
			continue // the synthetic case whose registry file is meant to be rejected
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		reg, err := claude.ParseRegistry(data)
		if err != nil {
			t.Errorf("%s: %v", f, err)
			continue
		}
		if reg.PID < 1 || reg.SessionID == "" || reg.CWD == "" || reg.ProcStart == "" || reg.Version == "" || reg.Status == "" {
			t.Errorf("%s: registry = %+v", f, reg)
		}
	}
}

func TestParseRegistryFields(t *testing.T) {
	data, err := os.ReadFile(fixture(t, "2.1.332", "darwin", "waiting-permission", "registry.json"))
	if err != nil {
		t.Fatal(err)
	}
	reg, err := claude.ParseRegistry(data)
	if err != nil {
		t.Fatal(err)
	}
	if reg.Status != claude.StatusWaiting || reg.WaitingFor != claude.WaitingPermission || reg.PIDDomain != "darwin" ||
		reg.Tmux == "" || reg.PeerProtocol != 1 || len(reg.PeerFeatures) != 3 || reg.MessagingSocketPath == "" {
		t.Errorf("registry = %+v", reg)
	}
}

func TestParseRegistryRejections(t *testing.T) {
	tests := []struct {
		name   string
		data   string
		reason claude.RejectReason
	}{
		{"not json", `{"pid": 1`, claude.RejectNotJSON},
		{"pid of the wrong type", `{"pid":"1","sessionId":"s","cwd":"/c","procStart":"1"}`, claude.RejectBadType},
		{"status of the wrong type", `{"pid":1,"sessionId":"s","cwd":"/c","procStart":"1","status":3}`, claude.RejectBadType},
		{"no pid", `{"sessionId":"s","cwd":"/c","procStart":"1"}`, claude.RejectMissingField},
		{"no session", `{"pid":1,"cwd":"/c","procStart":"1"}`, claude.RejectMissingField},
		{"no cwd", `{"pid":1,"sessionId":"s","procStart":"1"}`, claude.RejectMissingField},
		{"no procStart", `{"pid":1,"sessionId":"s","cwd":"/c"}`, claude.RejectMissingField},
		{"too large", `{"pid":1,"sessionId":"` + strings.Repeat("x", claude.MaxRegistryBytes) + `"}`, claude.RejectTooLarge},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := claude.ParseRegistry([]byte(tc.data))
			var rej *claude.Rejection
			if !errors.As(err, &rej) || rej.Reason != tc.reason || !errors.Is(err, claude.ErrRejected) {
				t.Errorf("err = %v, want reason %s", err, tc.reason)
			}
		})
	}
}

func TestParseRegistryIgnoresUnknownFields(t *testing.T) {
	reg, err := claude.ParseRegistry([]byte(`{"pid":1,"sessionId":"s","cwd":"/c","procStart":"1","bridgeSessionId":"b","newThing":{"a":1},"status":"mystery"}`))
	if err != nil || reg.Status != "mystery" {
		t.Errorf("registry = %+v, %v", reg, err)
	}
}

func TestRegistryNames(t *testing.T) {
	for name, want := range map[string]int{"207.json": 207, "4165270.json": 4165270} {
		if pid, ok := claude.RegistryPID(name); !ok || pid != want {
			t.Errorf("RegistryPID(%q) = %d, %v", name, pid, ok)
		}
	}
	for _, name := range []string{"207.abc123.key", "207.json.tmp", ".207.json", "abc.json", "0.json", "207", "207.json.bak"} {
		if _, ok := claude.RegistryPID(name); ok {
			t.Errorf("%q is not a registry file", name)
		}
	}
	if !claude.IsKeyFile("207.abc123.key") || claude.IsKeyFile("207.json") {
		t.Error("IsKeyFile")
	}
}

func TestEncodeProjectDir(t *testing.T) {
	if got := claude.EncodeProjectDir("/Users/user/development/my.repo_x"); got != "-Users-user-development-my-repo-x" {
		t.Errorf("encoded = %s", got)
	}
}

const assistantLine = `{"type":"assistant","timestamp":"2025-11-08T16:45:35.883Z","sessionId":"s1","cwd":"/c","gitBranch":"main","message":{"id":"msg_1","model":"claude-haiku-5-5","stop_reason":"end_turn","content":[{"type":"thinking"},{"type":"text"}],"usage":{"input_tokens":2,"output_tokens":140,"cache_read_input_tokens":27105,"cache_creation_input_tokens":29229}}}`

func TestParseLineAssistant(t *testing.T) {
	line, err := claude.ParseLine([]byte(assistantLine))
	if err != nil {
		t.Fatal(err)
	}
	if line.Kind != claude.KindAssistant || line.MessageID != "msg_1" || line.Model != "claude-haiku-5-5" || line.StopReason != "end_turn" ||
		line.Branch != "main" || line.CWD != "/c" || !line.HasBlock("text") || line.HasBlock("tool_use") {
		t.Errorf("line = %+v", line)
	}
	if line.Usage != (claude.Usage{Input: 2, Output: 140, CacheRead: 27105, CacheCreation: 29229}) || line.Usage.Context() != 56336 {
		t.Errorf("usage = %+v", line.Usage)
	}
	if line.Timestamp.UnixMilli() != 1762620335883 {
		t.Errorf("timestamp = %v", line.Timestamp)
	}
}

func TestParseLineKindsAndRejections(t *testing.T) {
	skipped := []string{
		`{"type":"attachment","timestamp":"2025-11-08T16:45:35Z"}`,
		`{"type":"system","subtype":"turn_duration"}`,
		`{"type":"file-history-snapshot","timestamp":5}`, // a wrong type in a record we skip
		`{"type":"last-prompt"}`,
	}
	for _, in := range skipped {
		if line, err := claude.ParseLine([]byte(in)); err != nil || line.Kind != claude.KindOther {
			t.Errorf("ParseLine(%s) = %+v, %v", in, line, err)
		}
	}
	user, err := claude.ParseLine([]byte(`{"type":"user","timestamp":"2025-11-08T16:45:36Z","message":{"content":"<redacted>"}}`))
	if err != nil || user.Kind != claude.KindUser || len(user.Blocks) != 0 {
		t.Errorf("user line = %+v, %v", user, err)
	}
	result, err := claude.ParseLine([]byte(`{"type":"user","timestamp":"2025-11-08T16:45:36Z","message":{"content":[{"type":"tool_result"}]}}`))
	if err != nil || !result.HasBlock("tool_result") {
		t.Errorf("tool result line = %+v, %v", result, err)
	}

	rejected := map[string]claude.RejectReason{
		`not json`: claude.RejectNotJSON,
		`{"type":"assistant","message":{"id":"m","usage":{"input_tokens":1,"output_tokens":1}}}`:                                      claude.RejectMissingField,
		`{"type":"assistant","timestamp":"2025-11-08T16:45:35Z","message":{"usage":{"input_tokens":1,"output_tokens":1}}}`:            claude.RejectMissingField,
		`{"type":"assistant","timestamp":"2025-11-08T16:45:35Z","message":{"id":"m","usage":{"output_tokens":1}}}`:                    claude.RejectMissingField,
		`{"type":"assistant","timestamp":"2025-11-08T16:45:35Z","message":{"id":"m","usage":{"input_tokens":1}}}`:                     claude.RejectMissingField,
		`{"type":"assistant","timestamp":"2025-11-08T16:45:35Z","message":{"id":"m","usage":{"input_tokens":"1","output_tokens":1}}}`: claude.RejectBadType,
		`{"type":"assistant","timestamp":"yesterday","message":{"id":"m","usage":{"input_tokens":1,"output_tokens":1}}}`:              claude.RejectBadType,
		`{"type":"user"}`: claude.RejectMissingField,
	}
	for in, reason := range rejected {
		_, err := claude.ParseLine([]byte(in))
		var rej *claude.Rejection
		if !errors.As(err, &rej) || rej.Reason != reason {
			t.Errorf("ParseLine(%s): err = %v, want reason %s", in, err, reason)
		}
	}
}

func apply(t *testing.T, tail *claude.TailState, lines ...string) {
	t.Helper()
	for _, l := range lines {
		line, err := claude.ParseLine([]byte(l))
		if err != nil {
			t.Fatal(err)
		}
		tail.Apply(line)
	}
}

// The user lines a /compact writes, with the structure Claude Code 2.1.353 gives them (text replaced): the summary
// (isCompactSummary), the caveat (rowSource harness, isMeta), the command and its output (rowSource local).
const (
	compactSummary = `{"type":"user","timestamp":"2025-11-08T16:46:00Z","rowSource":"local","isCompactSummary":true,"message":{"content":"x"}}`
	compactCaveat  = `{"type":"user","timestamp":"2025-11-08T16:45:55Z","rowSource":"harness","isMeta":true,"message":{"content":"x"}}`
	compactCommand = `{"type":"user","timestamp":"2025-11-08T16:45:55Z","rowSource":"local","message":{"content":"x"}}`
	compactStdout  = `{"type":"user","timestamp":"2025-11-08T16:46:00Z","rowSource":"local","message":{"content":"x"}}`
)

// A session-start hook's record in Claude Code 2.1.353's structure (text replaced).
const hookRecord = `{"type":"user","timestamp":"2025-11-08T16:45:50Z","rowSource":"hook","isMeta":true,"message":{"content":"x"}}`

func TestTailStateDerivation(t *testing.T) {
	user := `{"type":"user","timestamp":"2025-11-08T16:45:40Z","cwd":"/c2","message":{"content":"x"}}`
	toolUse := `{"type":"assistant","timestamp":"2025-11-08T16:45:41Z","message":{"id":"m2","model":"<synthetic>","stop_reason":null,"content":[{"type":"tool_use"}],"usage":{"input_tokens":1,"output_tokens":1}}}`
	toolStop := `{"type":"assistant","timestamp":"2025-11-08T16:45:41Z","message":{"id":"gamma","model":"claude-opus-5-5","stop_reason":"tool_use","content":[{"type":"text"}],"usage":{"input_tokens":1,"output_tokens":1}}}`
	streaming := `{"type":"assistant","timestamp":"2025-11-08T16:45:41Z","message":{"id":"m4","model":"claude-opus-5-5","stop_reason":null,"content":[{"type":"text"}],"usage":{"input_tokens":1,"output_tokens":1}}}`
	stopSeq := strings.Replace(assistantLine, "end_turn", "stop_sequence", 1)
	tests := []struct {
		name  string
		lines []string
		want  claude.TranscriptState
	}{
		{"no lines", nil, claude.StateUnknown},
		{"end of turn", []string{assistantLine}, claude.StateIdle},
		{"stop sequence", []string{stopSeq}, claude.StateIdle},
		{"tool use block without a later user line", []string{assistantLine, user, toolUse}, claude.StateWorking},
		{"tool_use stop reason", []string{toolStop}, claude.StateWorking},
		{"user line after the last assistant line", []string{assistantLine, user}, claude.StateWorking},
		{"tool result answered", []string{toolUse, user, assistantLine}, claude.StateIdle},
		{"an assistant line mid-stream decides nothing", []string{streaming}, claude.StateUnknown},
		// A /compact typed at the prompt (Claude Code 2.1.353) writes its summary, a caveat, the command and its
		// output as user lines after the turn ended; none of them starts a turn.
		{"a compaction after the turn keeps it finished", []string{assistantLine, compactSummary, compactCaveat, compactCommand, compactStdout}, claude.StateIdle},
		{"a prompt after a compaction starts a turn", []string{assistantLine, compactSummary, compactCommand, compactStdout, user}, claude.StateWorking},
		{"an auto-compaction mid-turn keeps the turn running", []string{toolUse, compactSummary}, claude.StateWorking},
		// A hook's isMeta record (rowSource hook) is written by Claude Code, not typed: after the turn's end_turn it
		// starts no turn, and with no assistant record yet it decides nothing (X158).
		{"a hook record after the turn keeps it finished", []string{assistantLine, hookRecord}, claude.StateIdle},
		{"a hook record alone decides nothing", []string{hookRecord}, claude.StateUnknown},
		{"a prompt after a hook record starts a turn", []string{assistantLine, hookRecord, user}, claude.StateWorking},
		{"a compaction summary without a row source", []string{assistantLine, strings.Replace(compactSummary, `"rowSource":"local",`, "", 1)}, claude.StateIdle},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var tail claude.TailState
			apply(t, &tail, tc.lines...)
			if got := tail.State(); got != tc.want {
				t.Errorf("State() = %v, want %v", got, tc.want)
			}
		})
	}

	var tail claude.TailState
	apply(t, &tail, assistantLine, user, toolUse)
	if tail.Model != "claude-haiku-5-5" || tail.Branch != "main" || tail.CWD != "/c2" || tail.Lines != 3 || tail.LastAt.Second() != 41 {
		t.Errorf("tail = %+v (a synthetic model never replaces the real one)", tail)
	}
}

func assistant(id string, in, out int64) claude.Line {
	return claude.Line{Kind: claude.KindAssistant, MessageID: id, Model: "claude-opus-5-5", Usage: claude.Usage{Input: in, Output: out, CacheRead: 10}}
}

func TestUsageCountsEachMessageOnceWithItsLastValues(t *testing.T) {
	var acc claude.UsageAcc
	// One API message spans three lines with the same ID; the last carries the full output count.
	acc.Add(assistant("m1", 5, 10))
	acc.Add(assistant("m1", 5, 20))
	acc.Add(assistant("m1", 5, 30))
	acc.Add(assistant("m2", 7, 1))
	acc.Add(claude.Line{Kind: claude.KindUser})
	want := claude.Usage{Input: 12, Output: 31, CacheRead: 20}
	if acc.Totals != want {
		t.Errorf("totals = %+v, want %+v", acc.Totals, want)
	}
	if acc.Context != 17 || acc.Model != "claude-opus-5-5" {
		t.Errorf("context = %d, model = %s", acc.Context, acc.Model)
	}
	acc.Add(claude.Line{Kind: claude.KindAssistant, MessageID: "s", Model: claude.SyntheticModel})
	if acc.Context != 17 || acc.Model != "claude-opus-5-5" {
		t.Error("a synthetic message must not change the context or the model")
	}
}

func TestUsageRestoreContinuesDeduplication(t *testing.T) {
	var first claude.UsageAcc
	first.Add(assistant("m1", 5, 10))
	first.Add(assistant("m2", 7, 1))

	restored := claude.Restore(first.Totals, first.Context, first.Model, first.Messages())
	restored.Add(assistant("m2", 7, 9)) // the next line of m2 arrives after a restart
	restored.Add(assistant("gamma", 1, 1))
	want := claude.Usage{Input: 13, Output: 20, CacheRead: 30}
	if restored.Totals != want {
		t.Errorf("totals = %+v, want %+v", restored.Totals, want)
	}
}

func TestUsageMemoryIsBounded(t *testing.T) {
	var acc claude.UsageAcc
	for i := range claude.RecentLimit + 500 {
		acc.Add(assistant(string(rune('a'+i%26))+strings.Repeat("x", i), 1, 1))
	}
	if n := len(acc.Messages()); n != claude.RecentLimit {
		t.Errorf("remembered %d messages, want %d", n, claude.RecentLimit)
	}
	if acc.Totals.Input != int64(claude.RecentLimit+500) {
		t.Errorf("an evicted message still counts: input = %d", acc.Totals.Input)
	}
}

func TestEveryCapturedTranscriptParsesWithoutDrift(t *testing.T) {
	files, err := filepath.Glob(fixture(t, "*", "*", "*", "transcript.jsonl"))
	if err != nil || len(files) == 0 {
		t.Fatalf("transcripts = %v, %v", files, err)
	}
	more, _ := filepath.Glob(fixture(t, "*", "*", "*", "subagents", "*.jsonl"))
	for _, f := range append(files, more...) {
		if strings.Contains(f, "/format-drift/") {
			continue // the synthetic case that is meant to drift
		}
		file, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(file)
		sc.Buffer(make([]byte, 1<<20), 8<<20)
		var tail claude.TailState
		var acc claude.UsageAcc
		for sc.Scan() {
			line, err := claude.ParseLine(sc.Bytes())
			if err != nil {
				t.Errorf("%s: %v", f, err)
				continue
			}
			tail.Apply(line)
			acc.Add(line)
		}
		_ = file.Close()
		if tail.Lines == 0 || acc.Totals.Output == 0 {
			t.Errorf("%s: no lines or no usage (%d lines, %+v)", f, tail.Lines, acc.Totals)
		}
	}
}

// The setting that says whether a session takes messages from other sessions is read when a registry has it. No
// captured registry does, so absent is allow's own: the empty string.
func TestParseRegistryReadsCrossSessionInbound(t *testing.T) {
	const base = `{"pid":1,"sessionId":"s","cwd":"/x","procStart":"p"`
	for text, want := range map[string]string{base + `}`: "", base + `,"crossSessionInbound":"hold"}`: "hold", base + `,"crossSessionInbound":"refuse"}`: "refuse"} {
		reg, err := claude.ParseRegistry([]byte(text))
		if err != nil || reg.CrossSessionInbound != want {
			t.Errorf("%s: %q, %v, want %q", text, reg.CrossSessionInbound, err, want)
		}
	}
	if _, err := claude.ParseRegistry([]byte(base + `,"crossSessionInbound":3}`)); err == nil {
		t.Error("a setting that is no string was accepted")
	}
}
