package link

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Exit statuses of atcd for the refusals that end it (worker-protocol.md, "Common rules").
const (
	// ExitJoinRefused is the status of `atcd join` when the join token or the name is refused.
	ExitJoinRefused = 2
	// ExitProtocol is the status of atcd when the console does not accept its protocol version.
	ExitProtocol = 3
	// ExitDuplicateProcess is the status of atcd after a second stale_epoch within protocol.StaleEpochWindow.
	ExitDuplicateProcess = 4
)

// Action is what atcd does with a refusal of the console.
type Action int

// The actions, one per row of the table in the worker protocol spec's "Common rules".
const (
	// ActionRetry is for a failed call with no better answer: back off and call again. It covers an
	// unreachable console, a 5xx, and any code this table does not know.
	ActionRetry Action = iota
	// ActionDrop logs the refusal and drops the request, which is not retried unchanged (400 invalid).
	ActionDrop
	// ActionStopCalls stops every call but keeps the running sessions: the credential is refused (401
	// bad_credential), and the log says to join again.
	ActionStopCalls
	// ActionExitJoin ends `atcd join` with ExitJoinRefused.
	ActionExitJoin
	// ActionDropTarget says the relay or route target is gone (404 not_found): drop it.
	ActionDropTarget
	// ActionReopen opens a new session once (409 stale_epoch). A second stale_epoch within
	// protocol.StaleEpochWindow ends atcd with ExitDuplicateProcess.
	ActionReopen
	// ActionResend resends events from HighWater + 1 (409 seq_gap).
	ActionResend
	// ActionHalve halves the batch and sends it again (413 too_large).
	ActionHalve
	// ActionExitProtocol ends atcd with ExitProtocol and logs both versions (426 protocol).
	ActionExitProtocol
	// ActionWait waits Wait (the Retry-After) before the next call (429 and 503).
	ActionWait
	// ActionCanceled says the caller's own context ended the call.
	ActionCanceled
)

// Decision is Classify's answer.
type Decision struct {
	Action Action
	// Code is the console's error code, empty for a call that got no answer.
	Code string
	// HighWater is the stored high-water mark of a seq_gap.
	HighWater int64
	// Wait is how long ActionWait waits.
	Wait time.Duration
	// Worker, Oldest and Newest are the protocol numbers of an ActionExitProtocol, for the log line.
	Worker, Oldest, Newest int
}

// Classify says what atcd does with the error of a call, following the spec's table. A nil error is not
// a refusal and classifies as ActionRetry with no code; callers do not ask.
func Classify(err error) Decision {
	if errors.Is(err, context.Canceled) {
		return Decision{Action: ActionCanceled}
	}
	var refused *protocol.Error
	if !errors.As(err, &refused) {
		return Decision{Action: ActionRetry}
	}
	d := Decision{Code: refused.Detail.Code}
	switch refused.Detail.Code {
	case protocol.CodeInvalid:
		d.Action = ActionDrop
	case protocol.CodeBadCredential:
		d.Action = ActionStopCalls
	case protocol.CodeBadJoinToken, protocol.CodeJoinTokenExpired, protocol.CodeJoinTokenRevoked,
		protocol.CodeJoinTokenUsed, protocol.CodeNameTaken, protocol.CodeNameMismatch:
		d.Action = ActionExitJoin
	case protocol.CodeNotFound:
		d.Action = ActionDropTarget
	case protocol.CodeStaleEpoch:
		d.Action = ActionReopen
	case protocol.CodeSeqGap:
		d.Action = ActionResend
		if refused.Detail.HighWater != nil {
			d.HighWater = *refused.Detail.HighWater
		}
	case protocol.CodeTooLarge:
		d.Action = ActionHalve
	case protocol.CodeProtocol:
		d.Action = ActionExitProtocol
		d.Worker, d.Oldest, d.Newest = refused.Detail.WorkerProtocol, refused.Detail.OldestProtocol, refused.Detail.NewestProtocol
	case protocol.CodeTooManyAttempts, protocol.CodeUnavailable:
		d.Action = ActionWait
		d.Wait, _ = RetryAfterOf(err)
	default:
		d.Action = ActionRetry
	}
	return d
}

// RetryAfterOf returns how long the console asked atcd to wait, for a 429 or a 503: its Retry-After, or
// UnavailableWait for a 503 that names none. A 429 that names none is not a request to wait a fixed time,
// so it reports false and the backoff applies.
func RetryAfterOf(err error) (time.Duration, bool) {
	var refused *protocol.Error
	if !errors.As(err, &refused) {
		return 0, false
	}
	switch refused.Status {
	case http.StatusTooManyRequests:
		return refused.RetryAfter, refused.RetryAfter > 0
	case http.StatusServiceUnavailable:
		if refused.RetryAfter > 0 {
			return refused.RetryAfter, true
		}
		return UnavailableWait, true
	}
	return 0, false
}
