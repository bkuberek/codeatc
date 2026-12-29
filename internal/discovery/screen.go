package discovery

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/discovery/merge"
	dtmux "github.com/bkuberek/codeatc/internal/discovery/tmux"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/tmux"
)

type screenObservation struct {
	readAt, idleSince time.Time
	evidence          screenEvidence
	generation        int
	pane              string
	idle, dialog      bool
}

type screenEvidence struct {
	recordAt                        time.Time
	registryUpdated, registryStatus int64
	fileSize                        int64
	fileInode                       uint64
	state, reason                   string
}

// screenEvidence follows provider records, excluding descendant CPU and background
// transcript activity: a background process can outlive the main prompt.
func (e *Engine) screenEvidence(r *record, s merge.Session) screenEvidence {
	evidence := screenEvidence{recordAt: s.LastRecordAt, state: s.State.State, reason: s.State.Reason}
	if reg := s.Registry; reg != nil {
		evidence.registryUpdated, evidence.registryStatus = reg.UpdatedAt, reg.StatusUpdatedAt
	}
	if t := e.transcripts[r.psid]; t != nil {
		evidence.fileSize, evidence.fileInode = t.tail.size, t.tail.inode
	}
	if t := e.threads[s.ThreadID]; t != nil {
		evidence.fileSize, evidence.fileInode = t.tail.size, t.tail.inode
	}
	return evidence
}

func (e *Engine) screenState(ctx context.Context, r *record, s merge.Session) merge.Derived {
	reader, ok := e.cfg.Tmux.(dtmux.ScreenSource)
	if !ok || s.Pane == nil || s.Headless || s.Pane.Dead {
		r.screen = screenObservation{}
		return s.State
	}
	o := &r.screen
	evidence := e.screenEvidence(r, s)
	pane := s.Pane.SocketPath + ":" + s.Pane.Target()
	if o.generation != r.generation || o.pane != pane {
		*o = screenObservation{evidence: evidence, generation: r.generation, pane: pane}
	} else if o.evidence != evidence {
		// Provider activity clears idle conclusions immediately without
		// turning every appended record into another capture-pane subprocess.
		// A dialog remains authoritative until a new capture shows it dismissed.
		*o = screenObservation{evidence: evidence, generation: r.generation, pane: pane, readAt: o.readAt, dialog: o.dialog}
	}
	if o.readAt.IsZero() || e.now.Sub(o.readAt) >= e.iv.Panes {
		view, err := reader.Screen(ctx, s.Pane.SocketPath, s.Pane.PaneID)
		o.readAt = e.now
		if err != nil {
			o.idle, o.dialog, o.idleSince = false, false, time.Time{}
			return s.State
		}
		o.dialog = permissionDialog(view)
		o.idle = !o.dialog && idleScreen(view)
		if !o.idle {
			o.idleSince = time.Time{}
		} else if o.idleSince.IsZero() {
			o.idleSince = e.now
		}
	}
	if o.dialog {
		return merge.Derived{State: protocol.StateWaitingForInput, Reason: protocol.StateReasonAwaitingPermission, Source: protocol.SourceProcess, At: o.readAt}
	}
	debounce := ScreenIdleDebounce
	if e.cfg.Scale > 0 {
		debounce = time.Duration(float64(debounce) * e.cfg.Scale)
	}
	if s.State.State == protocol.StateWorking && o.idle && o.readAt.After(o.idleSince) && o.readAt.Sub(o.idleSince) >= debounce {
		return merge.Derived{State: protocol.StateIdle, Reason: "idle_by_screen", Source: protocol.SourceProcess, At: o.readAt}
	}
	return s.State
}

var screenANSI = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

func idleScreen(view string) bool {
	// The shared composer parser rejects busy spinners, queued messages, search
	// overlays, and nonempty drafts. Require the idle footer as additional evidence.
	if !tmux.EmptyCommandPrompt(view) {
		return false
	}
	plain := screenANSI.ReplaceAllString(view, "")
	lines := strings.Split(plain, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "❯") || strings.HasPrefix(strings.TrimSpace(lines[i]), "›") {
			footer := strings.Join(lines[i+1:], "\n")
			return strings.Contains(footer, "? for shortcuts") || strings.Contains(footer, "shift+tab to cycle")
		}
	}
	return false
}

var dialogQuestion = regexp.MustCompile(`(?i)^(do you want to (?:proceed|allow|run|execute|apply)|would you like to (?:proceed|allow|run|apply)|allow |trust this (?:folder|directory)|do you trust this (?:folder|directory))`)
var dialogChoice = regexp.MustCompile(`^[1-9][0-9]*\.\s+\S`)

func permissionDialog(view string) bool {
	lines := strings.Split(strings.TrimSpace(screenANSI.ReplaceAllString(view, "")), "\n")
	// Only a question followed by an active numbered menu qualifies. A later
	// composer means the menu is conversation history, even if still visible.
	question, choices := false, 0
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if dialogQuestion.MatchString(line) {
			question, choices = true, 0
			continue
		}
		if !question {
			continue
		}
		option := strings.TrimSpace(strings.TrimLeft(line, "❯›> "))
		if dialogChoice.MatchString(option) {
			choices++
			continue
		}
		if strings.HasPrefix(line, "❯") || strings.HasPrefix(line, "›") {
			question, choices = false, 0
		}
	}
	return question && choices >= 2
}
