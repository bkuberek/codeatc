package proc_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

func TestParsePS(t *testing.T) {
	out := `  207 99961 Sat Nov  8 16:45:33 2025 ttys018 claude
99961 61084 Sat Nov  8 16:45:32 2025 ttys018 -zsh
47781     1 Mon Dec  7 07:16:58 2026 ??       /Users/user/.codex/packages/app-server-daemon/releases/0.174.0-aarch64-apple-darwin/bin/codex
95797 28864 Sat Dec 12 22:12:26 2026 ??       /Users/user/.codex/plugins/ChatGPT for Chrome
garbage line
`
	procs, skipped := proc.ParsePS(out)
	if skipped != 1 {
		t.Errorf("skipped = %d, want 1", skipped)
	}
	if len(procs) != 4 {
		t.Fatalf("parsed %d processes, want 4", len(procs))
	}
	claude := procs[0]
	if claude.PID != 207 || claude.PPID != 99961 || claude.TTY != "ttys018" || claude.Comm != "claude" || claude.Exe != "" {
		t.Errorf("claude row = %+v", claude)
	}
	if got := claude.Start.Format(time.RFC3339); got != "2025-11-08T16:45:33Z" {
		t.Errorf("claude start = %s", got)
	}
	if procs[2].Comm != "codex" || procs[2].TTY != "" || procs[2].Exe == "" {
		t.Errorf("daemon row = %+v", procs[2])
	}
	if procs[3].Comm != "ChatGPT for Chrome" {
		t.Errorf("a name with spaces = %q", procs[3].Comm)
	}
}

func TestSameStart(t *testing.T) {
	darwin := proc.Proc{PID: 207, Start: time.Date(2025, 11, 8, 16, 45, 33, 0, time.UTC)}
	linux := proc.Proc{PID: 4165270, StartKey: "138014508"}
	tests := []struct {
		name      string
		procStart string
		proc      proc.Proc
		want      bool
	}{
		{"lstart matches", "Sat Nov  8 16:45:33 2025", darwin, true},
		{"lstart with one space", "Sat Nov 8 16:45:33 2025", darwin, true},
		{"lstart differs", "Sat Nov  8 16:45:34 2025", darwin, false},
		{"ticks match", "138014508", linux, true},
		{"ticks differ", "138014509", linux, false},
		{"ticks against a process with no key", "138014508", darwin, false},
		{"not a date", "yesterday", darwin, false},
		{"empty", "", darwin, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := proc.SameStart(tc.procStart, tc.proc); got != tc.want {
				t.Errorf("SameStart(%q) = %v, want %v", tc.procStart, got, tc.want)
			}
		})
	}
}

func TestTableAncestorsAndDescendants(t *testing.T) {
	at := time.Unix(1_700_000_000, 0).UTC()
	table := proc.NewTable([]proc.Proc{
		{PID: 1, PPID: 0, Start: at}, {PID: 10, PPID: 1, Start: at}, {PID: 20, PPID: 10, Start: at},
		{PID: 30, PPID: 20, Start: at}, {PID: 31, PPID: 20, Start: at}, {PID: 40, PPID: 30, Start: at},
		{PID: 50, PPID: 51, Start: at}, {PID: 51, PPID: 50, Start: at},
	})
	pids := func(ps []proc.Proc) []int {
		var out []int
		for _, p := range ps {
			out = append(out, p.PID)
		}
		return out
	}
	if got := pids(table.Ancestors(40, 8)); !reflect.DeepEqual(got, []int{30, 20, 10}) {
		t.Errorf("ancestors of 40 = %v, want [30 20 10] (PID 1 is not an ancestor)", got)
	}
	if got := pids(table.Ancestors(40, 2)); !reflect.DeepEqual(got, []int{30, 20}) {
		t.Errorf("ancestors with a limit of 2 = %v", got)
	}
	if got := pids(table.Ancestors(50, 8)); !reflect.DeepEqual(got, []int{51}) {
		t.Errorf("a parent loop must end: %v", got)
	}
	if got := table.Descendants(20); !reflect.DeepEqual(got, []int{30, 31, 40}) {
		t.Errorf("descendants of 20 = %v", got)
	}
}

