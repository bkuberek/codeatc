package terminal

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestNamesServer(t *testing.T) {
	socket := "/tmp/tmux-501/codeatc"
	tests := []struct {
		name    string
		command string
		want    bool
	}{
		{"the starter's command line on macOS", "/opt/homebrew/bin/tmux -u -f /dev/null -L codeatc start-server ; set-option -g status off", true},
		{"the title tmux sets on Linux", "tmux: server (/tmp/tmux-501/codeatc)", true},
		{"the title with the macOS path", "tmux: server (/private/tmp/tmux-501/codeatc)", true},
		{"another socket's server", "tmux -u -f /dev/null -L lab-other start-server", false},
		{"a title of another socket", "tmux: server (/tmp/tmux-501/default)", false},
		{"a name that only starts the same", "tmux -L lab-console-pilot new-session -d", false},
		{"not tmux at all", "/usr/bin/vim -L codeatc", false},
		{"no -L", "tmux new-session -d -s codeatc", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		if got := namesServer(strings.Fields(tt.command), "codeatc", socket); got != tt.want {
			t.Errorf("%s: namesServer = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestParsePS(t *testing.T) {
	out := "  101     1   501 /usr/bin/tmux -L codeatc start-server\n  102   101   501 /bin/sh -c sleep 1\nnot a line\n   x    1   501 oops\n"
	got := parsePS(out)
	if len(got) != 2 || got[0].pid != 101 || got[0].ppid != 1 || got[0].uid != 501 || got[1].ppid != 101 {
		t.Fatalf("parsePS = %+v", got)
	}
	if !slices.Equal(got[0].command, []string{"/usr/bin/tmux", "-L", "codeatc", "start-server"}) {
		t.Errorf("command = %q", got[0].command)
	}
}

func TestScrubKeepsCredentialsOutOfMessages(t *testing.T) {
	tests := map[string]string{
		"fatal: unable to access 'https://user:ghp_secret@github.com/o/r.git/': 403": "fatal: unable to access 'https://github.com/o/r.git/': 403",
		"fatal: could not read from remote git@github.com:o/r.git":                   "fatal: could not read from remote git@github.com:o/r.git",
		"clone ssh://deploy:hunter2@host.example:2222/o/r failed":                    "clone ssh://host.example:2222/o/r failed",
	}
	for in, want := range tests {
		if got := scrub(in); got != want {
			t.Errorf("scrub(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("é", 2000) // 4000 bytes
	if got := scrub(long); len(got) > stderrLimit || strings.ContainsRune(got, '�') {
		t.Errorf("scrub of a long text: %d bytes", len(got))
	}
}

func TestTailBytesKeepsTheEndOnALineOrCharacterBoundary(t *testing.T) {
	text := strings.Repeat("line of the screen\n", 400)
	got := tailBytes(text, 4096)
	if len(got) > 4096 || !strings.HasPrefix(got, "line of the screen") || !strings.HasSuffix(got, "\n") {
		t.Errorf("tail = %d bytes starting %q", len(got), got[:20])
	}
	if got := tailBytes("short", 4096); got != "short" {
		t.Errorf("a short text changed: %q", got)
	}
	wide := strings.Repeat("日本語", 3000)
	if got := tailBytes(wide, 100); len(got) > 100 || strings.ContainsRune(got, '�') {
		t.Errorf("a tail of wide characters: %q", got)
	}
}

func TestLaunchArguments(t *testing.T) {
	base := protocol.LaunchItem{
		LaneID: "01JF2ABCDEFGHJKMNPQRSTVWXY", Provider: protocol.ProviderClaude, Role: protocol.RoleWorker, PermissionMode: "default",
		Project: protocol.ProjectRef{Slug: "config"},
	}
	with := func(mutate func(*protocol.LaunchItem)) protocol.LaunchItem {
		item := base
		mutate(&item)
		return item
	}
	lane6 := strings.ToLower(base.LaneID[len(base.LaneID)-6:])
	tests := []struct {
		name string
		item protocol.LaunchItem
		id   string
		want []string
	}{
		{"claude with the name from the lane", base, "UUID", []string{"--session-id", "UUID", "--name", "config-worker-" + lane6, "--remote-control", "config-worker-" + lane6, "--settings", `{"promptSuggestionEnabled":false}`}},
		{"claude with an issue", with(func(l *protocol.LaunchItem) {
			l.BeadsIssue = "cfg-42"
			l.Model = "opus"
			l.PermissionMode = "acceptEdits"
		}),
			"UUID", []string{"--session-id", "UUID", "--name", "config-worker-cfg-42", "--remote-control", "config-worker-cfg-42", "--settings", `{"promptSuggestionEnabled":false}`, "--model", "opus", "--permission-mode", "acceptEdits"}},
		{"claude with a given name", with(func(l *protocol.LaunchItem) { l.Name = "fix the login"; l.BeadsIssue = "cfg-42" }),
			"UUID", []string{"--session-id", "UUID", "--name", "fix the login", "--remote-control", "fix the login", "--settings", `{"promptSuggestionEnabled":false}`}},
		{"claude resumed keeps the name", with(func(l *protocol.LaunchItem) { l.Name = "w1"; l.ResumeProviderSessionID = "abc" }),
			"", []string{"--resume", "abc", "--name", "w1", "--remote-control", "w1", "--settings", `{"promptSuggestionEnabled":false}`}},
		{"codex ignores the name", with(func(l *protocol.LaunchItem) { l.Provider = protocol.ProviderCodex; l.Name = "w1" }), "", []string{"--no-daemon"}},
		{"codex default", with(func(l *protocol.LaunchItem) { l.Provider = protocol.ProviderCodex }), "", []string{"--no-daemon"}},
		{"codex bypass", with(func(l *protocol.LaunchItem) { l.Provider, l.PermissionMode = protocol.ProviderCodex, "bypass" }), "",
			[]string{"--no-daemon", "--dangerously-bypass-approvals-and-sandbox"}},
	}
	for _, tt := range tests {
		got, err := launchArguments(tt.item, tt.id, "", "", nil, nil)
		if err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%s: %q, %v, want %q", tt.name, got, err, tt.want)
		}
	}
	if _, err := launchArguments(with(func(l *protocol.LaunchItem) { l.PermissionMode = "full_auto" }), "UUID", "", "", nil, nil); err == nil {
		t.Error("a Codex permission mode was accepted for Claude")
	}
	if _, err := launchArguments(with(func(l *protocol.LaunchItem) { l.Provider = "gemini" }), "", "", "", nil, nil); err == nil {
		t.Error("an unknown provider was accepted")
	}
}

// A Codex launch trusts its own working directory for the one process, with an inline projects table, before the
// resume subcommand; a Claude launch has no such flag.
func TestCodexLaunchTrustsItsWorkingDirectory(t *testing.T) {
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	item := protocol.LaunchItem{LaneID: "01JF2ABCDEFGHJKMNPQRSTVWXY", Provider: protocol.ProviderCodex, Role: protocol.RoleWorker, PermissionMode: "bypass"}
	trust := []string{"-c", `projects={"` + resolved + `"={trust_level="trusted"}}`}
	got, err := launchArguments(item, "", "do it", dir, nil, nil)
	want := append(append([]string{"--no-daemon", "--dangerously-bypass-approvals-and-sandbox"}, trust...), "do it")
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("a Codex launch: %q, %v, want %q", got, err, want)
	}
	item.ResumeProviderSessionID = "abc"
	got, err = launchArguments(item, "", "", dir, nil, nil)
	want = append(append([]string{"--no-daemon", "--dangerously-bypass-approvals-and-sandbox"}, trust...), "resume", "abc")
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("a Codex resume: %q, %v, want %q", got, err, want)
	}
	if got := codexTrust(`/work/a"b\c`); len(got) != 2 || got[1] != `projects={"/work/a\"b\\c"={trust_level="trusted"}}` {
		t.Errorf("a quote and a backslash are escaped: %q", got)
	}
	if got := codexTrust("/work/a\nb"); got != nil {
		t.Errorf("a directory with a control character is left to the prompt: %q", got)
	}
	item.Provider, item.ResumeProviderSessionID, item.PermissionMode = protocol.ProviderClaude, "", "default"
	if got, err := launchArguments(item, "UUID", "", dir, nil, nil); err != nil || slices.Contains(got, "-c") {
		t.Errorf("a Claude launch: %q, %v", got, err)
	}
}

func TestLaterStepsOfTheEnvironmentOverrideEarlierOnes(t *testing.T) {
	v := newVariables()
	v.set("PATH", "/a")
	v.set("HOME", "/h")
	v.set("PATH", "/b")
	if got := v.list(); !slices.Equal(got, []string{"PATH=/b", "HOME=/h"}) {
		t.Errorf("list = %q", got)
	}
}

func TestTheEnvFileIsParsedAndRefusedWhenLoose(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "env")
	h := &Handler{cfg: Config{EnvFile: path}}
	write := func(mode os.FileMode, content string) {
		t.Helper()
		_ = os.Remove(path)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}

	if pairs, err := h.readEnvFile(); err != nil || pairs != nil {
		t.Errorf("a missing file: %v, %v", pairs, err)
	}
	write(0o600, "# secrets\n\nA=1\n  B = two words = still two\nEMPTY=\nURL=https://x/?a=b\n")
	pairs, err := h.readEnvFile()
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{"A", "1"}, {"B", " two words = still two"}, {"EMPTY", ""}, {"URL", "https://x/?a=b"}}
	if len(pairs) != len(want) {
		t.Fatalf("pairs = %q", pairs)
	}
	for i := range want {
		if pairs[i] != want[i] {
			t.Errorf("pair %d = %q, want %q", i, pairs[i], want[i])
		}
	}

	for _, mode := range []os.FileMode{0o640, 0o604, 0o644, 0o666} {
		write(mode, "A=1\n")
		if _, err := h.readEnvFile(); err == nil || !strings.Contains(err.Error(), "mode") {
			t.Errorf("mode %04o: err = %v", mode, err)
		}
	}
	// A line that is no assignment is refused without echoing it: it may be a secret that lost its name.
	write(0o600, "ghp_thisIsASecret\n")
	if _, err := h.readEnvFile(); err == nil || strings.Contains(err.Error(), "ghp_") {
		t.Errorf("a malformed line: %v", err)
	}
	write(0o600, "1BAD=x\n")
	if _, err := h.readEnvFile(); err == nil {
		t.Error("a name that starts with a digit was accepted")
	}
}

func TestUntilNextSweepIsTheNextFourOClockInLocalTime(t *testing.T) {
	zone := time.FixedZone("test", -5*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 13, h, m, 0, 0, zone) }
	if got := untilNextSweep(at(3, 30), 4); got != 30*time.Minute {
		t.Errorf("from 03:30 = %s", got)
	}
	if got := untilNextSweep(at(4, 0), 4); got != 24*time.Hour {
		t.Errorf("from 04:00 = %s", got)
	}
	if got := untilNextSweep(at(15, 0), 4); got != 13*time.Hour {
		t.Errorf("from 15:00 = %s", got)
	}
}

// A launch in the first hour of a day, in UTC or in local time, must look in that day's rollout directory: Codex
// names the directory by its own clock, so a rollout written just after midnight is in the new day.
func TestRolloutDaysIncludeTheDaysOfBothEndsOfTheWindow(t *testing.T) {
	local := time.Local
	t.Cleanup(func() { time.Local = local })
	for _, offset := range []int{-5 * 3600, 9 * 3600} {
		zone := time.FixedZone("test", offset)
		time.Local = zone
		tests := []struct {
			name     string
			from, to time.Time
		}{
			{"just after midnight UTC", time.Date(2026, 12, 14, 0, 20, 27, 0, time.UTC), time.Date(2026, 12, 14, 0, 20, 31, 0, time.UTC)},
			{"across midnight UTC", time.Date(2026, 12, 13, 23, 59, 58, 0, time.UTC), time.Date(2026, 12, 14, 0, 0, 5, 0, time.UTC)},
			{"just after local midnight", time.Date(2026, 12, 14, 0, 20, 27, 0, zone), time.Date(2026, 12, 14, 0, 20, 31, 0, zone)},
			{"a window of two days", time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC), time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)},
		}
		for _, tt := range tests {
			got := rolloutDays(tt.from, tt.to)
			for _, at := range []time.Time{tt.from, tt.to} {
				for _, day := range []string{at.Local().Format("2006/01/02"), at.UTC().Format("2006/01/02")} {
					if !slices.Contains(got, day) {
						t.Errorf("UTC%+d, %s: rolloutDays = %v, lacks %s", offset/3600, tt.name, got, day)
					}
				}
			}
		}
	}
}

