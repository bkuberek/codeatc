// Package daemon is atcd, the machine daemon: it joins a console once (Join), and then runs (Daemon.Run) as a
// service that keeps one link to the console, journals every event before it uploads it, serves the local
// socket of `atc`, and receives the CLIs' telemetry on loopback.
//
// The pieces, by spec:
//
//   - join.go, identity.go: enrollment and the files it writes (worker-protocol.md, "Register"; security.md,
//     "Daemon credentials").
//   - loop.go, upload.go, sleep.go: the link loop: session open, heartbeats, the desired-state watch, the
//     upload of the journal, reconnection with backoff, the stale-epoch rule and sleep detection
//     (worker-protocol.md, "Open a session and negotiate" to "Retry, backoff and sleep").
//   - journal (subpackage): the durable event queue.
//   - localsock (subpackage), localhandler.go: the local socket and who is at the other end of it
//     (security.md, "Local socket").
//   - source.go: SessionSource, the seam that session discovery implements (the package discover adapts the
//     engine of internal/discovery to it). The console assigns the lanes of observed sessions, the daemon hands
//     each assignment to the source, and the source keeps them in lanes.json for the next start.
//   - machine.go, resources.go: what atcd reports of its machine: the manifest, the provider CLIs and the
//     resource report.
//
// Everything that waits uses Timing, so tests of the loops run in milliseconds and not in the 10-second
// beat and the 60-second backoff of production.
package daemon
