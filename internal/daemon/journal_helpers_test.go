package daemon_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/protocol"
)

type journalOption = journal.Option

func withRollupCap(maxAge time.Duration, maxBytes int64) journalOption {
	return journal.WithRollupCap(maxAge, maxBytes)
}

// seedJournal prepares the journal of the rig's machine before atcd runs: it behaves as if a session had opened
// when the console's high-water mark was seed, and then journaled n events.
func seedJournal(t *testing.T, r *rig, seed int64, n int) {
	t.Helper()
	j, err := journal.Open(r.paths.Journal)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	ctx := context.Background()
	if err := j.Bind(ctx, r.identity.MachineID); err != nil {
		t.Fatal(err)
	}
	if err := j.Seed(ctx, seed); err != nil {
		t.Fatal(err)
	}
	for range n {
		data, _ := json.Marshal(protocol.SessionStopped{Mode: protocol.StopGraceful, EndReason: protocol.EndStopped})
		if _, err := j.Append(ctx, journal.Entry{
			Type: protocol.EventSessionStopped, OccurredAt: time.Now().UnixMilli(), LaneID: protocol.NewULID(), Generation: 1, Data: data,
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// journalRollupBytes reads the payload that unconfirmed rollups hold, through a connection of the test.
func journalRollupBytes(t *testing.T, r *rig) int64 {
	t.Helper()
	j, err := journal.Open(r.paths.Journal)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	stats, err := j.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return stats.RollupBytes
}

// seedForeignJournal writes a journal that belongs to another machine and holds events the console never got.
func seedForeignJournal(t *testing.T, path string) {
	t.Helper()
	j, err := journal.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	ctx := context.Background()
	if err := j.Bind(ctx, protocol.NewULID()); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(protocol.SessionStopped{Mode: protocol.StopGraceful, EndReason: protocol.EndStopped})
	for range 3 {
		if _, err := j.Append(ctx, journal.Entry{
			Type: protocol.EventSessionStopped, OccurredAt: time.Now().UnixMilli(), LaneID: protocol.NewULID(), Generation: 1, Data: data,
		}); err != nil {
			t.Fatal(err)
		}
	}
}
