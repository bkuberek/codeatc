package discovery

import (
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/discovery/merge"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// prepareHandoffs transfers a managed owner's cache before compose can emit its end. A successful
// process scan and an exact launch/pane match distinguish replacement from a nested agent.
func (e *Engine) prepareHandoffs(sessions []merge.Session) {
	if e.tableErr != nil {
		return
	}
	owners := map[string]int{}
	live := map[protocol.ProcessKey]bool{}
	for _, s := range sessions {
		live[protocol.ProcessKey{PID: s.Proc.PID, ProcessStartedAt: s.Proc.StartedAt()}] = true
		if s.Pane != nil && s.Pane.Managed() {
			owners[s.Pane.Lane]++
		}
	}
	for _, s := range sessions {
		pane := s.Pane
		if pane == nil || !pane.Managed() || !protocol.ValidULID(pane.Launch) || owners[pane.Lane] != 1 {
			continue
		}
		if current := e.lanes.get(s.Proc.PID, s.Proc.StartedAt(), ""); current != nil && current.Adopted {
			continue
		}
		generation, err := strconv.Atoi(pane.Generation)
		if err != nil || generation < 1 {
			continue
		}
		e.rememberWrapperLaunch(s)
		var previous *laneEntry
		for _, entry := range e.lanes.entries {
			if entry.PID == s.Proc.PID && entry.StartedAt == s.Proc.StartedAt() {
				continue
			}
			if entry.LaneID != pane.Lane || entry.Provider != s.Provider || entry.Adopted ||
				entry.LaunchID != pane.Launch || entry.PaneSocket != pane.SocketPath ||
				paneIdentity(entry.PaneTarget) != paneIdentity(pane.Target()) ||
				entry.PaneGeneration != pane.Generation {
				continue
			}
			if previous != nil {
				previous = nil
				break
			}
			previous = entry
		}
		if previous == nil {
			continue
		}
		key := protocol.ProcessKey{PID: previous.PID, ProcessStartedAt: previous.StartedAt}
		if live[key] {
			continue
		} // the old owner is still a session: this is not a handoff
		if p, alive := e.table.Get(key.PID); alive && p.StartedAt() == key.ProcessStartedAt {
			// Only the actual launch wrapper may live on. A previously bound owner is ineligible,
			// even when a source read failed to identify it during this cycle.
			if previous.BoundOwner || pane.PID != key.PID || (s.ProviderSessionID == "" && s.Proc.PPID != key.PID) || !e.table.LauncherPath(key.PID, s.Proc.PID) {
				continue
			}
		}
		e.transferOwner(s, previous)
	}
}

func paneIdentity(target string) string {
	_, pane, ok := strings.Cut(target, ":")
	if !ok {
		return ""
	}
	return pane
}

// rememberWrapperLaunch covers a wrapper the launch recorded before discovery saw any session.
func (e *Engine) rememberWrapperLaunch(s merge.Session) {
	pane := s.Pane
	for key, launch := range e.launch {
		if key.PID != pane.PID || launch.LaunchID != pane.Launch || launch.LaneID != pane.Lane || launch.Provider != s.Provider || strconv.Itoa(launch.Generation) != pane.Generation {
			continue
		}
		entry := e.lanes.touch(s.Provider, key.PID, key.ProcessStartedAt, "", e.now)
		if entry.Adopted {
			continue
		}
		entry.LaneID, entry.Generation = launch.LaneID, max(entry.Generation, launch.Generation)
		if entry.ProviderSessionID == "" {
			entry.ProviderSessionID = launch.ProviderSessionID
		}
		entry.LaunchID, entry.PaneSocket, entry.PaneTarget = pane.Launch, pane.SocketPath, pane.Target()
		entry.PaneGeneration = pane.Generation
	}
}

func (e *Engine) transferOwner(s merge.Session, previous *laneEntry) {
	oldKey := protocol.ProcessKey{PID: previous.PID, ProcessStartedAt: previous.StartedAt}
	for key, r := range e.records {
		if r.proc.PID == previous.PID && r.proc.StartedAt() == previous.StartedAt && r.laneID == previous.LaneID {
			e.flush(r, true)
			e.emitUsage(r, true)
			delete(e.records, key) // no session.ended: the lane continues under the replacement
		}
	}
	if r := e.records[s.Key]; r != nil {
		if r.laneID != "" && r.laneID != previous.LaneID {
			e.abandon(r.laneID)
		}
		delete(e.records, s.Key)
	}
	next := *previous
	// An older daemon may already have discovered the native owner but kept the pane PID in the
	// console. Keep that process's conversation generation while correcting the console's owner key.
	if current := e.lanes.get(s.Proc.PID, s.Proc.StartedAt(), ""); current != nil &&
		!current.Adopted && current.Provider == s.Provider &&
		(current.LaneID == "" || current.LaneID == previous.LaneID) && current.Generation >= next.Generation {
		next.Generation, next.ProviderSessionID = current.Generation, current.ProviderSessionID
	}
	next.PID, next.StartedAt, next.LastSeenAt = s.Proc.PID, s.Proc.StartedAt(), e.now.UnixMilli()
	next.ReplacesProcess = &oldKey
	next.BoundOwner = false
	e.lanes.entries[laneKey(next.PID, next.StartedAt, "")] = &next
	delete(e.lanes.entries, laneKey(previous.PID, previous.StartedAt, previous.Thread))
	e.lanes.dirty = true
	delete(e.launch, oldKey)
}

func (e *Engine) rememberOwner(r *record, row *protocol.SessionRow) {
	entry := e.lanes.get(r.proc.PID, r.proc.StartedAt(), r.laneThread())
	if entry == nil {
		return
	}
	if row.Kind == protocol.KindManaged && row.LaunchID != "" && row.TmuxConsole {
		if entry.LaneID != r.laneID || entry.Generation != r.generation || entry.LaunchID != row.LaunchID || entry.PaneSocket != row.TmuxSocket || entry.PaneTarget != row.TmuxTarget || entry.PaneGeneration != r.sess.Pane.Generation {
			entry.LaneID, entry.Generation = r.laneID, r.generation
			entry.LaunchID, entry.PaneSocket, entry.PaneTarget = row.LaunchID, row.TmuxSocket, row.TmuxTarget
			entry.PaneGeneration = r.sess.Pane.Generation
			e.lanes.dirty = true
		}
		if !entry.BoundOwner && r.sess.ProviderSessionID != "" && r.sess.Method != protocol.BindFlag {
			entry.BoundOwner = true
			e.lanes.dirty = true
		}
		row.ReplacesProcess = entry.ReplacesProcess
	}
}
