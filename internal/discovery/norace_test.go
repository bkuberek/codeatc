//go:build !race

package discovery_test

// raceEnabled says the tests run with the race detector, which slows the code by an order of magnitude, so
// the limits that measure time are relaxed.
const raceEnabled = false
