package discovery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/discovery/merge"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func itoa(n int) string     { return strconv.Itoa(n) }
func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

// driftThreshold is how many refused records a tail needs before the format-drift rule can fire, so that
// one bad line of a short file is not drift.
const driftThreshold = 4

// halveAt keeps the counters of a tail to roughly the last window of records: past this many, both halve.
const halveAt = 2000

// drifting says more than half of the records a tail saw were refused (session-discovery.md, "Format drift").
func drifting(lines, rejected int) bool {
	return rejected >= driftThreshold && rejected*2 > lines+rejected
}

// transcript follows one Claude session's transcript and its subagents'.
type transcript struct {
	sessionID string
	// cwd is where the registry says the session started, which names its project folder.
	cwd  string
	path string
	// pathTried is when the path was last looked for and not found.
	pathTried time.Time
	tail      tailFile
	state     claude.TailState
	// scan totals the usage of the file; subs are the subagent transcripts, by path.
	scan    *scan
	subs    map[string]*subFile
	subsAt  time.Time
	grewAt  time.Time
	working bool
}

// subFile is one subagent transcript. Only its size matters for activity, and its usage is scanned.
type subFile struct {
	path string
	size int64
	mod  time.Time
	scan *scan
	// started is the timestamp of the first record, once read; startTried says it was looked for at this size, and
	// startDone that the first record was whole, so it is never read again.
	started    time.Time
	startTried int64
	startDone  bool
	// factsSize and factsMod are the transcript's size and time when its facts were last looked at.
	factsSize int64
	factsMod  time.Time
	// meta is what the sidecar agent-<hex>.meta.json says, metaAt the sidecar's size and time when it was read.
	meta     claude.SubagentMeta
	metaSize int64
	metaMod  time.Time
}

// ensureTranscripts creates the transcript of each Claude session's current provider session ID, and drops
// the ones no session names any more.
func (e *Engine) ensureTranscripts(ctx context.Context, claudes []merge.ClaudeInput) {
	live := map[string]bool{}
	for i := range claudes {
		c := &claudes[i]
		switch {
		case c.Registry != nil:
			live[c.Registry.SessionID] = true
			e.transcript(c.Registry.SessionID, c.Registry.CWD)
		case c.RegistryInvalid:
			if sid := e.newestTranscript(ctx, c); sid != "" {
				c.TranscriptSessionID = sid
				live[sid] = true
				e.transcript(sid, e.fallbackCWD[c.Proc.PID])
			}
		case c.FlagSessionID != "":
			live[c.FlagSessionID] = true
		}
	}
	for _, rec := range e.records {
		if rec.provider == "claude" && rec.psid != "" {
			live[rec.psid] = true
		}
	}
	for _, pending := range e.lanes.pendingUsage {
		live[pending.ProviderSessionID] = true
		e.transcript(pending.ProviderSessionID, pending.CWD)
	}
	for sid := range e.transcripts {
		if !live[sid] {
			e.dropTranscript(sid)
		}
	}
}

func (e *Engine) transcript(sessionID, cwd string) *transcript {
	t := e.transcripts[sessionID]
	if t == nil {
		t = &transcript{sessionID: sessionID, cwd: cwd, subs: map[string]*subFile{}}
		e.transcripts[sessionID] = t
	}
	return t
}

func (e *Engine) dropTranscript(sessionID string) {
	t := e.transcripts[sessionID]
	if t == nil {
		return
	}
	e.putScan(t.scan)
	for _, s := range t.subs {
		e.putScan(s.scan)
	}
	delete(e.transcripts, sessionID)
}

