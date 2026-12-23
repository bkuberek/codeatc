// Package protocol defines the wire types that atc-tower and atcd share, as
// docs/specs/worker-protocol.md, data-model.md (event catalog), terminal.md and
// metrics.md specify them. It holds no behavior beyond encoding, validation and
// small helpers, so the console (internal/console) and the daemon (internal/daemon)
// can be built against it in parallel.
//
// Conventions:
//
//   - Every time on the wire is a UTC epoch millisecond count in an int64 named
//     *_at or *_ms. Durations measured on a machine cross as durations (age_ms).
//   - IDs are 26-character ULIDs (see NewULID and ValidULID).
//   - Request types have a Validate method that refuses what the spec refuses and
//     never repeats a token or credential in its error.
//   - Responses of the console are written with WriteJSON and WriteError, and a
//     request body is read with DecodeBody, so both ends agree on error envelopes.
//   - Journaled events carry an opaque Data object; Event.Payload decodes it into
//     the typed payload that the event catalog names.
//
// The HTTP client of atcd lives in the subpackage protocol/link.
package protocol
