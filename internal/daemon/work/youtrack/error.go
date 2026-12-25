package youtrack

import "github.com/bkuberek/codeatc/internal/daemon/work/remote"

// Error is the shared redacted error understood by the API relay adapter.
type Error = remote.Error

func refused() error { return &Error{Code: "credential_refused"} }