// newestTranscript finds, for a process whose registry file was rejected, the newest transcript in the
// project folder of its working directory (session-discovery.md, "Format drift", fallbacks).
func (e *Engine) newestTranscript(ctx context.Context, c *merge.ClaudeInput) string {
	key := procKey(c.Proc)
	info := e.procInfo[key]
	if info == nil {
		info = &procInfo{}
		e.procInfo[key] = info
	}
	if info.cwd == "" && (info.cwdTried.IsZero() || e.now.Sub(info.cwdTried) >= e.iv.Reconcile) {
		info.cwdTried = e.now
		if cwd, err := e.cfg.Procs.Cwd(ctx, c.Proc.PID); err == nil {
			info.cwd = cwd
		}
	}
	if info.cwd == "" {
		return ""
	}
	if e.fallbackCWD == nil {
		e.fallbackCWD = map[int]string{}
	}
	e.fallbackCWD[c.Proc.PID] = info.cwd
	dir := filepath.Join(e.paths.claudeProjects, claude.EncodeProjectDir(info.cwd))
	entries, err := e.cfg.FS.ReadDir(dir)
	if err != nil {
		return ""
	}
	var newest string
	var newestMod time.Time
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		fi, err := entry.Info()
		if err != nil {
			continue
		}
		if newest == "" || fi.ModTime().After(newestMod) {
			newest, newestMod = strings.TrimSuffix(name, ".jsonl"), fi.ModTime()
		}
	}
	return newest
}

// locate finds the transcript file: where the registry's cwd puts it, else any project folder.
func (e *Engine) locate(t *transcript) bool {
	if t.path != "" {
		return true
	}
	if !t.pathTried.IsZero() && e.now.Sub(t.pathTried) < e.iv.Index {
		return false
	}
	t.pathTried = e.now
	name := t.sessionID + ".jsonl"
	if t.cwd != "" {
		path := filepath.Join(e.paths.claudeProjects, claude.EncodeProjectDir(t.cwd), name)
		if _, err := e.cfg.FS.Stat(path); err == nil {
			t.path, t.tail.path = path, path
			return true
		}
	}
	dirs, err := e.cfg.FS.ReadDir(e.paths.claudeProjects)
	if err != nil {
		return false
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		path := filepath.Join(e.paths.claudeProjects, d.Name(), name)
		if _, err := e.cfg.FS.Stat(path); err == nil {
			t.path, t.tail.path = path, path
			return true
		}
	}
	return false
}

// interval is how often a tail is stat-ed: every second for a session that is working or waiting, and every
// five seconds otherwise.
func (e *Engine) tailInterval(working bool) time.Duration {
	if working {
		return e.iv.TailWorking
	}
	return e.iv.TailIdle
}

// pollTranscripts reads what was appended to each transcript, and lists its subagents.
func (e *Engine) pollTranscripts(_ context.Context, reconcile bool) {
	for _, sid := range sortedKeys(e.transcripts) {
		t := e.transcripts[sid]
		if !e.locate(t) {
			continue
		}
		due := t.tail.lastPoll.IsZero() || e.now.Sub(t.tail.lastPoll) >= e.tailInterval(t.working)
		if !due && !reconcile {
			continue
		}
		res, err := t.tail.poll(e.cfg.FS, e.now, func(line []byte) { e.foldClaude(t, line) })
		e.stats.FileReads += readsOf(res)
		e.stats.BytesRead += res.Bytes
		if err != nil {
			e.log.Warn("transcript not read", "err", err)
			continue
		}
		if res.Reset {
			t.state = claude.TailState{}
			t.scan = nil
		}
		if !res.Exists {
			t.path, t.tail.path, t.tail.primed = "", "", false
			continue
		}
		if res.TooLong > 0 {
			e.rejects.add("transcript", "line_too_long", e.now)
		}
		if res.Grew && !res.First {
			t.grewAt = e.now
		}
		if t.scan == nil {
			t.scan = e.newScan(t.path, FileInfo{Size: t.tail.size, Inode: t.tail.inode})
		}
		t.scan.size, t.scan.inode = t.tail.size, t.tail.inode
		e.pollSubagents(t, res.Grew || reconcile)
	}
}

func readsOf(res pollResult) int64 {
	if res.Bytes > 0 {
		return 1
	}
	return 0
}

func (e *Engine) foldClaude(t *transcript, line []byte) {
	e.stats.Lines++
	parsed, err := claude.ParseLine(line)
	if err != nil {
		var rej *claude.Rejection
		reason := "unreadable"
		if errors.As(err, &rej) {
			reason = string(rej.Reason)
		}
		e.rejects.add("transcript", reason, e.now)
		t.state.Rejected++
		return
	}
	t.state.Apply(parsed)
	if t.state.Lines+t.state.Rejected > halveAt {
		t.state.Lines, t.state.Rejected = t.state.Lines/2, t.state.Rejected/2
	}
}

