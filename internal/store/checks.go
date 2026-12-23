package store

import "regexp"

// The regex CHECKs of the Postgres schema that SQLite cannot hold, kept in Go before each write (data-model.md,
// Storage): machines.name (ValidMachineName), projects.slug and repositories.slug (ValidSlug), projects.color
// (colorPattern), and the two below.
var (
	sha256Pattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	windowNamePattern = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
)
