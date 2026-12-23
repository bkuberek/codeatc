package store

import (
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// NewULID returns a 26-character ULID stamped with now: 48 bits of millisecond
// time and 80 random bits in Crockford base32. It is protocol.NewULIDAt, so
// the console and the daemons generate one format. It is not monotonic within a
// millisecond.
func NewULID(now time.Time) string { return protocol.NewULIDAt(now) }
