package notifications

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/bkuberek/codeatc/internal/store"
	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// TestAnAlertAnswersOnlyOneApprovalOrApproveDenyRequest proves which Web Push alerts carry what their Approve and Deny
// buttons answer (notifications.md, "Answering from an alert"): one pending approval, or one request of kind approval
// whose two options map to approve and deny, on Web Push, not private, while the setting is on. Nothing else does.
func TestAnAlertAnswersOnlyOneApprovalOrApproveDenyRequest(t *testing.T) {
	push := store.NotificationDestination{Provider: "webpush"}
	approval := store.NotificationJob{Kind: "approval", SourceID: "01JAPPROVAL0000000000000000"}
	request := store.NotificationJob{Kind: "request", SourceID: "01JREQUEST00000000000000000"}
	yesNo := &store.Request{Kind: "approval", Options: []string{"Yes", "No"}}
	for _, c := range []struct {
		name    string
		d       store.NotificationDestination
		active  []store.NotificationJob
		on      bool
		request *store.Request
		want    *pushAnswer
	}{
		{"an approval", push, []store.NotificationJob{approval}, true, nil, &pushAnswer{Kind: "approval", ID: approval.SourceID}},
		{"an approve-or-deny request", push, []store.NotificationJob{request}, true, yesNo, &pushAnswer{Kind: "request", ID: request.SourceID}},
		{"deny first", push, []store.NotificationJob{request}, true, &store.Request{Kind: "approval", Options: []string{"Decline", "Go ahead"}}, &pushAnswer{Kind: "request", ID: request.SourceID}},
		{"the setting off", push, []store.NotificationJob{approval}, false, nil, nil},
		{"a private alert", store.NotificationDestination{Provider: "webpush", Private: true}, []store.NotificationJob{approval}, true, nil, nil},
		{"another provider", store.NotificationDestination{Provider: "ntfy"}, []store.NotificationJob{approval}, true, nil, nil},
		{"a batch", push, []store.NotificationJob{approval, approval}, true, nil, nil},
		{"a message", push, []store.NotificationJob{{Kind: "message", SourceID: "01JMESSAGE00000000000000000"}}, true, nil, nil},
		{"a decision", push, []store.NotificationJob{request}, true, &store.Request{Kind: "decision", Options: []string{"Yes", "No"}}, nil},
		{"three options", push, []store.NotificationJob{request}, true, &store.Request{Kind: "approval", Options: []string{"Yes", "No", "Later"}}, nil},
		{"two approving options", push, []store.NotificationJob{request}, true, &store.Request{Kind: "approval", Options: []string{"Yes", "OK"}}, nil},
		{"labels that only start like one", push, []store.NotificationJob{request}, true, &store.Request{Kind: "approval", Options: []string{"Yes, but later", "No"}}, nil},
		{"a request without its row", push, []store.NotificationJob{request}, true, nil, nil},
	} {
		got := answerOf(c.d, c.active, c.on, c.request)
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%s: answerOf = %+v, want %+v", c.name, got, c.want)
		}
	}
	raw, _ := json.Marshal(envelope{ID: "alpha", Body: "Done"})
	if strings.Contains(string(raw), "answer") {
		t.Fatalf("an envelope without an answer has one: %s", raw)
	}
}

