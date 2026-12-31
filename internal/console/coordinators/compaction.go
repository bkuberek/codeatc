package coordinators

import (
	"context"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// CompactInstructions is what a Claude Code coordinator's automatic /compact asks it to keep (coordinators.md,
// "Compaction"). Codex's /compact takes no instructions, so a Codex coordinator gets a plain /compact.
const CompactInstructions = "Keep: every lane in flight (handle, item, branch, state, what it waits on); each item you are tracking " +
	"and its state; decisions pending and whose they are; the owner's answers and instructions still in force; your " +
	"brief's rules. Drop the detail of finished tasks."

// queueCompactions queues /compact for each coordinator that is between tasks, idle with nothing waiting for it, and
// whose context is at or above its project's coordinator_compact_above_tokens. A threshold of 0 is off. The console
// queues it through the coordinator's own command queue (self_commands), as the system, and records
// session.compaction_queued; typing it is typeSelfCommands' job. A compaction is never queued over a command already
// waiting, and the coordinator is not told: a notice would wake it.
func (m *Module) queueCompactions(ctx context.Context) {
	candidates, err := m.st.CompactionCandidates(ctx)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("coordinators between tasks could not be read", "error", err)
		}
		return
	}
	if len(candidates) == 0 {
		return
	}
	thresholds := make(map[string]int64, len(candidates))
	lanes := make([]string, 0, len(candidates))
	for _, c := range candidates {
		p, err := m.st.GetProject(ctx, c.ProjectID)
		if err != nil {
			if ctx.Err() == nil {
				m.log.Warn("a project's compaction threshold could not be read", "project", c.ProjectID, "error", err)
			}
			continue
		}
		if t := p.EconomySettings().CoordinatorCompactAboveTokens; t > 0 {
			thresholds[c.LaneID] = t
			lanes = append(lanes, c.LaneID)
		}
	}
	if len(lanes) == 0 {
		return
	}
	use, err := m.st.LatestContextUse(ctx, lanes)
	if err != nil {
		if ctx.Err() == nil {
			m.log.Warn("coordinators' context use could not be read", "error", err)
		}
		return
	}
	queued := false
	for _, c := range candidates {
		threshold, ok := thresholds[c.LaneID]
		u, known := use[c.LaneID]
		// A reading taken at or before the last compaction (or the generation's start) still shows the context as it
		// was: usage.session comes at most once a minute, so it can lag a compaction that was just typed.
		if !ok || !known || u.UsedTokens == nil || u.TakenAt <= c.Since || *u.UsedTokens < threshold {
			continue
		}
		in := protocol.LabCommand{LaneID: c.LaneID, Command: protocol.CommandCompact}
		if c.Provider == protocol.ProviderClaude {
			in.Instructions = CompactInstructions
		}
		command, text, err := protocol.CommandText(c.Provider, in)
		if err != nil {
			m.log.Warn("a coordinator's compaction could not be made", "lane", c.LaneID, "provider", c.Provider, "error", err)
			continue
		}
		ok, err = m.st.QueueCompaction(ctx, store.SelfCommand{
			LaneID: c.LaneID, Generation: c.Generation, Command: command, Text: text, InstructionsBytes: len(in.Instructions),
			ActorKind: store.SystemActor.Kind, ActorID: store.SystemActor.ID,
		}, store.CompactionQueued{
			ContextUsedTokens: *u.UsedTokens, ThresholdTokens: threshold, TriggerLaneID: c.TriggerLaneID, TriggerReason: c.TriggerReason,
		})
		if err != nil {
			if ctx.Err() == nil {
				m.log.Warn("a coordinator's compaction could not be queued", "lane", c.LaneID, "error", err)
			}
			continue
		}
		if ok {
			queued = true
			m.log.Info("queued a compaction for a coordinator between tasks", "lane", c.LaneID, "context_used_tokens", *u.UsedTokens,
				"threshold_tokens", threshold, "trigger", c.TriggerHandle, "trigger_reason", c.TriggerReason)
		}
	}
	if queued {
		m.hub.Poke()
	}
}
