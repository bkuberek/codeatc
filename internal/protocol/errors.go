// Copied from RopeShift internal/api/types.go at a830cb4 (ErrorBody, ErrorDetail).
// Copied from RopeShift internal/api/worker.go at a830cb4 (error codes).
// Copied from RopeShift internal/ledger/plane.go at a830cb4 (NegotiateProtocol).

package protocol

import (
	"errors"
	"fmt"
	"net/http"
	"time"
)

// The error codes of the worker protocol and the browser routes. A client decides on the code, never
// on the text (worker-protocol.md, "Common rules").
const (
	CodeInvalid            = "invalid"
	CodeBadCredential      = "bad_credential"
	CodeBadJoinToken       = "bad_join_token"
	CodeJoinTokenExpired   = "join_token_expired"
	CodeJoinTokenRevoked   = "join_token_revoked"
	CodeJoinTokenUsed      = "join_token_used"
	CodeNameTaken          = "name_taken"
	CodeNameMismatch       = "name_mismatch"
	CodeNotFound           = "not_found"
	CodeStaleEpoch         = "stale_epoch"
	CodeSeqGap             = "seq_gap"
	CodeTooLarge           = "too_large"
	CodeProtocol           = "protocol"
	CodeTooManyAttempts    = "too_many_attempts"
	CodeUnavailable        = "unavailable"
	CodeInternal           = "internal"
	CodeMachineUnreachable = "machine_unreachable"
	CodeTooManyRelays      = "too_many_relays"

	// Browser and owner routes (terminal.md).
	CodeSessionRequired              = "session_required"
	CodeForbidden                    = "forbidden"
	CodeLaneEnded                    = "lane_ended"
	CodeNoPane                       = "no_pane"
	CodeObservedConfirmationRequired = "observed_confirmation_required"
	CodeLaunchIDConflict             = "launch_id_conflict"
	// CodeLaunchBlocked refuses an owner's launch from the browser that a safety of the machine blocks: the error's
	// blocks name each one, and overridable says whether the same request with override: true launches over them
	// (terminal.md, "Owner override").
	CodeLaunchBlocked = "launch_blocked"

	// Messaging (messaging.md, "Sending" and "Guards").
	CodeAmbiguous     = "ambiguous"
	CodeLimitReached  = "limit_reached"
	CodeUndeliverable = "undeliverable"

	// Coordinators (coordinators.md, "Kill switches" and "Autonomy levels").
	CodePaused           = "paused"
	CodeApprovalRequired = "approval_required"
	CodeApprovalClosed   = "approval_closed"
	// CodeBusy refuses atc_command to a worker that is not at its prompt.
	CodeBusy = "busy"
	// CodeCommandUnconfirmed is a potentially submitted command that must not be retried automatically.
	CodeCommandUnconfirmed = "command_unconfirmed"
	CodeFeatureDisabled    = "feature_disabled"

	// Proposal 0002 (release A2). Handles (terminal.md, "Session handles").
	CodeHandleTaken = "handle_taken"
	// Launch options and resuming (terminal.md, "Launch options" and "Resuming a conversation").
	CodeLaunchOptionsUnsupported = "launch_options_unsupported"
	CodeLaunchEffortUnsupported  = "launch_effort_unsupported"
	CodeConversationInUse        = "conversation_in_use"
	CodeSessionAlive             = "session_alive"
	// Machine terminals (terminal.md, "Machine terminals").
	CodeTerminalsUnsupported = "terminals_unsupported"
	CodeTooManyTerminals     = "too_many_terminals"
	CodeTerminalPending      = "terminal_pending"
	CodeTerminalClosed       = "terminal_closed"
	// Owner requests (owner-requests.md).
	CodeRequestClosed    = "request_closed"
	CodeRequestEscalated = "request_escalated"
)

