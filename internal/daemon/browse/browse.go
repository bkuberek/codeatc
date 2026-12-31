// Package browse is atcd's side of the file browser (files.md): it serves the files relays of desired state,
// answering each roots, list and read request of the console with a project's roots on this machine, a directory's
// entries, or a file's bytes. It takes a root from atcd's own registry, never a directory from the console, and reads
// through the browse mode of the A5 file reader (internal/daemon/work/files), so every read stays inside the root and
// passes the attachment path check. It never writes, and it reads only when asked.
package browse

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/daemon/work/files"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// Config is the handler's.
type Config struct {
	Logger *slog.Logger
	// Home is the home directory whose credential directories the reader refuses.
	Home string
	// Rules overrides the path check (tests).
	Rules *attachpath.Rules
}

// Handler serves the files relays of desired state. It is a daemon.Binder and is safe for concurrent use.
type Handler struct {
	cfg   Config
	host  daemon.HandlerHost
	ctx   context.Context
	rules attachpath.Rules
	wg    sync.WaitGroup

	mu       sync.Mutex
	inflight map[string]bool
}

var _ daemon.Binder = (*Handler)(nil)

// New returns a handler; it does nothing until the daemon binds it.
func New(cfg Config) *Handler {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Handler{cfg: cfg, inflight: map[string]bool{}}
}

// Bind takes the daemon's host.
func (h *Handler) Bind(ctx context.Context, host daemon.HandlerHost) error {
	h.host, h.ctx = host, ctx
	if h.cfg.Rules != nil {
		h.rules = *h.cfg.Rules
	} else {
		dir := host.Paths().Dir
		h.rules = attachpath.Rules{Home: h.cfg.Home, StateDir: dir, AttachmentsDir: filepath.Join(dir, "attachments"), GOOS: runtime.GOOS}
	}
	return nil
}

// Wait returns when every relay it served has ended.
func (h *Handler) Wait() { h.wg.Wait() }

// Apply opens each files relay of the snapshot once.
func (h *Handler) Apply(_ context.Context, desired protocol.DesiredState) error {
	if h.host == nil {
		return errors.New("the files handler is not bound to the daemon yet")
	}
	for _, item := range desired.Relays {
		if item.Kind != protocol.RelayFiles {
			continue
		}
		key := "relay:" + item.RelayID
		h.mu.Lock()
		busy := h.inflight[key]
		h.inflight[key] = true
		h.mu.Unlock()
		if busy {
			continue
		}
		if _, applied, err := h.host.Applied(h.ctx, key); err != nil || applied {
			h.release(key)
			continue
		}
		h.wg.Add(1)
		go func() {
			defer h.wg.Done()
			defer h.release(key)
			h.open(item, key)
		}()
	}
	return nil
}

func (h *Handler) release(key string) {
	h.mu.Lock()
	delete(h.inflight, key)
	h.mu.Unlock()
}

// open dials the relay and serves it until the console closes it.
func (h *Handler) open(item protocol.RelayItem, key string) {
	ctx := h.ctx
	if h.host.Now().UnixMilli() >= item.ExpiresAt {
		_ = h.host.MarkApplied(ctx, key, "expired")
		return
	}
	conn, err := h.host.DialRelay(ctx, item.RelayID)
	switch {
	case err == nil:
	case protocol.IsCode(err, protocol.CodeNotFound):
		_ = h.host.MarkApplied(ctx, key, "gone")
		return
	default:
		if ctx.Err() == nil {
			h.cfg.Logger.Warn("a files relay could not be opened", "relay", item.RelayID, "error", err)
		}
		return
	}
	_ = h.host.MarkApplied(ctx, key, "opened")
	defer func() { _ = conn.CloseNow() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		if err := link.KeepAlive(ctx, conn); err != nil && ctx.Err() == nil {
			cancel()
		}
	}()
	Serve(ctx, conn, Project{ID: item.ProjectID, Registry: h.host.Projects, Rules: h.rules, WorktreeRoot: h.worktreeRoot})
}

