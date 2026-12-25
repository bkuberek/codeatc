package work

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// target is where and what a project's tracker is read: its tracker machine and the read atcd is asked for. err is
// why it cannot be read now (no machine, an atcd too old, no checkout), with the machine when there is one.
type target struct {
	kind, ref string
	config    json.RawMessage
	// machine is the tracker machine; isDefault says it was not chosen but resolved.
	machine   store.Machine
	isDefault bool
	read      protocol.WorkRead
	err       *protocol.Error
}

// same says whether two targets read the same thing on the same machine.
func (t target) same(o target) bool {
	return t.kind == o.kind && t.ref == o.ref && string(t.config) == string(o.config) && t.machine.ID == o.machine.ID &&
		t.read.CheckoutPath == o.read.CheckoutPath && t.gitKey() == o.gitKey() && (t.err == nil) == (o.err == nil)
}

// readable says whether atcd is asked to read: a tracker other than none, a machine and a checkout.
func (t target) readable() bool { return protocol.ReadableTracker(t.kind) && t.err == nil }

// resolve works out a project's target (work.md, "Trackers", "The tracker machine"): the chosen machine, else the
// project's coordinator machine, else the default coordinator machine setting, else the first machine by name with a
// checkout path stored for the home repository, else the only live machine; and the home repository's checkout path
// on it.
func (m *Module) resolve(ctx context.Context, p store.Project, choice store.ProjectUpdate) (target, error) {
	t := target{kind: p.TrackerKind, ref: deref(p.TrackerRef), config: p.TrackerConfig}
	if choice.TrackerKind != nil {
		t.kind, t.ref, t.config = *choice.TrackerKind, deref(choice.TrackerRef), deref(choice.TrackerConfig)
	}
	if !protocol.ReadableTracker(t.kind) {
		return t, nil
	}
	machineID := deref(p.TrackerMachineID)
	if choice.TrackerMachineID != nil {
		machineID = *choice.TrackerMachineID
	}
	var root string
	if t.kind == protocol.TrackerFiles {
		if c, err := protocol.ParseTrackerConfig(t.kind, t.config); err == nil {
			root = c.Root
		}
	}
	folder, err := m.rootFolder(ctx, p, root)
	if err != nil {
		return t, err
	}
	machine, isDefault, err := m.trackerMachine(ctx, p, machineID, root, folder)
	if err != nil {
		return t, err
	}
	t.machine, t.isDefault = machine, isDefault
	switch {
	case machine.ID == "":
		t.err = protocol.NewError(protocol.WorkErrNoMachine, "no tracker machine: choose one in the project's Settings")
		return t, nil
	case !protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureWork):
		t.err = protocol.NewError(protocol.WorkErrLabdTooOld, "atcd on %s reads no tracker: upgrade it to release A5 or later", machine.Name)
		return t, nil
	}
	path, failed, err := m.rootPath(ctx, p, root, folder, machine)
	if protocol.APITracker(t.kind) && failed != nil && protocol.IsCode(failed, protocol.WorkErrCheckoutMissing) {
		path, failed = "", nil
	}
	if err != nil || failed != nil {
		t.err = failed
		return t, err
	}
	t.read = protocol.WorkRead{Kind: t.kind, Ref: t.ref, Config: t.config, CheckoutPath: path}
	repos, err := m.st.ListRepositories(ctx, p.ID)
	if err != nil {
		return t, err
	}
	for _, repo := range repos {
		checkout, ok, err := m.st.RepositoryCheckoutPath(ctx, repo, machine.ID, machine.Home())
		if err != nil {
			return t, err
		}
		if !ok {
			continue
		}
		t.read.Repositories = append(t.read.Repositories, protocol.WorkRepository{Slug: repo.Slug, CheckoutPath: checkout, DefaultBranch: repo.DefaultBranch})
		if repo.ID == deref(p.HomeRepositoryID) {
			t.read.DefaultRepository = repo.Slug
		}
	}
	if folder == nil && root != "" {
		for _, repo := range t.read.Repositories {
			if repo.Slug == root {
				t.read.DefaultRepository = root
			}
		}
	}
	if err := t.read.Validate(); err != nil {
		t.err = protocol.Invalid("%s", err)
	}
	return t, nil
}

// rootRepository is the repository a tracker's root names, or the home repository for none.
func (m *Module) rootRepository(ctx context.Context, p store.Project, root string) (store.Repository, error) {
	if root == "" {
		return m.st.HomeRepository(ctx, p)
	}
	return m.st.FindRepository(ctx, p.ID, root)
}

