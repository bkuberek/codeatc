package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Where a repository's project path came from (data-model.md, "Checkout paths").
const (
	// CheckoutSourceOwner: the owner's repositories.checkout_path.
	CheckoutSourceOwner = "owner"
	// CheckoutSourceCoordinator: the layout machine's own row, made home-relative.
	CheckoutSourceCoordinator = "coordinator"
	// CheckoutSourceURL: ~/development/<owner>/<repo> from the repository URL.
	CheckoutSourceURL = "url"
)

// MaxCheckoutPathBytes bounds a checkout path the owner sets for every machine.
const MaxCheckoutPathBytes = 1024

// homePrefix starts a home-relative checkout path.
const homePrefix = "~/"

// ProjectPath is a repository's path on every machine without its own: home-relative (~/...) or absolute, and where
// it came from. Path is "" when none can be worked out (a URL with no owner and repository).
type ProjectPath struct {
	Path   string
	Source string
}

// ValidateCheckoutPath checks a checkout path the owner sets for every machine: ~/ and a relative path, or an
// absolute path; clean, at most MaxCheckoutPathBytes, with no control character; neither /, the home itself, nor
// the worktree root or a path inside it.
func ValidateCheckoutPath(p string, roots ...string) error {
	switch {
	case p == "":
		return invalid("a checkout path is not empty")
	case len(p) > MaxCheckoutPathBytes:
		return invalid("a checkout path is at most %d bytes", MaxCheckoutPathBytes)
	case strings.IndexFunc(p, unicode.IsControl) >= 0:
		return invalid("a checkout path has no control character")
	}
	rel, home := strings.CutPrefix(p, homePrefix)
	if !home {
		if !strings.HasPrefix(p, "/") {
			return invalid("a checkout path starts with ~/ (below each machine's home) or / (the same absolute path everywhere)")
		}
		rel = p[1:]
	}
	if rel == "" {
		return invalid("a checkout path is not the home directory or /")
	}
	segs := strings.Split(rel, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return invalid("a checkout path is clean: no empty, . or .. segment and no trailing slash")
		}
	}
	if len(roots) == 0 {
		roots = []string{protocol.DefaultWorktreeRoot}
	}
	for _, root := range roots {
		if protocol.Holds(root, p) {
			return invalid("a checkout path is inside the worktree root")
		}
		if strings.HasPrefix(root, "~/") {
			suffix := "/" + strings.TrimPrefix(root, "~/")
			if i := strings.Index(p, suffix); i >= 0 && protocol.Holds(suffix, p[i:]) {
				return invalid("a checkout path is inside the worktree root")
			}
		}
	}

	return nil
}

// HomeRelative turns an absolute path below home into ~/ and the part below it. A path outside home, the home
// itself, or any path when home is unknown is returned as it is.
func HomeRelative(p, home string) string {
	home = strings.TrimSuffix(home, "/")
	if home == "" || !path.IsAbs(home) {
		return p
	}
	if rel, ok := strings.CutPrefix(path.Clean(p), home+"/"); ok && rel != "" {
		return homePrefix + rel
	}
	return p
}

// ExpandCheckoutPath is a project path on a machine whose home is home: ~/ is replaced by the home, and an absolute
// path is itself. ok is false for a home-relative path while the home is unknown, and for "".
func ExpandCheckoutPath(p, home string) (string, bool) {
	if rel, ok := strings.CutPrefix(p, homePrefix); ok {
		if home == "" || !path.IsAbs(home) {
			return "", false
		}
		return path.Join(home, rel), true
	}
	if path.IsAbs(p) {
		return p, true
	}
	return "", false
}

// urlProjectPath is step 4 of the resolution: the URL's default below the home.
func urlProjectPath(repoURL string) ProjectPath {
	relative, err := DefaultCheckoutPath(repoURL)
	if err != nil {
		return ProjectPath{}
	}
	return ProjectPath{Path: homePrefix + relative, Source: CheckoutSourceURL}
}