// worktreeRoot is the machine's worktree root as the daemon's host keeps it from desired state, "" while the machine
// has none, which grants nothing below the default root (worker-protocol.md, "Configurable worktree roots"). A host
// that keeps no root has the default below the home.
func (h *Handler) worktreeRoot() string {
	if provider, ok := h.host.(interface{ WorktreeRoot() string }); ok {
		return provider.WorktreeRoot()
	}
	return protocol.WorktreeRoot(h.cfg.Home)
}

// Project is what one relay reads: a project of atcd's registry, read again at each request so a path the owner
// changed applies at once, and the path check.
type Project struct {
	WorktreeRoot func() string
	ID           string
	Registry     func() []protocol.ProjectRef
	Rules        attachpath.Rules
}

// ref is the project's entry in the registry, false when the registry has none.
func (p Project) ref() (protocol.ProjectRef, bool) {
	for _, ref := range p.Registry() {
		if ref.ID == p.ID {
			return ref, true
		}
	}
	return protocol.ProjectRef{}, false
}

// rootDirs are the project's roots on this machine: its repositories' checkouts, then its folders' paths.
func rootDirs(ref protocol.ProjectRef) []protocol.Root {
	var out []protocol.Root
	repos := ref.Repositories
	if len(repos) == 0 && ref.CheckoutPath != "" {
		slug := ref.Repository
		if slug == "" {
			slug = ref.Slug
		}
		repos = []protocol.RepositoryRef{{Slug: slug, CheckoutPath: ref.CheckoutPath}}
	}
	for _, r := range repos {
		if r.CheckoutPath != "" && protocol.ValidRootSlug(r.Slug) {
			out = append(out, protocol.Root{Slug: r.Slug, Kind: protocol.RootRepository, Path: filepath.Clean(r.CheckoutPath)})
		}
	}
	for _, f := range ref.Folders {
		if f.Path != "" && protocol.ValidRootSlug(f.Slug) {
			out = append(out, protocol.Root{Slug: f.Slug, Kind: protocol.RootFolder, Path: filepath.Clean(f.Path)})
		}
	}
	return out
}

// Roots answers the project's roots on this machine, with each checkout's worktrees, by kind then slug.
func (p Project) Roots() []protocol.Root {
	ref, ok := p.ref()
	if !ok {
		return nil
	}
	roots := rootDirs(ref)
	n := 0
	for i := range roots {
		info, err := os.Stat(roots[i].Path)
		roots[i].Exists = err == nil && info.IsDir()
		if !roots[i].Exists {
			continue
		}
		roots[i].Branch = branchOf(roots[i].Path)
		if roots[i].Kind == protocol.RootRepository {
			roots[i].Worktrees = p.worktrees(ref, roots[i].Path)
		}
		n += 1 + len(roots[i].Worktrees)
		if n > protocol.MaxRoots {
			roots[i].Worktrees = roots[i].Worktrees[:max(0, len(roots[i].Worktrees)-(n-protocol.MaxRoots))]
			n = protocol.MaxRoots
		}
	}
	sort.SliceStable(roots, func(i, j int) bool {
		if roots[i].Kind != roots[j].Kind {
			return roots[i].Kind == protocol.RootRepository
		}
		return roots[i].Slug < roots[j].Slug
	})
	return roots
}

// reader is a reader of one root, or worktree of a root, of the project: root_missing when the registry has no
// such root on this machine, the checkout lists no such worktree, or its directory is gone.
func (p Project) reader(slug, worktree string) (*files.Reader, error) {
	ref, ok := p.ref()
	if !ok {
		return nil, missing("the project has no roots on this machine")
	}
	for _, root := range rootDirs(ref) {
		if root.Slug != slug {
			continue
		}
		dir := root.Path
		if worktree != "" {
			if root.Kind != protocol.RootRepository {
				return nil, missing("the folder " + slug + " has no worktrees")
			}
			dir = worktreeDir(p.worktrees(ref, root.Path), worktree)
			if dir == "" {
				return nil, missing("the checkout " + slug + " has no worktree " + worktree + " on this machine")
			}
		}
		r, err := files.New(dir, p.Rules)
		if err != nil {
			return nil, missing(dir + " is not a directory on this machine")
		}
		return r, nil
	}
	return nil, missing("the project has no repository or folder " + slug + " on this machine")
}

