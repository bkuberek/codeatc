package store_test

import (
	"errors"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

// notices_in_inbox is on with no row and takes only a boolean; while it is off the inbox's badge leaves the console's
// notices out, and they stay unread in the store (messaging.md, "Owner inbox").
func TestNoticesInInboxLeavesNoticesOutOfTheBadge(t *testing.T) {
	f := newFixture(t)
	if s, err := f.GetSettings(f.ctx); err != nil || !s.NoticesInInbox {
		t.Fatalf("default = %+v, %v; want on", s, err)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingNoticesInInbox: "no"}, owner, nil); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("a string = %v, want invalid", err)
	}
	send := func(kind, from, body string) {
		t.Helper()
		seq, err := f.NextSenderSeq(f.ctx, kind, from)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.CreateMessage(f.ctx, store.NewMessage{FromKind: kind, FromID: from, SenderSeq: seq, Kind: store.MsgNotice, Address: "owner", Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	send(store.FromSystem, store.SystemActor.ID, "A worker ended without a stop request.")
	send(store.FromSystem, store.SystemActor.ID, "A queued launch expired.")
	send(store.FromOwner, "owner", "A note to self.")
	count := func(want int) {
		t.Helper()
		if n, err := f.CountInboxBadge(f.ctx); err != nil || n != want {
			t.Fatalf("badge = %d, %v; want %d", n, err, want)
		}
	}
	count(3)
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingNoticesInInbox: false}, owner, nil); err != nil {
		t.Fatal(err)
	}
	count(1)
	if n, err := f.CountInboxUnread(f.ctx); err != nil || n != 3 {
		t.Fatalf("unread in the store = %d, %v; the hidden notices stay unread", n, err)
	}
	if _, err := f.ChangeSettings(f.ctx, map[string]any{store.SettingNoticesInInbox: nil}, owner, nil); err != nil {
		t.Fatal(err)
	}
	count(3)
}