// layoutMachine is the machine whose own rows give a project's coordinator layout: the project's coordinator
// machine, else the default_coordinator_machine setting, each while it is not revoked, else the first machine by
// name with a row for the project's home repository. ok is false when there is none.
func (q *Queries) layoutMachine(ctx context.Context, p Project) (Machine, bool, error) {
	candidates := []string{}
	if p.CoordinatorMachineID != nil && *p.CoordinatorMachineID != "" {
		candidates = append(candidates, *p.CoordinatorMachineID)
	}
	s, err := q.GetSettings(ctx)
	if err != nil {
		return Machine{}, false, err
	}
	if s.DefaultCoordinatorMachine != "" {
		candidates = append(candidates, s.DefaultCoordinatorMachine)
	}
	for _, id := range candidates {
		m, err := q.GetMachine(ctx, id)
		switch {
		case err == nil && !m.Revoked():
			return m, true, nil
		case err != nil && !errors.Is(err, ErrNotFound):
			return Machine{}, false, err
		}
	}
	if p.HomeRepositoryID == nil {
		return Machine{}, false, nil
	}
	m, err := queryOne[Machine](ctx, q.db, "SELECT "+prefixed("m", machineCols)+`
FROM machines m JOIN repository_checkouts c ON c.machine_id = m.id
WHERE c.repository_id = $1 AND m.revoked_at IS NULL ORDER BY m.name, m.id LIMIT 1`, *p.HomeRepositoryID)
	switch {
	case errors.Is(err, ErrNotFound):
		return Machine{}, false, nil
	case err != nil:
		return Machine{}, false, fmt.Errorf("store: layout machine: %w", err)
	}
	q.applyHeartbeat(&m)
	return m, true, nil
}

// ProjectCheckoutPaths returns the project path of each repository of a project, by repository ID: the owner's
// checkout_path, else the layout machine's own row made home-relative, else the URL's default (data-model.md,
// "Checkout paths", steps 2 to 4).
func (q *Queries) ProjectCheckoutPaths(ctx context.Context, projectID string) (map[string]ProjectPath, error) {
	p, err := q.GetProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	repos, err := q.ListRepositories(ctx, projectID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]ProjectPath, len(repos))
	var layout map[string]string // the layout machine's rows, made home-relative, by repository ID
	for _, r := range repos {
		if r.CheckoutPath != nil && *r.CheckoutPath != "" {
			out[r.ID] = ProjectPath{Path: *r.CheckoutPath, Source: CheckoutSourceOwner}
			continue
		}
		if layout == nil {
			if layout, err = q.layoutPaths(ctx, p); err != nil {
				return nil, err
			}
		}
		if lp, ok := layout[r.ID]; ok {
			out[r.ID] = ProjectPath{Path: lp, Source: CheckoutSourceCoordinator}
			continue
		}
		out[r.ID] = urlProjectPath(r.RepoURL)
	}
	return out, nil
}

// layoutPaths is the layout machine's own rows for the project's repositories, made home-relative; empty when the
// project has no layout machine or its home is not known yet.
func (q *Queries) layoutPaths(ctx context.Context, p Project) (map[string]string, error) {
	out := map[string]string{}
	m, ok, err := q.layoutMachine(ctx, p)
	if err != nil || !ok {
		return out, err
	}
	rows, err := queryAll[RepositoryCheckout](ctx, q.db, `
SELECT c.repository_id, c.machine_id, c.path FROM repository_checkouts c JOIN repositories r ON r.id = c.repository_id
WHERE r.project_id = $1 AND c.machine_id = $2`, p.ID, m.ID)
	if err != nil {
		return nil, fmt.Errorf("store: layout paths: %w", err)
	}
	// Keep the shared layout read independent of whether a heartbeat has supplied the home yet.
	home := m.Home()
	if home == "" {
		return out, nil
	}
	for _, row := range rows {
		out[row.RepositoryID] = HomeRelative(row.Path, home)
	}
	return out, nil
}

