package merge

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	"github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// MaxAncestors is how many ancestors of a process the pane join and the terminal check walk.
const MaxAncestors = 8

// DormantAfter is how long a daemon thread with no client stays a session after its last rollout append.
const DormantAfter = 30 * time.Minute

// ClaudeInput is one Claude Code candidate: a process that is a `claude` process, with what its registry
// file and transcript showed.
type ClaudeInput struct {
	Proc proc.Proc
	// Registry is the valid registry file whose PID and start time match the process, nil when there is none.
	Registry *claude.Registry
	// RegistryInvalid says a registry file for the PID exists and was rejected, so the state falls back to
	// the transcript.
	RegistryInvalid bool
	// FlagSessionID is the session ID a managed launch passed with --session-id, empty otherwise.
	FlagSessionID string
	// Tail is the transcript tail of the session, nil when there is no transcript.
	Tail *claude.TailState
	// TranscriptSessionID is the session a fallback found in the transcript folder when the registry is invalid.
	TranscriptSessionID string
	// Subagents is the number of subagent transcripts of the session.
	Subagents int
	// SubagentList is the subagent_list of the session (ListSubagents).
	SubagentList []protocol.Subagent
}

// CodexProc is a Codex process that is not a thread: a TUI or the shared daemon.
type CodexProc struct {
	Proc  proc.Proc
	Flags []string
	// Cwd is the working directory of a TUI, empty when it could not be read.
	Cwd string
	// Daemon says the process is the shared app-server daemon, or its helper.
	Daemon bool
}

// NoDaemon says the process runs with --no-daemon, so it writes its own rollout.
func (c CodexProc) NoDaemon() bool { return slices.Contains(c.Flags, "--no-daemon") }

// Thread is a Codex thread held by a live Codex process.
type Thread struct {
	ID string
	// Holder is the PID of the process that holds the thread-writer lock.
	Holder int
	Meta   *codex.Meta
	Tail   *codex.TailState
	// Name is the thread name of the session index.
	Name string
}

// subagent says the thread is a subagent's.
func (t Thread) subagent() bool { return t.Meta != nil && t.Meta.Source.Subagent }

// Input is one snapshot of what the sources show.
type Input struct {
	Now   time.Time
	Table *proc.Table
	// Panes maps a pane's process to the pane, over every live socket.
	Panes  map[int]tmux.Pane
	Claude []ClaudeInput
	Codex  []CodexProc
	// Threads are the threads whose lock a live Codex process holds and whose rollout was found.
	Threads []Thread
	// Live holds the keys of sessions already known, so a daemon thread that stopped working stays a session
	// until it is dormant.
	Live map[string]bool
	// BoundOwners keeps a previously proved Codex owner from becoming a wrapper during a transient lock loss.
	BoundOwners map[protocol.ProcessKey]bool
}

// Unbound says a Codex TUI could not be bound to a thread.
type Unbound struct {
	Reason     string
	Candidates []string
}

// Session is one session as the sources show it now. State is empty when no source decided.
type Session struct {
	Provider string
	// Key identifies the session across cycles.
	Key  string
	Proc proc.Proc
	// ClientPID is the Codex TUI attached to the shared daemon.
	ClientPID int
	// Headless says a daemon thread with no client, keyed by the daemon and the thread.
	Headless bool

	ThreadID          string
	ProviderSessionID string
	Method            string
	// Threads are the thread IDs whose usage counts for the session: the thread and its subagents.
	Threads []string
	// Unbound is set for a Codex TUI with several candidate threads. NoRollout is set when a TUI has
	// none, which becomes an unbound event after 30 seconds.
	Unbound   *Unbound
	NoRollout bool
	// NoRegistry says a Claude process has no registry file.
	NoRegistry bool

	CWD        string
	Branch     string
	Model      string
	Effort     string
	Title      string
	Entrypoint string
	CLIVersion string
	Messaging  *protocol.Messaging

	Pane         *tmux.Pane
	TerminalKind string
	TTY          string

	State    Derived
	Warnings []string
	// StartedAt is when the session's own record says it started, zero when the process start decides.
	StartedAt time.Time
	// LastRecordAt is the newest record time of the session's files, and RegistryAt the registry's own times.
	LastRecordAt time.Time
	Subagents    int
	SubagentList []protocol.Subagent
	Registry     *claude.Registry
}