func TestFlagsOfDropsValues(t *testing.T) {
	got := proc.FlagsOf([]string{"/x/codex", "app-server", "--listen", "unix://", "-a", "on-request", "--model=gpt", "--", "-", "secret prompt"})
	want := []string{"app-server", "--listen", "-a", "--model"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("flags = %v, want %v", got, want)
	}
}

func TestParseCPUTime(t *testing.T) {
	tests := map[string]time.Duration{
		"0:00.00":     0,
		"0:01.50":     1500 * time.Millisecond,
		"12:34.56":    12*time.Minute + 34560*time.Millisecond,
		"1:02:03.00":  time.Hour + 2*time.Minute + 3*time.Second,
		"2-01:00:00":  49 * time.Hour,
		"  0:00.10  ": 100 * time.Millisecond,
	}
	for in, want := range tests {
		got, err := proc.ParseCPUTime(in)
		if err != nil || got != want {
			t.Errorf("ParseCPUTime(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "abc", "1", "1:x", "x-1:00:00"} {
		if _, err := proc.ParseCPUTime(bad); err == nil {
			t.Errorf("ParseCPUTime(%q) read", bad)
		}
	}
}

func TestParseStatHandlesParenthesesInTheName(t *testing.T) {
	line := "4165270 (tmux: (server) x) S 1 4165270 4165270 34816 4165270 4194560 100 0 0 0 7 8 0 0 20 0 1 0 138014508 1000 100 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0"
	st, err := proc.ParseStat(line)
	if err != nil {
		t.Fatal(err)
	}
	if st.Comm != "tmux: (server) x" || st.PPID != 1 || st.UTime != 7 || st.STime != 8 || st.StartTicks != 138014508 {
		t.Errorf("stat = %+v", st)
	}
	if proc.TTYName(st.TTYNr) != "pts/0" {
		t.Errorf("tty_nr %d names %q, want pts/0", st.TTYNr, proc.TTYName(st.TTYNr))
	}
	for _, bad := range []string{"", "1 tmux S 1", "1 (x) S 1 2 3"} {
		if _, err := proc.ParseStat(bad); err == nil {
			t.Errorf("ParseStat(%q) read", bad)
		}
	}
}

func TestTTYName(t *testing.T) {
	tests := map[int]string{0: "", 34816: "pts/0", 34817: "pts/1", 34816 + 256*0 + 0x100000: "pts/256", 1025: "tty1", 12345678: ""}
	for nr, want := range tests {
		if got := proc.TTYName(nr); got != want {
			t.Errorf("TTYName(%d) = %q, want %q", nr, got, want)
		}
	}
}

func TestTableTextRoundTrips(t *testing.T) {
	text := "207\t99961\tSat Nov  8 16:45:33 2025\tttys018\tclaude\n" +
		"35647\t3976450\tSat Nov  8 17:26:12 2025\tpts/0\tcodex\t--no-daemon\t138014999\n" +
		"61084\t1\tWed Oct 22 17:17:11 2025\t\ttmux: server\n"
	procs, err := proc.ParseTable(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(procs) != 3 || procs[1].StartKey != "138014999" || procs[2].TTY != "" || procs[2].Comm != "tmux: server" {
		t.Fatalf("procs = %+v", procs)
	}
	flags := proc.ParseTableFlags(text)
	if !reflect.DeepEqual(flags[35647], []string{"--no-daemon"}) || len(flags[207]) != 0 {
		t.Errorf("flags = %v", flags)
	}
	if got := proc.FormatTable(procs, flags); got != text {
		t.Errorf("FormatTable =\n%q\nwant\n%q", got, text)
	}
	if _, err := proc.ParseTable("1\t2\tnot a date\t\tx\n"); err == nil {
		t.Error("a bad start read")
	}
	if _, err := proc.ParseTable("1\t2\n"); err == nil {
		t.Error("a short line read")
	}
}

// writeProc lays out one process of a fake /proc tree.
func writeProc(t *testing.T, root string, pid int, stat, comm string) {
	t.Helper()
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.MkdirAll(filepath.Join(dir, "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"stat": stat, "comm": comm + "\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProcfsReadsAFakeTree(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "stat"), []byte("cpu  1 2 3\nbtime 1700000000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeProc(t, root, 100, "100 (claude) S 1 100 100 34816 100 0 0 0 0 0 250 50 0 0 20 0 1 0 12345 0 0 0", "claude")
	writeProc(t, root, 200, "200 (tmux: server) S 1 200 200 0 -1 0 0 0 0 0 1 1 0 0 20 0 1 0 500 0 0 0", "tmux: server")
	if err := os.WriteFile(filepath.Join(root, "notapid"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(t.TempDir(), "locks", "x.lock")
	if err := os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(lock, filepath.Join(root, "100", "fd", "7")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/work/repo", filepath.Join(root, "100", "cwd")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "100", "cmdline"), []byte("/bin/codex\x00--no-daemon\x00-a\x00on-request\x00do the thing\x00"), 0o644); err != nil {
		t.Fatal(err)
	}

	src := proc.Procfs{Root: root}
	ctx := context.Background()
	table, err := src.Table(ctx)
	if err != nil {
		t.Fatal(err)
	}
	claude, ok := table.Get(100)
	if !ok || claude.Comm != "claude" || claude.StartKey != "12345" || claude.TTY != "pts/0" || claude.PPID != 1 {
		t.Fatalf("claude = %+v", claude)
	}
	if want := time.Unix(1_700_000_000, 0).UTC().Add(123450 * time.Millisecond); !claude.Start.Equal(want) {
		t.Errorf("start = %v, want %v", claude.Start, want)
	}
	if tmux, _ := table.Get(200); tmux.Comm != "tmux: server" || tmux.TTY != "" {
		t.Errorf("tmux = %+v", tmux)
	}
	if table.Len() != 2 {
		t.Errorf("table holds %d processes, want 2", table.Len())
	}
	if flags, err := src.Flags(ctx, 100); err != nil || !reflect.DeepEqual(flags, []string{"--no-daemon", "-a"}) {
		t.Errorf("flags = %v, %v", flags, err)
	}
	if cwd, err := src.Cwd(ctx, 100); err != nil || cwd != "/work/repo" {
		t.Errorf("cwd = %q, %v", cwd, err)
	}
	if _, err := src.Cwd(ctx, 999); !errors.Is(err, proc.ErrGone) {
		t.Errorf("cwd of a missing process: %v", err)
	}
	held, err := src.OpenFiles(ctx, []int{100, 200, 999}, filepath.Dir(lock))
	if err != nil || !reflect.DeepEqual(held, map[string][]int{lock: {100}}) {
		t.Errorf("held = %v, %v", held, err)
	}
	cpu, err := src.CPU(ctx, []int{100, 999})
	if err != nil || len(cpu) != 1 || cpu[100] != 3*time.Second {
		t.Errorf("cpu = %v, %v", cpu, err)
	}
}

func TestProcfsFindsALockHeldUnderADirectoryThatIsALink(t *testing.T) {
	root := t.TempDir()
	writeProc(t, root, 100, "100 (codex) S 1 100 100 34816 100 0 0 0 0 0 250 50 0 0 20 0 1 0 12345 0 0 0", "codex")
	// The system names an open file by its real path, and the lock directory is reached through a link: a home
	// on another volume, or a ~/.codex that a tool links.
	realDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(realDir, "x.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(lock, filepath.Join(root, "100", "fd", "7")); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(t.TempDir(), "locks")
	if err := os.Symlink(realDir, linked); err != nil {
		t.Fatal(err)
	}
	held, err := proc.Procfs{Root: root}.OpenFiles(context.Background(), []int{100}, linked)
	if err != nil || !reflect.DeepEqual(held, map[string][]int{lock: {100}}) {
		t.Errorf("held = %v, %v: a lock under a directory that is a link is held all the same", held, err)
	}
}

func TestProcfsNeedsBootTime(t *testing.T) {
	root := t.TempDir()
	if _, err := (proc.Procfs{Root: root}).Table(context.Background()); err == nil {
		t.Error("a tree with no /proc/stat read")
	}
}

func TestStaticSourceCountsCalls(t *testing.T) {
	at := time.Unix(1_700_000_000, 0).UTC()
	src := &proc.Static{
		Procs: proc.NewTable([]proc.Proc{{PID: 5, Start: at}}),
		Held:  map[int][]string{5: {"/d/a.lock", "/other/b"}},
	}
	ctx := context.Background()
	if _, err := src.Table(ctx); err != nil {
		t.Fatal(err)
	}
	held, _ := src.OpenFiles(ctx, []int{5, 6}, "/d")
	if !reflect.DeepEqual(held, map[string][]int{"/d/a.lock": {5}}) {
		t.Errorf("held = %v", held)
	}
	if _, err := src.Flags(ctx, 6); !errors.Is(err, proc.ErrGone) {
		t.Errorf("flags of a missing process: %v", err)
	}
	if src.Children() != 3 {
		t.Errorf("children = %d (%s), want 3", src.Children(), src)
	}
}

func TestLauncherPathRequiresExecutableEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, root, middle, child string
		want                      bool
	}{
		{"same native direct child", "/opt/codex", "", "/opt/codex", false},
		{"versioned native", "/opt/codex/0.179/bin/codex", "", "/opt/codex/0.180/bin/codex", false},
		{"native release asset", "/opt/codex-aarch64-apple-darwin", "", "/opt/codex", false},
		{"loader is not wrapper evidence", "/usr/lib/dyld", "", "/opt/codex", false},
		{"non-exec shell", "/opt/launcher", "/bin/bash", "/opt/codex", false},
		{"node wrapper", "/usr/bin/node", "", "/opt/codex", true},
		{"different launcher", "/opt/launcher", "", "/opt/codex", true},
		{"native through tool shell", "/opt/codex", "/bin/bash", "/opt/codex", false},
		{"native between wrappers", "/usr/bin/node", "/opt/codex", "/opt/codex", false},
		{"unknown root", "", "", "/opt/codex", false},
		{"unknown child", "/usr/bin/node", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			procs := []proc.Proc{{PID: 10, PPID: 1, Exe: tc.root}, {PID: 20, PPID: 10, Exe: tc.child}}
			if tc.middle != "" {
				procs[1].PPID = 15
				procs = append(procs, proc.Proc{PID: 15, PPID: 10, Exe: tc.middle})
			}
			if got := proc.NewTable(procs).LauncherPath(10, 20); got != tc.want {
				t.Fatalf("wrapper evidence=%v want %v", got, tc.want)
			}
		})
	}
}

func TestLauncherPathAcceptsNodeCommEvidence(t *testing.T) {
	for _, comm := range []string{"node", "nodejs"} {
		table := proc.NewTable([]proc.Proc{{PID: 10, PPID: 1, Comm: comm}, {PID: 20, PPID: 10, Comm: "codex", Exe: "/opt/codex"}})
		if !table.LauncherPath(10, 20) {
			t.Fatalf("%s Comm was not accepted", comm)
		}
	}
}

func TestNodeCommCannotDisguiseANativeCodex(t *testing.T) {
	table := proc.NewTable([]proc.Proc{{PID: 10, PPID: 1, Comm: "node", Exe: "/opt/codex/0.179/bin/codex"}, {PID: 20, PPID: 10, Comm: "codex", Exe: "/opt/codex/0.180/bin/codex"}})
	if table.LauncherPath(10, 20) {
		t.Fatal("Node Comm hid a native Codex executable")
	}
}

func TestLauncherPathRejectsAShellWithProviderArgvZero(t *testing.T) {
	table := proc.NewTable([]proc.Proc{{PID: 10, PPID: 1, Comm: "node", Exe: "/usr/bin/node"}, {PID: 15, PPID: 10, Comm: "codex", Exe: "/bin/bash"}, {PID: 20, PPID: 15, Comm: "codex", Exe: "/opt/codex"}})
	if table.LauncherPath(10, 20) {
		t.Fatal("provider argv[0] hid an intervening shell")
	}
}
