package integration

import (
	"os"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/store/storetest"
)

// A copy of the test binary named claude or codex is a process of that name. Started with fakeAgentEnv set it
// is a fake agent: it sleeps instead of running tests, and holds fakeHoldEnv's file open when that is set, as a
// Codex TUI holds its thread-writer lock.
const (
	fakeAgentEnv = "ATC_FAKE_AGENT"
	fakeHoldEnv  = "ATC_FAKE_HOLD"
	// fakeControlEnv names a FIFO that a fake agent reads commands from, and runs them as its children: a test
	// speaks as a session by having the session's process run `atc` (see control_test.go).
	fakeControlEnv = "ATC_FAKE_CONTROL"
)

func TestMain(m *testing.M) {
	if os.Getenv(fakeAgentEnv) != "" {
		if path := os.Getenv(fakeHoldEnv); path != "" {
			if held, err := os.Open(path); err == nil {
				defer func() { _ = held.Close() }()
			}
		}
		if path := os.Getenv(fakeControlEnv); path != "" {
			serveControl(path)
		}
		time.Sleep(10 * time.Minute)
		return
	}
	os.Exit(storetest.Run(m))
}
