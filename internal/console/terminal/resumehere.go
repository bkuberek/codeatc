package terminal

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// PathResumeHere is the owner's Resume here of an ended observed session (terminal.md, "Resume here"). It is a
// browser route only: no daemon route, atc command or MCP tool reaches it.
const PathResumeHere = "/v1/sessions/{lane_id}/resume-here"

// ResumeHereRequest is the body of PathResumeHere; every field is optional.
type ResumeHereRequest struct {
	// Project is the new lane's project, by ID or slug: the observed session's by default, and required when it has
	// none.
	Project        string               `json:"project,omitempty"`
	Name           string               `json:"name,omitempty"`
	Prompt         string               `json:"prompt,omitempty"`
	Effort         string               `json:"effort,omitempty"`
	Model          string               `json:"model,omitempty"`
	PermissionMode string               `json:"permission_mode,omitempty"`
	AddDirs        []string             `json:"add_dirs,omitempty"`
	CodexConfig    protocol.CodexConfig `json:"codex_config,omitempty"`
	LaunchID       string               `json:"launch_id,omitempty"`
	ExpiresInMs    int64                `json:"expires_in_ms,omitempty"`
	// Override resumes over the machine's safeties that a first request was refused for (terminal.md, "Owner
	// override"): Resume here is the owner's launch from the console, checked as the launch route is.
	Override bool `json:"override,omitempty"`
}

// shape checks what needs no session: the launch ID, the expiry, the prompt, the name and the options' shapes.
func (b ResumeHereRequest) shape() error {
	switch {
	case b.LaunchID != "" && !protocol.ValidULID(b.LaunchID):
		return protocol.Invalid("launch_id is a ULID")
	case b.ExpiresInMs < 0:
		return protocol.Invalid("expires_in_ms is a positive number of milliseconds")
	case len(b.Prompt) > MaxPromptBytes:
		return protocol.Invalid("the prompt is longer than %d bytes", MaxPromptBytes)
	}
	if name := strings.TrimSpace(b.Name); name != "" {
		if err := protocol.ValidSessionName(name); err != nil {
			return protocol.Invalid("%s", err)
		}
	}
	if err := protocol.ValidateLaunchOptions(protocol.LaunchOptions{AddDirs: b.AddDirs, CodexConfig: b.CodexConfig, Effort: b.Effort}, ""); err != nil {
		return protocol.Invalid("%s", err)
	}
	return nil
}

// ResumeHere continues an ended observed session's conversation as a new managed lane: a directory launch in its
// working directory on its machine, of role driven, that resumes its provider session and names it in
// resumed_from_lane_id. The checks run in the order of terminal.md, "Resume here"; pause, hands-off, the limits and
// the autonomy level do not apply, because it is the owner's own launch, but the machine's safeties do, as for the
// owner's launch route, and override goes over them. It is idempotent on the launch ID.
func (m *Module) ResumeHere(ctx context.Context, laneID string, body ResumeHereRequest, by store.Actor) (Launched, error) {
	if err := body.shape(); err != nil {
		return Launched{}, err
	}
	st := m.routes.Store()
	observed, err := st.GetSession(ctx, laneID)
	if errors.Is(err, store.ErrNotFound) {
		return Launched{}, protocol.NewError(protocol.CodeNotFound, "no session lane:%s", laneID)
	}
	if err != nil {
		return Launched{}, err
	}
	switch {
	case observed.Kind != store.KindObserved:
		return Launched{}, protocol.Invalid("the console launched this session: relaunch it from its page instead")
	case observed.Live():
		return Launched{}, protocol.NewError(protocol.CodeSessionAlive, "the session is still running: end it before resuming it here")
	case deref(observed.EndReason) == store.EndDormant:
		return Launched{}, protocol.NewError(protocol.CodeSessionAlive,
			"the session ended dormant: its Codex app-server daemon still runs and could take the thread up again")
	case deref(observed.ProviderSessionID) == "":
		return Launched{}, protocol.Invalid("the session has no provider session ID, so there is no conversation to resume")
	case deref(observed.CWD) == "" || protocol.ValidDirectory(*observed.CWD) != nil:
		return Launched{}, protocol.Invalid("the session has no working directory the console knows, so it cannot be resumed here")
	}
	// A repeat of the same launch ID answers the lane it made, though that lane now holds the conversation.
	if body.LaunchID != "" {
		if existing, found, err := m.existingLaunch(ctx, body.LaunchID); err != nil || found {
			if err != nil {
				return Launched{}, err
			}
			if deref(existing.ResumedFromLaneID) != observed.LaneID {
				return Launched{}, protocol.NewError(protocol.CodeLaunchIDConflict, "the launch ID was used for a different launch")
			}
			return Launched{Session: existing}, nil
		}
	}
	if err := m.CheckConversation(ctx, observed.Provider, *observed.ProviderSessionID); err != nil {
		return Launched{}, err
	}
	project := body.Project
	if project == "" {
		project = deref(observed.ProjectID)
	}
	if project == "" {
		return Launched{}, protocol.Invalid("the session belongs to no project: name the project to resume it in")
	}
	name := strings.TrimSpace(body.Name)
	if title := strings.TrimSpace(deref(observed.Title)); name == "" && title != "" && protocol.ValidSessionName(title) == nil {
		name = title
	}
	return m.Launch(ctx, LaunchRequest{
		LaunchID: body.LaunchID, Machine: observed.MachineID, Project: project, Provider: observed.Provider, Name: name,
		Mode: protocol.ModeDirectory, Directory: *observed.CWD, Prompt: body.Prompt, Model: body.Model, Effort: body.Effort, PermissionMode: body.PermissionMode,
		ResumeProviderSessionID: *observed.ProviderSessionID, ExpiresInMs: body.ExpiresInMs,
		AddDirs: body.AddDirs, CodexConfig: body.CodexConfig, resumedFrom: observed.LaneID, Safety: OwnerSafety(body.Override),
	}, by)
}

// postResumeHere is `POST /v1/sessions/{lane_id}/resume-here`: 201 for a new lane, 200 for a repeat of its launch ID.
func (m *Module) postResumeHere(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var body ResumeHereRequest
	if r.ContentLength != 0 {
		if err := protocol.DecodeBody(w, r, &body); err != nil {
			return err
		}
	}
	launched, err := m.ResumeHere(r.Context(), r.PathValue("lane_id"), body, store.OwnerActor(owner.Login))
	if err != nil {
		return err
	}
	status := http.StatusOK
	if launched.Created {
		status = http.StatusCreated
	}
	s := launched.Session
	protocol.WriteJSON(w, status, map[string]any{
		"lane_id": s.LaneID, "handle": s.Handle, "launch_id": deref(s.LaunchID), "machine_id": s.MachineID, "state": s.State,
		"generation": s.Generation, "expires_at": deref(s.LaunchExpiresAt), "resumed_from_lane_id": s.ResumedFromLaneID,
		"created": launched.Created,
	})
	return nil
}
