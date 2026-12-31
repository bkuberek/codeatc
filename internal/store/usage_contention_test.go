package store_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// Done observes the writer select without waiting for a wall-clock interval.
type usageAdmissionContext struct {
	context.Context
	once     sync.Once
	admitted chan struct{}
}

func (c *usageAdmissionContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.admitted) })
	return c.Context.Done()
}

func TestProviderWindowsWaitForBulkUsageSeed(t *testing.T) {
	if storetest.Backend() != "sqlite" {
		t.Skip("SQLite writer admission")
	}
	held, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releaseSeed := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseSeed()
	var seeding, bypass atomic.Bool
	batches := 0
	st := storetest.New(t, store.WithClock(func() time.Time { return t0 }), store.WithMaxConns(2), store.WithQueryHook(func(_ context.Context, query string, _ []any) {
		if strings.HasPrefix(query, "INSERT INTO usage_minute (") {
			batches++
			if batches == 2 {
				seeding.Store(true)
				close(held)
				<-release
				seeding.Store(false)
			}
		}
		if strings.Contains(query, "INSERT INTO provider_windows") && seeding.Load() {
			bypass.Store(true)
		}
	}))
	f := &fixture{Store: st, clock: storetest.NewClock(t0), ctx: t.Context()}
	machine := f.machine(t, "alpha")
	rows := make([]store.UsageMinute, 60)
	for i := range rows {
		rows[i] = store.UsageMinute{MachineID: machine.ID, Provider: store.ProviderClaude, MinuteAt: minuteAt(time.Duration(i) * time.Minute)}
	}
	seeded := make(chan error, 1)
	go func() { seeded <- st.SeedUsageMinutes(t.Context(), rows) }()
	seedRead := false
	defer func() {
		releaseSeed()
		if !seedRead {
			if err := <-seeded; err != nil {
				t.Error(err)
			}
		}
	}()
	select {
	case <-held:
	case err := <-seeded:
		seedRead = true
		t.Fatalf("seed returned before holding its second batch: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("seed did not reach its second batch")
	}
	// One connection is held by the seed. Disable SQLite's busy wait on the
	// other connection, making any writer-admission bypass fail immediately.
	if err := st.DisableSQLiteBusyWait(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx := &usageAdmissionContext{Context: t.Context(), admitted: make(chan struct{})}
	recorded := make(chan error, 1)
	recordedRead := false
	defer func() {
		releaseSeed()
		if !recordedRead {
			if err := <-recorded; err != nil {
				t.Error(err)
			}
		}
	}()
	go func() {
		_, err := st.RecordProviderWindow(ctx, store.ProviderWindow{Provider: store.ProviderClaude, WindowName: "five_hour", ObservedAt: t0.UnixMilli(), MachineID: machine.ID, UsedPct: 25, Source: store.SourceStatusline})
		recorded <- err
	}()
	select {
	case <-ctx.admitted:
	case err := <-recorded:
		recordedRead = true
		t.Fatalf("provider write returned before admission: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("provider write did not reach admission")
	}
	if bypass.Load() {
		err := <-recorded
		recordedRead = true
		t.Fatalf("provider write bypassed the bulk seed's writer admission: %v", err)
	}
	releaseSeed()
	seedRead = true
	if err := <-seeded; err != nil {
		t.Fatal(err)
	}
	recordedRead = true
	if err := <-recorded; err != nil {
		t.Fatal(err)
	}
	if bypass.Load() {
		t.Fatal("provider window executed while the bulk seed held writer admission")
	}
	windows, err := st.LatestProviderWindows(t.Context())
	if err != nil || len(windows) != 1 {
		t.Fatalf("windows = %d, %v", len(windows), err)
	}
	minutes, err := st.ListUsageMinutes(t.Context(), store.UsageMinuteFilter{MachineID: machine.ID})
	if err != nil || len(minutes) != len(rows) {
		t.Fatalf("seeded minutes = %d, %v", len(minutes), err)
	}
}

// A standalone exec must honor cancellation before the active writer releases
// admission, and must not persist a reading after cancellation.
func TestProviderWindowCancellationDuringAdmission(t *testing.T) {
	if storetest.Backend() != "sqlite" {
		t.Skip("SQLite writer admission")
	}
	st := storetest.New(t, store.WithClock(func() time.Time { return t0 }))
	f := &fixture{Store: st, clock: storetest.NewClock(t0), ctx: t.Context()}
	machine := f.machine(t, "alpha")
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	releaseWriter := func() { once.Do(func() { close(release) }) }
	writer := make(chan error, 1)
	go func() {
		writer <- st.InTx(t.Context(), func(context.Context, *store.Tx) error {
			close(held)
			<-release
			return nil
		})
	}()
	defer func() {
		releaseWriter()
		if err := <-writer; err != nil {
			t.Error(err)
		}
	}()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("writer did not acquire admission")
	}
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &usageAdmissionContext{Context: base, admitted: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		_, err := st.RecordProviderWindow(ctx, store.ProviderWindow{Provider: store.ProviderClaude, WindowName: "five_hour", ObservedAt: t0.UnixMilli(), MachineID: machine.ID, UsedPct: 25, Source: store.SourceStatusline})
		result <- err
	}()
	select {
	case <-ctx.admitted:
	case err := <-result:
		t.Fatalf("provider write returned before admission: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("provider write did not reach admission")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) || err.Error() != "store: record provider window: context canceled" {
			t.Fatalf("canceled provider write = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("provider write did not cancel while writer held admission")
	}
	releaseWriter()
	windows, err := st.LatestProviderWindows(t.Context())
	if err != nil || len(windows) != 0 {
		t.Fatalf("windows after canceled write = %d, %v", len(windows), err)
	}
}