// worktreeDir is the directory of the worktree Git names name, else of the one worktree whose directory is called
// name (Git adds a number to a name another worktree took, and a link from a path names the directory); "" for none.
func worktreeDir(wts []protocol.Worktree, name string) string {
	found := ""
	for _, w := range wts {
		if w.Exists && w.Name == name {
			return w.Path
		}
		if w.Exists && filepath.Base(w.Path) == name {
			if found != "" {
				return ""
			}
			found = w.Path
		}
	}
	return found
}

func missing(message string) *files.BrowseError {
	return &files.BrowseError{Code: protocol.FilesErrRootMissing, Message: message}
}

// Serve answers the requests of one files relay until the socket closes: each roots, list or read frame gets its
// answer, at most protocol.MaxFilesInFlight at once (busy past that). A request is in flight until its last frame is
// being written: its slot is freed once that frame holds the socket, just before the write, so a console that waits
// for an answer before it asks again is never refused, and a last frame waiting behind a slow write still counts.
func Serve(ctx context.Context, conn *websocket.Conn, p Project) {
	s := &server{slots: make(chan struct{}, protocol.MaxFilesInFlight), write: func(ctx context.Context, data []byte) error {
		return conn.Write(ctx, websocket.MessageText, data)
	}}
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if kind != websocket.MessageText {
			continue
		}
		frame, err := protocol.DecodeConsoleFrame(data)
		if err != nil {
			continue
		}
		s.request(ctx, p, frame, &wg)
	}
}

// request admits one request and answers it on its own goroutine, or refuses it busy when every slot is taken. The
// refusal is written before the next request is read, so a socket that does not drain stops the reading too.
func (s *server) request(ctx context.Context, p Project, frame protocol.Frame, wg *sync.WaitGroup) {
	reqID := requestID(frame)
	if reqID == "" {
		return
	}
	select {
	case s.slots <- struct{}{}:
	default:
		s.send(ctx, protocol.NewErrorFrame(reqID, protocol.CodeBusy, "the machine reads two files for this view already: try again"))
		return
	}
	done := sync.OnceFunc(func() { <-s.slots })
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer done()
		s.answer(ctx, p, frame, done)
	}()
}

func requestID(f protocol.Frame) string {
	switch f := f.(type) {
	case protocol.Roots:
		return f.ReqID
	case protocol.List:
		return f.ReqID
	case protocol.Read:
		return f.ReqID
	}
	return ""
}

// server is one relay's socket: write sends one text message on it. waiting, nil but in tests, is called as a frame
// starts waiting for the socket.
type server struct {
	write   func(ctx context.Context, data []byte) error
	waiting func(frame protocol.Frame)
	slots   chan struct{}
	writeMu sync.Mutex
}

// answer answers one request, and has done called as the request's last frame is written.
func (s *server) answer(ctx context.Context, p Project, frame protocol.Frame, done func()) {
	switch f := frame.(type) {
	case protocol.Roots:
		s.last(ctx, done, protocol.NewRootsResult(f.ReqID, p.Roots()))
	case protocol.List:
		r, err := p.reader(f.Root, f.Worktree)
		if err != nil {
			s.fail(ctx, done, f.ReqID, err)
			return
		}
		entries, more, err := r.List(f.Path, f.Prefix)
		if err != nil {
			s.fail(ctx, done, f.ReqID, err)
			return
		}
		s.last(ctx, done, protocol.NewListResult(f.ReqID, f.Path, entries, more))
	case protocol.Read:
		r, err := p.reader(f.Root, f.Worktree)
		if err != nil {
			s.fail(ctx, done, f.ReqID, err)
			return
		}
		data, info, err := r.Open(f.Path, f.Limit)
		if err != nil {
			s.fail(ctx, done, f.ReqID, err)
			return
		}
		s.file(ctx, done, f.ReqID, path.Base(f.Path), data, info)
	}
}

