package daemon

import (
	"context"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/journal"
	"github.com/bkuberek/codeatc/internal/localapi"
)

// Delivery is the part of atcd that puts the console's messages into the sessions of this machine (messaging.md,
// "Delivery by provider"). internal/daemon/delivery implements it. It is a DesiredHandler for the messages item of
// desired state, and it runs a loop of its own that delivers, reports each step to the console as a
// message.report event through the Host, and watches the sessions' files for the moment a message is admitted.
//
// Apply never waits on a session: it takes the messages and returns, because the link loop that calls it also
// keeps the heartbeat. The work is Run's.
type Delivery interface {
	DesiredHandler
	// Run delivers until ctx ends. It returns nil after a clean stop; the daemon logs an error and runs it again,
	// and what it had taken stays taken, because the steps are recorded in the journal's applied items.
	Run(ctx context.Context, host DeliveryHost, sessions SessionSource) error
}

// WaitingSource is a Delivery that tells which messages wait for a session (messaging.md, "Waiting messages"). It
// answers from memory: a hook asks after every tool call of a Codex session, so the answer reads no journal and
// no database.
type WaitingSource interface {
	// Waiting lists the messages held for a lane's generation that no turn has taken yet. With notice it lists only
	// those that no earlier notice listed, and marks them listed.
	Waiting(lane string, generation int, notice bool) []localapi.WaitingMessage
}

// DeliveryHost is the Host a Delivery runs with, and the record of what it already did.
type DeliveryHost interface {
	Host
	Ledger
}

// Ledger is the journal's table of applied desired-state items (worker-protocol.md, "Desired state": atcd applies
// every item idempotently and records each applied key in its journal). A part that applies an item in steps keeps
// the newest step as the outcome, so that after a restart it goes on from there.
type Ledger interface {
	// Applied returns the outcome recorded for a key.
	Applied(ctx context.Context, key string) (outcome string, ok bool, err error)
	// SetApplied records the outcome of a key, replacing an earlier one.
	SetApplied(ctx context.Context, key, outcome string) error
	// AppliedWithPrefix lists the items whose key starts with the prefix.
	AppliedWithPrefix(ctx context.Context, prefix string) ([]journal.AppliedItem, error)
	// PruneApplied forgets the items with the prefix that were recorded before a time.
	PruneApplied(ctx context.Context, prefix string, before time.Time) (int64, error)
}

// Applied, SetApplied, AppliedWithPrefix and PruneApplied are the journal's, through the host.
func (h hostOf) Applied(ctx context.Context, key string) (string, bool, error) {
	return h.d.journal.Applied(ctx, key)
}

func (h hostOf) SetApplied(ctx context.Context, key, outcome string) error {
	return h.d.journal.SetApplied(ctx, key, outcome)
}

func (h hostOf) AppliedWithPrefix(ctx context.Context, prefix string) ([]journal.AppliedItem, error) {
	return h.d.journal.AppliedWithPrefix(ctx, prefix)
}

func (h hostOf) PruneApplied(ctx context.Context, prefix string, before time.Time) (int64, error) {
	return h.d.journal.PruneApplied(ctx, prefix, before)
}

var _ DeliveryHost = hostOf{}
