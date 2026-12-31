// Package testwait is the one place where a test may pause for wall-clock time: between two checks of a condition
// (docs/proposals/0008-testing-and-ci.md, "Test layers"). A forbidigo rule refuses time.Sleep in every other test
// file, so a test waits on what it can observe, never on a guess of how long something takes.
package testwait

import "time"

// Until calls done until it answers true, pausing interval between calls, and reports whether it did before guard
// passed. done is called at least once and once more after the guard, so a condition met at the last moment counts.
// The guard means "this will never happen"; it is not a measurement.
func Until(guard, interval time.Duration, done func() bool) bool {
	deadline := time.Now().Add(guard)
	for {
		if done() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(interval)
	}
}
