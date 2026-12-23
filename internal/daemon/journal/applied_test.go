package journal_test

import (
	"context"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/journal"
)

// SetApplied replaces the outcome and its time, where MarkApplied keeps the first: a message that goes through steps
// records the newest.
func TestSetAppliedReplacesWhereMarkAppliedKeeps(t *testing.T) {
	c := &clock{now: t0}
	j, _ := open(t, journal.WithClock(c.Now))
	ctx := context.Background()

	if err := j.MarkApplied(ctx, "launch:a", "first"); err != nil {
		t.Fatal(err)
	}
	if err := j.MarkApplied(ctx, "launch:a", "second"); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := j.Applied(ctx, "launch:a"); err != nil || !ok || got != "first" {
		t.Fatalf("MarkApplied twice: %q %v %v, want the first outcome", got, ok, err)
	}

	if err := j.SetApplied(ctx, "message:1", "taken"); err != nil {
		t.Fatal(err)
	}
	c.now = t0.Add(time.Minute)
	if err := j.SetApplied(ctx, "message:1", "handed_off"); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := j.Applied(ctx, "message:1"); err != nil || !ok || got != "handed_off" {
		t.Fatalf("SetApplied twice: %q %v %v, want the newest outcome", got, ok, err)
	}
	items, err := j.AppliedWithPrefix(ctx, "message:")
	if err != nil || len(items) != 1 || items[0].At != t0.Add(time.Minute).UnixMilli() {
		t.Fatalf("items = %+v, %v: the time moves with the outcome", items, err)
	}
	// SetApplied also replaces what MarkApplied recorded.
	if err := j.SetApplied(ctx, "launch:a", "third"); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := j.Applied(ctx, "launch:a"); got != "third" {
		t.Fatalf("outcome = %q", got)
	}
}

func TestAppliedWithPrefixListsOldestFirstAndOnlyThePrefix(t *testing.T) {
	c := &clock{now: t0}
	j, _ := open(t, journal.WithClock(c.Now))
	ctx := context.Background()
	for i, key := range []string{"message:b", "message:a", "launch:x", "messag", "message%", "message_c"} {
		c.now = t0.Add(time.Duration(i) * time.Second)
		if err := j.SetApplied(ctx, key, "o"); err != nil {
			t.Fatal(err)
		}
	}
	items, err := j.AppliedWithPrefix(ctx, "message:")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, item := range items {
		keys = append(keys, item.Key)
	}
	if len(keys) != 2 || keys[0] != "message:b" || keys[1] != "message:a" {
		t.Fatalf("keys = %v, want message:b then message:a (oldest first, and no wildcard)", keys)
	}
	for _, prefix := range []string{"message%", "message_"} {
		if items, _ := j.AppliedWithPrefix(ctx, prefix); len(items) != 1 {
			t.Errorf("prefix %q matched %d keys, want only the literal one", prefix, len(items))
		}
	}
}

func TestPruneAppliedDeletesTheOldOfAPrefixOnly(t *testing.T) {
	c := &clock{now: t0}
	j, _ := open(t, journal.WithClock(c.Now))
	ctx := context.Background()
	for key, at := range map[string]time.Time{
		"message:old": t0, "message:new": t0.Add(48 * time.Hour), "launch:old": t0,
	} {
		c.now = at
		if err := j.SetApplied(ctx, key, "o"); err != nil {
			t.Fatal(err)
		}
	}
	n, err := j.PruneApplied(ctx, "message:", t0.Add(24*time.Hour))
	if err != nil || n != 1 {
		t.Fatalf("pruned %d, %v", n, err)
	}
	if _, ok, _ := j.Applied(ctx, "message:old"); ok {
		t.Error("an old message record stays")
	}
	for _, key := range []string{"message:new", "launch:old"} {
		if _, ok, _ := j.Applied(ctx, key); !ok {
			t.Errorf("%s was pruned", key)
		}
	}
	if _, err := j.PruneApplied(ctx, "  ", t0); err == nil {
		t.Error("an empty prefix would delete every item, and was accepted")
	}
}
