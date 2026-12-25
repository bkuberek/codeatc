package daemon

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/protocol"
)

type idleSource struct {
	NoSource
	row      protocol.SessionRow
	complete bool
}

func (s *idleSource) Snapshot() ([]protocol.SessionRow, bool) {
	return []protocol.SessionRow{s.row}, s.complete
}

func TestIdleStopRequiresFreshLocalEvidence(t *testing.T) {
	ctx := context.Background()
	j, err := journal.Open(filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	source := &idleSource{row: protocol.SessionRow{LaneID: "lane", Generation: 1, State: protocol.StateIdle, StateAt: 100}, complete: true}
	d := &daemon{journal: j, cfg: Config{Source: source, Now: func() time.Time { return time.UnixMilli(101) }}}
	host := handlerHost{hostOf{d}}
	signals := 0
	check := func(at int64, want bool) {
		t.Helper()
		ok, err := host.WithIdleStop(ctx, "lane", 1, at, func() error { signals++; return nil })
		if err != nil || ok != want {
			t.Fatalf("allowed=%v err=%v want=%v", ok, err, want)
		}
	}
	check(100, true)
	if err := host.InvalidateIdleStop(ctx, "lane", 1); err != nil {
		t.Fatal(err)
	}
	check(100, false)
	source.row.State = protocol.StateWorking
	source.row.StateAt = 102
	check(102, false)
	source.row.State = protocol.StateIdle
	source.row.StateAt = 103
	check(100, false)
	check(103, true)
	source.complete = false
	check(103, false)
	if signals != 2 {
		t.Fatalf("signals=%d", signals)
	}
}

func TestOlderWorkCannotEraseNewGenerationBarrier(t *testing.T) {
	ctx := context.Background()
	j, err := journal.Open(filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	source := &idleSource{row: protocol.SessionRow{LaneID: "lane", Generation: 2, State: protocol.StateIdle, StateAt: 100}, complete: true}
	d := &daemon{journal: j, cfg: Config{Source: source, Now: func() time.Time { return time.UnixMilli(101) }}}
	host := handlerHost{hostOf{d}}
	if err := host.InvalidateIdleStop(ctx, "lane", 2); err != nil {
		t.Fatal(err)
	}
	if err := host.InvalidateIdleStop(ctx, "lane", 1); err != nil {
		t.Fatal(err)
	}
	if host.IdleStopAllowed(ctx, "lane", 2, 100) {
		t.Fatal("old generation erased new work barrier")
	}
}