func TestALedgerThatCannotBeReadIsMovedAsideAndLabdStartsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "launches.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := openLedger(path)
	if l == nil || err == nil || !strings.Contains(err.Error(), "moved to") {
		t.Fatalf("openLedger = %v, %v", l, err)
	}
	if len(l.all()) != 0 {
		t.Error("an unreadable ledger held entries")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the unreadable file was not moved aside: %v", err)
	}

	if err := l.put(entry{LaneID: "L1", LaunchID: "A1", State: stateLive, Worktree: worktreePresent}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("ledger file: %v, %v", info, err)
	}
	again, err := openLedger(path)
	if err != nil || len(again.all()) != 1 {
		t.Fatalf("reopened: %v, %v", again, err)
	}
	if e, ok := again.get("L1"); !ok || e.State != stateLive || e.Worktree != worktreePresent {
		t.Errorf("entry = %+v", e)
	}
	if ok, err := again.closeIf("L1", "B1"); ok || err != nil {
		t.Errorf("closeIf of another launch: %v, %v", ok, err)
	}
	if err := again.forget("L1", "B1"); err != nil || !again.active() {
		t.Errorf("forget of another launch dropped the entry: %v", err)
	}
	if e, _ := again.get("L1"); e.State != stateLive {
		t.Errorf("another launch's close changed the entry: %+v", e)
	}
	if ok, err := again.closeIf("L1", "A1"); !ok || err != nil {
		t.Errorf("closeIf of the launch: %v, %v", ok, err)
	}
	if err := again.forget("L1", "A1"); err != nil || again.active() {
		t.Errorf("forget: %v, active %v", err, again.active())
	}
}

