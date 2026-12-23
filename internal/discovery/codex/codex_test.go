package codex_test

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/codex"
)

func fixtureRollouts(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "testdata", "fixtures", "codex", "*", "*", "*", "rollout.jsonl"))
	if err != nil || len(files) < 5 {
		t.Fatalf("rollout fixtures = %v, %v", files, err)
	}
	return files
}

func foldFile(t *testing.T, path string) *codex.TailState {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	tail := &codex.TailState{}
	for sc.Scan() {
		line, err := codex.ParseLine(sc.Bytes())
		if err != nil {
			t.Errorf("%s: %v", path, err)
			tail.Rejected++
			continue
		}
		tail.Apply(line)
	}
	return tail
}

func TestEveryCapturedRolloutParsesWithoutDrift(t *testing.T) {
	for _, path := range fixtureRollouts(t) {
		tail := foldFile(t, path)
		if tail.Rejected != 0 || tail.Meta == nil || tail.Meta.ID == "" || tail.Meta.CWD == "" || tail.Model == "" || tail.Effort == "" {
			t.Errorf("%s: tail = %+v", path, tail)
		}
		// A turn that has not made its first request yet has written no token_count.
		if tail.Tokens == nil && !strings.Contains(path, "0.172.0/linux/waiting-approval") {
			t.Errorf("%s: no token count", path)
		}
	}
}

func TestStateOfCapturedRollouts(t *testing.T) {
	root := filepath.Join("..", "..", "..", "testdata", "fixtures", "codex")
	tests := map[string]string{
		"0.177.3/darwin/no-daemon-idle":    codex.StateIdle,
		"0.172.0/linux/no-daemon-idle":     codex.StateIdle,
		"0.177.3/darwin/queued-while-busy": codex.StateIdle,
		"0.177.3/darwin/waiting-approval":  codex.StateWorking, // Codex writes no approval record (spike S2)
		"0.172.0/linux/waiting-approval":   codex.StateWorking,
	}
	for dir, want := range tests {
		tail := foldFile(t, filepath.Join(root, dir, "rollout.jsonl"))
		if got, _ := tail.State(); got != want {
			t.Errorf("%s: state = %s, want %s", dir, got, want)
		}
	}
}

func TestMetaOfACapturedRollout(t *testing.T) {
	tail := foldFile(t, filepath.Join("..", "..", "..", "testdata", "fixtures", "codex", "0.177.3", "darwin", "no-daemon-idle", "rollout.jsonl"))
	m := tail.Meta
	if m.ID != "5d8db490-971d-415e-86b6-ee04eadb9c61" || m.CLIVersion != "0.177.3" || m.Originator != "codex-tui" || m.Source.Name != "cli" || m.Source.Subagent {
		t.Errorf("meta = %+v", m)
	}
	if tail.Model != "gpt-6.2-astra" || tail.Effort != "low" || tail.LatestCWD() != m.CWD {
		t.Errorf("model = %s, effort = %s, cwd = %s", tail.Model, tail.Effort, tail.LatestCWD())
	}
	rl := tail.Limits
	if rl == nil || rl.PlanType != "prolite" || rl.Primary == nil || rl.Primary.WindowMinutes != 10080 || rl.Secondary != nil || len(rl.Windows()) != 1 {
		t.Errorf("limits = %+v", rl)
	}
	usage := codex.UsageOf(tail.Tokens.Total)
	// input_tokens 70315 includes 52352 cached ones: the fixture's total_tokens is input plus output.
	if usage.Input != 17963 || usage.CacheRead != 52352 || usage.Output != 179 || usage.CacheCreation != 0 || usage.Reasoning != 0 {
		t.Errorf("usage = %+v", usage)
	}
	if tail.Tokens.Total.TotalTokens != tail.Tokens.Total.InputTokens+tail.Tokens.Total.OutputTokens {
		t.Error("total_tokens is no longer input plus output: input_tokens may not include the cached ones")
	}
	if tail.Tokens.ModelContextWindow != 258400 || tail.Tokens.Last.InputTokens != 17825 {
		t.Errorf("token info = %+v", tail.Tokens)
	}
}

