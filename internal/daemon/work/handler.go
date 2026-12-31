package work

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// Timing of a work relay (work.md, "The work relay").
const (
	// ReadEvery is how often atcd reads Beads and task files while the relay is open.
	ReadEvery = 5 * time.Second
	// RefreshAtMost is the least time between two reads that a refresh asks for.
	RefreshAtMost = 2 * time.Second
	// ReadTimeout cancels a read that takes longer.
	ReadTimeout = 30 * time.Second
)

// Config is the handler's.
type Config struct {
	Logger *slog.Logger
	// Home is the home directory whose credential directories the file reader refuses.
	Home string
	// Env overrides the readers' environment (tests).
	Env *Env
	// ReadEvery overrides the interval (tests).
	ReadEvery time.Duration
}

// Handler serves the work and folder relays of desired state. It is a daemon.Binder and is safe for concurrent use.
type Handler struct {
	cfg  Config
	host daemon.HandlerHost
	ctx  context.Context
	env  Env
	wg   sync.WaitGroup

	mu       sync.Mutex
	inflight map[string]bool
}

var _ daemon.Binder = (*Handler)(nil)

// New returns a handler; it does nothing until the daemon binds it.
func New(cfg Config) *Handler {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.ReadEvery <= 0 {
		cfg.ReadEvery = ReadEvery
	}
	return &Handler{cfg: cfg, inflight: map[string]bool{}}
}

// Bind takes the daemon's host.
func (h *Handler) Bind(ctx context.Context, host daemon.HandlerHost) error {
	h.host, h.ctx = host, ctx
	if h.cfg.Env != nil {
		h.env = *h.cfg.Env
	} else {
		dir := host.Paths().Dir
		h.env = Env{Rules: attachpath.Rules{Home: h.cfg.Home, StateDir: dir, AttachmentsDir: filepath.Join(dir, "attachments"), GOOS: runtime.GOOS},
			Now: host.Now}
	}
	return nil
}

// Wait returns when every relay it served has ended.
func (h *Handler) Wait() { h.wg.Wait() }

