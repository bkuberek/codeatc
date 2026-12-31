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
	head := cut("You work for the stream "+oneLine(stream.Name, protocol.MaxStreamName)+" ("+stream.Slug+") of the project "+project.Slug+". "+
		"Report to "+protocol.StreamCoordinatorAddress(project.Slug, stream.Slug)+".", maxStreamBlock)
	// The notes sentence goes whole or not at all: a cut one would name a wrong file and lose "never write them".
	if stream.NotesPath != nil && stream.NotesRoot != nil {
		notes := " Read the stream's notes first: " + *stream.NotesPath + " in " + *stream.NotesRoot + " (atc_project lists where it is); read them, never write them."
		if len(head)+len(notes) <= maxStreamBlock {
			head += notes
		}
	}
	if len(stream.Paths) == 0 {
		return head
	}
	return head + "\nThe stream owns these paths; agree with its coordinator before you change a file outside them:\n- " + strings.Join(stream.Paths, "\n- ")
}

// restream swaps the stream block a relaunch's prompt holds, old, for block, the one of the session's stream as it is
// now: the stream's name, notes or paths may have changed since, or the stream was deleted, and then block is "" and
// the old one goes with the blank line that set it apart (coordinators.md, "Opening prompts"). It answers the prompt
// and the block it now holds: "" when the prompt held no old block, which a relaunch with a prompt of its own replaces.
func restream(prompt, old, block string) (string, string) {
	if old == "" || !strings.Contains(prompt, old) {
		return prompt, ""
	}
	if block != "" {
		return strings.Replace(prompt, old, block, 1), block
	}
	for _, part := range []string{"\n\n" + old, old + "\n\n", old} {
		if strings.Contains(prompt, part) {
			return strings.Replace(prompt, part, "", 1), ""
		}
	}
	return prompt, ""
}

// relaunchStreamBlock is the stream block of a relaunched worker: its stream's as the stream is now, "" for a session
// with no stream or a stream deleted since its launch, which cleared the session's stream_id.
func (m *Module) relaunchStreamBlock(ctx context.Context, s store.Session, project store.Project) (string, error) {
	if s.StreamID == nil || cmpOr(s.Role, protocol.RoleWorker) != protocol.RoleWorker {
		return "", nil
	}
	streams, err := m.routes.Store().StreamsByID(ctx, []string{*s.StreamID})
	if err != nil {
		return "", err
	}
	stream, ok := streams[*s.StreamID]
	if !ok || stream.ProjectID != project.ID {
		return "", nil
	}
	return StreamBlock(project, &stream), nil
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