// statuses maps each code to the HTTP status it travels with.
var statuses = map[string]int{
	CodeInvalid:            http.StatusBadRequest,
	CodeBadCredential:      http.StatusUnauthorized,
	CodeBadJoinToken:       http.StatusUnauthorized,
	CodeJoinTokenExpired:   http.StatusUnauthorized,
	CodeJoinTokenRevoked:   http.StatusUnauthorized,
	CodeJoinTokenUsed:      http.StatusConflict,
	CodeNameTaken:          http.StatusConflict,
	CodeNameMismatch:       http.StatusConflict,
	CodeNotFound:           http.StatusNotFound,
	CodeStaleEpoch:         http.StatusConflict,
	CodeSeqGap:             http.StatusConflict,
	CodeTooLarge:           http.StatusRequestEntityTooLarge,
	CodeProtocol:           http.StatusUpgradeRequired,
	CodeTooManyAttempts:    http.StatusTooManyRequests,
	CodeUnavailable:        http.StatusServiceUnavailable,
	CodeInternal:           http.StatusInternalServerError,
	CodeMachineUnreachable: http.StatusConflict,
	CodeTooManyRelays:      http.StatusConflict,

	CodeSessionRequired:              http.StatusUnauthorized,
	CodeForbidden:                    http.StatusForbidden,
	CodeLaneEnded:                    http.StatusConflict,
	CodeNoPane:                       http.StatusConflict,
	CodeObservedConfirmationRequired: http.StatusForbidden,
	CodeLaunchIDConflict:             http.StatusConflict,
	CodeLaunchBlocked:                http.StatusConflict,

	CodeAmbiguous:     http.StatusConflict,
	CodeLimitReached:  http.StatusTooManyRequests,
	CodeUndeliverable: http.StatusConflict,

	CodePaused:             http.StatusConflict,
	CodeApprovalRequired:   http.StatusForbidden,
	CodeApprovalClosed:     http.StatusConflict,
	CodeBusy:               http.StatusConflict,
	CodeCommandUnconfirmed: http.StatusConflict,
	CodeFeatureDisabled:    http.StatusConflict,

	CodeHandleTaken:              http.StatusConflict,
	CodeLaunchOptionsUnsupported: http.StatusConflict,
	CodeLaunchEffortUnsupported:  http.StatusConflict,
	CodeConversationInUse:        http.StatusConflict,
	CodeSessionAlive:             http.StatusConflict,
	CodeTerminalsUnsupported:     http.StatusConflict,
	CodeTooManyTerminals:         http.StatusConflict,
	CodeTerminalPending:          http.StatusConflict,
	CodeTerminalClosed:           http.StatusConflict,
	CodeTerminalFilesUnsupported: http.StatusConflict,
	CodeDeliveryIDConflict:       http.StatusConflict,
	CodeRequestClosed:            http.StatusConflict,
	CodeRequestEscalated:         http.StatusConflict,
	CodeNotOpen:                  http.StatusConflict,
	CodeFoldersUnsupported:       http.StatusConflict,
	CodeFolderWriteTaken:         http.StatusConflict,
	CodeFilesUnsupported:         http.StatusConflict,
	CodeRoleInUse:                http.StatusConflict,
	CodeStreamInUse:              http.StatusConflict,
	CodeStreamSkipFull:           http.StatusConflict,
	CodeRolesUnsupported:         http.StatusConflict,
	CodeLoginUnsupported:         http.StatusConflict,
	CodeCLIMissing:               http.StatusConflict,
	CodeLoginInProgress:          http.StatusConflict,
	CodeLoginNotWaiting:          http.StatusConflict,
	CodeRecipientsChanged:        http.StatusConflict,
	CodeCloneUnsupported:         http.StatusConflict,
	CodeCloneInProgress:          http.StatusConflict,

	CodePermissionModeUnsupported: http.StatusConflict,
}

// StatusOf returns the HTTP status of a code, 500 for a code this package does not know.
func StatusOf(code string) int {
	if status, ok := statuses[code]; ok {
		return status
	}
	return http.StatusInternalServerError
}

