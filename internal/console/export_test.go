package console

import (
	"context"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// WithBoundListener reports the address owned by this Serve instance after migrations.
func WithBoundListener(report func(string)) Option {
	return func(o *options) { o.boundListener = report }
}

// WithRecheckEvery sets how often an open stream looks for its session in the store.
func WithRecheckEvery(d time.Duration) Option { return func(o *options) { o.recheckEvery = d } }

// WithAfterAuthenticate runs fn between a streaming owner route's authentication and its hold on the session.
func WithAfterAuthenticate(fn func()) Option { return func(o *options) { o.afterAuth = fn } }

// DiscoverRow runs discovery alone on a row no lane owns, for the machine: the session discovery starts, without the
// heartbeat's patch that applyRow runs after it, so that a test sees what discovery itself stores.
func DiscoverRow(ctx context.Context, c *Console, machineID string, row protocol.SessionRow) (store.Session, error) {
	var s store.Session
	err := c.st.InTx(ctx, func(ctx context.Context, tx *store.Tx) error {
		m, err := tx.GetMachine(ctx, machineID)
		if err != nil {
			return err
		}
		s, err = c.newApplier(m).discover(ctx, tx, row, nil)
		return err
	})
	return s, err
}
