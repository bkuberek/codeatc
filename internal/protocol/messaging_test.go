package protocol_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// The examples of worker-protocol.md, "Messages", decode into their types with no field left over, and encode
// back to the same JSON.
func TestMessagingExamplesRoundTrip(t *testing.T) {
	t.Run("send request", func(t *testing.T) {
		req := roundTrip[protocol.SendRequest](t, "send_request.json")
		if err := req.Validate(); err != nil {
			t.Error(err)
		}
		if req.Epoch != 7 || req.From.LaneID == "" || req.To != "coordinator:ropeshift" || req.ExpiresInMs != 3_600_000 {
			t.Errorf("request = %+v", req)
		}
	})
	t.Run("send reply", func(t *testing.T) {
		reply := roundTrip[protocol.SendReply](t, "send_reply.json")
		if len(reply.Messages) != 2 || len(reply.Skipped) != 1 || !reply.Redacted || reply.Duplicate {
			t.Errorf("reply = %+v", reply)
		}
	})
	t.Run("directory", func(t *testing.T) {
		directory := roundTrip[protocol.Directory](t, "directory.json")
		if len(directory.Sessions) != 1 || !directory.Sessions[0].Self || directory.Owner != "owner" {
			t.Errorf("directory = %+v", directory)
		}
	})
}

func TestSendBodyValidateAndRefusal(t *testing.T) {
	ulid := protocol.NewULID()
	ok := protocol.SendBody{ID: ulid, To: "lane:" + ulid, Body: "hi"}
	for _, tc := range []struct {
		name   string
		mutate func(*protocol.SendBody)
		code   string // "" is a body that passes
	}{
		{"a body that passes", func(*protocol.SendBody) {}, ""},
		{"a reply with no address", func(b *protocol.SendBody) { b.To, b.ReplyTo = "", ulid }, ""},
		{"no ID", func(b *protocol.SendBody) { b.ID = "" }, ""},
		{"the largest body", func(b *protocol.SendBody) { b.Body = strings.Repeat("é", protocol.MaxMessageBody/2) }, ""},
		{"a body of 8193 bytes", func(b *protocol.SendBody) { b.Body = strings.Repeat("x", protocol.MaxMessageBody+1) }, protocol.CodeTooLarge},
		{"an empty body", func(b *protocol.SendBody) { b.Body = "" }, protocol.CodeInvalid},
		{"a body with a NUL", func(b *protocol.SendBody) { b.Body = "done \x00 here" }, protocol.CodeInvalid},
		{"a body that is not UTF-8", func(b *protocol.SendBody) { b.Body = "done \xff here" }, protocol.CodeInvalid},
		{"a body with an escape and a tab", func(b *protocol.SendBody) { b.Body = "\x1b[32mok\x1b[0m\tdone\n" }, ""},
		{"a body of white space", func(b *protocol.SendBody) { b.Body = " \n\t" }, protocol.CodeInvalid},
		{"no address and no reply", func(b *protocol.SendBody) { b.To = "" }, protocol.CodeInvalid},
		{"an address of no form", func(b *protocol.SendBody) { b.To = "every one" }, protocol.CodeInvalid},
		{"a bare handle", func(b *protocol.SendBody) { b.To = "codeatc-worker-12" }, ""},
		{"a handle address", func(b *protocol.SendBody) { b.To = "handle:codeatc-worker-12" }, ""},
		{"a handle address that is no handle", func(b *protocol.SendBody) { b.To = "handle:Worker" }, protocol.CodeInvalid},
		{"an address with no value", func(b *protocol.SendBody) { b.To = "name:" }, protocol.CodeInvalid},
		{"an address with a line break", func(b *protocol.SendBody) { b.To = "name:a\nb" }, protocol.CodeInvalid},
		{"an ID that is no ULID", func(b *protocol.SendBody) { b.ID = "x" }, protocol.CodeInvalid},
		{"a reply to no ULID", func(b *protocol.SendBody) { b.ReplyTo = "x" }, protocol.CodeInvalid},
		{"a kind that is none", func(b *protocol.SendBody) { b.Kind = "yell" }, protocol.CodeInvalid},
		{"an expiry of a second", func(b *protocol.SendBody) { b.ExpiresInMs = 1000 }, protocol.CodeInvalid},
		{"an expiry of a minute", func(b *protocol.SendBody) { b.ExpiresInMs = 60_000 }, ""},
		{"an expiry of a week", func(b *protocol.SendBody) { b.ExpiresInMs = 7 * 24 * 3_600_000 }, ""},
		{"an expiry past a week", func(b *protocol.SendBody) { b.ExpiresInMs = 7*24*3_600_000 + 1 }, protocol.CodeInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := ok
			tc.mutate(&body)
			refusal := body.Refusal()
			if tc.code == "" {
				if refusal != nil || body.Validate() != nil {
					t.Fatalf("refusal = %v, validate = %v", refusal, body.Validate())
				}
				return
			}
			if refusal == nil || refusal.Detail.Code != tc.code || refusal.Status != protocol.StatusOf(tc.code) {
				t.Fatalf("refusal = %v, want %s", refusal, tc.code)
			}
			if body.Validate() == nil {
				t.Fatal("Validate passes what Refusal refuses")
			}
		})
	}
}