// Apply opens each work relay of the snapshot once.
func (h *Handler) Apply(_ context.Context, desired protocol.DesiredState) error {
	if h.host == nil {
		return errors.New("the work handler is not bound to the daemon yet")
	}
	for _, item := range desired.Relays {
		if (item.Kind != protocol.RelayWork || item.Work == nil) && (item.Kind != protocol.RelayFolder || item.Folder == nil) {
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

// open dials the relay and serves it until it ends.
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
			h.cfg.Logger.Warn("a work relay could not be opened", "relay", item.RelayID, "error", err)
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
	if item.Kind == protocol.RelayFolder {
		h.serveFolder(ctx, conn, item)
		return
	}
	build := func() (Reader, error) {
		if (!protocol.APITracker(item.Work.Kind) || item.Work.CheckoutPath != "") && !h.knownCheckout(item.ProjectID, item.Work.CheckoutPath) {
			return nil, readErr(protocol.WorkErrCheckoutMissing, "the checkout "+item.Work.CheckoutPath+" is not one of the project's repositories or folders on this machine")
		}
		for _, repo := range item.Work.Repositories {
			if !h.knownRepository(item.ProjectID, repo.CheckoutPath) {
				return nil, readErr(protocol.WorkErrCheckoutMissing, "a Git checkout is not registered for this project")
			}
		}
		return NewReader(*item.Work, h.env)
	}
	interval := h.cfg.ReadEvery
	if protocol.APITracker(item.Work.Kind) && interval == ReadEvery {
		interval = time.Minute
	}
	Serve(ctx, conn, item.Work.Once, build, Timing{Every: interval, Now: h.host.Now})
}

// knownCheckout says whether path is the checkout of one of the project's repositories, or the path of one of its
// folders, in atcd's registry: the roots a files tracker reads (folders.md, "The files tracker").
func (h *Handler) knownCheckout(projectID, path string) bool {
	for _, p := range h.host.Projects() {
		if p.ID != projectID {
			continue
		}
		if p.CheckoutPath == path {
			return true
		}
		for _, r := range p.Repositories {
			if r.CheckoutPath == path {
				return true
			}
		}
		if h.knownFolder(p, path) {
			return true
		}
	}
	return false
}

// knownRepository excludes folders from the authority for local Git reads.
func (h *Handler) knownRepository(projectID, checkout string) bool {
	for _, p := range h.host.Projects() {
		if p.ID != projectID {
			continue
		}
		if p.CheckoutPath == checkout {
			return true
		}
		for _, repo := range p.Repositories {
			if repo.CheckoutPath == checkout {
				return true
			}
		}
	}
	return false
}

// knownFolder says whether path is the path of one of the registry project's folders.
func (h *Handler) knownFolder(p protocol.ProjectRef, path string) bool {
	for _, f := range p.Folders {
		if f.Path == path {
			return true
		}
	}
	return false
}

// Timing is a relay's clock and interval. Every and Now default to ReadEvery and time.Now, and After, the wait
// before a refresh that comes within RefreshAtMost of the last read, to time.After.
type Timing struct {
	Every time.Duration
	Now   func() time.Time
	After func(time.Duration) <-chan time.Time
}

// Serve runs one work relay on an open socket (work.md, "The work relay"): it reads at once and then every interval,
// sends a work_snapshot only when the read differs from the last one sent, and an error frame only when the error
// differs, reads at once on a refresh (at most every RefreshAtMost), answers item requests, and with once ends after
// its first snapshot or error. build makes the reader, again after a failure, so a checkout that appears is read.
func Serve(ctx context.Context, conn *websocket.Conn, once bool, build func() (Reader, error), timing Timing) {
	if timing.Every <= 0 {
		timing.Every = ReadEvery
	}
	if timing.Now == nil {
		timing.Now = time.Now
	}
	if timing.After == nil {
		timing.After = time.After
	}
	s := &server{conn: conn, build: build, now: timing.Now}
	refresh := make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		defer cancel()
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
			switch f := frame.(type) {
			case protocol.Refresh:
				if f.Branches != nil {
					// Never s.mu here: a read holds it for up to ReadTimeout, and this goroutine must keep answering
					// pings. The next read or item read hands the hints to the reader.
					s.setHints(f.Branches)
				}
				select {
				case refresh <- struct{}{}:
				default:
				}
			case protocol.ItemRequest:
				go s.item(ctx, f)
			}
		}
	}()

	ticker := time.NewTicker(timing.Every)
	defer ticker.Stop()
	var last time.Time
	for {
		last = timing.Now()
		if done := s.read(ctx); done && once {
			s.exit(ctx)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-refresh:
			if wait := RefreshAtMost - timing.Now().Sub(last); wait > 0 {
				select {
				case <-ctx.Done():
					return
				case <-timing.After(wait):
				}
			}
			ticker.Reset(timing.Every)
		}
	}
}

// server is one relay's state: its reader and what it last sent.
type server struct {
	conn  *websocket.Conn
	build func() (Reader, error)
	now   func() time.Time

	mu       sync.Mutex // one read at a time, and the reader with it
	reader   Reader
	lastHash [32]byte
	sent     bool
	lastErr  string
	writeMu  sync.Mutex

	hintsMu sync.Mutex // the latest branch hints; the socket reader takes only this lock
	hints   []protocol.WorkBranch
}

// branchHinter is a reader that takes the console's branch hints: the heads reader.
type branchHinter interface {
	setBranches([]protocol.WorkBranch)
}

// setHints keeps the latest branch hints of a refresh.
func (s *server) setHints(branches []protocol.WorkBranch) {
	s.hintsMu.Lock()
	s.hints = branches
	s.hintsMu.Unlock()
}

