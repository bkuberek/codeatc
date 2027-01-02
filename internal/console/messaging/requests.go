package messaging

import (
	"context"
	"fmt"

	"github.com/bkuberek/codeatc/internal/store"
)

// What the requests module (owner-requests.md) uses of messaging: a request's messages are messages, so it reads the
// directory as a send does and gives the copies of a request's files their bytes as a broadcast does.

// Directory is the live sessions as a send reads them: who can receive, and how each is best addressed.
type Directory struct{ b *book }

// LoadDirectory reads the live sessions, machines and projects once.
func LoadDirectory(ctx context.Context, q *store.Queries) (*Directory, error) {
	b, err := loadBook(ctx, q)
	if err != nil {
		return nil, err
	}
	return &Directory{b: b}, nil
}

// Sessions are the live sessions.
func (d *Directory) Sessions() []store.Session { return d.b.sessions }

// BestAddress is a session's best address, as the console's views show it.
func (d *Directory) BestAddress(s store.Session) string { return d.b.bestAddress(s) }

// MachineName is the name of a session's machine.
func (d *Directory) MachineName(s store.Session) string { return d.b.machineName(s) }

// Coordinators lists the live coordinators of the project p (stream "") or of one of its streams (an ID), oldest
// first, but the session except: a stream's coordinator is never the project's (coordinators.md, "Streams").
func (d *Directory) Coordinators(p store.Project, stream, except string) []store.Session {
	return d.b.liveCoordinators(p, stream, except)
}

// NamedCoordinator is the one of the live coordinators found that named names, else the only one, as
// coordinator:<project> picks it; false when none is.
func NamedCoordinator(found []store.Session, named *string) (store.Session, bool) {
	return namedCoordinator(found, named)
}

// Project returns a project the directory read, by ID.
func (d *Directory) Project(id string) (store.Project, bool) {
	p, ok := d.b.projects[id]
	return p, ok
}

// ShareFiles gives each copy of a file the bytes of its original, as a broadcast's recipients get theirs: copies[i]
// is a copy of originals[i].
func (m *Module) ShareFiles(originals, copies []store.Attachment) error {
	if len(originals) != len(copies) {
		return fmt.Errorf("share files: %d originals and %d copies", len(originals), len(copies))
	}
	for i := range copies {
		if err := m.files.share(originals[i].ID, copies[i].ID); err != nil {
			return fmt.Errorf("copy a file of a request: %w", err)
		}
	}
	return nil
}