func TestSourceForms(t *testing.T) {
	cli := `{"timestamp":"2025-11-08T16:48:18.970Z","type":"session_meta","payload":{"id":"t","cwd":"/c","source":"vscode","originator":"codex-tui"}}`
	sub := `{"timestamp":"2025-11-08T16:48:18.970Z","type":"session_meta","payload":{"id":"t2","cwd":"/c","source":{"subagent":{"thread_spawn":{"parent_thread_id":"parent","depth":1,"agent_path":"x","agent_nickname":"nick","agent_role":"explorer"}}}}}`
	review := `{"timestamp":"2025-11-08T16:48:18.970Z","type":"session_meta","payload":{"id":"t3","cwd":"/c","source":{"subagent":"review"}}}`
	other := `{"timestamp":"2025-11-08T16:48:18.970Z","type":"session_meta","payload":{"id":"t4","cwd":"/c","source":{"mcp":{}}}}`
	null := `{"timestamp":"2025-11-08T16:48:18.970Z","type":"session_meta","payload":{"id":"t5","cwd":"/c","source":null}}`
	for line, want := range map[string]codex.Source{
		cli:    {Name: "vscode"},
		sub:    {Subagent: true, ParentThreadID: "parent", Nickname: "nick", Role: "explorer"},
		review: {Subagent: true},
		other:  {},
		null:   {},
	} {
		parsed, err := codex.ParseLine([]byte(line))
		if err != nil || parsed.Meta == nil || parsed.Meta.Source != want {
			t.Errorf("%s\n  source = %+v, %v; want %+v", line, parsed.Meta, err, want)
		}
	}
}

func TestParseLineRejectionsAndSkips(t *testing.T) {
	rejected := map[string]codex.RejectReason{
		`nope`: codex.RejectNotJSON,
		`{"timestamp":"2025-11-08T16:48:18Z","payload":{}}`:                                                 codex.RejectMissingField,
		`{"type":"event_msg","payload":{}}`:                                                                 codex.RejectMissingField,
		`{"type":"event_msg","timestamp":"2025-11-08T16:48:18Z"}`:                                           codex.RejectMissingField,
		`{"type":"event_msg","timestamp":"2025-11-08T16:48:18Z","payload":null}`:                            codex.RejectMissingField,
		`{"type":"event_msg","timestamp":7,"payload":{}}`:                                                   codex.RejectBadType,
		`{"type":"event_msg","timestamp":"soon","payload":{}}`:                                              codex.RejectBadType,
		`{"type":"session_meta","timestamp":"2025-11-08T16:48:18Z","payload":{"cwd":"/c"}}`:                 codex.RejectMissingField,
		`{"type":"session_meta","timestamp":"2025-11-08T16:48:18Z","payload":{"id":"x"}}`:                   codex.RejectMissingField,
		`{"type":"session_meta","timestamp":"2025-11-08T16:48:18Z","payload":{"id":5,"cwd":"/c"}}`:          codex.RejectBadType,
		`{"type":"event_msg","timestamp":"2025-11-08T16:48:18Z","payload":{"type":"token_count","info":3}}`: codex.RejectBadType,
	}
	for in, reason := range rejected {
		_, err := codex.ParseLine([]byte(in))
		var rej *codex.Rejection
		if !errors.As(err, &rej) || rej.Reason != reason || !errors.Is(err, codex.ErrRejected) {
			t.Errorf("ParseLine(%s): err = %v, want %s", in, err, reason)
		}
	}
	// Unknown record types, and a null info and rate_limits, are fine.
	for _, in := range []string{
		`{"type":"token_usage_record","timestamp":"2025-11-08T16:48:18Z","payload":{"x":1}}`,
		`{"type":"world_state","timestamp":"2025-11-08T16:48:18Z","payload":{"full":true}}`,
		`{"type":"event_msg","timestamp":"2025-11-08T16:48:18Z","payload":{"type":"token_count","info":null,"rate_limits":null}}`,
		`{"type":"response_item","timestamp":"2025-11-08T16:48:18Z","payload":{"type":"message"}}`,
	} {
		if _, err := codex.ParseLine([]byte(in)); err != nil {
			t.Errorf("ParseLine(%s): %v", in, err)
		}
	}
}