func TestFitMessageDropsTheOldestLines(t *testing.T) {
	text := "one\ntwo\nthree\nfour\n"
	if got := fitMessage(text, 100); got != text {
		t.Errorf("a text that fits changed: %q", got)
	}
	if got := fitMessage(text, 11); got != "three\nfour\n" {
		t.Errorf("fitMessage at a line start = %q", got)
	}
	if got := fitMessage(text, 10); got != "four\n" {
		t.Errorf("fitMessage in the middle of a line = %q", got)
	}
	if got := fitMessage("no newline here at all", 5); got != "" {
		t.Errorf("fitMessage of one long line = %q", got)
	}
}

// The hook's trust hash is the one Codex computes. Both values were trusted by Codex 0.172.0 in a live session
// started with -c: the hook ran after each tool call, and no "Hooks need review" stopped the start.
func TestNoticeHookHashIsCodexs(t *testing.T) {
	for command, want := range map[string]string{
		"/tmp/claude-1000/s/887604936434/scratchpad/codexhook/hook.sh":                       "sha256:5cf8aad37a27c634fcc535cd265934226d6e5d53099be54f6d42dbf6d4ba7f12",
		"'/tmp/claude-1000/s/887604936434/scratchpad/codexhook/fake lab' inbox --codex-hook": "sha256:fd972d0067fe8fcd7705d998c3c47bcbcccfc0f1af85cd92f936d084c394dc81",
	} {
		if got := noticeHookHash(command); got != want {
			t.Errorf("hash of %q = %s, want %s", command, got, want)
		}
	}
	// Go's JSON would write <, > and & as escapes; Codex's does not.
	if noticeHookHash("a<b") == noticeHookHash(`a\u003cb`) {
		t.Error("the hash escapes HTML")
	}
}

