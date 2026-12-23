package usage

import (
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/otel"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// SessionInfo is what atcd knows of a session when it labels a data point: the discovery record that matches the
// point's provider session ID (metrics.md, "Joining sessions").
type SessionInfo struct {
	Provider   string
	PSID       string
	LaneID     string
	Generation int
	Kind       string
	CWD        string
	State      string
	// Project is the label of the project the working directory resolves to.
	Project Project
}

// SessionList is what the usage collector reads of session discovery: daemon.SessionSource implements it.
type SessionList interface {
	Snapshot() (rows []protocol.SessionRow, complete bool)
}

// directoryRefresh is how old the snapshot a lookup uses may be. The snapshot answers from memory, so this only
// bounds how much work a burst of points does.
const directoryRefresh = time.Second

// resolvedKeep bounds the sessions the directory remembers after discovery stops listing them, so a point that
// arrives a few seconds after its session ended, or after /clear changed the ID, still finds its lane.
const resolvedKeep = 2048

// directory looks sessions up by provider and provider session ID.
type directory struct {
	list     SessionList
	projects *ProjectResolver
	now      func() time.Time

	mu       sync.Mutex
	loadedAt time.Time
	live     map[string]SessionInfo
	resolved map[string]SessionInfo
	order    []string
	working  map[string]SessionInfo
}

func newDirectory(list SessionList, projects *ProjectResolver, now func() time.Time) *directory {
	return &directory{list: list, projects: projects, now: now, live: map[string]SessionInfo{}, resolved: map[string]SessionInfo{}}
}

func sessionKey(provider, psid string) string { return provider + "/" + psid }

// refresh reads the snapshot when the one in hand is old.
func (d *directory) refresh() {
	if d.list == nil {
		return
	}
	now := d.now()
	if !d.loadedAt.IsZero() && now.Sub(d.loadedAt) < directoryRefresh {
		return
	}
	d.loadedAt = now
	rows, _ := d.list.Snapshot()
	d.live = make(map[string]SessionInfo, len(rows))
	d.working = map[string]SessionInfo{}
	for _, row := range rows {
		if row.ProviderSessionID == "" || row.State == protocol.StateEnded {
			continue
		}
		info := SessionInfo{
			Provider: row.Provider, PSID: row.ProviderSessionID, LaneID: string(row.LaneID), Generation: row.Generation,
			Kind: row.Kind, CWD: row.CWD, State: row.State, Project: d.project(row),
		}
		d.live[sessionKey(row.Provider, row.ProviderSessionID)] = info
		if row.Provider == protocol.ProviderCodex && row.State == protocol.StateWorking {
			d.working[row.ProviderSessionID] = info
		}
		if info.LaneID != "" {
			d.remember(info)
		}
	}
}

// project places a session: by its working directory, and by the registry ID of its row when it has no
// directory to resolve.
func (d *directory) project(row protocol.SessionRow) Project {
	if row.CWD != "" {
		return d.projects.Resolve(row.CWD)
	}
	if row.ProjectID != "" {
		for _, p := range d.projects.registry() {
			if p.ID == row.ProjectID {
				return Project{ID: p.ID, Label: p.Slug}
			}
		}
	}
	return Project{Label: Unassigned}
}

func (d *directory) remember(info SessionInfo) {
	key := sessionKey(info.Provider, info.PSID)
	if _, ok := d.resolved[key]; !ok {
		d.order = append(d.order, key)
		if len(d.order) > resolvedKeep {
			delete(d.resolved, d.order[0])
			d.order = d.order[1:]
		}
	}
	d.resolved[key] = info
}

// find returns the session of a provider session ID. The second result says whether the lane is known: a record
// whose lane the console has not assigned yet is returned, so that the caller may use its project, but is
// not yet attributable.
func (d *directory) find(provider, psid string) (SessionInfo, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refresh()
	key := sessionKey(provider, psid)
	if info, ok := d.live[key]; ok {
		return info, true
	}
	info, ok := d.resolved[key]
	return info, ok
}

// workingCodex returns the provider session IDs of the Codex sessions that are working now.
func (d *directory) workingCodex() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refresh()
	out := make([]string, 0, len(d.working))
	for psid := range d.working {
		out = append(out, psid)
	}
	return out
}

// labels returns the labels of a data point: the attributes atcd sets on every point it aggregates or forwards.
// The machine, the worker and the provider always come from atcd; a point of a session atcd does not know carries
// the project unassigned and, when it names one, its provider session ID (metrics.md, "Labels").
func labels(machine, provider, psid string, info *SessionInfo) map[string]any {
	out := map[string]any{otel.LabelHostName: machine, otel.LabelWorker: machine, otel.LabelProject: Unassigned}
	if provider != "" {
		out[otel.LabelProvider] = provider
	}
	if psid != "" {
		out[otel.LabelSessionID] = psid
	}
	if info == nil {
		return out
	}
	out[otel.LabelProject] = info.Project.Label
	if info.LaneID != "" {
		out[otel.LabelLaneID] = info.LaneID
		out[otel.LabelGeneration] = int64(info.Generation)
	}
	if info.Kind != "" {
		out[otel.LabelKind] = info.Kind
	}
	return out
}