func fold(t *testing.T, lines ...string) *codex.TailState {
	t.Helper()
	tail := &codex.TailState{}
	for _, l := range lines {
		line, err := codex.ParseLine([]byte(l))
		if err != nil {
			t.Fatalf("%s: %v", l, err)
		}
		tail.Apply(line)
	}
	return tail
}

func ev(ts, kind string) string {
	return `{"type":"event_msg","timestamp":"2025-11-08T16:48:` + ts + `Z","payload":{"type":"` + kind + `"}}`
}

func TestDerivationRules(t *testing.T) {
	tests := []struct {
		name       string
		lines      []string
		state      string
		reason     string
		hasRequest bool
	}{
		{"no task events yet", nil, codex.StateIdle, "turn_finished", false},
		{"turn running", []string{ev("01", "task_started")}, codex.StateWorking, "turn_started", false},
		{"turn finished", []string{ev("01", "task_started"), ev("02", "task_complete")}, codex.StateIdle, "turn_finished", false},
		{"second turn running", []string{ev("01", "task_started"), ev("02", "task_complete"), ev("03", "task_started")}, codex.StateWorking, "turn_started", false},
		{"approval open", []string{ev("01", "task_started"), ev("02", "exec_approval_request")}, codex.StateWaiting, "awaiting_permission", true},
		{"question open", []string{ev("01", "task_started"), ev("02", "request_user_input")}, codex.StateWaiting, "awaiting_input", true},
		{"approval resolved by a later event", []string{ev("01", "task_started"), ev("02", "exec_approval_request"), ev("03", "exec_command_begin")}, codex.StateWorking, "turn_started", false},
		{"a token count does not resolve a request", []string{ev("01", "task_started"), ev("02", "exec_approval_request"), ev("03", "token_count")}, codex.StateWaiting, "awaiting_permission", true},
		{"request ended with the turn", []string{ev("01", "task_started"), ev("02", "exec_approval_request"), ev("03", "task_complete")}, codex.StateIdle, "turn_finished", false},
		{"a request before the last task_started is stale", []string{ev("01", "exec_approval_request"), ev("02", "task_started")}, codex.StateWorking, "turn_started", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			state, reason := fold(t, tc.lines...).State()
			if state != tc.state || reason != tc.reason {
				t.Errorf("State() = %s, %s; want %s, %s", state, reason, tc.state, tc.reason)
			}
		})
	}
}

