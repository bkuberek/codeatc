package delivery_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon/delivery"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// The wrapper is the text of messaging.md, "What the recipient sees", with the IDs written in full.
func TestWrap(t *testing.T) {
	const id, thread = "01JF4000000000000000000001", "01JF3000000000000000000002"
	for _, tc := range []struct {
		name string
		item protocol.MessageItem
		want string
	}{
		{
			"a coordinator's instruction",
			protocol.MessageItem{
				ID: id, ThreadID: thread, Kind: protocol.MessageInstruction, Body: "Review PR 12.\nSecond line.",
				From: protocol.MessageSender{Kind: protocol.FromSession, ID: "lane1", Address: "coordinator:ropeshift", Provider: "codex", Machine: "alpha"},
			},
			"[atc message " + id + " from coordinator:ropeshift (Codex on alpha) · kind instruction · thread " + thread + "]\n" +
				"Reply with: atc send --reply " + id + " \"<text>\"  (or the atc_send tool with reply_to)\n\n" +
				"Review PR 12.\nSecond line.",
		},
		{
			"a Claude Code session",
			protocol.MessageItem{
				ID: id, ThreadID: id, Kind: protocol.MessageAnswer, Body: "done",
				From: protocol.MessageSender{Kind: protocol.FromSession, ID: "lane1", Address: "name:infra-setup@gamma", Provider: "claude", Machine: "gamma"},
			},
			"[atc message " + id + " from name:infra-setup@gamma (Claude Code on gamma) · kind answer · thread " + id + "]\n" +
				"Reply with: atc send --reply " + id + " \"<text>\"  (or the atc_send tool with reply_to)\n\ndone",
		},
		{
			"a sender that is known by its lane only, and no thread",
			protocol.MessageItem{
				ID: id, Kind: protocol.MessageNotice, Body: "fyi",
				From: protocol.MessageSender{Kind: protocol.FromSession, ID: "01JFLANE"},
			},
			"[atc message " + id + " from lane:01JFLANE · kind notice · thread " + id + "]\n" +
				"Reply with: atc send --reply " + id + " \"<text>\"  (or the atc_send tool with reply_to)\n\nfyi",
		},
		{
			"only the provider, or only the machine",
			protocol.MessageItem{ID: id, Kind: protocol.MessageNotice, Body: "x", From: protocol.MessageSender{Kind: protocol.FromSession, ID: "l", Address: "lane:l", Provider: "claude"}},
			"[atc message " + id + " from lane:l (Claude Code) · kind notice · thread " + id + "]\n" +
				"Reply with: atc send --reply " + id + " \"<text>\"  (or the atc_send tool with reply_to)\n\nx",
		},
		{
			"the owner",
			protocol.MessageItem{ID: id, Kind: protocol.MessageInstruction, Body: "stop", From: protocol.MessageSender{Kind: protocol.FromOwner, ID: "o"}},
			"[atc message " + id + " from owner · kind instruction · thread " + id + "]\n" +
				"Reply with: atc send --reply " + id + " \"<text>\"  (or the atc_send tool with reply_to)\n\nstop",
		},
		{
			"the owner's schedule names itself",
			protocol.MessageItem{ID: id, Kind: protocol.MessageInstruction, Body: "Review today's pull requests.", Schedule: "nightly-review",
				From: protocol.MessageSender{Kind: protocol.FromOwner, ID: "o"}},
			"[atc message " + id + " from owner (schedule nightly-review) · kind instruction · thread " + id + "]\n" +
				"Reply with: atc send --reply " + id + " \"<text>\"  (or the atc_send tool with reply_to)\n\nReview today's pull requests.",
		},
		{
			"a schedule name on a message that is not the owner's is not shown",
			protocol.MessageItem{ID: id, Kind: protocol.MessageNotice, Body: "x", Schedule: "nightly-review",
				From: protocol.MessageSender{Kind: protocol.FromSystem, ID: "console"}},
			"[atc message " + id + " from the console · kind notice · thread " + id + "]\n" +
				"Reply with: atc send --reply " + id + " \"<text>\"  (or the atc_send tool with reply_to)\n\nx",
		},
		{
			"the console",
			protocol.MessageItem{ID: id, Kind: protocol.MessageNotice, Body: "stop at a clean point", From: protocol.MessageSender{Kind: protocol.FromSystem, ID: "console"}},
			"[atc message " + id + " from the console · kind notice · thread " + id + "]\n" +
				"Reply with: atc send --reply " + id + " \"<text>\"  (or the atc_send tool with reply_to)\n\nstop at a clean point",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := delivery.Wrap(tc.item); got != tc.want {
				t.Errorf("Wrap =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

// The first line of the wrapper holds the whole ID: the delivery finds the message by it in the session's files.
func TestTheWrapperHoldsTheIDInFull(t *testing.T) {
	item := protocol.MessageItem{ID: protocol.NewULID(), Kind: protocol.MessageNotice, Body: "x", From: protocol.MessageSender{Kind: protocol.FromOwner}}
	text := delivery.Wrap(item)
	if !strings.Contains(text, item.ID) {
		t.Fatalf("the wrapper lacks the ID:\n%s", text)
	}
}