func TestSendRequestValidate(t *testing.T) {
	lane := protocol.NewULID()
	body := protocol.SendBody{To: "owner", Body: "hi"}
	for _, tc := range []struct {
		name string
		req  protocol.SendRequest
		ok   bool
	}{
		{"a session", protocol.SendRequest{Epoch: 1, From: protocol.SendFrom{Kind: protocol.FromSession, LaneID: lane, Generation: 1}, SendBody: body}, true},
		{"the owner", protocol.SendRequest{Epoch: 1, From: protocol.SendFrom{Kind: protocol.FromOwner}, SendBody: body}, true},
		{"no epoch", protocol.SendRequest{From: protocol.SendFrom{Kind: protocol.FromOwner}, SendBody: body}, false},
		{"an owner with a lane", protocol.SendRequest{Epoch: 1, From: protocol.SendFrom{Kind: protocol.FromOwner, LaneID: lane}, SendBody: body}, false},
		{"a session with no lane", protocol.SendRequest{Epoch: 1, From: protocol.SendFrom{Kind: protocol.FromSession}, SendBody: body}, false},
		{"a sender that is the console", protocol.SendRequest{Epoch: 1, From: protocol.SendFrom{Kind: protocol.FromSystem}, SendBody: body}, false},
		{"a body that fails", protocol.SendRequest{Epoch: 1, From: protocol.SendFrom{Kind: protocol.FromOwner}, SendBody: protocol.SendBody{To: "owner"}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.req.Validate(); (err == nil) != tc.ok {
				t.Fatalf("Validate = %v", err)
			}
		})
	}
}

func TestMessagingErrorCodesTravelWithTheirStatuses(t *testing.T) {
	for code, status := range map[string]int{
		protocol.CodeAmbiguous: http.StatusConflict, protocol.CodeLimitReached: http.StatusTooManyRequests, protocol.CodeUndeliverable: http.StatusConflict,
	} {
		if got := protocol.StatusOf(code); got != status {
			t.Errorf("%s travels with %d, want %d", code, got, status)
		}
	}
}

// The wire shape of a send is flat: the body's fields sit beside the epoch and the sender, as the spec shows.
func TestSendRequestIsFlatOnTheWire(t *testing.T) {
	raw, err := json.Marshal(protocol.SendRequest{
		Epoch: 3, From: protocol.SendFrom{Kind: protocol.FromOwner}, SendBody: protocol.SendBody{To: "owner", Body: "hi"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(raw), `{"epoch":3,"from":{"kind":"owner"},"to":"owner","body":"hi"}`; got != want {
		t.Fatalf("encoded = %s, want %s", got, want)
	}
}
