// Package integration holds the tests that run the parts of CodeATC together, each one real: the console
// of internal/console on a real Postgres, served over loopback; the daemon of internal/daemon with session
// discovery of internal/discovery, in this process; real tmux on a disposable socket; and the fixtures of
// testdata/fixtures laid out in a home directory of the test's own. The package has no code of its own.
//
// What the tests prove is what no test of one part can: that a session that exists on a machine reaches the
// owner's API with the right state and a stable lane, and that a restart of atcd or of the console loses
// nothing and repeats nothing.
package integration
