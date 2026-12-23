package console

import (
	"testing"
	"time"
)

// The delay starts at 1 second after a source's first failure and doubles with each further one, to at most 30.
func TestTheSignInDelayGrowsAndStopsAtThirtySeconds(t *testing.T) {
	l := newSignInLimiter(signInFirstDelay, signInMaxDelay)
	now := time.UnixMilli(1_800_000_000_000)
	want := []time.Duration{1, 2, 4, 8, 16, 30, 30, 30}
	for i, w := range want {
		delay, ok := l.fail("127.0.0.1", now)
		if !ok || delay != w*time.Second {
			t.Fatalf("failure %d: %v, %v, want %v", i+1, delay, ok, w*time.Second)
		}
		l.done("127.0.0.1")
	}
	// Another source has a count of its own.
	if delay, _ := l.fail("::1", now); delay != time.Second {
		t.Errorf("another source waits %v", delay)
	}
}

// While 16 wrong attempts of a source wait, a further one is refused at once with the source's delay, and is not
// counted as a failure; once one is answered, the next waits again.
func TestSixteenWaitingAttemptsRefuseTheNext(t *testing.T) {
	l := newSignInLimiter(signInFirstDelay, signInMaxDelay)
	now := time.UnixMilli(1_800_000_000_000)
	for i := range signInMaxWaiting {
		if _, ok := l.fail("127.0.0.1", now); !ok {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	delay, ok := l.fail("127.0.0.1", now)
	if ok || delay != signInMaxDelay {
		t.Fatalf("the 17th attempt: %v, %v, want refused with %v", delay, ok, signInMaxDelay)
	}
	if got := len(l.sources["127.0.0.1"].failures); got != signInMaxWaiting {
		t.Errorf("%d failures counted, want the refused one left out", got)
	}
	if _, ok := l.fail("::1", now); !ok {
		t.Error("another source is refused")
	}
	l.done("127.0.0.1")
	if _, ok := l.fail("127.0.0.1", now); !ok {
		t.Error("an attempt after one was answered is refused")
	}

	// The refused attempts are logged as a count, at most once a minute.
	if n, ok := l.refusals(now); !ok || n != 1 {
		t.Errorf("refusals = %d, %v", n, ok)
	}
	l.fail("127.0.0.1", now)
	if _, ok := l.refusals(now.Add(30 * time.Second)); ok {
		t.Error("logged twice within a minute")
	}
	if n, ok := l.refusals(now.Add(time.Minute)); !ok || n != 1 {
		t.Errorf("refusals a minute later = %d, %v", n, ok)
	}
}

// Failures older than 15 minutes are forgotten, and a source with nothing left is dropped.
func TestSignInFailuresAreForgottenAfterFifteenMinutes(t *testing.T) {
	l := newSignInLimiter(signInFirstDelay, signInMaxDelay)
	now := time.UnixMilli(1_800_000_000_000)
	for range 5 {
		l.fail("127.0.0.1", now)
		l.done("127.0.0.1")
	}
	if delay, _ := l.fail("127.0.0.1", now.Add(signInForget-time.Second)); delay != 30*time.Second {
		t.Errorf("within 15 minutes the sixth failure waits %v", delay)
	}
	l.done("127.0.0.1")
	// The first five are forgotten; the sixth is not yet.
	if delay, _ := l.fail("127.0.0.1", now.Add(signInForget)); delay != 2*time.Second {
		t.Errorf("after 15 minutes: %v, want the second delay", delay)
	}
	l.done("127.0.0.1")
	l.fail("::1", now)
	l.done("::1")
	l.forget(now.Add(2 * signInForget))
	if len(l.sources) != 0 {
		t.Errorf("sources left: %v", l.sources)
	}
}

func TestSignInSourceIsThePeerAddress(t *testing.T) {
	for addr, want := range map[string]string{"127.0.0.1:51234": "127.0.0.1", "[::1]:80": "::1", "pipe": "pipe"} {
		if got := signInSourceOf(addr); got != want {
			t.Errorf("%s: %q", addr, got)
		}
	}
}
