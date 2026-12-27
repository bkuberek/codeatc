package messaging_test

import (
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Every transaction of the store holds its events lock, so the broadcasts that arrive together are decided one after
// another: the retry check and the rate each see what the earlier ones stored.

// together runs the functions at the same moment: each is ready before any starts.
func together(fns ...func()) {
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	ready.Add(len(fns))
	done.Add(len(fns))
	for _, fn := range fns {
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			fn()
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
}

// Tries of one broadcast with the same id that arrive together store it once: one answers 201 and the rest 200 with
// the stored rows.
func TestBroadcastsWithOneIDSentAtOnceStoreOnce(t *testing.T) {
	r := newRig(t)
	r.fleet()
	sel := protocol.BroadcastSelect{Role: "workers", Project: "demo"}
	req := confirmed(sel, r.mustPreview(sel), "once")

	const tries = 8
	got := make([]reply, tries)
	errs := make([]error, tries)
	fns := make([]func(), tries)
	for i := range fns {
		fns[i] = func() { got[i], errs[i] = r.owner.do(http.MethodPost, protocol.PathBroadcasts, req) }
	}
	together(fns...)

	var created, duplicates []protocol.BroadcastReply
	for i, g := range got {
		if errs[i] != nil {
			t.Fatalf("try %d: %v", i, errs[i])
		}
		var out protocol.BroadcastReply
		g.json(t, &out)
		switch {
		case g.StatusCode == http.StatusCreated && !out.Duplicate:
			created = append(created, out)
		case g.StatusCode == http.StatusOK && out.Duplicate:
			duplicates = append(duplicates, out)
		default:
			t.Fatalf("try %d = %d %s", i, g.StatusCode, g.Body)
		}
	}
	if len(created) != 1 || len(duplicates) != tries-1 {
		t.Fatalf("%d of %d tries created the broadcast and %d were duplicates", len(created), tries, len(duplicates))
	}
	for _, dup := range duplicates {
		if dup.BroadcastID != req.ID || !slices.Equal(dup.Messages, created[0].Messages) {
			t.Errorf("duplicate = %+v, created = %+v", dup, created[0])
		}
	}
	if n := len(r.rows(req.ID)); n != len(req.Recipients) {
		t.Errorf("%d rows for %d recipients", n, len(req.Recipients))
	}
	if n := len(r.eventsOf(protocol.EventMessageBroadcastSent)); n != 1 {
		t.Errorf("broadcast events = %d", n)
	}
	if rate := r.mustPreview(sel).Rate; rate.Used != 1 {
		t.Errorf("rate = %+v", rate)
	}
}

// Broadcasts that arrive together for the last slot of the hour are decided one by one: exactly one is stored and
// the others are limit_reached, whether they come through the browser's route or from a shell as project messages.
func TestBroadcastsRacingForTheLastRateSlotStoreExactlyOne(t *testing.T) {
	last := protocol.MaxBroadcastsPerWindow - 1
	for _, tc := range []struct {
		name           string
		browser, shell int
	}{
		{"two from the browser", 2, 0},
		{"the browser and a shell", 1, 1},
		{"several of each", 4, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			f := r.fleet()
			sel := protocol.BroadcastSelect{Lanes: []string{f.by["own"].LaneID}}
			preview := r.mustPreview(sel)
			for i := range last {
				r.clock.Advance(10 * time.Second)
				if got := r.post(confirmed(sel, preview, fmt.Sprintf("ping %d", i))); got.StatusCode != http.StatusCreated {
					t.Fatalf("broadcast %d = %d %s", i, got.StatusCode, got.Body)
				}
			}
			if rate := r.mustPreview(sel).Rate; rate.Used != last {
				t.Fatalf("rate = %+v", rate)
			}

			var fns []func()
			stored := make([]bool, tc.browser+tc.shell)
			limited := make([]bool, len(stored))
			for i := range tc.browser {
				req := confirmed(sel, preview, fmt.Sprintf("browser %d", i))
				fns = append(fns, func() {
					got, err := r.owner.do(http.MethodPost, protocol.PathBroadcasts, req)
					stored[i] = err == nil && got.StatusCode == http.StatusCreated
					limited[i] = err == nil && got.StatusCode == http.StatusTooManyRequests && got.code() == protocol.CodeLimitReached
				})
			}
			for i := range tc.shell {
				at := tc.browser + i
				body := to("project:demo", fmt.Sprintf("shell %d", i))
				fns = append(fns, func() {
					_, err := f.alpha.asOwner(body)
					stored[at] = err == nil
					limited[at] = protocol.IsCode(err, protocol.CodeLimitReached)
				})
			}
			together(fns...)

			ok, refused := 0, 0
			for i := range stored {
				switch {
				case stored[i]:
					ok++
				case limited[i]:
					refused++
				default:
					t.Errorf("attempt %d was neither stored nor limit_reached", i)
				}
			}
			if ok != 1 || refused != len(stored)-1 {
				t.Fatalf("%d stored and %d refused of %d attempts for one slot", ok, refused, len(stored))
			}
			if n := len(r.eventsOf(protocol.EventMessageBroadcastSent)); n != protocol.MaxBroadcastsPerWindow {
				t.Errorf("broadcast events = %d, want %d", n, protocol.MaxBroadcastsPerWindow)
			}
			if rate := r.mustPreview(sel).Rate; rate.Used != rate.Max {
				t.Errorf("rate = %+v", rate)
			}
		})
	}
}