// file sends a file's head, then its bytes in chunks.
func (s *server) file(ctx context.Context, done func(), reqID, name string, data []byte, info os.FileInfo) {
	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	sum := sha256.Sum256(data)
	if !s.send(ctx, protocol.FileHead{
		Type: protocol.FrameFileHead, ReqID: reqID, Name: name, Size: int64(len(data)), MtimeMs: info.ModTime().UnixMilli(),
		Media: protocol.BrowseMediaType(head, name), SHA256: hex.EncodeToString(sum[:]),
	}) {
		return
	}
	for seq := 0; ; seq++ {
		n := min(len(data), protocol.FileChunkBytes)
		last := n == len(data)
		chunk := protocol.FileChunk{Type: protocol.FrameFileChunk, ReqID: reqID, Seq: seq, Data: data[:n], Last: last}
		if last {
			s.last(ctx, done, chunk)
			return
		}
		if !s.send(ctx, chunk) {
			return
		}
		data = data[n:]
	}
}

// fail answers a request with its refusal, its last frame.
func (s *server) fail(ctx context.Context, done func(), reqID string, err error) {
	var refused *files.BrowseError
	if errors.As(err, &refused) {
		s.last(ctx, done, protocol.NewErrorFrame(reqID, refused.Code, refused.Message))
		return
	}
	s.last(ctx, done, protocol.NewErrorFrame(reqID, protocol.CodeInvalid, "the request failed"))
}

// last sends a request's last frame, and frees the request's slot once the frame holds the socket, just before it is
// written: a last frame waiting behind another write keeps its slot.
func (s *server) last(ctx context.Context, done func(), frame protocol.Frame) bool {
	return s.writeFrame(ctx, frame, done)
}

// send writes one frame, and says whether it went.
func (s *server) send(ctx context.Context, frame protocol.Frame) bool {
	return s.writeFrame(ctx, frame, nil)
}

