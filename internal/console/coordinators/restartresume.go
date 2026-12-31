package coordinators

import (
	"context"
	"errors"
	"fmt"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// resumeContextMaxPct is the context use at or above which the console's restart of a coordinator starts fresh
// instead of resuming (coordinators.md, "How the console applies this", Restart; decision R5): a conversation that
// full would compact at once, and a fresh coordinator reads the brief and its tools again.
const resumeContextMaxPct = 80

// Why a restart that was to resume starts fresh, as session.launch_requested records it in resume_skipped.
const (
	SkipNoProviderSession = "no_provider_session"
	SkipResumeFailed      = "resume_failed"
	SkipContextHigh       = "context_high"
	// SkipConversationInUse: a live session holds the conversation, such as one the owner resumed by hand.
	SkipConversationInUse = "conversation_in_use"
)

// resumeVerdict is whether a coordinator lane's ended generation can be resumed by the console's restart: skipped
// says why not, with the context use that decided a context_high.
type resumeVerdict struct {
	generation int
	skipped    string
	contextPct *float64
}

// restartPlan decides what the console's own restart of a coordinator it launched does: resume the last generation's
// conversation when the project's coordinator_restart_resume is on and none of the fallbacks holds, checked in
// order: no provider session ID, the last generation was a resume that failed to launch, its context use was at or
// above resumeContextMaxPct. The rows are read once per ended generation and kept in memory; nothing is written. A
// live holder of the conversation also starts fresh, and is looked up at each restart.
func (m *Module) restartPlan(ctx context.Context, p store.Project, current store.Session) (bool, resumeVerdict, error) {
	if !p.CoordinatorRestartResume {
		return false, resumeVerdict{}, nil
	}
	m.mu.Lock()
	known, ok := m.resumes[current.LaneID]
	m.mu.Unlock()
	if !ok || known.generation != current.Generation {
		var err error
		if known, err = m.readResumeVerdict(ctx, current); err != nil {
			return false, resumeVerdict{}, err
		}
		m.mu.Lock()
		if m.resumes == nil {
			m.resumes = map[string]resumeVerdict{}
		}
		m.resumes[current.LaneID] = known
		m.mu.Unlock()
	}
	if known.skipped != "" {
		return false, known, nil
	}
	if _, held, err := m.st.LiveConversationHolder(ctx, current.Provider, resumeConversation(current)); err != nil || held {
		return false, resumeVerdict{generation: current.Generation, skipped: SkipConversationInUse}, err
	}
	return true, known, nil
}

// resumeConversation is the conversation a resumed restart of a coordinator continues: the last generation's provider
// session ID, else, for a resumed generation that bound none (its launch expired, or failed), the conversation its
// launch tried to resume, which readResumeVerdict counts as its ID. The relaunch reads it again from the lane's row
// (terminal.RelaunchRequest.ResumeAttempted).
func resumeConversation(s store.Session) string {
	if id := deref(s.ProviderSessionID); id != "" {
		return id
	}
	return lastOptionsItem(s).ResumeProviderSessionID
}

// readResumeVerdict reads, for one ended generation, the start reason of the generation and its newest usage.
func (m *Module) readResumeVerdict(ctx context.Context, current store.Session) (resumeVerdict, error) {
	v := resumeVerdict{generation: current.Generation}
	m.resumeReads.Add(1)
	gen, err := m.st.GetGeneration(ctx, current.LaneID, current.Generation)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return v, err
	}
	resumed := err == nil && gen.StartReason == store.StartResume
	// A resumed generation that failed to launch bound no ID, but it had one: the conversation it tried to resume.
	if deref(current.ProviderSessionID) == "" && (!resumed || lastOptionsItem(current).ResumeProviderSessionID == "") {
		v.skipped = SkipNoProviderSession
		return v, nil
	}
	if resumed && deref(current.EndReason) == store.EndLaunchFailed {
		v.skipped = SkipResumeFailed
		return v, nil
	}
	usage, err := m.st.LatestSessionUsage(ctx, current.LaneID, current.Generation)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return v, err
	case usage.ContextPct != nil && *usage.ContextPct >= resumeContextMaxPct:
		pct := *usage.ContextPct
		v.skipped, v.contextPct = SkipContextHigh, &pct
	}
	return v, nil
}

// ResumeNotice is what the console's resumed restart of a coordinator sends instead of the opening prompt, so the
// coordinator does not wait at its prompt for a message (coordinators.md, "Opening prompts"). generation is the one
// the restart starts.
func ResumeNotice(generation int, endReason string) string {
	if endReason == "" {
		endReason = "unknown"
	}
	return fmt.Sprintf("The console restarted you as generation %d of this session, resuming your conversation, after the previous one ended (%s). "+
		"Check your workers with atc_sessions and your messages, then go on where you left off.", generation, endReason)
}

// resumable refuses the owner's resume of a coordinator lane: no ended lane the console launched (400 invalid), one
// with no provider session ID (400 invalid), or a conversation a live session holds (409 conversation_in_use).
func (m *Module) resumable(ctx context.Context, p store.Project, current *store.Session) error {
	switch {
	case current == nil || p.CoordinatorAdopted || current.Kind != store.KindManaged:
		return protocol.Invalid("%s has no coordinator the console launched to resume: start a new one", p.Slug)
	case current.Live():
		return protocol.Invalid("the coordinator of %s is running (lane:%s): release or stop it first", p.Slug, current.LaneID)
	case deref(current.ProviderSessionID) == "":
		return protocol.Invalid("the last generation of the coordinator of %s has no provider session ID, so there is no conversation to resume", p.Slug)
	}
	return m.term.CheckConversation(ctx, current.Provider, *current.ProviderSessionID)
}
