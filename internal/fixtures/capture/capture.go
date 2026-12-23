package capture

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	labtmux "github.com/bkuberek/codeatc/internal/tmux"
)

// DefaultLines is how many lines of a transcript or rollout a capture keeps.
const DefaultLines = 2000

// DefaultShiftDays is the constant by which every time of a capture moves, in whole days, which keeps the
// weekday and the time of day.
const DefaultShiftDays = -400

// Options says what to capture and where the machine's sources are.
type Options struct {
	// Provider is claude or codex, and Case names the case ("idle", "waiting-permission").
	Provider string
	Case     string
	// Out is the directory the case is written to, usually testdata/fixtures/<provider>/<version>/<os>/<case>.
	Out string
	// PID is the Claude Code process of a Claude capture. Thread is the thread ID of a Codex capture, and
	// ClientPID a Codex TUI attached to the shared daemon, whose ancestors and directory are captured too.
	PID       int
	Thread    string
	ClientPID int
	// Lines is how many of the last lines of the transcript or rollout to keep.
	Lines int
	Note  string
	// ShiftDays moves every time by that many days. Zero means DefaultShiftDays.
	ShiftDays int
	// Key is the HMAC key of the fake IDs. Nil means a random one that is never written down; a caller that
	// captures several cases of one session passes one key, so their IDs agree.
	Key []byte

	// Home is the home directory whose ~/.claude and ~/.codex are read. The default is the user's.
	Home string
	// Procs reads the process table, Tmux the panes, and CodexVersion the version of the Codex CLI. Each
	// defaults to the machine's.
	Procs        proc.Source
	Tmux         dtmux.Source
	CodexVersion func(ctx context.Context) string
	// User is the account name the self-check looks for in the output, and defaults to the user's.
	User string
}

// Result says what a capture wrote.
type Result struct {
	Files []string
	// Problems are what the self-check found in the output; a capture that has any is also an error.
	Problems []string
}

var casePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Run captures one session. It never opens a *.key file, ~/.codex/auth.json or a history file: it reads the
// registry file of the PID, the transcript or rollout it names, the session index, and the process table and
// tmux panes of the session's ancestors.
func Run(ctx context.Context, opts Options) (Result, error) {
	if err := opts.fill(); err != nil {
		return Result{}, err
	}
	redactor, err := NewRedactor(opts.Key, opts.Home, opts.ShiftDays)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(opts.Out, 0o755); err != nil {
		return Result{}, err
	}
	c := &run{opts: opts, red: redactor, files: []string{}}
	var meta *object
	switch opts.Provider {
	case "claude":
		meta, err = c.claude(ctx)
	case "codex":
		meta, err = c.codex(ctx)
	}
	if err != nil {
		return Result{}, err
	}
	meta.set("case", opts.Case)
	meta.set("os", runtime.GOOS)
	meta.set("note", opts.Note)
	if err := c.writeJSON("case.json", meta); err != nil {
		return Result{}, err
	}
	problems := Check(opts.Out, opts.Home, opts.User)
	res := Result{Files: c.files, Problems: problems}
	if len(problems) > 0 {
		return res, fmt.Errorf("the capture is not redacted: %s", strings.Join(problems, "; "))
	}
	return res, nil
}

func (o *Options) fill() error {
	if o.Provider != "claude" && o.Provider != "codex" {
		return errors.New("provider is claude or codex")
	}
	if !casePattern.MatchString(o.Case) {
		return errors.New("case is lowercase letters, digits and hyphens, such as idle or waiting-permission")
	}
	if o.Out == "" {
		return errors.New("out names the directory to write")
	}
	switch {
	case o.Provider == "claude" && o.PID < 1:
		return errors.New("a Claude capture needs the PID of the claude process")
	case o.Provider == "codex" && !codex.ValidThreadID(o.Thread):
		return errors.New("a Codex capture needs the thread ID")
	case o.Provider == "claude" && (o.Thread != "" || o.ClientPID != 0):
		return errors.New("thread and client-pid belong to Codex captures")
	case o.Provider == "codex" && o.PID != 0:
		return errors.New("a Codex capture is named by its thread, not a PID")
	}
	if o.Lines < 1 {
		o.Lines = DefaultLines
	}
	if o.ShiftDays == 0 {
		o.ShiftDays = DefaultShiftDays
	}
	if o.Home == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		o.Home = home
	}
	if o.Procs == nil {
		o.Procs = proc.System()
	}
	if o.Tmux == nil {
		o.Tmux = dtmux.NewSource(dtmux.SocketDir(os.Getenv("TMUX_TMPDIR"), os.Getuid()), labtmux.Options{})
	}
	if o.CodexVersion == nil {
		o.CodexVersion = codexVersionOnPath
	}
	if o.User == "" {
		o.User = os.Getenv("USER")
	}
	return nil
}

