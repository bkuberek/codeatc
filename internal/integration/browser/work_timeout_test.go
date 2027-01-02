//go:build browser

package browser

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"

	"github.com/bkuberek/codeatc/internal/console/work"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestWorkShowsASilentTrackersFailure(t *testing.T) {
	path := chromium(t)
	timers := make(chan func(), 8)
	w := newWorkWorldWithOptions(t, []work.Option{work.WithFirstAnswerTimer(func(_ time.Duration, expire func()) func() {
		timers <- expire
		return func() {}
	})})
	w.seed(t.TempDir())
	cookie := w.signIn()
	p := (&terminalWorld{world: w.world}).openTerminalPage(t, path, "desk", "light", &network.Cookie{Name: cookie.Name, Value: cookie.Value})
	p.prefix = "work-silent-tracker"
	p.navigate(w.base + "/#/projects/" + w.project.ID + "/work")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var item protocol.RelayItem
	// Poll the requested state, just as the disposable work daemon does, without supplying a tracker snapshot.
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for item.RelayID == "" {
		desired, err := w.client.Desired(ctx, w.machine.Epoch, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, candidate := range desired.Relays {
			if candidate.Kind == protocol.RelayWork && candidate.Work != nil && !candidate.Work.Once {
				item = candidate
				break
			}
		}
		if item.RelayID != "" {
			break
		}
		select {
		case <-poll.C:
		case <-deadline.C:
			t.Fatal("the page requested no work relay")
		}
	}
	conn, err := w.client.DialRelay(ctx, w.machine.Epoch, item.RelayID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	done := make(chan struct{})
	go func() { defer close(done); _, _, _ = conn.Read(ctx) }()
	defer func() { cancel(); <-done }()
	select {
	case expire := <-timers:
		expire()
	case <-deadline.C:
		t.Fatal("the relay did not start its first-answer timer")
	}
	p.waitFor(`document.querySelector('.work-error[role="alert"]')?.textContent.includes("alpha did not send the tracker's first answer in time")`)
	if text := p.read(`document.body.innerText`); strings.Contains(text, "Reading the tracker…") {
		t.Fatal("the failed tracker still says it is reading")
	}
	p.shoot("failed")
}