// writeFrame writes one frame, one at a time, calling holding (when set) once the frame holds the socket.
func (s *server) writeFrame(ctx context.Context, frame protocol.Frame, holding func()) bool {
	data, err := protocol.EncodeFrame(frame)
	if err != nil {
		slog.Default().Warn("a files frame does not validate", "type", frame.FrameType(), "error", err)
		return false
	}
	if s.waiting != nil {
		s.waiting(frame)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if holding != nil {
		holding()
	}
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.write(wctx, data) == nil
}

// Worktrees lists the worktrees of a checkout from its Git metadata, read as files (files.md, "Roots"): each
// .git/worktrees/<name> whose gitdir names a .git file that points back to it. A worktree whose directory or .git file
// is gone is listed as missing; one whose .git file points elsewhere is not listed. A checkout whose .git is a file
// lists none. At most protocol.MaxRoots, by name.
func Worktrees(checkout string) []protocol.Worktree {
	gitDir := filepath.Join(checkout, ".git")
	if info, err := os.Lstat(gitDir); err != nil || !info.IsDir() {
		return nil
	}
	admins, err := os.ReadDir(filepath.Join(gitDir, "worktrees"))
	if err != nil {
		return nil
	}
	var out []protocol.Worktree
	for _, a := range admins {
		if !a.IsDir() || !protocol.ValidWorktreeName(a.Name()) || len(out) >= protocol.MaxRoots {
			continue
		}
		admin := filepath.Join(gitDir, "worktrees", a.Name())
		raw, err := readSmall(filepath.Join(admin, "gitdir"))
		if err != nil {
			continue
		}
		dotGit := strings.TrimSpace(raw)
		if !filepath.IsAbs(dotGit) {
			dotGit = filepath.Join(admin, dotGit)
		}
		dotGit = filepath.Clean(dotGit)
		if filepath.Base(dotGit) != ".git" {
			continue
		}
		w := protocol.Worktree{Name: a.Name(), Path: filepath.Dir(dotGit)}
		if pointsBack(dotGit, admin) {
			w.Exists = true
			w.Branch = headBranch(admin)
		} else if _, err := os.Lstat(dotGit); err == nil {
			continue // a .git file that belongs to another checkout's worktree
		}
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// pointsBack says whether a worktree's .git file names the admin directory, compared by real path.
func pointsBack(dotGit, admin string) bool {
	raw, err := readSmall(dotGit)
	if err != nil {
		return false
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(raw), "gitdir: ")
	if !ok {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(dotGit), target)
	}
	a, err1 := filepath.EvalSymlinks(target)
	b, err2 := filepath.EvalSymlinks(admin)
	return err1 == nil && err2 == nil && a == b
}

// branchOf is the branch of a directory that holds .git itself, "" when none or detached.
func branchOf(dir string) string {
	dotGit := filepath.Join(dir, ".git")
	info, err := os.Lstat(dotGit)
	if err != nil {
		return ""
	}
	if info.IsDir() {
		return headBranch(dotGit)
	}
	raw, err := readSmall(dotGit)
	target, ok := strings.CutPrefix(strings.TrimSpace(raw), "gitdir: ")
	if err != nil || !ok {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	return headBranch(target)
}

// headBranch reads the branch a Git directory's HEAD names.
func headBranch(gitDir string) string {
	raw, err := readSmall(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	branch, _ := strings.CutPrefix(strings.TrimSpace(raw), "ref: refs/heads/")
	if branch == strings.TrimSpace(raw) {
		return ""
	}
	return branch
}

// readSmall reads a regular file of at most 4 KiB, as Git's pointer files are. ReadRegular takes a real path: the
// links of the file's directory are resolved first, the file's own never.
func readSmall(p string) (string, error) {
	dir, err := filepath.EvalSymlinks(filepath.Dir(p))
	if err != nil {
		return "", err
	}
	data, _, err := attachpath.ReadRegular(filepath.Join(dir, filepath.Base(p)), 4<<10)
	return string(data), err
}

// worktrees are the worktrees Git lists for a checkout that the project may show (files.md, "Configurable worktree
// roots"): each whose real path lies in the project's directory below the machine's worktree root, or is one of the
// project's persisted lane worktrees on this machine. Git records real paths, so every side is compared after
// resolving symbolic links. A worktree whose directory is gone, which is never read, is listed when the path Git
// recorded is one of those places as written. With no worktree root only the persisted lanes are listed.
func (p Project) worktrees(ref protocol.ProjectRef, checkout string) []protocol.Worktree {
	all := Worktrees(checkout)
	if p.WorktreeRoot == nil {
		return all
	}
	var roots []string
	if root := p.WorktreeRoot(); root != "" && filepath.IsAbs(root) {
		roots = withRealPath(filepath.Join(root, ref.Slug))
	}
	lanes := map[string]bool{}
	for _, lane := range ref.WorktreePaths {
		if filepath.IsAbs(lane) {
			for _, place := range withRealPath(filepath.Clean(lane)) {
				lanes[place] = true
			}
		}
	}
	var allowed []protocol.Worktree
	for _, tree := range all {
		where, err := filepath.EvalSymlinks(tree.Path)
		if err != nil {
			if tree.Exists {
				continue
			}
			where = filepath.Clean(tree.Path)
		}
		held := lanes[where]
		for _, root := range roots {
			held = held || protocol.Holds(root, where)
		}
		if held {
			allowed = append(allowed, tree)
		}
	}
	return allowed
}

// withRealPath is a clean absolute path and, when it exists and differs, its real path.
func withRealPath(p string) []string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != p {
		return []string{p, resolved}
	}
	return []string{p}
}