// pollSubagents lists <session>/subagents/*.jsonl. Each file counts as one subagent, adds to the parent's
// usage, and any growth of it is activity of the session.
func (e *Engine) pollSubagents(t *transcript, force bool) {
	if !force && !t.subsAt.IsZero() && e.now.Sub(t.subsAt) < e.tailInterval(t.working) {
		return
	}
	t.subsAt = e.now
	dir := strings.TrimSuffix(t.path, ".jsonl") + "/subagents"
	entries, err := e.cfg.FS.ReadDir(dir)
	if err != nil {
		return
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		path := filepath.Join(dir, name)
		seen[path] = true
		sub := t.subs[path]
		if sub == nil {
			sub = &subFile{path: path}
			t.subs[path] = sub
			sub.scan = e.newScan(path, e.statInfo(path, info.Size()))
		} else if info.Size() != sub.size {
			t.grewAt = e.now
		}
		sub.size, sub.mod = info.Size(), info.ModTime()
		e.readSubagentFacts(sub)
		sub.scan.size = info.Size()
		if st, err := e.cfg.FS.Stat(path); err == nil && st.Inode != sub.scan.inode {
			sub.scan.reset(st)
		}
	}
	for path, sub := range t.subs {
		if !seen[path] {
			e.putScan(sub.scan)
			delete(t.subs, path)
		}
	}
}

func (e *Engine) statInfo(path string, size int64) FileInfo {
	if info, err := e.cfg.FS.Stat(path); err == nil {
		return info
	}
	return FileInfo{Size: size}
}

// threadState follows one Codex thread's rollout.
type threadState struct {
	id        string
	path      string
	tail      tailFile
	state     *codex.TailState
	meta      *codex.Meta
	metaTried bool
	heldAt    time.Time
	holder    int
	grewAt    time.Time
	working   bool
}

type rolloutLookup struct {
	path  string
	tried time.Time
}

func (e *Engine) thread(id string) *threadState {
	th := e.threads[id]
	if th == nil {
		th = &threadState{id: id}
		e.threads[id] = th
	}
	return th
}

// findRollout looks for rollout-*-<thread>.jsonl in the three newest date directories first, then in the
// whole tree, and caches the answer. A thread with no rollout is looked for again after IndexInterval.
func (e *Engine) findRollout(id string) string {
	lookup := e.rollouts[id]
	if lookup.path != "" {
		return lookup.path
	}
	if !lookup.tried.IsZero() && e.now.Sub(lookup.tried) < e.iv.Index {
		return ""
	}
	lookup.tried = e.now
	suffix := "-" + id + ".jsonl"
	// The date directories come newest first, so the three newest are tried before the rest of the tree.
	for _, day := range e.dateDirs() {
		if path := e.rolloutIn(day, suffix); path != "" {
			lookup.path = path
			break
		}
	}
	e.rollouts[id] = lookup
	return lookup.path
}

// dateDirs lists the YYYY/MM/DD directories of the rollout tree, newest first.
func (e *Engine) dateDirs() []string {
	var days []string
	years := e.subdirs(e.paths.codexSessions)
	for _, y := range years {
		for _, m := range e.subdirs(y) {
			days = append(days, e.subdirs(m)...)
		}
	}
	slices.Sort(days)
	slices.Reverse(days)
	return days
}

// subdirs lists the date-named directories of a directory, newest first.
func (e *Engine) subdirs(dir string) []string {
	entries, err := e.cfg.FS.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if entry.IsDir() && codex.IsDatePart(entry.Name()) {
			out = append(out, filepath.Join(dir, entry.Name()))
		}
	}
	slices.Sort(out)
	slices.Reverse(out)
	return out
}

func (e *Engine) rolloutIn(dir, suffix string) string {
	entries, err := e.cfg.FS.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), suffix) && strings.HasPrefix(entry.Name(), "rollout-") {
			return filepath.Join(dir, entry.Name())
		}
	}
	return ""
}

