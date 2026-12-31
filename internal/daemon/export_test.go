package daemon

import "time"

// ShortName exposes shortName to the tests of package daemon_test.
func ShortName(host string) string { return shortName(host) }

// WithTimer returns the timing with the timer of the link's waits replaced, so that tests of package daemon_test
// drive the backoff and the credential poll with a fake clock.
func (t Timing) WithTimer(makeTimer func(time.Duration) (<-chan time.Time, func())) Timing {
	t.makeTimer = makeTimer
	return t
}
