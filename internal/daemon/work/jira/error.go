package jira

import "github.com/bkuberek/codeatc/internal/daemon/work/remote"

// Error is the shared sanitized API failure type understood by the work relay.
type Error = remote.Error

func failure(code string) error { return &Error{Code: code} }