// Join builds the sessions of one cycle (session-discovery.md, "Merge algorithm", steps 3 to 6).
func Join(in Input) []Session {
	var out []Session
	for _, c := range in.Claude {
		out = append(out, joinClaude(in, c))
	}
	out = append(out, joinCodex(in)...)
	out = omitCodexWrappers(in, out)
	unnest(in, out)
	slices.SortFunc(out, func(a, b Session) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// omitCodexWrappers keeps the bound native descendant rather than an unbound Codex launcher.
func omitCodexWrappers(in Input, sessions []Session) []Session {
	return slices.DeleteFunc(slices.Clone(sessions), func(wrapper Session) bool {
		if wrapper.Provider != protocol.ProviderCodex || wrapper.ProviderSessionID != "" || wrapper.Headless || in.BoundOwners[protocol.ProcessKey{PID: wrapper.Proc.PID, ProcessStartedAt: wrapper.Proc.StartedAt()}] {
			return false
		}
		for _, child := range sessions {
			if child.Provider == protocol.ProviderCodex && !child.Headless && child.ProviderSessionID != "" && in.Table.LauncherPath(wrapper.Proc.PID, child.Proc.PID) {
				return true
			}
		}
		return false
	})
}

// unnest takes the pane away from an agent CLI that another session's process started (Claude Code's Bash tool
// running `codex` or `claude -p`). It sits in that session's pane, but it is a session of its own: it must not take
// the pane's @lab_lane, or its end would end the lane while the session the console launched still runs, and
// nothing may type into the pane for it, since every key would reach the parent. So it is reported with no pane, no
// TTY and the terminal kind unknown: every keyboard route (a message typed into the pane, a command, an answer, the
// screen, an attach) finds no pane, and a message takes a route that does not touch the pane or is refused.
// Another session's process is one of this cycle's sessions, or any Claude Code process (one without a registry
// file is a session too, so a parent whose registry is unreadable for a moment still counts). A Codex ancestor
// with a bound thread is a session too; an unbound Codex wrapper still lets its native child keep the pane.
func unnest(in Input, sessions []Session) {
	agents := make(map[int]string, len(sessions)+len(in.Claude))
	boundCodex := make(map[int]bool)
	for _, s := range sessions {
		if !s.Headless {
			agents[s.Proc.PID] = s.Provider
			boundCodex[s.Proc.PID] = s.Provider == protocol.ProviderCodex && (s.ThreadID != "" || in.BoundOwners[protocol.ProcessKey{PID: s.Proc.PID, ProcessStartedAt: s.Proc.StartedAt()}])
		}
	}
	for _, c := range in.Claude {
		agents[c.Proc.PID] = protocol.ProviderClaude
	}
	for i := range sessions {
		s := &sessions[i]
		if s.Headless || s.Pane == nil || s.Pane.PID == s.Proc.PID {
			continue
		}
		for _, a := range in.Table.Ancestors(s.Proc.PID, MaxAncestors) {
			if provider, ok := agents[a.PID]; ok && (provider != protocol.ProviderCodex || s.Provider != protocol.ProviderCodex || boundCodex[a.PID] || !in.Table.LauncherPath(a.PID, s.Proc.PID)) {
				s.Pane, s.TTY, s.TerminalKind = nil, "", protocol.TerminalUnknown
				break
			}
			if a.PID == s.Pane.PID {
				break
			}
		}
	}
}

func processKey(provider string, p proc.Proc) string {
	return fmt.Sprintf("%s:%d:%d", provider, p.PID, p.StartedAt())
}

func joinClaude(in Input, c ClaudeInput) Session {
	s := Session{
		Provider: protocol.ProviderClaude, Key: processKey(protocol.ProviderClaude, c.Proc), Proc: c.Proc,
		Subagents: c.Subagents, SubagentList: c.SubagentList, Registry: c.Registry,
	}
	if c.Tail != nil {
		s.CWD, s.Branch, s.Model = c.Tail.CWD, c.Tail.Branch, c.Tail.Model
		s.LastRecordAt = c.Tail.LastAt
	}
	switch {
	case c.Registry != nil:
		r := c.Registry
		s.ProviderSessionID, s.Method = r.SessionID, protocol.BindRegistry
		s.Title, s.Entrypoint, s.CLIVersion = r.Name, r.Entrypoint, r.Version
		if s.CWD == "" {
			s.CWD = r.CWD
		}
		if r.StartedAt > 0 {
			s.StartedAt = time.UnixMilli(r.StartedAt).UTC()
		}
		if r.MessagingSocketPath != "" || r.PeerProtocol != 0 || len(r.PeerFeatures) > 0 || r.CrossSessionInbound != "" {
			s.Messaging = &protocol.Messaging{
				SocketPath: r.MessagingSocketPath, PeerProtocol: r.PeerProtocol, PeerFeatures: r.PeerFeatures, Inbound: r.CrossSessionInbound,
			}
		}
	case c.RegistryInvalid:
		// The newest transcript of the directory is not proved to be this process's, so it decides the
		// state and binds no provider session.
		s.Warnings = append(s.Warnings, WarnRegistryInvalid)
	default:
		s.NoRegistry = true
		if c.FlagSessionID != "" {
			s.ProviderSessionID, s.Method = c.FlagSessionID, protocol.BindFlag
		}
	}
	if s.ProviderSessionID == "" {
		s.Method = ""
	}
	if c.Registry != nil || c.RegistryInvalid {
		derived, warnings := Claude(c.Registry, c.Tail)
		s.State = derived
		s.Warnings = append(s.Warnings, warnings...)
	}
	placeInTerminal(in, &s, c.Proc)
	if c.Registry != nil && c.Registry.Tmux != "" && (s.Pane == nil || s.Pane.Target() != c.Registry.Tmux) {
		s.Warnings = append(s.Warnings, WarnTmuxMismatch)
	}
	return s
}

// placeInTerminal joins the process to its tmux pane by walking its ancestors, and otherwise names the
// plain terminal it runs in (session-discovery.md, "Plain-terminal sessions").
func placeInTerminal(in Input, s *Session, p proc.Proc) {
	ancestors := in.Table.Ancestors(p.PID, MaxAncestors)
	if pane, ok := in.Panes[p.PID]; ok {
		s.Pane = &pane
	} else {
		for _, a := range ancestors {
			if pane, ok := in.Panes[a.PID]; ok {
				s.Pane = &pane
				break
			}
		}
	}
	if s.Pane != nil {
		s.TerminalKind = protocol.TerminalTmux
		return
	}
	s.TerminalKind = TerminalKind(p, ancestors)
	s.TTY = p.TTY
}

// Names that mark where a plain-terminal session runs.
var (
	sshNames      = []string{"sshd"}
	terminalNames = []string{"terminal", "iterm2", "iterm", "ghostty", "wezterm-gui", "wezterm", "kitty", "alacritty", "gnome-terminal-server",
		"gnome-terminal-", "konsole", "xterm", "tilix", "terminator", "foot", "warp", "hyper", "rio", "tabby", "xfce4-terminal", "mate-terminal",
		"lxterminal", "urxvt", "rxvt", "login"}
	ideNames   = []string{"code", "code-insiders", "code-oss", "codium", "cursor", "windsurf", "idea", "goland", "pycharm", "webstorm", "clion", "rider", "rubymine", "phpstorm", "datagrip"}
	ideMarkers = []string{"code helper", "cursor helper", "visual studio code", "vscode-server", ".vscode", "cursor-server", "cursor.app", "jetbrains", "intellij"}
	shellNames = []string{"zsh", "bash", "fish", "sh", "dash", "ksh", "tcsh", "csh", "nu", "elvish", "xonsh"}
)

// TerminalKind names the terminal of a process that is in no tmux pane, from the first ancestor it
// recognizes, nearest first: `ssh` for sshd, `ide` for a VS Code, Cursor or JetBrains helper, `terminal` for
// a terminal application. Failing those, a login shell or any shell on a TTY is `terminal`, and anything
// else is `unknown`.
func TerminalKind(self proc.Proc, ancestors []proc.Proc) string {
	for _, a := range ancestors {
		name := strings.ToLower(a.Comm)
		trimmed := strings.TrimPrefix(name, "-")
		switch {
		case hasPrefixAny(name, sshNames):
			return protocol.TerminalSSH
		case slices.Contains(ideNames, name) || containsAny(name+" "+strings.ToLower(a.Exe), ideMarkers):
			return protocol.TerminalIDE
		case slices.Contains(terminalNames, name) || hasPrefixAny(name, []string{"gnome-terminal-"}):
			return protocol.TerminalTerminal
		case a.TTY != "" && (strings.HasPrefix(name, "-") || slices.Contains(shellNames, trimmed)):
			// A shell on a TTY says "terminal" only when nothing stronger sits further up the chain.
			if stronger := strongerAbove(ancestors, a); stronger != "" {
				return stronger
			}
			return protocol.TerminalTerminal
		}
	}
	if self.TTY != "" {
		return protocol.TerminalTerminal
	}
	return protocol.TerminalUnknown
}

// strongerAbove looks past a shell for an sshd, an IDE or a terminal application.
func strongerAbove(ancestors []proc.Proc, shell proc.Proc) string {
	seen := false
	for _, a := range ancestors {
		if a.PID == shell.PID {
			seen = true
			continue
		}
		if !seen {
			continue
		}
		name := strings.ToLower(a.Comm)
		switch {
		case hasPrefixAny(name, sshNames):
			return protocol.TerminalSSH
		case slices.Contains(ideNames, name) || containsAny(name+" "+strings.ToLower(a.Exe), ideMarkers):
			return protocol.TerminalIDE
		case slices.Contains(terminalNames, name):
			return protocol.TerminalTerminal
		}
	}
	return ""
}

func hasPrefixAny(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func containsAny(s string, parts []string) bool {
	for _, p := range parts {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// joinCodex builds the Codex sessions: writers by lock, clients of the daemon by working directory, and
// daemon threads that run with no client.
func joinCodex(in Input) []Session {
	procs := map[int]CodexProc{}
	for _, c := range in.Codex {
		procs[c.Proc.PID] = c
	}
	byThread := map[string]Thread{}
	for _, t := range in.Threads {
		byThread[t.ID] = t
	}

	// Subagent threads are not sessions: their usage joins the parent's.
	children := map[string][]string{}
	for _, t := range in.Threads {
		if t.subagent() && t.Meta.Source.ParentThreadID != "" {
			parent := t.Meta.Source.ParentThreadID
			children[parent] = append(children[parent], t.ID)
		}
	}
	for _, ids := range children {
		slices.Sort(ids)
	}

	var sessions []Session
	bound := map[string]bool{}

	// Writers: a TUI that holds a thread's lock owns that thread. One process is one session, so when it
	// holds several threads the one written most recently is the session's.
	writerThread := map[int]Thread{}
	for _, t := range in.Threads {
		holder, ok := procs[t.Holder]
		if !ok || holder.Daemon || t.subagent() {
			continue
		}
		if cur, have := writerThread[t.Holder]; !have || t.Tail.LastAt.After(cur.Tail.LastAt) || (t.Tail.LastAt.Equal(cur.Tail.LastAt) && t.ID > cur.ID) {
			writerThread[t.Holder] = t
		}
	}
	for pid, t := range writerThread {
		s := codexSession(in, procs[pid].Proc, t, protocol.BindWriterLock, children)
		bound[t.ID] = true
		sessions = append(sessions, s)
	}

	// Daemon threads and their clients.
	var daemonThreads []Thread
	for _, t := range in.Threads {
		if holder, ok := procs[t.Holder]; ok && holder.Daemon && !t.subagent() {
			daemonThreads = append(daemonThreads, t)
		}
	}
	var clients []CodexProc
	for _, c := range in.Codex {
		if _, isWriter := writerThread[c.Proc.PID]; !c.Daemon && !c.NoDaemon() && !isWriter {
			clients = append(clients, c)
		}
	}
	clients = deepest(in.Table, clients)
	sessions = append(sessions, matchClients(in, clients, daemonThreads, bound, children)...)

	// A --no-daemon TUI that holds no thread yet is a session with no provider session.
	for _, c := range in.Codex {
		if _, isWriter := writerThread[c.Proc.PID]; c.Daemon || !c.NoDaemon() || isWriter {
			continue
		}
		s := Session{Provider: protocol.ProviderCodex, Key: processKey(protocol.ProviderCodex, c.Proc), Proc: c.Proc, NoRollout: true, CWD: c.Cwd}
		placeInTerminal(in, &s, c.Proc)
		sessions = append(sessions, s)
	}

	// Daemon threads with no client are sessions while a turn runs, and until dormant after it.
	for _, t := range daemonThreads {
		if bound[t.ID] {
			continue
		}
		holder := procs[t.Holder]
		key := processKey(protocol.ProviderCodex, holder.Proc) + ":" + t.ID
		running := t.Tail.LastTask == codex.KindTaskStarted
		dormant := in.Now.Sub(t.Tail.LastAt) >= DormantAfter
		if dormant || (!running && !in.Live[key]) {
			continue
		}
		s := codexSession(in, holder.Proc, t, protocol.BindRolloutMatch, children)
		s.Key, s.Headless = key, true
		sessions = append(sessions, s)
	}
	return sessions
}

// deepest omits proven executable wrappers of another Codex process. A nested
// native process with the same executable cannot make its ancestor disappear.
func deepest(table *proc.Table, procs []CodexProc) []CodexProc {
	var out []CodexProc
	for _, c := range procs {
		hasChild := false
		for _, other := range procs {
			if other.Proc.PID != c.Proc.PID && table.LauncherPath(c.Proc.PID, other.Proc.PID) {
				hasChild = true
				break
			}
		}
		if !hasChild {
			out = append(out, c)
		}
	}
	return out
}

// matchClients binds each TUI that is a client of the daemon to the daemon thread it runs, by working
// directory. A client binds only when it is the sole client of its directory and exactly one thread of
// the daemon is there: with more of either, the match cannot be proved and the client stays unbound.
func matchClients(in Input, clients []CodexProc, threads []Thread, bound map[string]bool, children map[string][]string) []Session {
	perDir := map[string][]CodexProc{}
	for _, c := range clients {
		perDir[c.Cwd] = append(perDir[c.Cwd], c)
	}
	var out []Session
	for _, c := range clients {
		s := Session{Provider: protocol.ProviderCodex, Key: processKey(protocol.ProviderCodex, c.Proc), Proc: c.Proc, ClientPID: c.Proc.PID, CWD: c.Cwd}
		var candidates []Thread
		for _, t := range threads {
			if c.Cwd != "" && t.Tail.LatestCWD() == c.Cwd {
				candidates = append(candidates, t)
			}
		}
		switch {
		case len(candidates) == 1 && len(perDir[c.Cwd]) == 1:
			bound[candidates[0].ID] = true
			s = codexSession(in, c.Proc, candidates[0], protocol.BindRolloutMatch, children)
			s.ClientPID = c.Proc.PID
		case len(candidates) >= 1:
			ids := make([]string, len(candidates))
			for i, t := range candidates {
				ids[i] = t.ID
			}
			slices.Sort(ids)
			s.Unbound = &Unbound{Reason: protocol.UnboundAmbiguous, Candidates: ids}
			placeInTerminal(in, &s, c.Proc)
		default:
			s.NoRollout = true
			placeInTerminal(in, &s, c.Proc)
		}
		out = append(out, s)
	}
	return out
}

// codexSession builds the session of a thread, keyed by the process that stands for it.
func codexSession(in Input, p proc.Proc, t Thread, method string, children map[string][]string) Session {
	s := Session{
		Provider: protocol.ProviderCodex, Key: processKey(protocol.ProviderCodex, p), Proc: p,
		ThreadID: t.ID, ProviderSessionID: t.ID, Method: method, Threads: append([]string{t.ID}, children[t.ID]...),
		Title: t.Name, Messaging: &protocol.Messaging{QueueCapable: true}, Subagents: len(children[t.ID]), SubagentList: codexSubagents(in.Now, in.Threads, children[t.ID]),
		Model: t.Tail.Model, Effort: t.Tail.Effort, CWD: t.Tail.LatestCWD(), LastRecordAt: t.Tail.LastAt,
		State: Codex(t.Tail),
	}
	if t.Meta != nil {
		s.Branch, s.Entrypoint = t.Meta.Branch(), t.Meta.Originator
	}
	placeInTerminal(in, &s, p)
	return s
}
