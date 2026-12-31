//go:build !race

package messaging_test

// q1Race says the tests run under the race detector, which slows the SQLite driver by two orders of magnitude.
const q1Race = false
