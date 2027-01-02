package work_test

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestQueuedSummaryReadsStopWhenDisabledOrDisconnected(t *testing.T) {
	for _, transition := range []string{"disabled", "disconnected"} {
		t.Run(transition, func(t *testing.T) {
			finished := make(chan struct{}, 2)
			var started atomic.Int32
			r := newRig(t, work.WithSummaryRefreshObserver(func() { started.Add(1) }, func() { finished <- struct{}{} }))
			m := r.machine("alpha", protocol.FeatureWork)
			for i := range 5 {
				slug := fmt.Sprintf("project-%d", i)
				status, body := r.do(http.MethodPost, "/v1/projects", map[string]any{"slug": slug, "name": slug, "tracker_kind": "files", "tracker_ref": "odd/tasks/*.md", "tracker_machine": m.id, "repositories": []map[string]any{{"repo_url": "git@github.com:example/" + slug + ".git"}}})
				if status != http.StatusCreated {
					t.Fatalf("create = %d %s", status, body)
				}
				status, body = r.do(http.MethodPut, "/v1/projects/"+slug+"/repositories/"+slug+"/checkouts/"+m.id, map[string]string{"path": t.TempDir()})
				if status != http.StatusOK {
					t.Fatalf("checkout = %d %s", status, body)
				}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			resp := r.request(ctx, http.MethodGet, "/v1/events/stream", nil)
			defer resp.Body.Close()
			eventually(t, "four occupied summary slots", func() bool { return len(m.workRelays()) == 4 })
			if transition == "disabled" {
				status, body := r.do(http.MethodPatch, "/v1/settings", map[string]any{"work_summaries_auto_refresh": false})
				if status != http.StatusOK {
					t.Fatalf("disable = %d %s", status, body)
				}
			} else {
				cancel()
				_ = resp.Body.Close()
				eventually(t, "no browsers", func() bool { return !r.con.Hub().HasBrowsers() })
			}
			// Start every occupied reader before waiting, so later relays do not
			// expire while an earlier reader finishes. A dropped fifth target
			// leaves no pending relay after the batch completion barrier.
			served := make([]<-chan struct{}, 0, 4)
			for range 4 {
				served = append(served, m.serve(t.Context()))
			}
			for _, done := range served {
				<-done
			}
			eventually(t, "completed summary batch", func() bool {
				select {
				case <-finished:
					return true
				default:
					return false
				}
			})
			if relays := m.workRelays(); len(relays) != 0 {
				t.Fatalf("queued read started after %s: %+v", transition, relays)
			}
			if n := started.Load(); n != 4 {
				t.Fatalf("scheduled reads after %s = %d, want 4", transition, n)
			}
			// Explicit refresh is still admitted with no browser or a disabled setting.
			status, body := r.do(http.MethodPost, "/v1/work/summaries/refresh", nil)
			if status != http.StatusAccepted {
				t.Fatalf("explicit refresh = %d %s", status, body)
			}
			eventually(t, "explicit refresh relay", func() bool { return len(m.workRelays()) > 0 })
		})
	}
}

func TestScheduledSummarySharesLiveWorkReader(t *testing.T) {
	finished := make(chan struct{}, 1)
	var started atomic.Int32
	r := newRig(t, work.WithSummaryRefreshObserver(func() { started.Add(1) }, func() { close(finished) }))
	m := r.machine("alpha", protocol.FeatureWork)
	root := t.TempDir()
	write(t, filepath.Join(root, "odd/tasks/A.md"), "# A Example\n")
	p := r.project(m, root)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	views := r.views(ctx, p.ID)
	served := m.serve(ctx)
	until(t, views, "live tracker snapshot", func(v work.View) bool { return len(v.Items) == 1 })
	resp := r.request(ctx, http.MethodGet, "/v1/events/stream", nil)
	defer resp.Body.Close()
	select {
	case <-finished:
	case <-t.Context().Done():
		t.Fatal("batch did not finish")
	}
	if n := started.Load(); n != 0 {
		t.Fatalf("scheduled reads beside live reader = %d", n)
	}
	if relays := m.workRelays(); len(relays) != 0 {
		t.Fatalf("scheduled read beside live reader: %+v", relays)
	}
	select {
	case <-served:
		t.Fatal("live reader was stopped")
	default:
	}
}

func TestLiveWorkPreemptsScheduledSummary(t *testing.T) {
	finished := make(chan struct{}, 1)
	r := newRig(t, work.WithSummaryRefreshObserver(nil, func() { close(finished) }))
	m := r.machine("alpha", protocol.FeatureWork)
	root := t.TempDir()
	write(t, filepath.Join(root, "odd/tasks/A.md"), "# A Example\n")
	p := r.project(m, root)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	resp := r.request(ctx, http.MethodGet, "/v1/events/stream", nil)
	defer resp.Body.Close()
	eventually(t, "scheduled relay", func() bool { return len(m.workRelays()) == 1 })
	scheduled := m.workRelays()[0]
	conn, err := m.client.DialRelay(ctx, m.epoch, scheduled.RelayID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	closed := make(chan error, 1)
	go func() { _, _, err := conn.Read(ctx); closed <- err }()
	// Keep the scheduled reader connected without answering, then open Work.
	views := r.views(ctx, p.ID)
	served := m.serve(ctx)
	until(t, views, "live tracker snapshot", func(v work.View) bool { return len(v.Items) == 1 })
	eventually(t, "preempted summary batch", func() bool {
		select {
		case <-finished:
			return true
		default:
			return false
		}
	})
	if err := <-closed; err == nil {
		t.Fatal("scheduled relay stayed open")
	}
	select {
	case <-served:
		t.Fatal("live reader stopped")
	default:
	}
}