// metaHeadBytes are the first reads of a rollout's head, which holds the session_meta line.
var metaHeadBytes = []int{128 << 10, FirstReadBytes}

// readMeta reads the session_meta record from the first line of a rollout.
func (e *Engine) readMeta(path string) *codex.Meta {
	for _, size := range metaHeadBytes {
		head, err := e.readRange(path, 0, size)
		if err != nil || len(head) == 0 {
			return nil
		}
		nl := strings.IndexByte(string(head), '\n')
		if nl < 0 {
			if len(head) < size {
				nl = len(head) // a file of one line with no newline yet
			} else {
				continue
			}
		}
		line, err := codex.ParseLine(head[:nl])
		if err != nil {
			e.rejects.add("rollout", rejectReason(err), e.now)
			return nil
		}
		return line.Meta
	}
	return nil
}

func rejectReason(err error) string {
	var rej *codex.Rejection
	if errors.As(err, &rej) {
		return string(rej.Reason)
	}
	return "unreadable"
}

// pollThreads reads what was appended to each held thread's rollout.
func (e *Engine) pollThreads(_ context.Context) {
	for _, id := range sortedKeys(e.threads) {
		th := e.threads[id]
		if th.heldAt != e.now {
			continue // not held now: its rollout is not read
		}
		if th.path == "" {
			th.path = e.findRollout(id)
			if th.path == "" {
				continue
			}
			th.tail.path = th.path
		}
		if th.state != nil && !th.tail.lastPoll.IsZero() && e.now.Sub(th.tail.lastPoll) < e.tailInterval(th.working) {
			continue
		}
		if !th.metaTried {
			th.metaTried = true
			th.meta = e.readMeta(th.path)
		}
		state := th.state
		if state == nil {
			state = &codex.TailState{}
		}
		res, err := th.tail.poll(e.cfg.FS, e.now, func(line []byte) { e.foldCodex(state, line) })
		e.stats.FileReads += readsOf(res)
		e.stats.BytesRead += res.Bytes
		if err != nil {
			e.log.Warn("rollout not read", "thread", id, "err", err)
			continue
		}
		if res.Reset {
			state = &codex.TailState{}
			th.metaTried = false
		}
		if !res.Exists {
			th.path, th.tail.primed = "", false
			continue
		}
		if res.First && state.Tokens == nil && th.tail.firstStart > 0 {
			e.lookBack(th, state)
		}
		if state.Meta == nil && th.meta != nil {
			state.Meta = th.meta
		}
		if res.Grew && !res.First {
			th.grewAt = e.now
		}
		th.state = state
	}
}

func (e *Engine) foldCodex(state *codex.TailState, line []byte) {
	e.stats.Lines++
	parsed, err := codex.ParseLine(line)
	if err != nil {
		e.rejects.add("rollout", rejectReason(err), e.now)
		state.Rejected++
		return
	}
	state.Apply(parsed)
	if state.Lines+state.Rejected > halveAt {
		state.Lines, state.Rejected = state.Lines/2, state.Rejected/2
	}
}

// lookBack reads earlier blocks of a rollout, up to MaxCodexTokenLookback, to find the newest token_count
// when the last 1 MiB holds none, so an idle thread with a long last turn still shows its totals.
func (e *Engine) lookBack(th *threadState, state *codex.TailState) {
	end := th.tail.firstStart
	for end > 0 && th.tail.size-end < MaxCodexTokenLookback {
		start := max(0, end-FirstReadBytes)
		var older codex.TailState
		_, err := readLines(e.cfg.FS, th.path, start, end, start > 0, func(line []byte) {
			if parsed, err := codex.ParseLine(line); err == nil {
				older.Apply(parsed)
			}
		})
		e.stats.FileReads++
		if err != nil {
			return
		}
		if older.Tokens != nil {
			state.Tokens, state.TokenAt = older.Tokens, older.TokenAt
			if state.Limits == nil {
				state.Limits, state.LimitsAt = older.Limits, older.LimitsAt
			}
			return
		}
		end = start
	}
}