// MachineCheckoutRows returns a machine's own checkout paths, by repository ID.
func (q *Queries) MachineCheckoutRows(ctx context.Context, machineID string) (map[string]string, error) {
	rows, err := queryAll[RepositoryCheckout](ctx, q.db,
		"SELECT repository_id, machine_id, path FROM repository_checkouts WHERE machine_id = $1", machineID)
	if err != nil {
		return nil, fmt.Errorf("store: machine checkouts: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[r.RepositoryID] = r.Path
	}
	return out, nil
}

// SetRepositoryCheckoutPath sets the owner's path of a repository on every machine, or clears it with "", bumps
// every machine and writes project.updated. Setting the path it has writes nothing.
func (q *Queries) SetRepositoryCheckoutPath(ctx context.Context, repositoryID, p, by string) (Repository, error) {
	if p != "" {
		settings, err := q.GetSettings(ctx)
		if err != nil {
			return Repository{}, err
		}
		if err := ValidateCheckoutPath(p, settings.DefaultWorktreeRoot); err != nil {
			return Repository{}, err
		}
	}
	if p != "" {
		if err := q.checkCheckoutRoot(ctx, p); err != nil {
			return Repository{}, err
		}
	}
	var out Repository
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := queryOne[Repository](ctx, q.db, "SELECT "+repositoryCols+" FROM repositories WHERE id = $1 FOR UPDATE", repositoryID)
		if err != nil {
			return fmt.Errorf("store: set checkout path: %w", err)
		}
		out = cur
		if deref(cur.CheckoutPath) == p {
			return nil
		}
		out, err = queryOne[Repository](ctx, q.db, "UPDATE repositories SET checkout_path = $2, updated_at = $3 WHERE id = $1 RETURNING "+repositoryCols,
			repositoryID, nullString(p), q.nowMs())
		if err != nil {
			return fmt.Errorf("store: set checkout path: %w", err)
		}
		var changed any
		if p != "" {
			changed = p
		}
		return q.repositoryChanged(ctx, cur.ProjectID, map[string]any{"repository": map[string]any{"id": repositoryID, "checkout_path": changed}}, by)
	})
	return out, err
}

// ReportedCheckout is a repository's checkout as a machine's last report gives it, with CheckedAt, when atcd looked,
// by the console's clock (epoch ms), nil when the report has no date.
type ReportedCheckout struct {
	protocol.CheckoutStatus
	CheckedAt *int64
}

// Checkouts is the checkouts of the machine's last report (worker-protocol.md, "Heartbeat"), in its order; nil
// when the report names none, as an atcd without the feature checkouts sends.
func (m Machine) Checkouts() []ReportedCheckout {
	var parsed struct {
		Checkouts []protocol.CheckoutStatus `json:"checkouts"`
	}
	if len(m.LastReport) == 0 || json.Unmarshal(m.LastReport, &parsed) != nil {
		return nil
	}
	out := make([]ReportedCheckout, 0, len(parsed.Checkouts))
	for _, c := range parsed.Checkouts {
		r := ReportedCheckout{CheckoutStatus: c}
		if m.ReportedAt != nil {
			r.CheckedAt = new(*m.ReportedAt - c.CheckedAgeMs)
		}
		out = append(out, r)
	}
	return out
}

// CheckoutState is the state a machine's last report gives the repository at path: unknown when the report does
// not name it there.
func (m Machine) CheckoutState(repositoryID, path string) ReportedCheckout {
	for _, c := range m.Checkouts() {
		if c.RepositoryID == repositoryID && c.Path == path {
			if !protocol.ValidCheckoutState(c.State) {
				c.State = protocol.CheckoutUnknown
			}
			return c
		}
	}
	return ReportedCheckout{CheckoutStatus: protocol.CheckoutStatus{RepositoryID: repositoryID, Path: path, State: protocol.CheckoutUnknown}}
}

// RepositoryLabel names a repository of a project that is not archived.
type RepositoryLabel struct {
	ID          string `db:"id"`
	Slug        string `db:"slug"`
	ProjectID   string `db:"project_id"`
	ProjectSlug string `db:"project_slug"`
}