// readerLocked returns the reader, building it when there is none, with the latest branch hints. The caller holds mu.
func (s *server) readerLocked() (Reader, error) {
	if s.reader == nil {
		r, err := s.build()
		if err != nil {
			return nil, err
		}
		s.reader = r
	}
	if reader, ok := s.reader.(branchHinter); ok {
		s.hintsMu.Lock()
		hints := s.hints
		s.hintsMu.Unlock()
		reader.setBranches(hints)
	}
	return s.reader, nil
}

// read reads the tracker once and sends what changed. It says whether the read is settled: a snapshot or an error. An
// item that does not validate is left out and counted in dropped; a snapshot that still does not validate is a
// parse_failed error, so the relay never stays silent.
func (s *server) read(ctx context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	rctx, cancel := context.WithTimeout(ctx, ReadTimeout)
	defer cancel()
	reader, err := s.readerLocked()
	var snap snapshot
	if err == nil {
		snap, err = reader.Snapshot(rctx)
	}
	if ctx.Err() != nil {
		return false
	}
	if err != nil {
		code, message := codeOf(err)
		if code == protocol.WorkErrCheckoutMissing || code == protocol.WorkErrBdMissing {
			s.reader = nil
		}
		s.fail(ctx, code, message)
		return true
	}
	invalid := snap.dropInvalid()
	frame := snap.frame(s.now().UnixMilli())
	if err := frame.Validate(); err != nil {
		s.fail(ctx, protocol.WorkErrParseFailed, "the read does not make a valid snapshot: "+err.Error())
		return true
	}
	s.lastErr = ""
	hashed, _ := json.Marshal(struct {
		Items      []protocol.WorkItem
		Dropped    int
		LowerBound bool
		States     []protocol.WorkStateSeen
	}{frame.Items, frame.Dropped, frame.DroppedLowerBound, frame.States})
	sum := sha256.Sum256(hashed)
	if s.sent && sum == s.lastHash {
		return true
	}
	if invalid != nil {
		slog.Default().Warn("a work item does not validate and is left out", "error", invalid)
	}
	if s.send(ctx, frame) {
		s.lastHash, s.sent = sum, true
	}
	return true
}

// fail sends a failed read's error frame when it differs from the last one sent. The caller holds mu.
func (s *server) fail(ctx context.Context, code, message string) {
	key := code + "\x00" + message
	if key == s.lastErr {
		return
	}
	s.lastErr = key
	s.sent = false // a good read after the error is sent again, so the console sees it cleared
	s.send(ctx, protocol.NewErrorFrame("", code, message))
}

// item answers one item request.
func (s *server) item(ctx context.Context, req protocol.ItemRequest) {
	s.mu.Lock()
	rctx, cancel := context.WithTimeout(ctx, ReadTimeout)
	reader, err := s.readerLocked()
	var item protocol.WorkItem
	if err == nil {
		item, err = reader.Item(rctx, req.ID)
	}
	cancel()
	s.mu.Unlock()
	if err != nil {
		code, message := codeOf(err)
		s.send(ctx, protocol.NewErrorFrame(req.ReqID, code, message))
		return
	}
	if err := item.Validate(); err != nil {
		s.send(ctx, protocol.NewErrorFrame(req.ReqID, protocol.WorkErrParseFailed, "the item does not validate: "+err.Error()))
		return
	}
	s.send(ctx, protocol.NewItemResult(req.ReqID, item))
}

// send writes one frame, and says whether it went.
func (s *server) send(ctx context.Context, frame protocol.Frame) bool {
	data, err := protocol.EncodeFrame(frame)
	if err != nil {
		slog.Default().Warn("a work frame does not validate", "type", frame.FrameType(), "error", err)
		return false
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return s.conn.Write(wctx, websocket.MessageText, data) == nil
}

// exit tells the console the relay is done and closes it.
func (s *server) exit(ctx context.Context) {
	s.send(ctx, protocol.NewExit(protocol.ExitDetached, "one read"))
	_ = s.conn.Close(websocket.StatusNormalClosure, "")
}