// The notice is one -c argument holding the hook, quoted for the shell and for TOML, and its trust; it is left out
// for a Codex older than the checked one, an unknown version, no atc, and a path that cannot be held as is.
func TestCodexNoticeArgument(t *testing.T) {
	got := codexNotice(`/opt/my "lab"/lab`, "0.179.0")
	command := `'/opt/my "lab"/lab' inbox --codex-hook`
	want := `hooks={PostToolUse=[{hooks=[{type="command",command="'/opt/my \"lab\"/lab' inbox --codex-hook",timeout=5}]}],` +
		`state={"/<session-flags>/config.toml:post_tool_use:0:0"={trusted_hash="` + noticeHookHash(command) + `"}}}`
	if len(got) != 2 || got[0] != "-c" || got[1] != want {
		t.Fatalf("notice = %q\nwant %q", got, want)
	}
	for _, tt := range []struct{ atc, version string }{
		{"/usr/bin/lab", "0.171.9"}, {"/usr/bin/lab", ""}, {"/usr/bin/lab", "unknown"}, {"", "0.179.0"},
		{"/usr/bin/it's/lab", "0.179.0"}, {"/usr/bin/a\nb/lab", "0.179.0"}, {"/usr/bin/a\u2028b/lab", "0.179.0"},
	} {
		if got := codexNotice(tt.atc, tt.version); got != nil {
			t.Errorf("atc %q, Codex %q: %q", tt.atc, tt.version, got)
		}
	}
	for version, want := range map[string]bool{
		"0.172.0": true, "0.172.1": true, "0.180.0-alpha.22": true, "1.0.0": true, "9.9.9": true,
		"0.171.99": false, "0.99.0": false, "0.172": false, "x.172.0": false,
	} {
		if got := atLeast(version, minNoticeCodex); got != want {
			t.Errorf("atLeast(%q) = %t", version, got)
		}
	}
}