// rootFolder is the folder a files tracker's root names, or nil when the root is a repository or the home one.
func (m *Module) rootFolder(ctx context.Context, p store.Project, root string) (*store.Folder, error) {
	if root == "" {
		return nil, nil
	}
	f, err := m.st.FindFolder(ctx, p.ID, root)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	return &f, err
}

// rootPath is the path of a tracker's root on the machine (folders.md, "The files tracker"): a folder's path there,
// the named repository's checkout, or the home repository's. failed says why there is none.
func (m *Module) rootPath(ctx context.Context, p store.Project, root string, folder *store.Folder, machine store.Machine) (string, *protocol.Error, error) {
	if folder != nil {
		if !protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureFolders) {
			return "", protocol.NewError(protocol.WorkErrLabdTooOld, "atcd on %s reads no folder: upgrade it to release A6 or later", machine.Name), nil
		}
		places, err := m.st.FolderPlaces(ctx, machine.ID, p.ID)
		if err != nil {
			return "", nil, err
		}
		for _, place := range places {
			if place.ID == folder.ID {
				return place.Path, nil, nil
			}
		}
		return "", protocol.NewError(protocol.WorkErrCheckoutMissing, "the folder %s has no path on %s", folder.Slug, machine.Name), nil
	}
	var repo store.Repository
	var err error
	if root != "" {
		repo, err = m.st.FindRepository(ctx, p.ID, root)
		if errors.Is(err, store.ErrNotFound) {
			return "", protocol.NewError(protocol.WorkErrCheckoutMissing, "the tracker's root %s is no repository or folder of the project", root), nil
		}
	} else {
		repo, err = m.st.HomeRepository(ctx, p)
		if errors.Is(err, store.ErrNotFound) {
			return "", protocol.NewError(protocol.WorkErrCheckoutMissing, "the project has no repository to read the tracker in"), nil
		}
	}
	if err != nil {
		return "", nil, err
	}
	path, ok, err := m.st.RepositoryCheckoutPath(ctx, repo, machine.ID, machine.Home())
	if err != nil {
		return "", nil, err
	}
	if !ok {
		return "", protocol.NewError(protocol.WorkErrCheckoutMissing, "the console does not know where %s is checked out on %s", repo.Slug, machine.Name), nil
	}
	return path, nil, nil
}

// trackerMachine is the machine named, when it is live, else the default; the zero machine when there is none. The
// default prefers a machine with a path stored for the root: the folder's, else the home repository's checkout.
func (m *Module) trackerMachine(ctx context.Context, p store.Project, chosen, root string, folder *store.Folder) (store.Machine, bool, error) {
	live := func(id string) (store.Machine, bool, error) {
		machine, err := m.st.GetMachine(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return store.Machine{}, false, nil
		}
		return machine, err == nil && !machine.Revoked(), err
	}
	if chosen != "" {
		machine, ok, err := live(chosen)
		if err != nil || ok {
			return machine, false, err
		}
	}
	if p.CoordinatorMachineID != nil {
		if machine, ok, err := live(*p.CoordinatorMachineID); err != nil || ok {
			return machine, true, err
		}
	}
	settings, err := m.st.GetSettings(ctx)
	if err != nil {
		return store.Machine{}, false, err
	}
	if settings.DefaultCoordinatorMachine != "" {
		if machine, ok, err := live(settings.DefaultCoordinatorMachine); err != nil || ok {
			return machine, true, err
		}
	}
	machines, err := m.st.ListMachines(ctx, false)
	if err != nil {
		return store.Machine{}, false, err
	}
	machines = slices.DeleteFunc(machines, func(x store.Machine) bool { return x.Revoked() })
	if folder != nil {
		paths, err := m.st.ListFolderPaths(ctx, []string{folder.ID})
		if err != nil {
			return store.Machine{}, false, err
		}
		for _, machine := range machines {
			if slices.ContainsFunc(paths, func(fp store.FolderPath) bool { return fp.MachineID == machine.ID }) {
				return machine, true, nil
			}
		}
	} else if home, err := m.rootRepository(ctx, p, root); err == nil {
		checkouts, err := m.st.ListRepositoryCheckouts(ctx, home.ID)
		if err != nil {
			return store.Machine{}, false, err
		}
		for _, machine := range machines {
			if slices.ContainsFunc(checkouts, func(c store.RepositoryCheckout) bool { return c.MachineID == machine.ID }) {
				return machine, true, nil
			}
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return store.Machine{}, false, err
	}
	if len(machines) == 1 {
		return machines[0], true, nil
	}
	return store.Machine{}, false, nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func (t target) gitKey() string {
	raw, _ := json.Marshal(struct {
		Repositories []protocol.WorkRepository
		Default      string
	}{t.read.Repositories, t.read.DefaultRepository})
	return string(raw)
}
