package console

import (
	"net"
	"sync"
	"time"
)

// The sign-in rate limit (security.md, "Sign-in and sessions"): a growing delay per wrong owner token, never a
// lockout, so nothing can keep the owner out.
const (
	// signInFirstDelay is the delay after a source's first failure; each further failure doubles it.
	signInFirstDelay = time.Second
	// signInMaxDelay is the longest delay.
	signInMaxDelay = 30 * time.Second
	// signInMaxWaiting is how many wrong attempts of a source may wait at once; a further one is answered 429.
	signInMaxWaiting = 16
	// signInForget is how long a failure counts.
	signInForget = 15 * time.Minute
	// signInLogEvery is how often the attempts answered 429 are logged, as a count.
	signInLogEvery = time.Minute
)

// signInLimiter counts the wrong owner tokens of each source, the request's peer address, in memory: a console
// restart clears it. It never looks at the right token, which signs in at once whatever came before.
type signInLimiter struct {
	first, longest time.Duration

	mu      sync.Mutex
	sources map[string]*signInSource
	// refused counts the attempts answered 429 since loggedAt.
	refused  int
	loggedAt time.Time
}

type signInSource struct {
	failures []time.Time
	waiting  int
}

func newSignInLimiter(first, longest time.Duration) *signInLimiter {
	return &signInLimiter{first: first, longest: longest, sources: map[string]*signInSource{}}
}

// fail records a wrong token of a source at now and returns how long its answer waits. With signInMaxWaiting of the
// source's wrong attempts waiting already, it records nothing and returns false with the source's delay, and the
// attempt is answered 429 at once. A caller that got true calls done once the answer went out.
func (l *signInLimiter) fail(source string, now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.forget(now)
	s := l.sources[source]
	if s == nil {
		s = &signInSource{}
		l.sources[source] = s
	}
	if s.waiting >= signInMaxWaiting {
		l.refused++
		return l.delay(len(s.failures)), false
	}
	s.failures = append(s.failures, now)
	s.waiting++
	return l.delay(len(s.failures)), true
}

// done says that one waiting wrong attempt of a source was answered.
func (l *signInLimiter) done(source string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if s := l.sources[source]; s != nil && s.waiting > 0 {
		s.waiting--
	}
}

// refusals returns how many attempts were answered 429 since the last time it returned a count, at most once
// per signInLogEvery, so that a flood is logged as a count once a minute.
func (l *signInLimiter) refusals(now time.Time) (int, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.refused == 0 || now.Sub(l.loggedAt) < signInLogEvery {
		return 0, false
	}
	n := l.refused
	l.refused, l.loggedAt = 0, now
	return n, true
}

// forget drops the failures older than signInForget, and the sources left with nothing.
func (l *signInLimiter) forget(now time.Time) {
	for source, s := range l.sources {
		kept := s.failures[:0]
		for _, at := range s.failures {
			if now.Sub(at) < signInForget {
				kept = append(kept, at)
			}
		}
		s.failures = kept
		if len(s.failures) == 0 && s.waiting == 0 {
			delete(l.sources, source)
		}
	}
}

// delay is the wait after a source's nth failure: the first delay, doubled for each failure after the first, up to
// the longest.
func (l *signInLimiter) delay(n int) time.Duration {
	d := l.first
	for i := 1; i < n && d < l.longest; i++ {
		d *= 2
	}
	return min(d, l.longest)
}

// signInSourceOf is the source of a sign-in: the request's peer address, without its port.
func signInSourceOf(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	return remoteAddr
}
