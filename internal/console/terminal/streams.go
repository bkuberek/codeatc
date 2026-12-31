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
		if req.Lead > 0 {
			return protocol.Invalid("a lead is launched into a stream: name it")
		}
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
	if req.Lead > 0 {
		return m.settleLeadBlock(ctx, req, project)
	}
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

// settleLeadBlock sets the lead block of a lead's launch into its settled stream: a sub-lead reports to the handle of
// the lead that launched it, read from the launching lane.
func (m *Module) settleLeadBlock(ctx context.Context, req *LaunchRequest, project store.Project) error {
	reportTo := protocol.AddressCoordinator + project.Slug
	if req.Lead > 1 {
		lead, err := m.routes.Store().GetSession(ctx, req.CoordinatorLaneID)
		if err != nil {
			return err
		}
		reportTo = lead.Handle
	}
	req.leadBlock = LeadBlock(project, req.stream, req.Lead, reportTo)
	return nil
}

// LeadBlock is what the opening prompt of an on-demand lead (lead 1) or a sub-lead (lead 2) says before the task its
// launcher gave (coordinators.md, "Leads"): the stream it leads, what it may launch at the project's lead_depth, whom it
// reports to, when it is done, and the stream's notes and paths. A stream coordinator's brief can hold it as is. It is
// "" without a stream.
func LeadBlock(project store.Project, stream *store.Stream, lead int, reportTo string) string {
	if stream == nil || lead < 1 {
		return ""
	}
	name := oneLine(stream.Name, protocol.MaxStreamName) + " (" + stream.Slug + ")"
	var b strings.Builder
	if lead > 1 {
		b.WriteString("You are a sub-lead of the stream " + name + " of the project " + project.Slug + ", launched by the lead " + reportTo +
			" for a batch of the stream's items. You hold the coordinator role for this stream alone: launch workers into it with " +
			"atc_launch, and nothing else (no role session, no lead).")
	} else {
		b.WriteString("You are the on-demand lead of the stream " + name + " of the project " + project.Slug + ". You hold the " +
			"coordinator role for this stream alone: launch its workers and on-demand role sessions with atc_launch, which go into " +
			"your stream, and act only on its sessions.")
		if project.LeadDepth >= 3 {
			b.WriteString(" You may launch one level of sub-lead into your stream for a batch of its items (atc_launch with lead: " +
				"true), under the project's max_leads and max_leads_per_stream; stop it once its batch is merged.")
		} else {
			b.WriteString(" You launch no lead.")
		}
	}
	b.WriteString(" Report to " + reportTo + ", and tell it when the batch you were given is merged: it stops you then.")
	if stream.NotesPath != nil && stream.NotesRoot != nil {
		b.WriteString(" Read the stream's notes first: " + *stream.NotesPath + " in " + *stream.NotesRoot + " (atc_project lists where it is).")
	}
	if len(stream.Paths) > 0 {
		b.WriteString("\nThe stream owns these paths; agree with the coordinator of another stream before its workers change a file outside them:\n- " +
			strings.Join(stream.Paths, "\n- "))
	}
	return b.String()
}

// joinBlock puts a console block before a launch's prompt, with a blank line between them.
func joinBlock(block, prompt string) string {
	switch {
	case block == "":
		return prompt
	case strings.TrimSpace(prompt) == "":
		return block
	}
	return block + "\n\n" + prompt
}

// handleRole is the role a new session's default handle names: lead for an on-demand lead or a sub-lead, whose role
// is coordinator, so that a lead's handle tells it from the project's coordinator.
func handleRole(role string, lead int) string {
	if lead > 0 {
		return "lead"
	}
	return role
}
