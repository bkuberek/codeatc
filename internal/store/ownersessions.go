package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// OwnerSession is a signed-in browser session. Only the SHA-256 digest of its
// token is stored.
type OwnerSession struct {
	TokenDigest string `db:"token_digest"`
	Login       string `db:"login"`
	CreatedAt   int64  `db:"created_at"`
	ExpiresAt   int64  `db:"expires_at"`
	LastSeenAt  int64  `db:"last_seen_at"`
}

const ownerSessionCols = "token_digest, login, created_at, expires_at, last_seen_at"

// CreateOwnerSession stores a session that lasts ttl (12 hours in
// security.md) from now.
func (q *Queries) CreateOwnerSession(ctx context.Context, tokenDigest, login string, ttl time.Duration) (OwnerSession, error) {
	if tokenDigest == "" || login == "" || ttl <= 0 {
		return OwnerSession{}, invalid("owner session needs a token digest, a login and a positive lifetime")
	}
	now := q.nowMs()
	s, err := queryOne[OwnerSession](ctx, q.db, `
INSERT INTO owner_sessions (token_digest, login, created_at, expires_at, last_seen_at)
VALUES ($1, $2, $3, $4, $3) RETURNING `+ownerSessionCols,
		tokenDigest, login, now, now+ttl.Milliseconds())
	if err != nil {
		return OwnerSession{}, fmt.Errorf("store: create owner session: %w", err)
	}
	return s, nil
}

// OwnerSeenEvery is how often an owner session's last_seen_at is stamped. A
// signed-in page polls several routes every few seconds, so stamping on each
// request was a write (and a commit) per request for a value read by no one.
const OwnerSeenEvery = time.Minute

// TouchOwnerSession returns the live session for a token digest, stamping
// last_seen_at when the last stamp is OwnerSeenEvery old. A request in between
// only reads. An unknown or expired session returns ErrNotFound.
func (q *Queries) TouchOwnerSession(ctx context.Context, tokenDigest string) (OwnerSession, error) {
	now := q.nowMs()
	s, err := queryOne[OwnerSession](ctx, q.db, `
SELECT `+ownerSessionCols+` FROM owner_sessions WHERE token_digest = $1 AND expires_at > $2`, tokenDigest, now)
	if err != nil {
		return OwnerSession{}, fmt.Errorf("store: owner session: %w", err)
	}
	if now-s.LastSeenAt < OwnerSeenEvery.Milliseconds() {
		return s, nil
	}
	err = q.serialized(ctx, func() error {
		// SQLite queues behind daemon uploads. Postgres lets the guarded
		// statement recheck its row after a concurrent writer commits.
		now := q.nowMs()
		s, err = queryOne[OwnerSession](ctx, q.db, `
UPDATE owner_sessions SET last_seen_at = $2
WHERE token_digest = $1 AND expires_at > $2 AND last_seen_at <= $3
RETURNING `+ownerSessionCols, tokenDigest, now, now-OwnerSeenEvery.Milliseconds())
		if errors.Is(err, ErrNotFound) {
			s, err = queryOne[OwnerSession](ctx, q.db, `
SELECT `+ownerSessionCols+` FROM owner_sessions WHERE token_digest = $1 AND expires_at > $2`, tokenDigest, q.nowMs())
		}
		return err
	})
	if err == nil && s.ExpiresAt <= q.nowMs() {
		// The guarded update may have waited for the row lock past the session's
		// expiry; its bound was taken before the wait.
		err = ErrNotFound
	}
	if err != nil {
		return OwnerSession{}, fmt.Errorf("store: owner session: %w", err)
	}
	return s, nil
}

// DeleteOwnerSession signs a session out. Deleting a missing session is not an
// error.
func (q *Queries) DeleteOwnerSession(ctx context.Context, tokenDigest string) error {
	if _, err := q.db.Exec(ctx, "DELETE FROM owner_sessions WHERE token_digest = $1", tokenDigest); err != nil {
		return fmt.Errorf("store: delete owner session: %w", mapErr(err))
	}
	return nil
}
