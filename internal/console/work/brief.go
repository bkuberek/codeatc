package work

import (
	"bytes"
	"encoding/json"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// CachedLinearProjects returns names already in a matching live Work hub. It
// opens no hub or relay and performs no database or tracker read.
func (m *Module) CachedLinearProjects(projectID, ref string, config json.RawMessage) map[string]string {
	m.mu.Lock()
	h := m.hubs[projectID]
	m.mu.Unlock()
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.snapshot == nil || h.target.kind != protocol.TrackerLinear || h.target.ref != ref || !bytes.Equal(h.target.config, config) {
		return nil
	}
	projects := map[string]string{}
	for _, item := range h.snapshot.Items {
		if item.ProjectID != "" {
			projects[item.ProjectID] = item.ProjectName
		}
	}
	return projects
}