func TestRateLimitWindowPlans(t *testing.T) {
	plus := `{"type":"event_msg","timestamp":"2025-11-08T16:48:47.027Z","payload":{"type":"token_count","info":null,"rate_limits":{"limit_id":"codex","plan_type":"plus","primary":{"used_percent":41.5,"window_minutes":300,"resets_at":1763130577},"secondary":{"used_percent":12,"window_minutes":10080,"resets_at":1763500000}}}}`
	weeklyOnly := `{"type":"event_msg","timestamp":"2025-11-08T16:48:47.027Z","payload":{"type":"token_count","info":null,"rate_limits":{"limit_id":"codex","plan_type":"prolite","primary":{"used_percent":3,"window_minutes":10080,"resets_at":1763130577},"secondary":null}}}`
	nameless := `{"type":"event_msg","timestamp":"2025-11-08T16:48:47.027Z","payload":{"type":"token_count","rate_limits":{"primary":{"used_percent":3},"secondary":null}}}`
	if w := fold(t, plus).Limits.Windows(); len(w) != 2 || w[0].WindowMinutes != 300 || w[1].WindowMinutes != 10080 || w[0].UsedPercent != 41.5 {
		t.Errorf("plus windows = %+v", w)
	}
	if w := fold(t, weeklyOnly).Limits.Windows(); len(w) != 1 || w[0].WindowMinutes != 10080 {
		t.Errorf("weekly-only windows = %+v", w)
	}
	if w := fold(t, nameless).Limits.Windows(); len(w) != 0 {
		t.Errorf("a window with no duration is not a reading: %+v", w)
	}
	// A later null rate_limits keeps the newest reading.
	tail := fold(t, plus, `{"type":"event_msg","timestamp":"2025-11-08T16:49:00Z","payload":{"type":"token_count","info":null,"rate_limits":null}}`)
	if tail.Limits == nil || !tail.LimitsAt.Equal(time.Date(2025, 11, 8, 16, 48, 47, 27_000_000, time.UTC)) {
		t.Errorf("limits = %+v at %v", tail.Limits, tail.LimitsAt)
	}
}

func TestUsageOfNeverGoesNegative(t *testing.T) {
	u := codex.UsageOf(codex.TokenUsage{InputTokens: 5, CachedInputTokens: 9, OutputTokens: 2, CacheWriteInputTokens: 3, ReasoningOutput: 1})
	if u.Input != 0 || u.CacheRead != 9 || u.CacheCreation != 3 || u.Reasoning != 1 {
		t.Errorf("usage = %+v", u)
	}
	if sum := u.Add(u); sum.CacheRead != 18 {
		t.Errorf("sum = %+v", sum)
	}
}

func TestNames(t *testing.T) {
	id := "5d8db490-971d-415e-86b6-ee04eadb9c61"
	if got, ok := codex.LockThread(id + ".lock"); !ok || got != id {
		t.Errorf("LockThread = %q, %v", got, ok)
	}
	for _, bad := range []string{id, id + ".lock.bak", "x.lock", ".lock", id + "x.lock"} {
		if _, ok := codex.LockThread(bad); ok {
			t.Errorf("%q is not a lock", bad)
		}
	}
	name := "rollout-2025-11-08T11-48-09-" + id + ".jsonl"
	if got, ok := codex.RolloutThread(name); !ok || got != id {
		t.Errorf("RolloutThread = %q, %v", got, ok)
	}
	for _, bad := range []string{"rollout-" + id + ".json", "history.jsonl", "rollout-x-short.jsonl"} {
		if _, ok := codex.RolloutThread(bad); ok {
			t.Errorf("%q is not a rollout", bad)
		}
	}
	if !codex.IsDatePart("2025") || !codex.IsDatePart("11") || codex.IsDatePart("x") || codex.IsDatePart("202") {
		t.Error("IsDatePart")
	}
}

func TestIndex(t *testing.T) {
	var idx codex.Index
	lines := []string{
		`{"id":"a","thread_name":"first","updated_at":"2025-11-08T16:48:21.683Z"}`,
		`{"id":"a","thread_name":"renamed","updated_at":"2025-11-08T17:00:00Z"}`,
		`{"id":"a","thread_name":"older","updated_at":"2025-11-08T16:00:00Z"}`,
		`{"id":"b","name":"by name"}`,
	}
	for _, l := range lines {
		e, err := codex.ParseIndexLine([]byte(l))
		if err != nil {
			t.Fatal(err)
		}
		idx.Apply(e)
	}
	if idx.Name("a") != "renamed" || idx.Name("b") != "by name" || idx.Name("c") != "" || idx.Len() != 2 {
		t.Errorf("index = %v", idx)
	}
	for _, bad := range []string{`{"thread_name":"x"}`, `{"id":5}`, `nope`} {
		if _, err := codex.ParseIndexLine([]byte(bad)); err == nil {
			t.Errorf("ParseIndexLine(%s) read", bad)
		}
	}
}
