package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Sentinel errors. Callers match them with errors.Is.
var (
	ErrNotFound = errors.New("not found")
	// ErrDatabaseInUse is a SQLite file whose lock another process holds: another console, or a db copy.
	ErrDatabaseInUse     = errors.New("the database is in use")
	ErrConflict          = errors.New("conflict")
	ErrInvalid           = errors.New("invalid")
	ErrInvalidTransition = errors.New("invalid state transition")
	ErrStaleEpoch        = errors.New("stale epoch")
	ErrMachineRevoked    = errors.New("machine revoked")
	ErrBadCredential     = errors.New("bad credential")

	ErrBadJoinToken     = errors.New("bad join token")
	ErrJoinTokenExpired = errors.New("join token expired")
	ErrJoinTokenRevoked = errors.New("join token revoked")
	ErrJoinTokenUsed    = errors.New("join token used")
	ErrNameTaken        = errors.New("machine name taken")
	ErrNameMismatch     = errors.New("machine name does not match the join token")

	ErrApprovalNotPending = errors.New("approval is not pending")
	ErrApprovalExpired    = errors.New("approval expired")
	ErrNotConfirmed       = errors.New("stop of an observed session needs confirmation")

	// ErrApprovalLaneChanged says the owner approved a relaunch whose lane went live again or moved past the
	// generation it named: the approval is canceled (lane_changed).
	ErrApprovalLaneChanged = errors.New("the relaunch's lane changed since the approval was asked")

	ErrSchemaTooNew     = errors.New("database schema is newer than this binary")
	ErrChecksumMismatch = errors.New("applied migration differs from the embedded file")

	// ErrBadConnString says Open could not read the connection string. It is a
	// configuration error, so retrying cannot help.
	ErrBadConnString = errors.New("invalid database connection string")
)

// Postgres error codes the store maps to sentinels.
const (
	pgUniqueViolation     = "23505"
	pgForeignKeyViolation = "23503"
	pgCheckViolation      = "23514"
	pgNotNullViolation    = "23502"
)

// mapErr turns the drivers' errors into the sentinels above and keeps the original in
// the chain.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case pgUniqueViolation:
			if pg.ConstraintName == "machines_name_live" {
				return fmt.Errorf("%w: %w", ErrNameTaken, err)
			}
			return fmt.Errorf("%w: %w", ErrConflict, err)
		case pgForeignKeyViolation:
			return fmt.Errorf("%w: %w", ErrNotFound, err)
		case pgCheckViolation, pgNotNullViolation:
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	var lite *sqlite.Error
	if errors.As(err, &lite) {
		switch lite.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			// SQLite names the columns, not the index: machines.name is unique only through machines_name_live.
			if strings.Contains(lite.Error(), "machines.name") {
				return fmt.Errorf("%w: %w", ErrNameTaken, err)
			}
			return fmt.Errorf("%w: %w", ErrConflict, err)
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return fmt.Errorf("%w: %w", ErrNotFound, err)
		case sqlite3.SQLITE_CONSTRAINT_CHECK, sqlite3.SQLITE_CONSTRAINT_NOTNULL:
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
	}
	return err
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// IsUnavailable reports whether err means the database could not be reached or
// could not answer in time, as opposed to an answer the store gives (a sentinel
// above, or a statement the server refused). A caller retries the first kind
// and reports the second.
func IsUnavailable(err error) bool {
	if err == nil {
		return false
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		// 08 connection exception, 53 insufficient resources, 57 operator
		// intervention (a server that is starting up or shutting down).
		return strings.HasPrefix(pg.Code, "08") || strings.HasPrefix(pg.Code, "53") || strings.HasPrefix(pg.Code, "57")
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		// The SQLite file or its directory: a refusal of the file system, which waiting does not cure. (Its errno
		// would pass for a network error below.)
		return false
	}
	var lite *sqlite.Error
	if errors.As(err, &lite) {
		// Another connection held the write lock past the busy timeout.
		return lite.Code()&0xff == sqlite3.SQLITE_BUSY
	}
	var netErr net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return true
	case errors.As(err, &netErr), pgconn.SafeToRetry(err), pgconn.Timeout(err):
		return true
	}
	return false
}
