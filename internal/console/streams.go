package console

import (
	"context"
	"errors"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// nameStreams sets the stream of each view whose session works for one, with one read for all of them. views[i] is
// the view of sessions[i].
func (c *Console) nameStreams(ctx context.Context, sessions []store.Session, views []SessionView) error {
	var ids []string
	for _, s := range sessions {
		if s.StreamID != nil {
			ids = append(ids, *s.StreamID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	streams, err := c.st.StreamsByID(ctx, ids)
	if err != nil {
		return err
	}
	for i, s := range sessions {
		if s.StreamID == nil {
			continue
		}
		if stream, ok := streams[*s.StreamID]; ok {
			views[i].Stream = &SessionStream{ID: stream.ID, Slug: stream.Slug, Name: stream.Name}
		}
	}
	return nil
}

// streamFilter is the stream ?stream= names (console-api.md, "Sessions"): a stream's ID, or its slug within the
// project ?project= names. A stream that is not there is 404 not_found.
func (c *Console) streamFilter(ctx context.Context, named, project string) (string, error) {
	if protocol.ValidULID(named) {
		streams, err := c.st.StreamsByID(ctx, []string{named})
		if err != nil {
			return "", err
		}
		if s, ok := streams[named]; ok && (project == "" || s.ProjectID == project) {
			return s.ID, nil
		}
	}
	if project == "" {
		return "", protocol.Invalid("stream names a stream by its ID, or by its slug with project")
	}
	p, err := c.st.GetProject(ctx, project)
	if errors.Is(err, store.ErrNotFound) {
		p, err = c.st.GetProjectBySlug(ctx, project)
	}
	if errors.Is(err, store.ErrNotFound) {
		return "", protocol.NewError(protocol.CodeNotFound, "there is no project %q", project)
	}
	if err != nil {
		return "", err
	}
	s, err := c.st.FindStream(ctx, p.ID, named)
	if errors.Is(err, store.ErrNotFound) {
		return "", protocol.NewError(protocol.CodeNotFound, "project %s has no stream %q", p.Slug, named)
	}
	return s.ID, err
}
