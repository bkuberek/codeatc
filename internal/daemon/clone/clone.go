// Package clone is atcd's side of Clone here (worker-protocol.md, "On-demand relay WebSocket"; console-api.md,
// "Projects, approvals and switches"): it serves the clone relays of desired state. A clone relay names a project
// and a repository, never a URL or a path: the handler takes both from the registry of desired state, clones the
// URL into the path with the machine's own Git credentials, sends Git's progress and the outcome, and asks the
// daemon to check the registry's checkouts again.
package clone

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/checkout"
	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/daemon/agentenv"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// progressEvery is the shortest time between two clone_progress frames.
const progressEvery = 500 * time.Millisecond

// Config is the handler's.
type Config struct {
	Logger *slog.Logger
	// Home is the user's home directory, whose agents' environment Git runs in.
	Home string
	// Env is the agents' environment policy, which Git runs in, so it finds the owner's configuration, credential
	// helper and SSH agent as the agents do. The default is that of Home.
	Env agentenv.Policy
	// Git is the path of git; "" looks it up on PATH.
	Git string
}

// Handler serves the clone relays of desired state. It is a daemon.Binder and is safe for concurrent use.
type Handler struct {
	cfg  Config
	host daemon.HandlerHost
	ctx  context.Context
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
	if cfg.Env.Home == "" {
		cfg.Env.Home = cfg.Home
	}
	return &Handler{cfg: cfg, inflight: map[string]bool{}}
}

// Bind takes the daemon's host.
func (h *Handler) Bind(ctx context.Context, host daemon.HandlerHost) error {
	h.host, h.ctx = host, ctx
	return nil
}

// Wait returns when every relay it served has ended, and so every Git it started has ended.
func (h *Handler) Wait() { h.wg.Wait() }

// Apply opens each clone relay of the snapshot once.
func (h *Handler) Apply(_ context.Context, desired protocol.DesiredState) error {
	if h.host == nil {
		return errors.New("the clone handler is not bound to the daemon yet")
	}
	for _, item := range desired.Relays {
		if item.Kind != protocol.RelayClone {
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

// open dials the relay and serves it.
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
			h.cfg.Logger.Warn("a clone relay could not be opened", "relay", item.RelayID, "error", err)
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
	// The console sends nothing on a clone relay: a read that ends means the relay closed, and Git is killed.
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				cancel()
				return
			}
		}
	}()
	result := h.clone(ctx, conn, item)
	// The disk is as the clone left it: the checks run again before the console hears the outcome, so the next
	// report after it says what is there.
	if r, ok := h.host.(daemon.CheckoutRechecker); ok {
		r.RecheckCheckouts()
	}
	h.send(ctx, conn, result)
	h.send(ctx, conn, protocol.NewExit(protocol.ExitDetached, ""))
	_ = conn.Close(websocket.StatusNormalClosure, "done")
}

// clone finds the repository in the registry and clones it, sending Git's progress.
func (h *Handler) clone(ctx context.Context, conn *websocket.Conn, item protocol.RelayItem) protocol.CloneResult {
	repo, ok := h.registered(item.ProjectID, item.RepositoryID)
	if !ok {
		return protocol.NewCloneResult(protocol.CloneRefused, protocol.CloneReasonNotRegistered,
			"this machine has no path for the repository yet: its registry is read again at the next desired state")
	}
	env, err := h.cfg.Env.Environment()
	if err != nil {
		// The agents' env file is refused: Git still runs in atcd's own environment, as a launch's Git does.
		env = os.Environ()
	}
	var last time.Time
	progress := func(phase string, pct int) {
		if now := time.Now(); now.Sub(last) >= progressEvery || pct == 100 {
			last = now
			if len([]rune(phase)) > protocol.MaxClonePhaseRunes {
				phase = string([]rune(phase)[:protocol.MaxClonePhaseRunes])
			}
			h.send(ctx, conn, protocol.NewCloneProgress(phase, pct))
		}
	}
	h.cfg.Logger.Info("cloning a repository", "project", item.ProjectID, "repository", item.RepositoryID, "path", repo.CheckoutPath)
	err = checkout.Clone(ctx, checkout.Git{Path: h.cfg.Git, Env: env}, repo.RepoURL, repo.CheckoutPath, protocol.RegistryCheckoutPaths(h.host.Projects()), progress)
	var refusal *checkout.Refusal
	var failure *checkout.Failure
	switch {
	case err == nil:
		return protocol.NewCloneResult(protocol.CloneCloned, "", "")
	case errors.As(err, &refusal):
		return protocol.NewCloneResult(protocol.CloneRefused, refusal.Reason, checkout.Message(refusal.Message))
	case errors.As(err, &failure):
		h.cfg.Logger.Warn("a clone failed", "repository", item.RepositoryID, "path", repo.CheckoutPath, "reason", failure.Reason)
		return protocol.NewCloneResult(protocol.CloneFailed, failure.Reason, checkout.Message(failure.Message))
	default:
		return protocol.NewCloneResult(protocol.CloneFailed, protocol.CloneReasonGitFailed, checkout.Message(fmt.Sprint(err)))
	}
}

// registered is the repository of the registry that the relay names, with a path on this machine.
func (h *Handler) registered(projectID, repositoryID string) (protocol.RepositoryRef, bool) {
	for _, p := range h.host.Projects() {
		if p.ID != projectID {
			continue
		}
		for _, r := range p.Repositories {
			if r.ID == repositoryID && r.CheckoutPath != "" && r.RepoURL != "" {
				return r, true
			}
		}
	}
	return protocol.RepositoryRef{}, false
}

// send writes one frame; false when the relay is gone.
func (h *Handler) send(ctx context.Context, conn *websocket.Conn, f protocol.Frame) bool {
	data, err := protocol.EncodeFrame(f)
	if err != nil {
		h.cfg.Logger.Warn("a clone frame did not validate", "type", f.FrameType(), "error", err)
		return false
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, data) == nil
}
