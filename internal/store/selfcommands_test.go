package store_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

func TestSelfCommandReplacementPreservesTTLAndSurvivesStaleDrop(t *testing.T) {
	f, _, _, coord, _ := pendingFixture(t)
	c := store.SelfCommand{LaneID: coord.LaneID, Generation: coord.Generation, Command: "/compact", Text: "/compact", ActorKind: store.ActorSession, ActorID: coord.LaneID}
	first, old, err := f.QueueSelfCommand(f.ctx, c)
	if err != nil || old != nil {
		t.Fatalf("first: %+v, %+v, %v", first, old, err)
	}
	f.clock.Advance(40 * time.Minute)
	repeat, old, err := f.QueueSelfCommand(f.ctx, c)
	if err != nil || old == nil || !reflect.DeepEqual(first, repeat) {
		t.Fatalf("repeat: %+v, %+v, %v", repeat, old, err)
	}
	c.Command, c.Text = "/rename", "/rename alpha"
	next, old, err := f.QueueSelfCommand(f.ctx, c)
	if err != nil || old == nil || next.RequestedAt == first.RequestedAt {
		t.Fatalf("replacement: %+v, %+v, %v", next, old, err)
	}
	if dropped, err := f.DropSelfCommand(f.ctx, first); err != nil || dropped {
		t.Fatalf("stale drop: %v, %v", dropped, err)
	}
	rows, err := f.ListSelfCommands(f.ctx)
	if err != nil || len(rows) != 1 || !reflect.DeepEqual(rows[0], next) {
		t.Fatalf("rows: %+v, %v", rows, err)
	}
	if dropped, err := f.DropSelfCommand(f.ctx, next); err != nil || !dropped {
		t.Fatalf("current drop: %v, %v", dropped, err)
	}
	if dropped, err := f.DropSelfCommand(f.ctx, next); err != nil || dropped {
		t.Fatalf("repeat drop: %v, %v", dropped, err)
	}
}

func TestRestoreSelfCommandPreservesTTLAndNewerReplacement(t *testing.T) {
	f, _, _, coord, _ := pendingFixture(t)
	c, _, err := f.QueueSelfCommand(f.ctx, store.SelfCommand{LaneID: coord.LaneID, Generation: coord.Generation, Command: "/compact", Text: "/compact", ActorKind: store.ActorSession, ActorID: coord.LaneID})
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := f.DropSelfCommand(f.ctx, c); err != nil || !claimed {
		t.Fatalf("claim=%v %v", claimed, err)
	}
	f.clock.Advance(time.Minute)
	if err := f.RestoreSelfCommand(f.ctx, c); err != nil {
		t.Fatal(err)
	}
	rows, err := f.ListSelfCommands(f.ctx)
	if err != nil || len(rows) != 1 || !reflect.DeepEqual(rows[0], c) {
		t.Fatalf("restored=%+v %v", rows, err)
	}
	replacement := c
	replacement.Text = "/compact newer"
	next, _, err := f.QueueSelfCommand(f.ctx, replacement)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.RestoreSelfCommand(f.ctx, c); err != nil {
		t.Fatal(err)
	}
	rows, err = f.ListSelfCommands(f.ctx)
	if err != nil || len(rows) != 1 || !reflect.DeepEqual(rows[0], next) {
		t.Fatalf("replacement=%+v %v", rows, err)
	}
}
