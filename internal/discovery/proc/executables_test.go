package proc_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/proc"
)

func TestExecutableCacheResolvesTheWholePathAndRejectsPIDReuse(t *testing.T) {
	start := time.Unix(100, 0)
	rows := []proc.Proc{
		{PID: 10, PPID: 1, Start: start, Comm: "node"},
		{PID: 15, PPID: 10, Start: start, Comm: "nodejs"},
		{PID: 20, PPID: 15, Start: start, Comm: "codex"},
	}
	source := &proc.Static{ExeOf: map[int]string{10: "/usr/bin/node", 15: "/usr/bin/nodejs", 20: "/opt/codex"}}
	var cache proc.ExeCache
	for range 2 {
		table := proc.NewTable(rows)
		cache.ResolveAncestors(context.Background(), source, table, 20)
		for _, p := range table.All() {
			if p.Exe != source.ExeOf[p.PID] {
				t.Fatalf("unresolved executable: %+v", p)
			}
		}
		if !table.LauncherPath(10, 20) {
			t.Fatal("resolved Node path refused")
		}
	}
	if got := source.Calls.Exe.Load(); got != 3 {
		t.Fatalf("fallback calls = %d, want 3", got)
	}
	// A reused PID has no claim on the previous executable lookup.
	rows[0].Start = start.Add(time.Second)
	source.ExeOf[10] = "/opt/codex/0.180/bin/codex"
	table := proc.NewTable(rows)
	cache.ResolveAncestors(context.Background(), source, table, 20)
	if got := source.Calls.Exe.Load(); got != 4 {
		t.Fatalf("PID reuse calls = %d, want 4", got)
	}
	if table.LauncherPath(10, 20) {
		t.Fatal("reused native PID accepted as wrapper")
	}
}

func TestExecutableCacheRetriesFailedLookups(t *testing.T) {
	rows := []proc.Proc{{PID: 10, PPID: 1, Comm: "launcher"}, {PID: 20, PPID: 10, Comm: "codex"}}
	source := transientExecutableSource{&proc.Static{ExeOf: map[int]string{20: "/opt/codex"}}}
	now := time.Unix(100, 0)
	cache := proc.ExeCache{RetryInterval: time.Minute, Clock: func() time.Time { return now }}
	resolve := func() *proc.Table {
		table := proc.NewTable(rows)
		cache.ResolveAncestors(t.Context(), source, table, 20)
		return table
	}
	if resolve().LauncherPath(10, 20) {
		t.Fatal("unknown launcher accepted")
	}
	source.ExeOf[10] = "/opt/launcher"
	for _, elapsed := range []time.Duration{0, time.Second, 59 * time.Second} {
		now = time.Unix(100, 0).Add(elapsed)
		if resolve().LauncherPath(10, 20) {
			t.Fatal("retried before retry interval")
		}
		if calls := source.Calls.Exe.Load(); calls != 2 {
			t.Fatalf("early lookup calls=%d", calls)
		}
	}
	now = time.Unix(100, 0).Add(time.Minute)
	if !resolve().LauncherPath(10, 20) {
		t.Fatal("failed lookup not retried at deadline")
	}
	if calls := source.Calls.Exe.Load(); calls != 3 {
		t.Fatalf("lookup calls=%d, want 3", calls)
	}
	// A successful retry returns to permanent identity caching.
	now = now.Add(time.Hour)
	resolve()
	if calls := source.Calls.Exe.Load(); calls != 3 {
		t.Fatalf("success not cached: %d", calls)
	}
}

func TestExecutableCacheInvalidatesFailureOnIdentityChange(t *testing.T) {
	for _, reuse := range []bool{false, true} {
		t.Run(map[bool]string{false: "exec", true: "pid reuse"}[reuse], func(t *testing.T) {
			rows := []proc.Proc{{PID: 10, Comm: "launcher"}}
			source := transientExecutableSource{&proc.Static{ExeOf: map[int]string{}}}
			cache := proc.ExeCache{RetryInterval: time.Hour}
			cache.ResolveAncestors(t.Context(), source, proc.NewTable(rows), 10)
			if reuse {
				rows[0].Start = time.Unix(100, 0)
			} else {
				rows[0].Comm = "node"
			}
			source.ExeOf[10] = "/usr/bin/node"
			table := proc.NewTable(rows)
			cache.ResolveAncestors(t.Context(), source, table, 10)
			p, _ := table.Get(10)
			if p.Exe != "/usr/bin/node" || source.Calls.Exe.Load() != 2 {
				t.Fatalf("failure inherited: %+v", p)
			}
		})
	}
}

type transientExecutableSource struct{ *proc.Static }

func (s transientExecutableSource) Exe(ctx context.Context, pid int) (string, error) {
	exe, err := s.Static.Exe(ctx, pid)
	if err != nil {
		return "", errors.New("temporary executable lookup failure")
	}
	return exe, nil
}

func TestExecutableCachePrefersOSIdentityToAbsoluteArgvZero(t *testing.T) {
	source := &proc.Static{ExeOf: map[int]string{10: "/usr/bin/node", 20: "/opt/native/codex"}}
	rows := []proc.Proc{{PID: 10, PPID: 1, Comm: "codex", Exe: "/opt/npm/bin/codex"}, {PID: 20, PPID: 10, Comm: "codex", Exe: "/opt/native/codex"}}
	var cache proc.ExeCache
	for range 2 {
		table := proc.NewTable(rows)
		cache.ResolveAncestors(t.Context(), source, table, 20)
		if !table.LauncherPath(10, 20) {
			t.Fatal("absolute argv[0] hid a Node wrapper")
		}
	}
	if got := source.Calls.Exe.Load(); got != 2 {
		t.Fatalf("lookup calls = %d, want 2", got)
	}
	// Exec changes the table's command identity while preserving its process key.
	source.ExeOf[10] = "/opt/codex/0.180/bin/codex"
	rows[0].Comm = "native-codex"
	table := proc.NewTable(rows)
	cache.ResolveAncestors(t.Context(), source, table, 20)
	if table.LauncherPath(10, 20) {
		t.Fatal("exec inherited the old wrapper identity")
	}
}
