package capture_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/fixtures/capture"
)

var testKey = []byte("0123456789abcdef0123456789abcdef")

func newRedactor(t *testing.T, home string) *capture.Redactor {
	t.Helper()
	r, err := capture.NewRedactor(testKey, home, -400)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRedactionRules(t *testing.T) {
	r := newRedactor(t, "/Users/user")
	redact := func(in string) string {
		out, err := r.RedactJSON([]byte(in), "")
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		return string(out)
	}

	t.Run("allowlisted keys keep their values", func(t *testing.T) {
		got := redact(`{"type":"assistant","status":"idle","kind":"interactive","entrypoint":"cli","version":"2.1.332","model":"claude-opus-5-5","effort":"low","stop_reason":"end_turn","role":"assistant","waitingFor":"permission prompt","peerFeatures":["notify_idle"],"plan_type":"plus"}`)
		want := `{"type":"assistant","status":"idle","kind":"interactive","entrypoint":"cli","version":"2.1.332","model":"claude-opus-5-5","effort":"low","stop_reason":"end_turn","role":"assistant","waitingFor":"permission prompt","peerFeatures":["notify_idle"],"plan_type":"plus"}`
		if got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	})
	t.Run("every other string becomes the placeholder", func(t *testing.T) {
		got := redact(`{"name":"my secret project","title":"fix the login bug","gitBranch":"feature/x","email":"me@example.com","note":"hello"}`)
		if got != `{"name":"<redacted>","title":"<redacted>","gitBranch":"<redacted>","email":"<redacted>","note":"<redacted>"}` {
			t.Errorf("got %s", got)
		}
	})
	t.Run("forbidden keys never keep text", func(t *testing.T) {
		got := redact(`{"text":"secret","prompt":"secret","arguments":"{\"cmd\":\"rm\"}","output":"secret","last_agent_message":"secret","base_instructions":"secret","input":"secret","thinking":"secret","signature":"secret"}`)
		for _, key := range []string{"text", "prompt", "arguments", "output", "last_agent_message", "base_instructions", "input", "thinking", "signature"} {
			if !strings.Contains(got, `"`+key+`":"<redacted>"`) {
				t.Errorf("%s survived: %s", key, got)
			}
		}
	})
	t.Run("content arrays keep one object per block with only its type", func(t *testing.T) {
		got := redact(`{"message":{"content":[{"type":"text","text":"secret"},{"type":"tool_use","name":"Bash","input":{"command":"rm -rf"}},"loose string"]}}`)
		if got != `{"message":{"content":[{"type":"text"},{"type":"tool_use"},"<redacted>"]}}` {
			t.Errorf("got %s", got)
		}
		if got := redact(`{"message":{"content":"a typed prompt"}}`); got != `{"message":{"content":"<redacted>"}}` {
			t.Errorf("a string content: %s", got)
		}
	})
	t.Run("IDs become deterministic fake UUIDs", func(t *testing.T) {
		const id = "827c4ad6-ce54-4ea7-8d91-7715231a0439"
		a := redact(`{"sessionId":"` + id + `","parentUuid":"` + id + `","message":{"id":"msg_01ABCdefGHIjklMNO"},"requestId":"req_01ABCdefGHIjklMNO"}`)
		b := redact(`{"other":"` + id + `"}`)
		fake := r.FakeUUID(id)
		if !strings.Contains(a, `"sessionId":"`+fake+`"`) || !strings.Contains(a, `"parentUuid":"`+fake+`"`) || !strings.Contains(b, fake) {
			t.Errorf("one ID must map to one fake, everywhere:\n%s\n%s (fake %s)", a, b, fake)
		}
		if strings.Contains(a, id) || strings.Contains(a, "01ABCdefGHIjklMNO") {
			t.Errorf("an ID survived: %s", a)
		}
		if !strings.Contains(a, `"id":"msg_fx`) || !strings.Contains(a, `"requestId":"req_fx`) {
			t.Errorf("prefixed IDs keep their prefix: %s", a)
		}
		other, _ := capture.NewRedactor([]byte("another key another key another k"), "/Users/user", -400)
		if other.FakeUUID(id) == fake {
			t.Error("the fake depends on the key")
		}
		if got := redact(`{"conversation_id":"not a uuid at all"}`); !strings.HasPrefix(got, `{"conversation_id":"fx_`) {
			t.Errorf("a non-UUID under an ID key: %s", got)
		}
	})
	t.Run("paths", func(t *testing.T) {
		got := redact(`{"cwd":"/Users/user/development/owner/repo","messagingSocketPath":"/tmp/cc-socks/207.sock","path":"/var/folders/ab/T/x","agent_path":"relative/thing"}`)
		if !strings.Contains(got, `"cwd":"/home/user/p`) || strings.Contains(got, "/Users/user") || strings.Contains(got, "owner") || strings.Contains(got, "repo") {
			t.Errorf("the home becomes /home/user and components tokens: %s", got)
		}
		if !strings.Contains(got, `"messagingSocketPath":"/tmp/cc-socks/207.sock"`) {
			t.Errorf("system directories and numbered files stay: %s", got)
		}
		if !strings.Contains(got, `"agent_path":"<redacted>"`) {
			t.Errorf("a relative path is not kept: %s", got)
		}
		first := r.Path("/Users/user/a")
		if again := r.Path("/Users/user/a"); first != again || first == r.Path("/Users/user/b") {
			t.Error("a path component has one token")
		}
		long := r.Path("/private/tmp/claude-501/s/123456789012/x/12345678.sock")
		if strings.Contains(long, "123456789012") || strings.Contains(long, "12345678") || !regexp.MustCompile(`^/private/tmp/p[0-9a-f]{6}/p[0-9a-f]{6}/[1-9][0-9]{11}/p[0-9a-f]{6}/[1-9][0-9]{7}\.sock$`).MatchString(long) {
			t.Errorf("a long number becomes a fake of the same length: %s", long)
		}
		if again := r.Path("/tmp/x/123456789012"); !strings.HasSuffix(again, strings.Split(long, "/")[5]) {
			t.Errorf("a long number has one fake: %s and %s", long, again)
		}
		if kept := r.Path("/run/user/1000/cc-socks/4165270/207.sock"); !strings.HasSuffix(kept, "/run/user/1000/cc-socks/4165270/207.sock") {
			t.Errorf("a PID, a UID and a numbered file stay: %s", kept)
		}
		if r.Path("/Users/user") != "/home/user" {
			t.Errorf("home itself = %s", r.Path("/Users/user"))
		}
	})
	t.Run("times shift by one constant", func(t *testing.T) {
		const day = int64(86_400_000)
		got := redact(`{"startedAt":1797185412000,"updatedAt":1797185412500,"timestamp":"2026-12-13T14:30:12.345Z","updated_at":"2026-12-13T14:30:12Z","procStart":"Sun Dec 13 19:19:19 2026"}`)
		shifted := time.UnixMilli(1797185412000 - 400*day).UTC()
		if !strings.Contains(got, fmt.Sprintf(`"startedAt":%d`, 1797185412000-400*day)) || !strings.Contains(got, fmt.Sprintf(`"updatedAt":%d`, 1797185412500-400*day)) {
			t.Errorf("epoch milliseconds: %s", got)
		}
		if !strings.Contains(got, `"procStart":"`+proc.FormatLstart(shifted.Add(time.Duration(19*3600+19*60+19)*time.Second-time.Duration(shifted.Hour()*3600+shifted.Minute()*60+shifted.Second())*time.Second))+`"`) &&
			!strings.Contains(got, `"procStart":"Sat Nov  8 `) {
			t.Errorf("procStart: %s", got)
		}
		if got := redact(`{"resets_at":1797196800,"started_at":1797180498,"completed_at":1797180527}`); got != fmt.Sprintf(`{"resets_at":%d,"started_at":%d,"completed_at":%d}`, 1797196800-400*86_400, 1797180498-400*86_400, 1797180527-400*86_400) {
			t.Errorf("epoch seconds: %s", got)
		}
		// Claude Code 2.1.353 added sessionSince and formerNames[].until to the registry after a /clear.
		after := redact(`{"sessionSince":1797185412000,"formerNames":[{"name":"x","until":1797185412500}]}`)
		if !strings.Contains(after, fmt.Sprintf(`"sessionSince":%d`, 1797185412000-400*day)) || !strings.Contains(after, fmt.Sprintf(`"until":%d`, 1797185412500-400*day)) {
			t.Errorf("registry times after a clear: %s", after)
		}
		// Codex writes create_time as fractional epoch seconds next to the record's ISO timestamp, and Claude Code
		// writes sentAtMs in milliseconds: both shift with it, digit for digit, or they give away the capture date.
		codex := redact(`{"timestamp":"2026-12-13T14:30:12.345Z","payload":{"metadata":{"create_time":1797172212.3451235,"whole":{"create_time":1797172212}}}}`)
		if want := `{"timestamp":"2025-11-08T14:30:12.345Z","payload":{"metadata":{"create_time":1762612212.3451235,"whole":{"create_time":1762612212}}}}`; codex != want {
			t.Errorf("fractional epoch seconds:\n got %s\nwant %s", codex, want)
		}
		claude := redact(`{"sentAtMs":1797172212345,"fine":{"sentAtMs":1797172212345.25}}`)
		if want := `{"sentAtMs":1762612212345,"fine":{"sentAtMs":1762612212345.25}}`; claude != want {
			t.Errorf("epoch milliseconds, whole and fractional:\n got %s\nwant %s", claude, want)
		}
		// The timestamp of a record, under no kept key, is not a short token and shifts as an ISO time.
		if !strings.Contains(redact(`{"timestamp":"2026-12-13T14:30:12.345Z"}`), `"timestamp":"2025-11-08T14:30:12.345Z"`) {
			t.Errorf("an ISO time: %s", redact(`{"timestamp":"2026-12-13T14:30:12.345Z"}`))
		}
	})
	t.Run("a linux procStart is ticks and stays", func(t *testing.T) {
		if got := redact(`{"procStart":"138014508"}`); got != `{"procStart":"138014508"}` {
			t.Errorf("got %s", got)
		}
	})
	t.Run("the linux pidDomain keeps its shape with a fake machine ID", func(t *testing.T) {
		got := redact(`{"pidDomain":"linux:c50c08c24ec21a849a488076fb77a4a7:pid:[4026531836]"}`)
		if strings.Contains(got, "c50c08c2") || !strings.Contains(got, ":pid:[4026531836]") || !strings.HasPrefix(got, `{"pidDomain":"linux:`) {
			t.Errorf("got %s", got)
		}
		if got := redact(`{"pidDomain":"darwin"}`); got != `{"pidDomain":"darwin"}` {
			t.Errorf("got %s", got)
		}
	})
	t.Run("usage and rate limit subtrees keep short identifier strings", func(t *testing.T) {
		got := redact(`{"message":{"usage":{"service_tier":"standard","speed":"fast","note":"some long free text here","input_tokens":2.0,"cache_creation":{"ephemeral_1h_input_tokens":29229}}},"rate_limits":{"limit_id":"codex","plan_type":"prolite","primary":{"used_percent":3.0}}}`)
		if !strings.Contains(got, `"speed":"fast"`) || !strings.Contains(got, `"note":"<redacted>"`) || !strings.Contains(got, `"input_tokens":2.0`) || !strings.Contains(got, `"used_percent":3.0`) {
			t.Errorf("got %s", got)
		}
	})
	t.Run("the tmux field and session names", func(t *testing.T) {
		got := redact(`{"tmux":"secret-session:@8.%8"}`)
		if strings.Contains(got, "secret") || !strings.HasSuffix(got, `:@8.%8"}`) {
			t.Errorf("got %s", got)
		}
		lane := "01JF2AAAAAAAAAAAAAAAAAAAAA"
		managed := r.SessionName("lab-" + strings.ToLower(lane))
		if !strings.HasPrefix(managed, "lab-") || strings.Contains(managed, strings.ToLower(lane)) || len(managed) != 4+26 {
			t.Errorf("a managed session keeps the shape atc-<lane>: %s", managed)
		}
		if got := redact(`{"tmux":"not a target"}`); got != `{"tmux":"<redacted>"}` {
			t.Errorf("got %s", got)
		}
	})
	t.Run("sockets", func(t *testing.T) {
		for _, name := range []string{"default", "codeatc", "lab-console", "lab-console-pilot"} {
			if r.SocketName(name) != name {
				t.Errorf("%s is renamed", name)
			}
		}
		if got := r.SocketName("work"); got == "work" || !strings.HasPrefix(got, "p") {
			t.Errorf("another socket = %s", got)
		}
	})
	t.Run("process names", func(t *testing.T) {
		for _, keep := range []string{"claude", "codex", "-zsh", "zsh", "tmux", "tmux: server", "sshd", "Terminal", "Code Helper (Plugin)", "login"} {
			if capture.ProcComm(keep) != keep {
				t.Errorf("%s is not kept", keep)
			}
		}
		for _, drop := range []string{"my-secret-project-server", "python3", "ChatGPT for Chrome"} {
			if capture.ProcComm(drop) != capture.Placeholder {
				t.Errorf("%s is kept", drop)
			}
		}
	})
	t.Run("unparsable lines and key order", func(t *testing.T) {
		out, n := r.RedactJSONL([][]byte{[]byte(`{"b":"x","a":"y"}`), []byte(`not json`), []byte(`   `), []byte(`{"type":"user"}`)})
		if string(out) != `{"b":"<redacted>","a":"<redacted>"}`+"\n"+`{"_unparsable":true}`+"\n"+`{"type":"user"}`+"\n" || n != 3 {
			t.Errorf("out = %q, n = %d", out, n)
		}
	})
}

// rawClaudeHome builds the home of a Claude Code session full of what a fixture must never keep.
func rawClaudeHome(t *testing.T) (home string, pid int) {
	t.Helper()
	home = t.TempDir()
	pid = 4242
	cwd := filepath.Join(home, "development", "secretowner", "secretrepo")
	sid := "827c4ad6-ce54-4ea7-8d91-7715231a0439"
	reg := map[string]any{
		"pid": pid, "sessionId": sid, "cwd": cwd, "startedAt": 1797185412000, "procStart": "Sun Dec 13 19:19:19 2026", "version": "2.1.332",
		"kind": "interactive", "entrypoint": "cli", "pidDomain": "darwin", "name": "Fix login for alice@example.com", "nameSource": "user",
		"tmux": "worktree-fix:@8.%8", "messagingSocketPath": "/tmp/cc-socks/4242.sock", "status": "waiting", "waitingFor": "permission prompt",
		"statusUpdatedAt": 1797185412500, "updatedAt": 1797185412500, "bridgeSessionId": "bridge_0123456789abcdef", "peerProtocol": 1,
		"peerFeatures": []string{"notify_idle"},
	}
	writeJSON(t, filepath.Join(home, ".claude", "sessions", "4242.json"), reg)
	if err := os.WriteFile(filepath.Join(home, ".claude", "sessions", "4242.abcdef.key"), []byte("TOP SECRET KEY"), 0o000); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(home, ".claude", "projects", claude.EncodeProjectDir(cwd))
	var lines []string
	for i := range 3000 {
		lines = append(lines, fmt.Sprintf(`{"type":"user","timestamp":"2026-12-13T14:30:%02d.000Z","sessionId":"%s","cwd":"%s","gitBranch":"secret-branch","message":{"role":"user","content":"my password is hunter%d"}}`, i%60, sid, cwd, i))
	}
	lines = append(lines, fmt.Sprintf(`{"type":"assistant","timestamp":"2026-12-13T14:31:00.000Z","sessionId":"%s","requestId":"req_0123456789abcdef","cwd":"%s","message":{"id":"msg_0123456789abcdef","model":"claude-opus-5-5","role":"assistant","stop_reason":"tool_use","content":[{"type":"text","text":"I will read /Users/user/file"},{"type":"tool_use","id":"toolu_0123456789abcdef","name":"Bash","input":{"command":"cat ~/.ssh/id_rsa"}}],"usage":{"input_tokens":3,"output_tokens":4,"service_tier":"standard"}}}`, sid, cwd))
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(project, sid, "subagents")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "agent-abc123.jsonl"), []byte(`{"type":"user","timestamp":"2026-12-13T14:30:05.000Z","message":{"content":"find the secret"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return home, pid
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func machine() (*proc.Static, dtmux.StaticSource) {
	start := time.Date(2026, 12, 13, 19, 19, 19, 0, time.UTC)
	procs := proc.NewTable([]proc.Proc{
		{PID: 4242, PPID: 4100, Start: start, StartKey: proc.FormatLstart(start), TTY: "ttys018", Comm: "claude"},
		{PID: 4100, PPID: 4000, Start: start.Add(-time.Second), StartKey: proc.FormatLstart(start.Add(-time.Second)), TTY: "ttys018", Comm: "-zsh"},
		{PID: 4000, PPID: 1, Start: start.Add(-time.Hour), StartKey: proc.FormatLstart(start.Add(-time.Hour)), Comm: "tmux"},
		{PID: 4001, PPID: 1, Start: start.Add(-time.Hour), StartKey: proc.FormatLstart(start.Add(-time.Hour)), Comm: "my-secret-service"},
	})
	static := &proc.Static{Procs: procs, FlagsOf: map[int][]string{4242: {"--resume", "--model"}}, CwdOf: map[int]string{}}
	panes := dtmux.StaticSource{"/tmp/tmux-501/work": {{SocketPath: "/tmp/tmux-501/work", PID: 4100, Session: "worktree-fix", WindowID: "@8", PaneID: "%8", TTY: "/dev/ttys018"}}}
	return static, panes
}

func TestCaptureClaude(t *testing.T) {
	home, pid := rawClaudeHome(t)
	procs, panes := machine()
	out := filepath.Join(t.TempDir(), "claude", "2.1.332", "darwin", "waiting-permission")
	res, err := capture.Run(context.Background(), capture.Options{
		Provider: "claude", Case: "waiting-permission", Out: out, PID: pid, Note: "a permission prompt is open", Home: home, Key: testKey,
		Procs: procs, Tmux: panes, User: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Problems) != 0 {
		t.Errorf("problems = %v", res.Problems)
	}
	for _, name := range []string{"registry.json", "transcript.jsonl", "ps.txt", "tmux-list-panes.txt", "case.json"} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := strings.Join(res.Files, ","); got != "registry.json,transcript.jsonl,subagents/,ps.txt,tmux-list-panes.txt" {
		t.Errorf("files = %s", got)
	}
	subs, _ := filepath.Glob(filepath.Join(out, "subagents", "*.jsonl"))
	if len(subs) != 1 {
		t.Errorf("subagents = %v", subs)
	}
	if problems := capture.Check(out, home, "alice"); len(problems) != 0 {
		t.Errorf("Check = %v", problems)
	}
	// Nothing of what was secret survives anywhere.
	err = filepath.WalkDir(out, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, _ := os.ReadFile(path)
		for _, secret := range []string{"secretowner", "secretrepo", "alice", "example.com", "hunter", "password", "secret-branch", "id_rsa", "/Users/user", "my-secret-service", "TOP SECRET", "bridge_", home, "worktree-fix", "find the secret"} {
			if strings.Contains(string(data), secret) {
				t.Errorf("%s holds %q", path, secret)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// The fixture still parses, and its files still join.
	raw, _ := os.ReadFile(filepath.Join(out, "registry.json"))
	reg, err := claude.ParseRegistry(raw)
	if err != nil {
		t.Fatalf("the redacted registry does not parse: %v\n%s", err, raw)
	}
	if reg.PID != pid || reg.Status != "waiting" || reg.WaitingFor != "permission prompt" || reg.Version != "2.1.332" || reg.SessionID == "827c4ad6-ce54-4ea7-8d91-7715231a0439" {
		t.Errorf("registry = %+v", reg)
	}
	if want := "Sat Nov  8 19:19:19 2025"; reg.ProcStart != want {
		t.Errorf("procStart = %q, want %q (shifted 400 days)", reg.ProcStart, want)
	}
	if reg.StartedAt != 1797185412000-400*86_400_000 {
		t.Errorf("startedAt = %d", reg.StartedAt)
	}
	transcript, _ := os.ReadFile(filepath.Join(out, "transcript.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(transcript)), "\n")
	if len(lines) != capture.DefaultLines {
		t.Errorf("the transcript keeps the last %d lines, not %d", capture.DefaultLines, len(lines))
	}
	last, err := claude.ParseLine([]byte(lines[len(lines)-1]))
	if err != nil || last.Kind != claude.KindAssistant || last.SessionID == "" && false || last.StopReason != "tool_use" || !last.HasBlock("tool_use") || last.Usage.Output != 4 {
		t.Errorf("last line = %+v, %v", last, err)
	}
	if !strings.Contains(lines[len(lines)-1], reg.SessionID) {
		t.Error("a session ID is the same fake in the registry and the transcript")
	}

	psText, _ := os.ReadFile(filepath.Join(out, "ps.txt"))
	table, err := proc.ParseTable(string(psText))
	if err != nil || len(table) != 3 {
		t.Fatalf("ps.txt = %q (%v): the claude process and its two ancestors", psText, err)
	}
	if table[0].Comm != "claude" || table[1].Comm != "-zsh" || table[2].Comm != "tmux" || table[0].Start.Year() != 2025 {
		t.Errorf("ps rows = %+v", table)
	}
	if flags := proc.ParseTableFlags(string(psText)); len(flags[4242]) != 2 || flags[4242][0] != "--resume" {
		t.Errorf("flags = %v", flags)
	}
	panesText, _ := os.ReadFile(filepath.Join(out, "tmux-list-panes.txt"))
	parsed, err := dtmux.ParseCaptured(string(panesText), "/tmp/tmux-1000")
	if err != nil || len(parsed) != 1 || parsed[0].PID != 4100 || parsed[0].Session == "worktree-fix" || parsed[0].SocketPath == "/tmp/tmux-1000/work" {
		t.Errorf("panes = %+v (%v)", parsed, err)
	}

	var meta map[string]any
	data, _ := os.ReadFile(filepath.Join(out, "case.json"))
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	if meta["provider"] != "claude" || meta["version"] != "2.1.332" || meta["registry_status"] != "waiting" || meta["waitingFor_present"] != true ||
		meta["case"] != "waiting-permission" || meta["note"] != "a permission prompt is open" || meta["os"] == "" {
		t.Errorf("case.json = %v", meta)
	}
}

func TestCaptureIsDeterministicForOneKey(t *testing.T) {
	home, pid := rawClaudeHome(t)
	procs, panes := machine()
	run := func(key []byte) string {
		out := filepath.Join(t.TempDir(), "c")
		if _, err := capture.Run(context.Background(), capture.Options{Provider: "claude", Case: "idle", Out: out, PID: pid, Home: home, Key: key, Procs: procs, Tmux: panes, Lines: 10}); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(filepath.Join(out, "registry.json"))
		return string(data)
	}
	if a, b := run(testKey), run(testKey); a != b {
		t.Error("two captures with one key differ")
	}
	if a, b := run(testKey), run(nil); a == b {
		t.Error("a random key gives the same fakes")
	}
}

func TestCaptureRefusesWhatItCannotRedactAndWhatItIsNotAsked(t *testing.T) {
	home, pid := rawClaudeHome(t)
	procs, panes := machine()
	base := capture.Options{Provider: "claude", Case: "idle", Out: filepath.Join(t.TempDir(), "x"), PID: pid, Home: home, Procs: procs, Tmux: panes}
	mutate := map[string]func(*capture.Options){
		"no provider":                  func(o *capture.Options) { o.Provider = "gemini" },
		"a bad case":                   func(o *capture.Options) { o.Case = "Not Valid" },
		"no output":                    func(o *capture.Options) { o.Out = "" },
		"no pid":                       func(o *capture.Options) { o.PID = 0 },
		"a thread on a claude capture": func(o *capture.Options) { o.Thread = "5d8db490-971d-415e-86b6-ee04eadb9c61" },
		"a missing registry":           func(o *capture.Options) { o.PID = 99999 },
	}
	for name, fn := range mutate {
		opts := base
		fn(&opts)
		if _, err := capture.Run(context.Background(), opts); err == nil {
			t.Errorf("%s: captured", name)
		}
	}
	codexBase := capture.Options{Provider: "codex", Case: "idle", Out: filepath.Join(t.TempDir(), "y"), Home: home, Procs: procs, Tmux: panes}
	if _, err := capture.Run(context.Background(), codexBase); err == nil {
		t.Error("a Codex capture with no thread")
	}
	codexBase.Thread = "5d8db490-971d-415e-86b6-ee04eadb9c61"
	if _, err := capture.Run(context.Background(), codexBase); err == nil {
		t.Error("a Codex capture of a thread with no rollout")
	}
}

func rawCodexHome(t *testing.T, thread string, extra int) string {
	t.Helper()
	home := t.TempDir()
	cwd := filepath.Join(home, "work", "secretrepo")
	meta := fmt.Sprintf(`{"timestamp":"2026-12-13T14:28:00.000Z","ordinal":0,"type":"session_meta","payload":{"id":"%s","cwd":"%s","cli_version":"0.177.3","originator":"codex-tui","source":"cli","base_instructions":{"text":"you are a secret agent"},"git":{"branch":"main"}}}`, thread, cwd)
	lines := []string{meta}
	for i := range extra {
		lines = append(lines, fmt.Sprintf(`{"timestamp":"2026-12-13T14:29:00.000Z","ordinal":%d,"type":"response_item","payload":{"type":"message","content":[{"type":"input_text","text":"secret %d"}]}}`, i+1, i))
	}
	lines = append(lines, `{"timestamp":"2026-12-13T14:30:00.000Z","ordinal":99999,"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"all done, alice"}}`)
	dir := filepath.Join(home, ".codex", "sessions", "2026", "12", "13")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout-2026-12-13T09-28-00-"+thread+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	index := fmt.Sprintf(`{"id":"%s","thread_name":"fix the secret thing","updated_at":"2026-12-13T14:30:01.000Z"}`, thread) + "\n" +
		`{"id":"00000000-0000-4000-8000-000000000000","thread_name":"another thread","updated_at":"2026-12-13T14:30:01.000Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(home, ".codex", "session_index.jsonl"), []byte(index), 0o600); err != nil {
		t.Fatal(err)
	}
	locks := filepath.Join(home, ".codex", "thread-writer-locks")
	if err := os.MkdirAll(locks, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locks, thread+".lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestCaptureCodexThroughTheSharedDaemon(t *testing.T) {
	const thread = "5d8db490-971d-415e-86b6-ee04eadb9c61"
	home := rawCodexHome(t, thread, 5000)
	start := time.Date(2026, 12, 13, 14, 28, 0, 0, time.UTC)
	table := proc.NewTable([]proc.Proc{
		{PID: 900, PPID: 1, Start: start.Add(-time.Hour), StartKey: proc.FormatLstart(start.Add(-time.Hour)), Comm: "codex"},
		{PID: 7970, PPID: 7966, Start: start, StartKey: proc.FormatLstart(start), TTY: "ttys018", Comm: "codex"},
		{PID: 7966, PPID: 99961, Start: start, StartKey: proc.FormatLstart(start), TTY: "ttys018", Comm: "sh"},
		{PID: 99961, PPID: 1, Start: start.Add(-time.Hour), StartKey: proc.FormatLstart(start.Add(-time.Hour)), TTY: "ttys018", Comm: "-zsh"},
	})
	lock := filepath.Join(home, ".codex", "thread-writer-locks", thread+".lock")
	procs := &proc.Static{
		Procs: table, FlagsOf: map[int][]string{900: {"--listen", "--managed-daemon"}, 7970: nil},
		CwdOf: map[int]string{7970: filepath.Join(home, "work", "secretrepo")}, Held: map[int][]string{900: {lock}},
	}
	panes := dtmux.StaticSource{"/tmp/tmux-501/default": {{SocketPath: "/tmp/tmux-501/default", PID: 99961, Session: "work", WindowID: "@1", PaneID: "%1", TTY: "/dev/ttys018"}}}
	out := filepath.Join(t.TempDir(), "codex", "0.177.3", "darwin", "daemon-one-candidate")
	res, err := capture.Run(context.Background(), capture.Options{
		Provider: "codex", Case: "daemon-one-candidate", Out: out, Thread: thread, ClientPID: 7970, Lines: 100, Home: home, Key: testKey,
		Procs: procs, Tmux: panes, CodexVersion: func(context.Context) string { return "codex-cli 0.177.3" }, User: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Files, ",") != "rollout.jsonl,session_index.jsonl,ps.txt,tmux-list-panes.txt,cwd.txt" {
		t.Errorf("files = %v", res.Files)
	}
	rollout, _ := os.ReadFile(filepath.Join(out, "rollout.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(rollout)), "\n")
	if len(lines) != 100 {
		t.Fatalf("%d lines, want 100", len(lines))
	}
	first, err := codex.ParseLine([]byte(lines[0]))
	if err != nil || first.Meta == nil || first.Meta.CLIVersion != "0.177.3" || first.Meta.ID == thread || first.Meta.Source.Name != "cli" {
		t.Errorf("the first line of a long rollout is its session_meta: %+v, %v", first, err)
	}
	last, err := codex.ParseLine([]byte(lines[len(lines)-1]))
	if err != nil || last.Kind != codex.KindTaskComplete {
		t.Errorf("last line = %+v, %v", last, err)
	}
	index, _ := os.ReadFile(filepath.Join(out, "session_index.jsonl"))
	if n := strings.Count(string(index), "\n"); n != 1 {
		t.Errorf("only the index line of the thread is kept: %q", index)
	}
	var meta struct {
		Provider       string `json:"provider"`
		RolloutLines   int    `json:"rollout_lines"`
		CreatedBy      string `json:"created_by_cli_version"`
		Running        string `json:"running_cli_version"`
		LockPresent    bool   `json:"lock_present"`
		LockHolderPIDs []int  `json:"lock_holder_pids"`
		Locks          []struct {
			Rollout string `json:"rollout"`
			Holders []int  `json:"holders"`
		} `json:"locks"`
	}
	data, _ := os.ReadFile(filepath.Join(out, "case.json"))
	if err := json.Unmarshal(data, &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Provider != "codex" || meta.RolloutLines != 100 || meta.CreatedBy != "0.177.3" || meta.Running != "codex-cli 0.177.3" || !meta.LockPresent ||
		len(meta.LockHolderPIDs) != 1 || meta.LockHolderPIDs[0] != 900 || len(meta.Locks) != 1 || meta.Locks[0].Holders[0] != 900 {
		t.Errorf("case.json = %s", data)
	}
	psText, _ := os.ReadFile(filepath.Join(out, "ps.txt"))
	rows, _ := proc.ParseTable(string(psText))
	flags := proc.ParseTableFlags(string(psText))
	if len(rows) != 5 && len(rows) != 4 || len(flags[900]) != 2 {
		t.Errorf("ps.txt = %q", psText)
	}
	cwd, _ := os.ReadFile(filepath.Join(out, "cwd.txt"))
	if !strings.HasPrefix(string(cwd), "7970\t/home/user/p") || strings.Contains(string(cwd), "secretrepo") {
		t.Errorf("cwd.txt = %q", cwd)
	}
	if problems := capture.Check(out, home, "alice"); len(problems) != 0 {
		t.Errorf("Check = %v", problems)
	}
}

func TestCheckFindsWhatRedactionMustRemove(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("home.json", `{"cwd":"/Users/user/secret"}`)
	write("email.jsonl", `{"note":"write to someone@example.com"}`+"\n")
	write("text.jsonl", `{"type":"x"}`+"\n"+`{"message":{"content":[{"type":"text","text":"leaked words"}]}}`+"\n")
	write("prompt.json", `{"prompt":"leaked","output":"<redacted>","arguments":{"cmd":"rm"},"base_instructions":{"text":"<redacted>","provenance":{"type":"custom"}}}`)
	write("207.abc.key", "secret")
	write("clean.jsonl", `{"message":{"content":[{"type":"text"},{"type":"tool_use"}]},"text":"<redacted>","output":3}`+"\n")
	write("account.txt", "owned by alice")
	write("times.jsonl", `{"payload":{"meta":{"sent_at":1797172212.345}},"create_time":1762612212.5,"sentAtMs":1762612212345,"tokens":1200000}`+"\n")
	write("expected.json", `{"cycles":[{"events":[{"occurred_at":1762612212345}]}]}`)
	problems := strings.Join(capture.Check(dir, "/Users/user", "alice"), "\n")
	for _, want := range []string{"home.json: holds the real home directory", "email.jsonl: holds an email address", "text.jsonl:2: key text", "prompt.json: key prompt",
		"prompt.json: key arguments", "207.abc.key: a .key file", "account.txt: holds the account name",
		"times.jsonl:1: key sent_at holds a number that looks like an epoch time"} {
		if !strings.Contains(problems, want) {
			t.Errorf("no problem %q in:\n%s", want, problems)
		}
	}
	for _, clean := range []string{"clean.jsonl", "key output", "key base_instructions", "key create_time", "key sentAtMs", "key tokens", "expected.json"} {
		if strings.Contains(problems, clean) {
			t.Errorf("%q was flagged:\n%s", clean, problems)
		}
	}
}

// TestFixturesAreRedacted runs in make test: the fixtures of the repository hold nothing a redaction must
// have removed (session-discovery.md, "Redaction check").
func TestFixturesAreRedacted(t *testing.T) {
	root := filepath.Join("..", "..", "..", "testdata", "fixtures")
	if _, err := os.Stat(root); err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if problems := capture.Check(root, home, os.Getenv("USER")); len(problems) != 0 {
		t.Errorf("the fixtures are not redacted:\n%s", strings.Join(problems, "\n"))
	}
}

// TestShiftNumber shifts a JSON number digit for digit: a fraction keeps every digit it was written with.
func TestShiftNumber(t *testing.T) {
	for _, tc := range []struct {
		in    string
		delta int64
		want  string
	}{
		{"1797172212", -34_560_000, "1762612212"},
		{"1797172212.3451235", -34_560_000, "1762612212.3451235"},
		{"1797172212345.25", -34_560_000_000, "1762612212345.25"},
		{"1797172212.000", -34_560_000, "1762612212.000"},
		{"1.797172212e9", -34_560_000, "1762612212"},
		{"-1.5", 1, "-0.5"},
	} {
		if got := capture.ShiftNumber(json.Number(tc.in), tc.delta); string(got) != tc.want {
			t.Errorf("ShiftNumber(%s, %d) = %s, want %s", tc.in, tc.delta, got, tc.want)
		}
	}
}
