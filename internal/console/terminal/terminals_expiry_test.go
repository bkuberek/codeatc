package terminal

import (
	"context"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bkuberek/codeatc/internal/store"
)

type countingExpiry struct {
	reads   int
	expired chan string
}

func (s *countingExpiry) Now() time.Time { return time.Now() }

func (s *countingExpiry) PendingTerminals(context.Context) ([]store.Terminal, error) {
	s.reads++
	return []store.Terminal{{ID: "startup", ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}}, nil
}

func (s *countingExpiry) ExpireTerminal(_ context.Context, t store.Terminal) (bool, error) {
	s.expired <- t.ID
	return true, nil
}

func TestTerminalTimers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		st := &countingExpiry{expired: make(chan string, 4)}
		opens := make(chan store.Terminal)
		pokes := 0
		go runExpiry(ctx, st, opens, slog.Default(), func() { pokes++ })
		opens <- store.Terminal{ID: "new", ExpiresAt: time.Now().Add(2 * time.Minute).UnixMilli()}
		time.Sleep(59 * time.Second)
		synctest.Wait()
		if st.reads != 1 || len(st.expired) != 0 {
			t.Fatal("queried while waiting")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if len(st.expired) != 1 || <-st.expired != "startup" || pokes != 1 {
			t.Fatal("missed startup expiry")
		}
		cancel()
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if len(st.expired) != 0 || st.reads != 1 {
			t.Fatal("queried after shutdown")
		}
	})
}
