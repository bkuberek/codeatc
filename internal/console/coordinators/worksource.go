package coordinators

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// WorkSource exposes only names already known to an open Work hub, not a read.
type WorkSource interface {
	CachedLinearProjects(projectID, ref string, config json.RawMessage) map[string]string
	// CachedItemPriority is the priority of an item in the project's open Work hub, when it knows one.
	CachedItemPriority(projectID, itemID string) (int, bool)
}

// WithWork reuses project names in briefs without opening a tracker relay.
func WithWork(source WorkSource) Option { return func(m *Module) { m.work = source } }

func (m *Module) nameLinearProjects(p store.Project, t *briefTool) {
	if m.work == nil || t.Kind != protocol.TrackerLinear {
		return
	}
	config, err := protocol.ParseTrackerConfig(p.TrackerKind, p.TrackerConfig)
	if err != nil || (config.Scope == "" && len(config.Projects) == 0) {
		return
	}
	names := m.work.CachedLinearProjects(p.ID, deref(p.TrackerRef), p.TrackerConfig)
	if names == nil {
		return
	}
	t.WorkSnapshot = true
	if len(names) == 0 {
		return
	}
	ids := make([]string, 0, len(names))
	for id := range names {
		ids = append(ids, id)
	}
	if t.Scope == "" {
		if len(config.Projects) > 0 {
			ids = slices.Clone(config.Projects)
		} else if config.Project != "" {
			ids = []string{config.Project}
		}
	}
	slices.Sort(ids)
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		name := names[id]
		if name == "" {
			parts = append(parts, id)
		} else {
			name = string([]rune(name)[:min(len([]rune(name)), 128)])
			parts = append(parts, strconv.Quote(name+" ("+id+")"))
		}
	}
	t.ProjectNames = strings.Join(parts, ", ")
}
