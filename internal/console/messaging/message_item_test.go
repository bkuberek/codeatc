package messaging_test

import (
	"net/http"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/messaging"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

func TestMessageTaskDefaultsAndThreadFilters(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	p := r.project("example")
	worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: p.ID, tmux: true})
	coord := r.session(alpha, seat{name: "coordinator", role: store.RoleCoordinator, project: p.ID, tmux: true})
	for _, s := range []store.Session{worker, coord} {
		if _, _, err := r.st.ReportProgress(r.ctx(), s.LaneID, store.Progress{Item: "TASK-1", Note: "Working"}); err != nil {
			t.Fatal(err)
		}
	}
	send := func(lane, item, reply string) string {
		t.Helper()
		got, err := alpha.as(lane, protocol.SendBody{To: "owner", Body: "Task update", Item: item, ReplyTo: reply})
		if err != nil {
			t.Fatal(err)
		}
		return got.Messages[0].ID
	}
	root := send(worker.LaneID, "", "")
	explicit := send(worker.LaneID, "TASK-2", "")
	unlinked := send(coord.LaneID, "", "")
	named := send(coord.LaneID, "TASK-1", "")
	var ownerReply protocol.SendReply
	r.owner.send(http.MethodPost, protocol.PathOwnerMessages, protocol.SendBody{ReplyTo: root, Body: "Please continue"}).json(t, &ownerReply)
	reply := send(worker.LaneID, "TASK-2", ownerReply.Messages[0].ID)
	for id, want := range map[string]string{root: "TASK-1", explicit: "TASK-2", unlinked: "", named: "TASK-1", reply: "TASK-2"} {
		m := r.stored(id)
		got := ""
		if m.Item != nil {
			got = *m.Item
		}
		if got != want {
			t.Errorf("item=%q, want %q", got, want)
		}
	}
	for _, path := range []string{protocol.PathInbox, protocol.PathThreads} {
		got := r.owner.get(path + "?project=example&item=TASK-1")
		if got.StatusCode != http.StatusOK {
			t.Fatalf("filter: %d %s", got.StatusCode, got.Body)
		}
		var out struct {
			Messages []messaging.MessageView `json:"messages"`
			Threads  []messaging.ThreadView  `json:"threads"`
		}
		got.json(t, &out)
		if path == protocol.PathThreads {
			if len(out.Threads) != 2 {
				t.Fatalf("threads=%+v", out.Threads)
			}
		} else if len(out.Messages) != 3 {
			t.Fatalf("messages=%+v", out.Messages)
		}
	}
	if got := r.owner.get(protocol.PathInbox + "?item=%0A"); got.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid item: %d", got.StatusCode)
	}
	// A retry keeps its original item even after progress changes.
	body := protocol.SendBody{ID: protocol.NewULID(), To: "owner", Body: "Retry", Item: "TASK-1"}
	first, err := alpha.as(worker.LaneID, body)
	if err != nil {
		t.Fatal(err)
	}
	body.Item = "TASK-2"
	again, err := alpha.as(worker.LaneID, body)
	if err != nil || !again.Duplicate {
		t.Fatalf("retry: %+v %v", again, err)
	}
	if m := r.stored(first.Messages[0].ID); m.Item == nil || *m.Item != "TASK-1" {
		t.Fatal("retry changed item")
	}
}

func TestReviewProgressProjectSwitch(t *testing.T) {
	for _, change := range []string{"project", "task", "generation"} {
		t.Run(change, func(t *testing.T) {
			r := newRig(t)
			alpha := r.machine("alpha")
			a, b := r.project("example-a"), r.project("example-b")
			worker := r.session(alpha, seat{name: "worker", role: store.RoleWorker, project: a.ID, tmux: true})
			report := func() {
				t.Helper()
				if _, _, err := r.st.ReportProgress(r.ctx(), worker.LaneID, store.Progress{Item: "TASK-1", Note: "Working"}); err != nil {
					t.Fatal(err)
				}
			}
			report()
			var err error
			switch change {
			case "project":
				_, err = r.st.UpdateSession(r.ctx(), worker.LaneID, store.SessionUpdate{ProjectID: &b.ID})
			case "task":
				item := "TASK-2"
				_, err = r.st.UpdateSession(r.ctx(), worker.LaneID, store.SessionUpdate{IssueRef: &item})
			case "generation":
				_, err = r.st.StartGeneration(r.ctx(), worker.LaneID, store.GenerationStart{Reason: store.StartResume})
			}
			if err != nil {
				t.Fatal(err)
			}
			send := func() store.Message {
				t.Helper()
				got, err := alpha.as(worker.LaneID, protocol.SendBody{To: "owner", Body: "Task update"})
				if err != nil {
					t.Fatal(err)
				}
				return r.stored(got.Messages[0].ID)
			}
			if m := send(); m.Item != nil {
				t.Fatalf("stale progress attached after %s change: %s", change, *m.Item)
			}
			report()
			if m := send(); m.Item == nil || *m.Item != "TASK-1" {
				t.Fatal("fresh progress was not linked")
			}
		})
	}
}

func TestReviewCrossProjectItemFilter(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	a, b := r.project("example-a"), r.project("example-b")
	sender := r.session(alpha, seat{name: "sender", role: store.RoleWorker, project: a.ID, tmux: true})
	recipient := r.session(alpha, seat{name: "recipient", role: store.RoleWorker, project: b.ID, tmux: true})
	if _, _, err := r.st.ReportProgress(r.ctx(), sender.LaneID, store.Progress{Item: "TASK-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := alpha.as(sender.LaneID, protocol.SendBody{To: "lane:" + recipient.LaneID, Body: "A task"}); err != nil {
		t.Fatal(err)
	}
	if _, err := alpha.as(recipient.LaneID, protocol.SendBody{To: "owner", Body: "B task", Item: "TASK-1"}); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"example-a", "example-b"} {
		var out struct{ Threads []messaging.ThreadView }
		r.owner.get(protocol.PathThreads+"?project="+slug+"&item=TASK-1").json(t, &out)
		if len(out.Threads) != 1 || out.Threads[0].Root.Project != slug {
			t.Fatalf("%s threads: %+v", slug, out.Threads)
		}
	}
}

func TestReviewHistoricalProjectBinding(t *testing.T) {
	r := newRig(t)
	alpha := r.machine("alpha")
	a, b := r.project("example-a"), r.project("example-b")
	sender := r.session(alpha, seat{name: "sender", role: store.RoleWorker, project: a.ID, tmux: true})
	if _, err := alpha.as(sender.LaneID, protocol.SendBody{To: "owner", Body: "Historical task", Item: "TASK-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.UpdateSession(r.ctx(), sender.LaneID, store.SessionUpdate{ProjectID: &b.ID}); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"example-a", "example-b"} {
		var out struct{ Messages []messaging.MessageView }
		r.owner.get(protocol.PathInbox+"?project="+slug+"&item=TASK-1").json(t, &out)
		want := 0
		if slug == "example-a" {
			want = 1
		}
		if len(out.Messages) != want {
			t.Errorf("%s historical messages=%+v", slug, out.Messages)
		}
		for _, m := range out.Messages {
			if m.Project != "example-a" {
				t.Errorf("historical chip moved: %+v", m)
			}
		}
	}
}