// run is the state of one capture.
type run struct {
	opts  Options
	red   *Redactor
	files []string
}

func (c *run) write(name string, data []byte) error {
	path := filepath.Join(c.opts.Out, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	if !strings.HasPrefix(name, "subagents/") && name != "case.json" {
		c.files = append(c.files, name)
	}
	return nil
}

func (c *run) writeJSON(name string, v any) error {
	data, err := encodeOrdered(v, "  ")
	if err != nil {
		return err
	}
	return c.write(name, append(data, '\n'))
}

func (c *run) claude(ctx context.Context) (*object, error) {
	regPath := filepath.Join(c.opts.Home, ".claude", "sessions", strconv.Itoa(c.opts.PID)+".json")
	raw, err := os.ReadFile(regPath)
	if err != nil {
		return nil, fmt.Errorf("registry file of process %d: %w", c.opts.PID, err)
	}
	reg, err := claude.ParseRegistry(raw)
	if err != nil {
		return nil, fmt.Errorf("registry file of process %d: %w", c.opts.PID, err)
	}
	redacted, err := c.red.RedactJSON(raw, "  ")
	if err != nil {
		return nil, err
	}
	if err := c.write("registry.json", append(redacted, '\n')); err != nil {
		return nil, err
	}

	meta := newObject()
	meta.set("provider", "claude")
	meta.set("version", reg.Version)
	meta.set("registry_status", reg.Status)
	meta.set("waitingFor_present", reg.WaitingFor != "")
	meta.set("files", nil) // filled below, in order
	project := filepath.Join(c.opts.Home, ".claude", "projects", claude.EncodeProjectDir(reg.CWD))
	if lines, err := tailLines(filepath.Join(project, reg.SessionID+".jsonl"), c.opts.Lines, false); err == nil {
		out, n := c.red.RedactJSONL(lines)
		if err := c.write("transcript.jsonl", out); err != nil {
			return nil, err
		}
		meta.set("transcript_lines", json.Number(strconv.Itoa(n)))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("transcript: %w", err)
	}
	subs, _ := filepath.Glob(filepath.Join(project, reg.SessionID, "subagents", "*.jsonl"))
	slices.Sort(subs)
	for _, sub := range subs {
		lines, err := tailLines(sub, c.opts.Lines, false)
		if err != nil {
			continue
		}
		out, _ := c.red.RedactJSONL(lines)
		if err := c.write("subagents/"+c.red.FakeUUID(strings.TrimSuffix(filepath.Base(sub), ".jsonl"))+".jsonl", out); err != nil {
			return nil, err
		}
	}
	if len(subs) > 0 {
		c.files = append(c.files, "subagents/")
	}
	if err := c.chain(ctx, []int{c.opts.PID}, nil); err != nil {
		return nil, err
	}
	meta.set("files", stringsToAny(c.filesWithTrailing()))
	return meta, nil
}

func (c *run) filesWithTrailing() []string { return append([]string{}, c.files...) }

func stringsToAny(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func (c *run) codex(ctx context.Context) (*object, error) {
	rollout, err := c.findRollout()
	if err != nil {
		return nil, err
	}
	lines, err := tailLines(rollout, c.opts.Lines, true)
	if err != nil {
		return nil, fmt.Errorf("rollout: %w", err)
	}
	out, n := c.red.RedactJSONL(lines)
	if err := c.write("rollout.jsonl", out); err != nil {
		return nil, err
	}
	meta := newObject()
	meta.set("provider", "codex")
	meta.set("files", nil)
	meta.set("rollout_lines", json.Number(strconv.Itoa(n)))
	if len(lines) > 0 {
		if first, err := codex.ParseLine(lines[0]); err == nil && first.Meta != nil {
			meta.set("created_by_cli_version", first.Meta.CLIVersion)
		}
	}
	meta.set("running_cli_version", c.opts.CodexVersion(ctx))

	if idx, err := c.indexLines(); err == nil {
		out, _ := c.red.RedactJSONL(idx)
		if err := c.write("session_index.jsonl", out); err != nil {
			return nil, err
		}
	}

	table, err := c.opts.Procs.Table(ctx)
	if err != nil {
		return nil, fmt.Errorf("process table: %w", err)
	}
	var codexPIDs []int
	for _, p := range table.All() {
		if p.Comm == "codex" {
			codexPIDs = append(codexPIDs, p.PID)
		}
	}
	lock := filepath.Join(c.opts.Home, ".codex", "thread-writer-locks", c.opts.Thread+".lock")
	holders := []int{}
	if _, err := os.Stat(lock); err == nil {
		held, err := c.opts.Procs.OpenFiles(ctx, codexPIDs, filepath.Dir(lock))
		if err != nil {
			return nil, fmt.Errorf("lock holders: %w", err)
		}
		holders = append(holders, held[lock]...)
	}
	meta.set("lock_present", len(holders) > 0 || fileExists(lock))
	pids := make([]any, len(holders))
	for i, h := range holders {
		pids[i] = json.Number(strconv.Itoa(h))
	}
	meta.set("lock_holder_pids", pids)

	roots := holders
	if c.opts.ClientPID > 0 {
		roots = append([]int{c.opts.ClientPID}, holders...)
		locks := newObject()
		locks.set("rollout", "rollout.jsonl")
		locks.set("holders", pids)
		meta.set("locks", []any{locks})
	}
	if len(roots) > 0 {
		cwdFor := roots
		if c.opts.ClientPID > 0 {
			cwdFor = []int{c.opts.ClientPID}
		}
		if err := c.chain(ctx, roots, cwdFor); err != nil {
			return nil, err
		}
	}
	meta.set("files", stringsToAny(c.filesWithTrailing()))
	return meta, nil
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// findRollout finds rollout-*-<thread>.jsonl under ~/.codex/sessions.
func (c *run) findRollout() (string, error) {
	root := filepath.Join(c.opts.Home, ".codex", "sessions")
	suffix := "-" + c.opts.Thread + ".jsonl"
	var found string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), suffix) {
			found = path // the last one wins: the newest by date
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("rollouts: %w", err)
	}
	if found == "" {
		return "", fmt.Errorf("no rollout for thread %s", c.opts.Thread)
	}
	return found, nil
}

// indexLines returns the lines of the session index that name the thread.
func (c *run) indexLines() ([][]byte, error) {
	data, err := os.ReadFile(filepath.Join(c.opts.Home, ".codex", "session_index.jsonl"))
	if err != nil {
		return nil, err
	}
	var out [][]byte
	for _, line := range bytes.Split(data, []byte("\n")) {
		if bytes.Contains(line, []byte(c.opts.Thread)) {
			out = append(out, line)
		}
	}
	return out, nil
}

// chain writes ps.txt and tmux-list-panes.txt for the given processes and their ancestors, and cwd.txt for
// the processes named in cwdFor.
func (c *run) chain(ctx context.Context, roots, cwdFor []int) error {
	table, err := c.opts.Procs.Table(ctx)
	if err != nil {
		return fmt.Errorf("process table: %w", err)
	}
	var chain []proc.Proc
	seen := map[int]bool{}
	for _, pid := range roots {
		self, ok := table.Get(pid)
		if !ok {
			continue
		}
		for _, p := range append([]proc.Proc{self}, table.Ancestors(pid, 8)...) {
			if !seen[p.PID] {
				seen[p.PID] = true
				chain = append(chain, p)
			}
		}
	}
	rows := make([]proc.Proc, 0, len(chain))
	flags := map[int][]string{}
	for _, p := range chain {
		row := proc.Proc{PID: p.PID, PPID: p.PPID, Start: c.red.shiftTime(p.Start), TTY: p.TTY, Comm: ProcComm(p.Comm)}
		row.StartKey = proc.FormatLstart(row.Start)
		if p.Comm == "claude" || p.Comm == "codex" {
			if f, err := c.opts.Procs.Flags(ctx, p.PID); err == nil {
				flags[p.PID] = f
			}
			if p.StartKey != proc.FormatLstart(p.Start) {
				row.StartKey = p.StartKey // Linux: the clock ticks the registry's procStart names
			}
		}
		rows = append(rows, row)
	}
	if err := c.write("ps.txt", []byte(proc.FormatTable(rows, flags))); err != nil {
		return err
	}
	if err := c.panes(ctx, seen); err != nil {
		return err
	}
	if len(cwdFor) > 0 {
		var b strings.Builder
		for _, pid := range cwdFor {
			if cwd, err := c.opts.Procs.Cwd(ctx, pid); err == nil {
				fmt.Fprintf(&b, "%d\t%s\n", pid, c.red.Path(cwd))
			}
		}
		if b.Len() > 0 {
			if err := c.write("cwd.txt", []byte(b.String())); err != nil {
				return err
			}
		}
	}
	return nil
}

// panes writes the panes whose process is in the chain, one line each, in the format of the fixtures.
func (c *run) panes(ctx context.Context, chain map[int]bool) error {
	sockets, err := c.opts.Tmux.Sockets(ctx)
	if err != nil {
		sockets = nil // no tmux is a case too: a plain terminal
	}
	var rows [][]string
	extended := false
	for _, socket := range sockets {
		panes, err := c.opts.Tmux.ListPanes(ctx, socket)
		if err != nil {
			continue
		}
		for _, p := range panes {
			if !chain[p.PID] {
				continue
			}
			lane, launch := p.Lane, p.Launch
			if lane != "" {
				lane = c.red.FakeULID(lane)
			}
			if launch != "" {
				launch = c.red.FakeULID(launch)
			}
			if launch != "" || p.Generation != "" {
				extended = true
			}
			rows = append(rows, []string{
				c.red.SocketName(filepath.Base(p.SocketPath)), strconv.Itoa(p.PID), c.red.SessionName(p.Session), p.WindowID, p.PaneID, p.TTY,
				lane, launch, p.Generation,
			})
		}
	}
	header := dtmux.CapturedHeader
	if extended {
		header += "\t@lab_launch\t@lab_generation"
	}
	var b strings.Builder
	b.WriteString(header + "\n")
	for _, row := range rows {
		if !extended {
			row = row[:7]
		}
		b.WriteString(strings.Join(row, "\t") + "\n")
	}
	return c.write("tmux-list-panes.txt", []byte(b.String()))
}

// tailLines returns the last n lines of a file. With head set, the first line replaces the oldest of them
// when the file is longer: a Codex rollout's session_meta is its first line. It reads the file from its end,
// so a 300 MB transcript costs the lines asked for.
func tailLines(path string, n int, head bool) ([][]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const block = 1 << 20
	var buf []byte
	pos := info.Size()
	for pos > 0 && bytes.Count(buf, []byte("\n")) <= n {
		start := max(0, pos-block)
		chunk := make([]byte, pos-start)
		if _, err := f.ReadAt(chunk, start); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		buf = append(chunk, buf...)
		pos = start
	}
	lines := bytes.Split(bytes.TrimRight(buf, "\n"), []byte("\n"))
	cut := pos > 0
	if cut && len(lines) > 0 {
		lines = lines[1:] // the first line of the window may be cut
	}
	if len(lines) > n {
		lines, cut = lines[len(lines)-n:], true
	}
	if head && cut {
		first, err := readFirstLine(path)
		if err != nil {
			return nil, err
		}
		if len(lines) > n-1 {
			lines = lines[len(lines)-(n-1):]
		}
		lines = append([][]byte{first}, lines...)
	}
	return lines, nil
}

func readFirstLine(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return nil, err
	}
	line, _, _ := bytes.Cut(data, []byte("\n"))
	return line, nil
}

// codexVersionOnPath runs `codex --version` from the PATH.
func codexVersionOnPath(ctx context.Context) string {
	path, err := exec.LookPath("codex")
	if err != nil {
		return ""
	}
	out, err := proc.ExecRunner(ctx, nil, path, "--version")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
