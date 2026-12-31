package terminal

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// maxStreamBlock bounds the stream block of a worker's opening prompt, without its paths (coordinators.md, "Opening
// prompts").
const maxStreamBlock = 600

// launchStream settles the stream a new launch works for (data-model.md, "Workstreams"): the one the request names,
// by ID or slug within the project, or, for a role session that serves a lane, that lane's. A stream the project does
// not have is 404 not_found, and naming another stream than the served lane's is 400 invalid.
func (m *Module) launchStream(ctx context.Context, req *LaunchRequest, project store.Project) error {
	st := m.routes.Store()
	named := strings.TrimSpace(req.Stream)
	var served string
	if req.ServedLaneID != "" {
		s, err := st.GetSession(ctx, req.ServedLaneID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		served = deref(s.StreamID)
	}
	if named == "" && served == "" {
		req.stream = nil
		return nil
	}
	id := served
	if named != "" {
		stream, err := st.FindStream(ctx, project.ID, named)
		if errors.Is(err, store.ErrNotFound) {
			return protocol.NewError(protocol.CodeNotFound, "the project %s has no stream %s", project.Slug, named)
		}
		if err != nil {
			return err
		}
		if served != "" && stream.ID != served {
			return protocol.Invalid("a role session that serves a lane works for that lane's stream: name no other stream")
		}
		id = stream.ID
	}
	streams, err := st.StreamsByID(ctx, []string{id})
	if err != nil {
		return err
	}
	stream, ok := streams[id]
	if !ok || stream.ProjectID != project.ID {
		return protocol.NewError(protocol.CodeNotFound, "the project %s has no such stream", project.Slug)
	}
	req.stream = &stream
	return nil
}

// StreamBlock is what a worker's opening prompt says about its stream (coordinators.md, "Opening prompts"): its
// name, the address it reports to, the paths it owns and the notes file to read first. It is "" without a stream.
func StreamBlock(project store.Project, stream *store.Stream) string {
	if stream == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("You work for the stream " + oneLine(stream.Name, protocol.MaxStreamName) + " (" + stream.Slug + ") of the project " + project.Slug + ". ")
	b.WriteString("Report to " + protocol.StreamCoordinatorAddress(project.Slug, stream.Slug) + ".")
	if stream.NotesPath != nil && stream.NotesRoot != nil {
		b.WriteString(" Read the stream's notes first: " + *stream.NotesPath + " in " + *stream.NotesRoot + " (atc_project lists where it is); read them, never write them.")
	}
	head := cut(b.String(), maxStreamBlock)
	if len(stream.Paths) == 0 {
		return head
	}
	return head + "\nThe stream owns these paths; agree with its coordinator before you change a file outside them:\n- " + strings.Join(stream.Paths, "\n- ")
}

// oneLine is s on one line, at most n bytes.
func oneLine(s string, n int) string {
	return cut(strings.Join(strings.Fields(s), " "), n)
}

// cut is s at most n bytes long, cut at a character's start.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