// ErrorBody is every error response: {"error": {...}}.
type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail says what went wrong. The optional fields appear only where a code names them:
// the protocol numbers with protocol, HighWater with seq_gap, RetryAfterMs with a code that asks
// the caller to wait. A message never repeats a token, credential or join string.
type ErrorDetail struct {
	// Cleared is the verified removed-input preview when clearing fails partway.
	Cleared string `json:"cleared,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
	// WorkerProtocol, OldestProtocol and NewestProtocol say which protocols a refusing console accepts.
	WorkerProtocol int `json:"worker_protocol,omitempty"`
	OldestProtocol int `json:"oldest_protocol,omitempty"`
	NewestProtocol int `json:"newest_protocol,omitempty"`
	// HighWater is the stored high-water mark, present on seq_gap even when it is 0.
	HighWater *int64 `json:"high_water,omitempty"`
	// RetryAfterMs is how long to wait, in milliseconds.
	RetryAfterMs int64 `json:"retry_after_ms,omitempty"`
	// Blocks names each safety of the machine that refuses an owner's launch, with launch_blocked and with
	// machine_unreachable from a launch route.
	Blocks []LaunchBlock `json:"blocks,omitempty"`
	// Overridable says the owner may send the same request again with override: true to launch over Blocks.
	Overridable bool `json:"overridable,omitempty"`
}

// LaunchBlock is one safety of a machine that blocks a launch: a code a client decides on, and a message that says
// it with the machine's figures (terminal.md, "Owner override").
type LaunchBlock struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Until is when a budget guard hold ends, in epoch milliseconds: the window's reset, the time its use is back on
	// pace, or the next midnight; ResetsAt is the reset of the window that holds it (coordinators.md, "Budget
	// guard"). Both are 0 for every other block, and ResetsAt for the daily spend cap.
	Until    int64 `json:"until,omitempty"`
	ResetsAt int64 `json:"resets_at,omitempty"`
}

// The codes of a LaunchBlock. memory_low, memory_pressure, disk_low and tmux_missing are also the reasons atcd gives
// for no capacity (worker-protocol.md, "Heartbeat").
const (
	BlockUnreachable    = "unreachable"
	BlockNoReport       = "no_report"
	BlockNoCapacity     = "no_capacity"
	BlockMemoryLow      = ReasonMemoryLow
	BlockMemoryPressure = ReasonMemoryPressure
	BlockDiskLow        = ReasonDiskLow
	BlockTmuxMissing    = ReasonTmuxMissing
	BlockWorkerCap      = "worker_cap"
	BlockNotAllowed     = "machine_not_allowed"
	BlockLabdOutdated   = "labd_outdated"
	// BlockSubscriptionPace and BlockDailySpendCap are the budget guard's holds of a coordinator's launch.
	BlockSubscriptionPace = "subscription_pace"
	BlockDailySpendCap    = "daily_spend_cap"
)

// Blocked is the launch_blocked refusal of an owner's launch: the blocks, and whether override: true launches over
// them.
func Blocked(blocks []LaunchBlock, overridable bool, format string, args ...any) *Error {
	err := NewError(CodeLaunchBlocked, format, args...)
	err.Detail.Blocks, err.Detail.Overridable = blocks, overridable
	return err
}

// Error is a refusal as a Go error. The console returns one from a handler and WriteError renders
// it; the client of atcd returns one when the console refused a call.
type Error struct {
	// Status is the HTTP status.
	Status int
	// Detail is the body of the refusal.
	Detail ErrorDetail
	// RetryAfter is how long the answer asked the caller to wait, from its Retry-After header or
	// its retry_after_ms field. Zero means no request to wait.
	RetryAfter time.Duration
}

// Error renders the code and the message.
func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Detail.Code, e.Detail.Message)
}

// Code returns the error's code.
func (e *Error) Code() string { return e.Detail.Code }

// NewError makes the refusal for a code, with the status the code travels with.
func NewError(code, format string, args ...any) *Error {
	return &Error{Status: StatusOf(code), Detail: ErrorDetail{Code: code, Message: fmt.Sprintf(format, args...)}}
}

// Invalid is a 400 invalid refusal.
func Invalid(format string, args ...any) *Error { return NewError(CodeInvalid, format, args...) }

// SeqGap is the 409 seq_gap refusal that names the stored high-water mark.
func SeqGap(highWater int64) *Error {
	err := NewError(CodeSeqGap, "events start after the stored high-water mark")
	err.Detail.HighWater = &highWater
	return err
}

// WaitFor sets how long the caller should wait, in both the retry_after_ms field and RetryAfter.
func (e *Error) WaitFor(d time.Duration) *Error {
	e.RetryAfter = d
	e.Detail.RetryAfterMs = d.Milliseconds()
	return e
}

// CodeOf returns the code of the protocol error in err's chain, or "" when it holds none.
func CodeOf(err error) string {
	var refused *Error
	if errors.As(err, &refused) {
		return refused.Detail.Code
	}
	return ""
}

// IsCode says whether err's chain holds a protocol error with this code.
func IsCode(err error, code string) bool { return CodeOf(err) == code }

// ProtocolError is the 426 refusal of a protocol version the console does not accept.
func UnsupportedProtocol(worker, oldest, newest int) *Error {
	err := NewError(CodeProtocol, "protocol %d is not accepted: this console accepts %d to %d", worker, oldest, newest)
	err.Detail.WorkerProtocol, err.Detail.OldestProtocol, err.Detail.NewestProtocol = worker, oldest, newest
	return err
}

// Negotiate accepts an atcd one version behind the console and refuses an older one and any version
// before OldestVersion. An atcd ahead of the console is refused too, because a console cannot
// promise what it has not seen. It returns the version both ends then speak. Numbering restarts at 1
// here, where RopeShift's NegotiateProtocol counted on from its own.
func Negotiate(server, worker int) (int, error) {
	oldest := max(server-1, OldestVersion)
	if worker < oldest || worker > server {
		return 0, UnsupportedProtocol(worker, oldest, server)
	}
	return worker, nil
}
