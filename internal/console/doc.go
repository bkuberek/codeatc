// Package console is the CodeATC server: the routes atcd calls (join, register, session open, heartbeat,
// event upload, desired state, watch stream), the routes the owner's browser calls (sign-in, join tokens,
// revocation, the JSON API of sessions, machines and events), the application of what daemons report to the
// stored sessions, and the background jobs that expire what nobody answered.
//
// Two kinds of caller reach it, and each has its own gate (security.md):
//
//   - atcd authenticates with the Bearer credential of its machine and never sends an identity header;
//   - the owner's browser arrives through tailscale serve with the Tailscale-User-Login header, which must be
//     the owner, and holds a session cookie it got by signing in with the owner token.
//
// Features that come after the core (the terminal relay, messaging, metrics) add their routes from their own
// packages through the Module interface, so this package never imports them.
package console