// pollIndex reads what was appended to ~/.codex/session_index.jsonl.
func (e *Engine) pollIndex() {
	if len(e.threads) == 0 {
		return // no Codex thread is held, so no title is wanted
	}
	if !e.indexTail.lastPoll.IsZero() && e.now.Sub(e.indexTail.lastPoll) < e.iv.Index {
		return
	}
	res, err := e.indexTail.poll(e.cfg.FS, e.now, func(line []byte) {
		e.stats.Lines++
		entry, err := codex.ParseIndexLine(line)
		if err != nil {
			e.rejects.add("index", rejectReason(err), e.now)
			return
		}
		e.index.Apply(entry)
	})
	e.stats.FileReads += readsOf(res)
	e.stats.BytesRead += res.Bytes
	if err != nil {
		e.log.Warn("session index not read", "err", err)
	}
}

// subagentHeadBytes bounds the read of a subagent transcript's first record, and subagentMetaBytes of its sidecar.
const (
	subagentHeadBytes = 64 << 10
	subagentMetaBytes = 4 << 10
)

// readSubagentFacts reads what a subagent's entry needs beyond its transcript's size and time: the time of its first
// record, once, and its sidecar again whenever the sidecar's size or time changes (session-discovery.md, "Subagents").
// A finished subagent whose transcript has not changed since is left alone: its sidecar is not even looked at.
func (e *Engine) readSubagentFacts(sub *subFile) {
	if sub.meta.Finished && sub.size == sub.factsSize && sub.mod.Equal(sub.factsMod) {
		return
	}
	sub.factsSize, sub.factsMod = sub.size, sub.mod
	if !sub.startDone && sub.size > 0 && sub.startTried != sub.size {
		sub.startTried = sub.size
		if head, err := e.readRange(sub.path, 0, subagentHeadBytes); err == nil {
			// Once the first line is whole (or longer than the read), its timestamp is what it is: it is read once.
			if nl := bytes.IndexByte(head, '\n'); nl >= 0 {
				head, sub.startDone = head[:nl], true
			} else if len(head) == subagentHeadBytes {
				head, sub.startDone = nil, true
			}
			var first struct {
				Timestamp string `json:"timestamp"`
			}
			if len(head) > 0 && json.Unmarshal(head, &first) == nil {
				if ts, err := time.Parse(time.RFC3339Nano, first.Timestamp); err == nil {
					sub.started, sub.startDone = ts.UTC(), true
				}
			}
		}
	}
	metaPath := strings.TrimSuffix(sub.path, ".jsonl") + ".meta.json"
	st, err := e.cfg.FS.Stat(metaPath)
	if err != nil {
		sub.meta, sub.metaSize, sub.metaMod = claude.SubagentMeta{}, 0, time.Time{}
		return
	}
	if st.Size == sub.metaSize && st.ModTime.Equal(sub.metaMod) {
		return
	}
	sub.metaSize, sub.metaMod = st.Size, st.ModTime
	data, err := e.readRange(metaPath, 0, subagentMetaBytes)
	if err != nil {
		return
	}
	if meta, err := claude.ParseSubagentMeta(data); err == nil {
		sub.meta = meta
	} else {
		e.rejects.add("subagent_meta", "unreadable", e.now)
	}
}

// claudeSubagents is the subagent_list of a Claude session, from its subagent transcripts and their sidecars.
func (e *Engine) claudeSubagents(t *transcript) []protocol.Subagent {
	if len(t.subs) == 0 {
		return nil
	}
	all := make([]protocol.Subagent, 0, len(t.subs))
	for path, sub := range t.subs {
		s := protocol.Subagent{
			ID:   strings.TrimPrefix(strings.TrimSuffix(filepath.Base(path), ".jsonl"), "agent-"),
			Type: sub.meta.AgentType, Task: sub.meta.Description,
			Active: !sub.meta.Finished && e.now.Sub(sub.mod) < merge.SubagentQuiet,
		}
		if !sub.started.IsZero() {
			s.StartedAt = sub.started.UnixMilli()
		}
		if !sub.mod.IsZero() {
			s.LastActivityAt = sub.mod.UnixMilli()
		}
		all = append(all, s)
	}
	return merge.ListSubagents(e.now, all)
}