// TestDispatchPutsTheAnswerOnAWebPushAlert proves that dispatch sends an approval's kind and ID on the Web Push payload,
// never a label, and none once the owner turns notification_actions off.
func TestDispatchPutsTheAnswerOnAWebPushAlert(t *testing.T) {
	clock := storetest.NewClock(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
	st := storetest.New(t, store.WithClock(clock.Now))
	ctx := t.Context()
	v, err := openVault(t.TempDir(), false)
	must(t, err)
	var sent []envelope
	m := &Module{st: st, v: v, now: clock.Now, sent: func(_ store.NotificationDestination, p envelope) sendResult {
		sent = append(sent, p)
		return sendResult{Status: 201}
	}}
	must(t, m.loadKeys(ctx))
	raw, _ := json.Marshal(credentials{Subscription: &webpush.Subscription{Endpoint: "https://fcm.googleapis.com/fcm/send/example", Keys: webpush.Keys{P256dh: "key", Auth: "auth"}}})
	id := st.NewID()
	secret, err := v.seal(id, "webpush", raw)
	must(t, err)
	must(t, st.SaveNotificationDestination(ctx, store.NotificationDestination{ID: id, Provider: "webpush", Label: "Example phone", Enabled: true, Primary: true, Secret: secret}, true, store.SystemActor))
	p, err := st.CreateProject(ctx, store.NewProject{Slug: "example", Name: "Example", Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo.git"}}}, "owner")
	must(t, err)
	pending := func(launch string, seq int64) store.Approval {
		a, created, err := st.CreateApproval(ctx, store.NewApproval{ProjectID: p.ID, LaunchID: launch, Request: json.RawMessage(`{"name":"prototype","machine_name":"alpha","prompt":"private instructions"}`)})
		if err != nil || !created {
			t.Fatal("create approval", err)
		}
		_, _, err = st.CreateMessage(ctx, store.NewMessage{ID: a.ID, Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: seq, Kind: store.MsgInstruction, Body: "Pending launch"})
		must(t, err)
		return a
	}
	first := pending("example-launch-1", 1)
	clock.Advance(15 * time.Second)
	must(t, m.dispatch(ctx))
	if len(sent) != 1 || sent[0].Answer == nil || *sent[0].Answer != (pushAnswer{Kind: "approval", ID: first.ID}) {
		t.Fatalf("sent = %+v; want the approval's answer", sent)
	}
	if sent[0].Body != "example · coordinator · approval · Launch prototype for example on alpha is waiting for approval" {
		t.Fatalf("launch alert = %q", sent[0].Body)
	}
	body, _ := json.Marshal(sent[0])
	if !strings.Contains(string(body), `"answer":{"kind":"approval","id":"`+first.ID+`"}`) {
		t.Fatalf("payload %s; want answer with the kind and the ID only", body)
	}

	_, err = st.ChangeSettings(ctx, map[string]any{store.SettingNotificationActions: false}, "owner", nil)
	must(t, err)
	pending("example-launch-2", 2)
	clock.Advance(2 * time.Minute)
	must(t, m.dispatch(ctx))
	if len(sent) != 2 || sent[1].Answer != nil {
		t.Fatalf("sent with the setting off = %+v; want no answer", sent)
	}
	// The same detailed launch stays completely private when the destination requests Private alert.
	d, err := st.NotificationDestination(ctx, id)
	must(t, err)
	d.Private = true
	must(t, st.SaveNotificationDestination(ctx, d, true, store.SystemActor))
	pending("example-launch-3", 3)
	clock.Advance(2 * time.Minute)
	must(t, m.dispatch(ctx))
	if len(sent) != 3 {
		t.Fatalf("sent %d alerts; want 3", len(sent))
	}
	private := sent[2]
	if private.Body != "A message is waiting in CodeATC" || private.Kind != "" || private.Project != "" || private.Sender != "" || private.Answer != nil {
		t.Fatalf("private alert exposed launch metadata: %+v", private)
	}
}

// Hiding a copy during collection or the first upgrade sweep is not owner attention.
func TestHidingApprovalCopiesStillDispatchesThePendingPush(t *testing.T) {
	for _, upgrade := range []bool{false, true} {
		name := "setting off"
		if upgrade {
			name = "upgrade sweep"
		}
		t.Run(name, func(t *testing.T) {
			clock := storetest.NewClock(time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC))
			st := storetest.New(t, store.WithClock(clock.Now))
			ctx := t.Context()
			v, err := openVault(t.TempDir(), false)
			must(t, err)
			var sent []envelope
			m := &Module{st: st, v: v, now: clock.Now, sent: func(_ store.NotificationDestination, p envelope) sendResult {
				sent = append(sent, p)
				return sendResult{Status: 201}
			}}
			must(t, m.loadKeys(ctx))
			raw, _ := json.Marshal(credentials{Subscription: &webpush.Subscription{Endpoint: "https://fcm.googleapis.com/fcm/send/example", Keys: webpush.Keys{P256dh: "key", Auth: "auth"}}})
			id := st.NewID()
			secret, err := v.seal(id, "webpush", raw)
			must(t, err)
			must(t, st.SaveNotificationDestination(ctx, store.NotificationDestination{ID: id, Provider: "webpush", Label: "Example phone", Enabled: true, Primary: true, Secret: secret}, true, store.SystemActor))
			p, err := st.CreateProject(ctx, store.NewProject{Slug: "example", Name: "Example", Repositories: []store.NewRepository{{Slug: "repo", RepoURL: "https://github.com/example/repo.git"}}}, "owner")
			must(t, err)
			if !upgrade {
				_, err = st.ChangeSettings(ctx, map[string]any{store.SettingApprovalsInInbox: true}, "owner", nil)
				must(t, err)
			}
			a, _, err := st.CreateApproval(ctx, store.NewApproval{ProjectID: p.ID, LaunchID: "example-launch", Request: json.RawMessage(`{"machine_name":"alpha"}`)})
			must(t, err)
			_, _, err = st.CreateMessage(ctx, store.NewMessage{ID: a.ID, Address: "owner", FromKind: store.FromSession, FromID: "alpha", SenderSeq: 1, Kind: store.MsgInstruction, Body: "Pending launch"})
			must(t, err)
			clock.Advance(5 * time.Second)
			if !upgrade {
				_, err = st.ChangeSettings(ctx, map[string]any{store.SettingApprovalsInInbox: false}, "owner", nil)
				must(t, err)
			}
			n, err := st.HideApprovalCopies(ctx)
			must(t, err)
			if n != 1 {
				t.Fatalf("hidden = %d", n)
			}
			must(t, m.dispatch(ctx))
			if len(sent) != 0 {
				t.Fatal("push sent before collection ended")
			}
			clock.Advance(10 * time.Second)
			must(t, m.dispatch(ctx))
			if len(sent) != 1 || sent[0].Kind != "approval" || sent[0].Answer == nil || sent[0].Answer.ID != a.ID {
				t.Fatalf("pending push = %+v", sent)
			}
		})
	}
}
