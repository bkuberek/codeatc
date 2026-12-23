package daemon

import (
	"errors"
	"fmt"

	"github.com/bkuberek/codeatc/internal/protocol/link"
)

// The exit statuses of atcd. 2, 3 and 4 are the ones worker-protocol.md names; the rest is plain failure.
const (
	// ExitOK is a clean shutdown.
	ExitOK = 0
	// ExitFailure is any other fatal error: not joined, a state directory that cannot be used, a socket that
	// cannot be made.
	ExitFailure = 1
	// ExitJoinRefused is the status of `atcd join` when the join string, the token or the name is refused, or
	// the machine joined already (and of a command line that makes no sense).
	ExitJoinRefused = link.ExitJoinRefused
	// ExitProtocol is the status of atcd when the console accepts none of its protocol versions.
	ExitProtocol = link.ExitProtocol
	// ExitDuplicateProcess is the status of atcd when another process of this machine holds the daemon's lock
	// or opened its own epoch twice within a minute.
	ExitDuplicateProcess = link.ExitDuplicateProcess
)

// ExitError is a failure that ends atcd with a status of its own. Its text is the message the owner reads.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string { return e.Err.Error() }

// Unwrap returns the cause.
func (e *ExitError) Unwrap() error { return e.Err }

func exitf(code int, format string, args ...any) *ExitError {
	return &ExitError{Code: code, Err: fmt.Errorf(format, args...)}
}

// ExitCode returns the status that ends atcd with err: the status of an ExitError in its chain, and 1 for any
// other error. It is 0 for nil.
func ExitCode(err error) int {
	if err == nil {
		return ExitOK
	}
	var exit *ExitError
	if errors.As(err, &exit) {
		return exit.Code
	}
	return ExitFailure
}