// RepositoryLabels returns, by ID, every repository of the projects that are not archived, with its project's slug.
func (q *Queries) RepositoryLabels(ctx context.Context) (map[string]RepositoryLabel, error) {
	rows, err := queryAll[RepositoryLabel](ctx, q.db, `
SELECT r.id, r.slug, p.id AS project_id, p.slug AS project_slug
FROM repositories r JOIN projects p ON p.id = r.project_id WHERE p.archived_at IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("store: repository labels: %w", err)
	}
	out := make(map[string]RepositoryLabel, len(rows))
	for _, r := range rows {
		out[r.ID] = r
	}
	return out, nil
}

func pinKey(machineID, repositoryID string) string { return machineID + "/" + repositoryID }

// pinCheckout gives a machine a row of its own for a repository, at path, when it has none: the first use of a
// checkout pins it, so a later change of the coordinator's layout never moves a checkout in use (data-model.md,
// "Checkout paths"). It writes project.updated as the console when it pins, and moves no machine's revision: the
// path is the one the machine resolves to already. It answers whether it wrote a row.
func (q *Queries) pinCheckout(ctx context.Context, repositoryID, machineID, path string) (bool, error) {
	settings, err := q.GetSettings(ctx)
	if err != nil {
		return false, err
	}
	if !strings.HasPrefix(path, "/") || ValidateCheckoutPath(path, settings.DefaultWorktreeRoot) != nil {
		return false, nil
	}
	tag, err := q.exec(ctx, `
INSERT INTO repository_checkouts (repository_id, machine_id, path)
SELECT $1, $2, $3 WHERE EXISTS (SELECT 1 FROM repositories WHERE id = $1)
  AND EXISTS (SELECT 1 FROM machines WHERE id = $2 AND revoked_at IS NULL)
ON CONFLICT (repository_id, machine_id) DO NOTHING`, repositoryID, machineID, path)
	if err != nil {
		return false, fmt.Errorf("store: pin checkout: %w", mapErr(err))
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	q.pinned.Store(pinKey(machineID, repositoryID), true)
	var projectID string
	if err := q.db.QueryRow(ctx, "SELECT project_id FROM repositories WHERE id = $1", repositoryID).Scan(&projectID); err != nil {
		return true, fmt.Errorf("store: pin checkout: %w", mapErr(err))
	}
	return true, q.emit(ctx, SystemActor, "project.updated", Subject{SubjectProject, projectID}, map[string]any{"checkout": map[string]any{
		"repository_id": repositoryID, "machine_id": machineID, "path": path, "pinned": true,
	}})
}

// pinLaunchCheckout pins the checkout a new launch runs in: its launch item names the project's repository and the
// path the console resolved for it, pinned only while it is still the path the machine resolves to (a queued launch
// may carry an older one). A directory launch runs where it names and pins nothing.
func (q *Queries) pinLaunchCheckout(ctx context.Context, r LaunchRequest) error {
	var item struct {
		Mode      string `json:"mode"`
		Directory string `json:"directory"`
		Project   struct {
			ID           string `json:"id"`
			Repository   string `json:"repository"`
			CheckoutPath string `json:"checkout_path"`
		} `json:"project"`
	}
	if len(r.Spec) == 0 || json.Unmarshal(r.Spec, &item) != nil || item.Directory != "" || item.Mode == protocol.ModeDirectory ||
		item.Project.Repository == "" || item.Project.CheckoutPath == "" || r.ProjectID == "" {
		return nil
	}
	repo, err := q.FindRepository(ctx, r.ProjectID, item.Project.Repository)
	switch {
	case errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return err
	}
	machine, err := q.GetMachine(ctx, r.MachineID)
	if err != nil {
		return err
	}
	now, ok, err := q.RepositoryCheckoutPath(ctx, repo, r.MachineID, machine.Home())
	if err != nil || !ok || now != item.Project.CheckoutPath {
		return err
	}
	_, err = q.pinCheckout(ctx, repo.ID, r.MachineID, item.Project.CheckoutPath)
	return err
}

// PinReadyCheckouts pins each checkout that a machine's report says is ready at the path the machine resolves to
// now and that has no row of its own (data-model.md, "Checkout paths"). A pair known to have a row costs no read.
func (s *Store) PinReadyCheckouts(ctx context.Context, m Machine) error {
	var own map[string]string
	paths := map[string]map[string]ProjectPath{}
	for _, c := range m.Checkouts() {
		if c.State != protocol.CheckoutReady {
			continue
		}
		key := pinKey(m.ID, c.RepositoryID)
		if _, known := s.pinned.Load(key); known {
			continue
		}
		if own == nil {
			var err error
			if own, err = s.MachineCheckoutRows(ctx, m.ID); err != nil {
				return err
			}
		}
		if _, ok := own[c.RepositoryID]; ok {
			s.pinned.Store(key, true)
			continue
		}
		byRepo, ok := paths[c.ProjectID]
		if !ok {
			var err error
			if byRepo, err = s.ProjectCheckoutPaths(ctx, c.ProjectID); errors.Is(err, ErrNotFound) {
				byRepo = map[string]ProjectPath{}
			} else if err != nil {
				return err
			}
			paths[c.ProjectID] = byRepo
		}
		if now, ok := ExpandCheckoutPath(byRepo[c.RepositoryID].Path, m.Home()); !ok || now != c.Path {
			continue // the registry the machine checked is older than the layout: the next report says
		}
		if err := s.atomic(ctx, func(ctx context.Context, q *Queries) error {
			_, err := q.pinCheckout(ctx, c.RepositoryID, m.ID, c.Path)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}
