package store_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

func TestMain(m *testing.M) { os.Exit(storetest.Run(m)) }

// t0 is the fixed instant tests start their clocks at.
var t0 = time.Date(2026, time.December, 13, 15, 0, 0, 0, time.UTC)

// fixture is a migrated store with a settable clock.
type fixture struct {
	*store.Store
	clock *storetest.Clock
	ctx   context.Context
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	clock := storetest.NewClock(t0)
	return &fixture{
		Store: storetest.New(t, store.WithClock(clock.Now)),
		clock: clock,
		ctx:   context.Background(),
	}
}

func (f *fixture) ms() int64 { return f.clock.Now().UnixMilli() }
