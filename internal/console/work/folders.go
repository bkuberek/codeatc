package work

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// PathFolderCheck is Check of a folder (folders.md, "Check"): the work module owns it, since it owns the one-read
// relays.
const PathFolderCheck = "/v1/projects/{project}/folders/{folder}/check"

// What Check found at a folder's path on one machine.
const (
	FolderOK          = "ok"
	FolderMissing     = "missing"
	FolderNotDir      = "not_dir"
	FolderRefused     = "refused"
	FolderUnreachable = "unreachable"
	FolderUnsupported = "unsupported"
)

// FolderCheckView is Check's answer for one machine.
type FolderCheckView struct {
	MachineID string              `json:"machine_id"`
	Machine   string              `json:"machine"`
	Path      string              `json:"path"`
	Status    string              `json:"status"`
	RealPath  string              `json:"real_path,omitempty"`
	Rule      string              `json:"rule,omitempty"`
	Git       *protocol.FolderGit `json:"git"`
	Message   string              `json:"message,omitempty"`
}

// checkFolder is `POST /v1/projects/{project}/folders/{folder}/check`: it asks atcd on every machine where the folder
// has a path, at once, and stores nothing.
func (m *Module) checkFolder(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	p, err := m.project(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	f, err := m.st.FindFolder(ctx, p.ID, r.PathValue("folder"))
	if errors.Is(err, store.ErrNotFound) {
		return protocol.NewError(protocol.CodeNotFound, "the project %s has no folder %s", p.Slug, r.PathValue("folder"))
	}
	if err != nil {
		return err
	}
	paths, err := m.st.ListFolderPaths(ctx, []string{f.ID})
	if err != nil {
		return err
	}
	checks := make([]FolderCheckView, len(paths))
	var wg sync.WaitGroup
	for i, fp := range paths {
		machine, err := m.st.GetMachine(ctx, fp.MachineID)
		if err != nil {
			return err
		}
		checks[i] = FolderCheckView{MachineID: machine.ID, Machine: machine.Name, Path: fp.Path}
		if machine.Revoked() {
			checks[i].Status, checks[i].Message = FolderUnreachable, machine.Name+" is revoked"
			continue
		}
		if !protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureFolders) {
			checks[i].Status, checks[i].Message = FolderUnsupported, "atcd on "+machine.Name+" checks no folder: upgrade it to release A6 or later"
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.checkOne(ctx, p.ID, machine, &checks[i])
		}()
	}
	wg.Wait()
	slices.SortFunc(checks, func(a, b FolderCheckView) int { return strings.Compare(a.Machine, b.Machine) })
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"checks": checks})
	return nil
}

// checkOne asks one machine's atcd through a folder relay and fills in its answer.
func (m *Module) checkOne(ctx context.Context, projectID string, machine store.Machine, out *FolderCheckView) {
	out.Status = FolderUnreachable
	rel, err := m.reserveFolder(machine, projectID, out.Path)
	if err != nil {
		out.Message = refusalText(err)
		return
	}
	if err := m.poke(ctx, machine.ID); err != nil {
		rel.finish("the relay could not be requested")
		out.Message = "the relay could not be requested"
		return
	}
	if !rel.waitOpen(ctx) {
		out.Message = machine.Name + " did not open the relay: is it online, and is its atcd running?"
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		rel.read(0, func(f protocol.Frame) bool {
			switch f := f.(type) {
			case protocol.FolderCheck:
				fill(out, f)
				return true
			case protocol.ErrorFrame:
				out.Message = f.Message
				return true
			case protocol.Exit:
				return true
			}
			return false
		})
	}()
	select {
	case <-done:
	case <-ctx.Done():
		rel.finish("the caller left")
		<-done
	case <-time.After(20 * time.Second):
		rel.finish("no answer in time")
		<-done
		out.Message = machine.Name + " answered nothing in time"
	}
}

// fill turns atcd's folder_check into the view's status.
func fill(out *FolderCheckView, f protocol.FolderCheck) {
	out.Message = ""
	out.RealPath, out.Rule, out.Git = f.RealPath, f.Refused, f.Git
	switch {
	case f.Refused != "":
		out.Status, out.Message = FolderRefused, "the path is "+f.Refused+", which no folder may be"
	case !f.Exists:
		out.Status, out.Message = FolderMissing, "nothing is at this path"
	case !f.Dir:
		out.Status, out.Message = FolderNotDir, "the path is not a directory"
	default:
		out.Status = FolderOK
	}
}

// refusalText is what a refusal says, for a check's message.
func refusalText(err error) string {
	var refused *protocol.Error
	if errors.As(err, &refused) {
		return refused.Detail.Message
	}
	return "the check could not start"
}

// reserveFolder records a folder relay to a machine, within its limit of work relays.
func (m *Module) reserveFolder(machine store.Machine, projectID, path string) (*relay, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, rel := range m.relays {
		if rel.machineID == machine.ID {
			n++
		}
	}
	if n >= MaxWorkRelays {
		return nil, protocol.NewError(protocol.CodeTooManyRelays, "%s reads as much as it may at once: try again shortly", machine.Name)
	}
	rel := &relay{m: m, id: protocol.NewULID(), machineID: machine.ID, opened: make(chan struct{}), done: make(chan struct{})}
	rel.item = protocol.RelayItem{
		RelayID: rel.id, Kind: protocol.RelayFolder, ReadOnly: true, ProjectID: projectID, Folder: &protocol.FolderProbe{Path: path},
		ExpiresAt: m.st.Now().Add(m.opts.openWait).UnixMilli(),
	}
	m.relays[rel.id] = rel
	return rel, nil
}