// A launch of a Beads project gets BEADS_ACTOR with its handle, so a claim names the session (work.md, "Beads");
// another tracker's launch, or one with no handle, gets none.
func TestBeadsActorOnALaunch(t *testing.T) {
	home := t.TempDir()
	h := New(Config{Home: home, Environ: func() []string { return []string{"HOME=" + home} }})
	item := protocol.LaunchItem{LaneID: protocol.NewULID(), Generation: 1, LaunchID: protocol.NewULID(), Role: "worker",
		Handle: "demo-worker-3", Project: protocol.ProjectRef{Slug: "demo"}, TrackerKind: protocol.TrackerBeads}
	vars, err := h.launchEnvironment(t.Context(), item, "testbox")
	if err != nil {
		t.Fatal(err)
	}
	if got := vars.values["BEADS_ACTOR"]; got != "demo-worker-3" {
		t.Errorf("BEADS_ACTOR = %q", got)
	}
	for _, change := range []func(*protocol.LaunchItem){
		func(l *protocol.LaunchItem) { l.TrackerKind = protocol.TrackerFiles },
		func(l *protocol.LaunchItem) { l.TrackerKind = "" },
		func(l *protocol.LaunchItem) { l.Handle = "" },
	} {
		other := item
		change(&other)
		vars, err := h.launchEnvironment(t.Context(), other, "testbox")
		if err != nil {
			t.Fatal(err)
		}
		if got, set := vars.values["BEADS_ACTOR"]; set {
			t.Errorf("BEADS_ACTOR = %q for tracker %q, handle %q", got, other.TrackerKind, other.Handle)
		}
	}
}
