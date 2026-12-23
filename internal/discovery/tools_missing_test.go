package discovery_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery"
	"github.com/bkuberek/codeatc/internal/discovery/proc"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	labtmux "github.com/bkuberek/codeatc/internal/tmux"
)

// erroringTmux fails the listing of panes with a given error.
type erroringTmux struct {
	dtmux.Source
	err error
}

func (e *erroringTmux) ListPanes(ctx context.Context, socket string) ([]dtmux.Pane, error) {
	if e.err != nil {
		return nil, e.err
	}
	return e.Source.ListPanes(ctx, socket)
}

// countingProcs fails the process table on demand and counts the reads that were tried.
type countingProcs struct {
	*proc.Static
	fail  bool
	reads int
}

func (c *countingProcs) Table(ctx context.Context) (*proc.Table, error) {
	c.reads++
	if c.fail {
		return nil, errors.New("ps did not answer within 10s")
	}
	return c.Static.Table(ctx)
}

// loggedEngine builds an engine whose logger writes warnings to the returned buffer.
func loggedEngine(t *testing.T, r *rig, procs proc.Source, tmux dtmux.Source) (*discovery.Engine, *bytes.Buffer) {
	t.Helper()
	var log bytes.Buffer
	engine, err := discovery.New(discovery.Config{
		Home: r.home, StateDir: filepath.Join(r.home, "state-"+t.Name()), UID: 1000, SelfPID: 999999, Procs: procs, Tmux: tmux,
		FS: r.fs, Clock: func() time.Time { return r.now }, Logger: slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	if err != nil {
		t.Fatal(err)
	}
	return engine, &log
}

func TestAMissingTmuxIsLoggedOnceNotOncePerSocketAndCycle(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	panes := &erroringTmux{Source: r.tmux, err: labtmux.ErrNoTmux}
	engine, log := loggedEngine(t, r, r.procs, panes)
	for range 4 {
		stepOf(r, engine, 6*time.Second)
	}
	if got := strings.Count(log.String(), "tmux was not found"); got != 1 || strings.Contains(log.String(), "tmux panes not listed") {
		t.Fatalf("log holds %d warnings of the missing tmux:\n%s", got, log)
	}
	if engine.Snapshot().Complete {
		t.Error("a machine whose tmux cannot be found was taken for seen")
	}
}

func TestAPaneErrorIsLoggedAgainOnlyWhenItChanges(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	panes := &erroringTmux{Source: r.tmux, err: errors.New("tmux did not answer")}
	engine, log := loggedEngine(t, r, r.procs, panes)
	for range 3 {
		stepOf(r, engine, 6*time.Second)
	}
	panes.err = errors.New("tmux list-panes: protocol error")
	stepOf(r, engine, 6*time.Second)
	if got := strings.Count(log.String(), "tmux panes not listed"); got != 2 {
		t.Fatalf("log holds %d pane warnings, want 2 (one per distinct error):\n%s", got, log)
	}
}

func TestAProcessTableThatFailsIsRetriedWithBackoffAndLoggedOncePerStreak(t *testing.T) {
	r := newRig(t, caseNamed(t, claudeIdle))
	procs := &countingProcs{Static: r.procs}
	engine, log := loggedEngine(t, r, procs, r.tmux)
	stepOf(r, engine, 0)
	procs.fail, procs.reads = true, 0
	for range 40 {
		stepOf(r, engine, time.Second)
	}
	if procs.reads > 6 {
		t.Errorf("%d reads of a failing process table in 40 seconds: no backoff", procs.reads)
	}
	if got := strings.Count(log.String(), "process table not read"); got != 1 {
		t.Errorf("%d warnings for one streak:\n%s", got, log)
	}
	if engine.Snapshot().Complete {
		t.Error("the snapshot is complete after a process table that was not read")
	}
	procs.fail = false
	for range 31 {
		stepOf(r, engine, time.Second)
	}
	if snap := engine.Snapshot(); !snap.Complete || len(snap.Rows) != 1 {
		t.Errorf("the table was read again: complete %v with %d rows", snap.Complete, len(snap.Rows))
	}
}
