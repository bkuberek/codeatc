package link_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/protocol/link"
)

func TestBackoffDoublesFromOneSecondToSixtyAndResets(t *testing.T) {
	b := link.Backoff{Float: func() float64 { return 0.5 }} // jitter factor 1.0
	var waits []time.Duration
	for range 9 {
		waits = append(waits, b.Next())
	}
	want := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60, 60}
	for i, w := range want {
		if waits[i] != w*time.Second {
			t.Errorf("wait %d is %s, want %s", i, waits[i], w*time.Second)
		}
	}
	if b.Failures() != 9 {
		t.Errorf("failures %d", b.Failures())
	}
	b.Reset()
	if got := b.Next(); got != time.Second {
		t.Errorf("after a reset the wait is %s", got)
	}
}

func TestBackoffJitterStaysWithinAFifthEitherWay(t *testing.T) {
	low := link.Backoff{Float: func() float64 { return 0 }}
	high := link.Backoff{Float: func() float64 { return 0.999999 }}
	for range 4 {
		l, h := low.Next(), high.Next()
		if l >= h {
			t.Fatalf("low %s is not below high %s", l, h)
		}
	}
	// The fifth wait is 16 seconds before jitter.
	if got := low.Next(); got != time.Duration(float64(16*time.Second)*0.8) {
		t.Errorf("lowest wait %s", got)
	}
	if got := high.Next(); got < 19*time.Second || got > 19300*time.Millisecond {
		t.Errorf("highest wait %s, want about 19.2s", got)
	}
	var live link.Backoff
	for range 100 {
		live.Reset()
		if got := live.Next(); got < 800*time.Millisecond || got > 1200*time.Millisecond {
			t.Fatalf("a first wait of %s is outside [0.8 s, 1.2 s]", got)
		}
	}
}

func TestBackoffHonorsRetryAfterInsteadOfTheSchedule(t *testing.T) {
	b := link.Backoff{Float: func() float64 { return 0.5 }}
	limited := protocol.NewError(protocol.CodeTooManyAttempts, "slow").WaitFor(15 * time.Minute)
	if got := b.Failure(limited); got != 15*time.Minute {
		t.Errorf("429 waits %s", got)
	}
	if b.Failures() != 0 {
		t.Error("a Retry-After wait counted toward the backoff")
	}
	if got := b.Failure(protocol.NewError(protocol.CodeUnavailable, "db")); got != 5*time.Second {
		t.Errorf("503 with no Retry-After waits %s, want 5 s", got)
	}
	if got := b.Failure(protocol.NewError(protocol.CodeUnavailable, "db").WaitFor(9 * time.Second)); got != 9*time.Second {
		t.Errorf("503 with Retry-After waits %s", got)
	}
	// A 429 that names no wait, and an unreachable console, follow the schedule.
	if got := b.Failure(protocol.NewError(protocol.CodeTooManyAttempts, "slow")); got != time.Second {
		t.Errorf("429 with no Retry-After waits %s", got)
	}
	if got := b.Failure(fmt.Errorf("%w: refused", link.ErrUnreachable)); got != 2*time.Second {
		t.Errorf("an unreachable console waits %s", got)
	}
}

func TestSleepEndsWithTheContext(t *testing.T) {
	if err := link.Sleep(t.Context(), time.Millisecond); err != nil {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	start := time.Now()
	if err := link.Sleep(ctx, time.Hour); !errors.Is(err, context.Canceled) || time.Since(start) > time.Second {
		t.Errorf("a canceled sleep: %v after %s", err, time.Since(start))
	}
}

// The table of the worker protocol spec, one row each: what atcd does with each refusal.
func TestClassifyFollowsTheSpecTable(t *testing.T) {
	fail := func(code string, status int, mutate func(*protocol.Error)) error {
		err := protocol.NewError(code, "x")
		err.Status = status
		if mutate != nil {
			mutate(err)
		}
		return fmt.Errorf("call: %w", err)
	}
	tests := []struct {
		name string
		err  error
		want link.Action
	}{
		{"invalid", fail("invalid", 400, nil), link.ActionDrop},
		{"bad credential", fail("bad_credential", 401, nil), link.ActionStopCalls},
		{"bad join token", fail("bad_join_token", 401, nil), link.ActionExitJoin},
		{"join token expired", fail("join_token_expired", 401, nil), link.ActionExitJoin},
		{"join token revoked", fail("join_token_revoked", 401, nil), link.ActionExitJoin},
		{"join token used", fail("join_token_used", 409, nil), link.ActionExitJoin},
		{"name taken", fail("name_taken", 409, nil), link.ActionExitJoin},
		{"name mismatch", fail("name_mismatch", 409, nil), link.ActionExitJoin},
		{"not found", fail("not_found", 404, nil), link.ActionDropTarget},
		{"stale epoch", fail("stale_epoch", 409, nil), link.ActionReopen},
		{"seq gap", fail("seq_gap", 409, func(e *protocol.Error) { hw := int64(40); e.Detail.HighWater = &hw }), link.ActionResend},
		{"too large", fail("too_large", 413, nil), link.ActionHalve},
		{"protocol", fail("protocol", 426, func(e *protocol.Error) {
			e.Detail.WorkerProtocol, e.Detail.OldestProtocol, e.Detail.NewestProtocol = 5, 1, 2
		}), link.ActionExitProtocol},
		{"too many attempts", fail("too_many_attempts", 429, func(e *protocol.Error) { _ = e.WaitFor(time.Minute) }), link.ActionWait},
		{"unavailable", fail("unavailable", 503, nil), link.ActionWait},
		{"internal", fail("internal", 500, nil), link.ActionRetry},
		{"unknown code", fail("something_new", 418, nil), link.ActionRetry},
		{"no answer", fmt.Errorf("%w: eof", link.ErrUnreachable), link.ActionRetry},
		{"canceled", fmt.Errorf("beat: %w", context.Canceled), link.ActionCanceled},
	}
	for _, tt := range tests {
		if got := link.Classify(tt.err); got.Action != tt.want {
			t.Errorf("%s: action %d, want %d", tt.name, got.Action, tt.want)
		}
	}
	d := link.Classify(fail("seq_gap", 409, func(e *protocol.Error) { hw := int64(40); e.Detail.HighWater = &hw }))
	if d.HighWater != 40 {
		t.Errorf("seq_gap high-water %d", d.HighWater)
	}
	d = link.Classify(fail("protocol", 426, func(e *protocol.Error) {
		e.Detail.WorkerProtocol, e.Detail.OldestProtocol, e.Detail.NewestProtocol = 5, 1, 2
	}))
	if d.Worker != 5 || d.Oldest != 1 || d.Newest != 2 {
		t.Errorf("protocol numbers %+v", d)
	}
	d = link.Classify(fail("unavailable", http.StatusServiceUnavailable, nil))
	if d.Wait != 5*time.Second {
		t.Errorf("503 wait %s", d.Wait)
	}
	if link.ExitJoinRefused != 2 || link.ExitProtocol != 3 || link.ExitDuplicateProcess != 4 {
		t.Error("exit statuses differ from the spec (2, 3, 4)")
	}
}
