package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// slugPattern is the CHECK on projects.slug and repositories.slug.
var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidSlug says whether s is a project's or a repository's slug.
func ValidSlug(s string) bool { return slugPattern.MatchString(s) }

// Repository is one Git repository of a project (data-model.md, "Projects").
type Repository struct {
	ID            string `db:"id"`
	ProjectID     string `db:"project_id"`
	Slug          string `db:"slug"`
	Name          string `db:"name"`
	RepoURL       string `db:"repo_url"`
	DefaultBranch string `db:"default_branch"`
	// CheckoutPath is the owner's path on every machine without its own, ~/... or absolute; nil for the default
	// (data-model.md, "Checkout paths").
	CheckoutPath *string `db:"checkout_path"`
	CreatedAt    int64   `db:"created_at"`
	UpdatedAt    int64   `db:"updated_at"`
}

const repositoryCols = `id, project_id, slug, name, repo_url, default_branch, checkout_path, created_at, updated_at`

// NewRepository describes a repository to add to a project. An empty Slug is made from the repository URL's last
// path segment, an empty Name is the slug, and an empty DefaultBranch is main.
type NewRepository struct {
	ID            string // generated when empty
	Slug          string
	Name          string
	RepoURL       string
	DefaultBranch string
}

// RepositoryUpdate patches a repository. A nil field is left as it is. A slug never changes: worktree paths and
// launch items name it.
type RepositoryUpdate struct {
	Name          *string
	RepoURL       *string
	DefaultBranch *string
}

// RepositoryCheckout is a repository's checkout path on one machine.
type RepositoryCheckout struct {
	RepositoryID string `db:"repository_id"`
	MachineID    string `db:"machine_id"`
	Path         string `db:"path"`
}

// SlugFromURL makes a slug from a repository URL's last path segment: lowercase, with every run of other
// characters turned into one hyphen. It is "" when nothing is left.
func SlugFromURL(repoURL string) string {
	p := strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(repoURL), "/"), ".git")
	if i := strings.LastIndexAny(p, "/:"); i >= 0 {
		p = p[i+1:]
	}
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(p) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.TrimRight(b.String(), "-")
	if len(slug) > 63 {
		slug = strings.TrimRight(slug[:63], "-")
	}
	return slug
}

// CreateRepository adds a repository to a project, bumps every machine's desired revision (the registry holds the
// repositories) and writes project.updated with the repository. A project with no home repository takes this one.
func (q *Queries) CreateRepository(ctx context.Context, projectID string, r NewRepository, by string) (Repository, error) {
	var out Repository
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		p, err := queryOne[Project](ctx, q.db, "SELECT "+projectCols+" FROM projects WHERE id = $1 FOR UPDATE", projectID)
		if err != nil {
			return fmt.Errorf("store: create repository: %w", err)
		}
		slug := r.Slug
		if slug == "" {
			slug = SlugFromURL(r.RepoURL)
		}
		if err := q.slugFree(ctx, p, slug); err != nil {
			return err
		}
		if out, err = q.insertRepository(ctx, projectID, r); err != nil {
			return err
		}
		data := map[string]any{"repository": out.changes()}
		if p.HomeRepositoryID == nil {
			if err := q.setHome(ctx, projectID, &out.ID); err != nil {
				return err
			}
			data["home_repository_id"] = out.ID
		}
		return q.repositoryChanged(ctx, projectID, data, by)
	})
	return out, err
}

// insertRepository writes the row of a new repository, with the defaults NewRepository describes, and nothing else.
func (q *Queries) insertRepository(ctx context.Context, projectID string, r NewRepository) (Repository, error) {
	if strings.TrimSpace(r.RepoURL) == "" {
		return Repository{}, invalid("a repository needs a repo_url")
	}
	if r.Slug == "" {
		r.Slug = SlugFromURL(r.RepoURL)
	}
	if !ValidSlug(r.Slug) {
		return Repository{}, invalid("repository slug %q is lowercase letters, digits and hyphens", r.Slug)
	}
	if strings.TrimSpace(r.Name) == "" {
		r.Name = r.Slug
	}
	id := r.ID
	if id == "" {
		id = q.newID()
	}
	out, err := queryOne[Repository](ctx, q.db, `
INSERT INTO repositories (id, project_id, slug, name, repo_url, default_branch, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, coalesce($6, 'main'), $7, $7)
RETURNING `+repositoryCols, id, projectID, r.Slug, strings.TrimSpace(r.Name), strings.TrimSpace(r.RepoURL),
		nullString(strings.TrimSpace(r.DefaultBranch)), q.nowMs())
	if err != nil {
		return out, fmt.Errorf("store: create repository: %w", err)
	}
	return out, nil
}

// changes is the repository as an event's data names it.
func (r Repository) changes() map[string]any {
	return map[string]any{"id": r.ID, "slug": r.Slug, "name": r.Name, "repo_url": r.RepoURL, "default_branch": r.DefaultBranch}
}

// GetRepository returns one repository by ID.
func (q *Queries) GetRepository(ctx context.Context, id string) (Repository, error) {
	return queryOne[Repository](ctx, q.db, "SELECT "+repositoryCols+" FROM repositories WHERE id = $1", id)
}

// FindRepository returns a project's repository by its ID or its slug.
func (q *Queries) FindRepository(ctx context.Context, projectID, idOrSlug string) (Repository, error) {
	return queryOne[Repository](ctx, q.db,
		"SELECT "+repositoryCols+" FROM repositories WHERE project_id = $1 AND (id = $2 OR slug = $2)", projectID, idOrSlug)
}

// ListRepositories returns a project's repositories by slug.
func (q *Queries) ListRepositories(ctx context.Context, projectID string) ([]Repository, error) {
	return queryAll[Repository](ctx, q.db,
		"SELECT "+repositoryCols+" FROM repositories WHERE project_id = $1 ORDER BY slug", projectID)
}

// HomeRepository returns the repository a project's coordinator runs in and a launch takes when it names none: the
// project's home repository, or its oldest when none is set. A project with no repository is ErrNotFound.
func (q *Queries) HomeRepository(ctx context.Context, p Project) (Repository, error) {
	if p.HomeRepositoryID != nil {
		r, err := q.GetRepository(ctx, *p.HomeRepositoryID)
		if !errors.Is(err, ErrNotFound) {
			return r, err
		}
	}
	return queryOne[Repository](ctx, q.db,
		"SELECT "+repositoryCols+" FROM repositories WHERE project_id = $1 ORDER BY created_at, id LIMIT 1", p.ID)
}

// UpdateRepository applies the patch, bumps every machine and writes project.updated with the repository's changed
// columns.
func (q *Queries) UpdateRepository(ctx context.Context, id string, u RepositoryUpdate, by string) (Repository, error) {
	var out Repository
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		cur, err := queryOne[Repository](ctx, q.db, "SELECT "+repositoryCols+" FROM repositories WHERE id = $1 FOR UPDATE", id)
		if err != nil {
			return fmt.Errorf("store: update repository: %w", err)
		}
		out = cur
		var cols []string
		args := []any{id}
		changed := map[string]any{"id": id}
		for col, v := range map[string]*string{"name": u.Name, "repo_url": u.RepoURL, "default_branch": u.DefaultBranch} {
			if v == nil {
				continue
			}
			if strings.TrimSpace(*v) == "" {
				return invalid("repository %s is not empty", col)
			}
			args = append(args, strings.TrimSpace(*v))
			cols = append(cols, col+" = $"+strconv.Itoa(len(args)))
			changed[col] = strings.TrimSpace(*v)
		}
		if len(cols) == 0 {
			return nil
		}
		args = append(args, q.nowMs())
		out, err = queryOne[Repository](ctx, q.db, "UPDATE repositories SET "+strings.Join(cols, ", ")+
			", updated_at = $"+strconv.Itoa(len(args))+" WHERE id = $1 RETURNING "+repositoryCols, args...)
		if err != nil {
			return fmt.Errorf("store: update repository: %w", err)
		}
		return q.repositoryChanged(ctx, cur.ProjectID, map[string]any{"repository": changed}, by)
	})
	return out, err
}

// DeleteRepository removes a repository and its checkout paths. When it was the project's home repository, the
// oldest one left becomes the home, or none when none is left. Sessions keep running in it; only new launches and the
// registry change.
func (q *Queries) DeleteRepository(ctx context.Context, id, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		r, err := queryOne[Repository](ctx, q.db, "SELECT "+repositoryCols+" FROM repositories WHERE id = $1 FOR UPDATE", id)
		if err != nil {
			return fmt.Errorf("store: delete repository: %w", err)
		}
		p, err := queryOne[Project](ctx, q.db, "SELECT "+projectCols+" FROM projects WHERE id = $1 FOR UPDATE", r.ProjectID)
		if err != nil {
			return fmt.Errorf("store: delete repository: %w", err)
		}
		if err := q.rolesHomedIn(ctx, protocol.HomeRepository, id); err != nil {
			return err
		}
		if _, err := q.db.Exec(ctx, "DELETE FROM repositories WHERE id = $1", id); err != nil {
			return fmt.Errorf("store: delete repository: %w", mapErr(err))
		}
		data := map[string]any{"repository": map[string]any{"id": id, "slug": r.Slug, "removed": true}}
		if p.HomeRepositoryID != nil && *p.HomeRepositoryID == id {
			var home *string
			next, err := queryOne[Repository](ctx, q.db,
				"SELECT "+repositoryCols+" FROM repositories WHERE project_id = $1 ORDER BY created_at, id LIMIT 1", p.ID)
			switch {
			case err == nil:
				home = &next.ID
			case !errors.Is(err, ErrNotFound):
				return err
			}
			if err := q.setHome(ctx, p.ID, home); err != nil {
				return err
			}
			data["home_repository_id"] = home
		}
		return q.repositoryChanged(ctx, p.ID, data, by)
	})
}

// SetHomeRepository makes a repository of the project its home repository: where its coordinator runs, and what a
// launch that names no repository takes. Setting the current one changes nothing.
func (q *Queries) SetHomeRepository(ctx context.Context, projectID, repositoryID, by string) (Project, error) {
	var out Project
	err := q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		p, err := queryOne[Project](ctx, q.db, "SELECT "+projectCols+" FROM projects WHERE id = $1 FOR UPDATE", projectID)
		if err != nil {
			return fmt.Errorf("store: set home repository: %w", err)
		}
		out = p
		if p.HomeRepositoryID != nil && *p.HomeRepositoryID == repositoryID {
			return nil
		}
		if _, err := q.FindRepository(ctx, projectID, repositoryID); err != nil {
			return fmt.Errorf("store: set home repository: %w", err)
		}
		if err := q.setHome(ctx, projectID, &repositoryID); err != nil {
			return err
		}
		if err := q.repositoryChanged(ctx, projectID, map[string]any{"home_repository_id": repositoryID}, by); err != nil {
			return err
		}
		out, err = q.GetProject(ctx, projectID)
		return err
	})
	return out, err
}

func (q *Queries) setHome(ctx context.Context, projectID string, repositoryID *string) error {
	_, err := q.exec(ctx, "UPDATE projects SET home_repository_id = $2, updated_at = $3 WHERE id = $1",
		projectID, repositoryID, q.nowMs())
	if err != nil {
		return fmt.Errorf("store: set home repository: %w", mapErr(err))
	}
	return nil
}

// repositoryChanged bumps every machine, whose registry holds the project's repositories and their paths, and
// writes project.updated as the owner login by, or as the console when by is empty.
func (q *Queries) repositoryChanged(ctx context.Context, projectID string, data map[string]any, by string) error {
	if err := q.bumpAllDesiredRevs(ctx); err != nil {
		return err
	}
	actor := SystemActor
	if by != "" {
		actor = OwnerActor(by)
	}
	return q.emit(ctx, actor, "project.updated", Subject{SubjectProject, projectID}, data)
}

// SetRepositoryCheckout sets the checkout path of a repository on a machine, bumps every machine and writes
// project.updated with the checkout. The path must be absolute.
func (q *Queries) SetRepositoryCheckout(ctx context.Context, repositoryID, machineID, path, by string) error {
	machine, err := q.GetMachine(ctx, machineID)
	if err != nil {
		return err
	}
	root, err := q.MachineWorktreeRoot(ctx, machine)
	if err != nil {
		return err
	}
	if err := ValidateCheckoutPath(path, root); err != nil {
		return err
	}
	if !strings.HasPrefix(path, "/") {
		return invalid("checkout path %q is not absolute", path)
	}
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		r, err := q.GetRepository(ctx, repositoryID)
		if err != nil {
			return fmt.Errorf("store: set repository checkout: %w", err)
		}
		_, err = q.db.Exec(ctx, `
INSERT INTO repository_checkouts (repository_id, machine_id, path) VALUES ($1, $2, $3)
ON CONFLICT (repository_id, machine_id) DO UPDATE SET path = EXCLUDED.path`, repositoryID, machineID, path)
		if err != nil {
			return fmt.Errorf("store: set repository checkout: %w", mapErr(err))
		}
		return q.repositoryChanged(ctx, r.ProjectID, map[string]any{"checkout": map[string]any{
			"repository_id": repositoryID, "machine_id": machineID, "path": path,
		}}, by)
	})
}

// DeleteRepositoryCheckout removes the explicit checkout path, so the default applies again. Removing a path that is
// not there changes nothing.
func (q *Queries) DeleteRepositoryCheckout(ctx context.Context, repositoryID, machineID, by string) error {
	return q.atomic(ctx, func(ctx context.Context, q *Queries) error {
		r, err := q.GetRepository(ctx, repositoryID)
		if err != nil {
			return fmt.Errorf("store: delete repository checkout: %w", err)
		}
		tag, err := q.db.Exec(ctx, "DELETE FROM repository_checkouts WHERE repository_id = $1 AND machine_id = $2",
			repositoryID, machineID)
		if err != nil {
			return fmt.Errorf("store: delete repository checkout: %w", mapErr(err))
		}
		q.pinned.Delete(pinKey(machineID, repositoryID))
		if tag.RowsAffected() == 0 {
			return nil
		}
		return q.repositoryChanged(ctx, r.ProjectID, map[string]any{"checkout": map[string]any{
			"repository_id": repositoryID, "machine_id": machineID, "path": nil,
		}}, by)
	})
}

// ListRepositoryCheckouts returns a repository's explicit checkout paths.
func (q *Queries) ListRepositoryCheckouts(ctx context.Context, repositoryID string) ([]RepositoryCheckout, error) {
	return queryAll[RepositoryCheckout](ctx, q.db,
		"SELECT repository_id, machine_id, path FROM repository_checkouts WHERE repository_id = $1 ORDER BY machine_id", repositoryID)
}

// RepositoryPlace is a repository of a project, whether it is the project's home, and its explicit checkout path on
// one machine; MachineID and Path are nil for a repository with no explicit path on the machines asked about.
type RepositoryPlace struct {
	ProjectID    string  `db:"project_id"`
	RepositoryID string  `db:"repository_id"`
	Slug         string  `db:"slug"`
	RepoURL      string  `db:"repo_url"`
	Home         bool    `db:"home"`
	MachineID    *string `db:"machine_id"`
	Path         *string `db:"path"`
	// ProjectPath is the repository's project path (ProjectCheckoutPaths), which a machine without its own path
	// expands with its home (ExpandCheckoutPath).
	ProjectPath string `db:"-"`
}

// RepositoryPlaces lists, in one query, the repositories of the projects by project and slug, each with its explicit
// checkout path on each of the machines that has one, or once with none.
func (q *Queries) RepositoryPlaces(ctx context.Context, projectIDs, machineIDs []string) ([]RepositoryPlace, error) {
	places, err := queryAll[RepositoryPlace](ctx, q.db, `
SELECT r.project_id, r.id AS repository_id, r.slug, r.repo_url, coalesce(p.home_repository_id = r.id, false) AS home, c.machine_id, c.path
FROM repositories r
JOIN projects p ON p.id = r.project_id
LEFT JOIN repository_checkouts c ON c.repository_id = r.id AND c.machine_id = ANY($2)
WHERE r.project_id = ANY($1)
ORDER BY r.project_id, r.slug, c.machine_id`, projectIDs, machineIDs)
	if err != nil {
		return nil, err
	}
	paths := map[string]map[string]ProjectPath{}
	for i := range places {
		pl := &places[i]
		byRepo, ok := paths[pl.ProjectID]
		if !ok {
			if byRepo, err = q.ProjectCheckoutPaths(ctx, pl.ProjectID); err != nil {
				return nil, err
			}
			paths[pl.ProjectID] = byRepo
		}
		pl.ProjectPath = byRepo[pl.RepositoryID].Path
	}
	return places, nil
}

// RepositoryCheckoutPath returns the repository's checkout path on a machine (data-model.md, "Checkout paths"): the
// machine's own row, else the repository's project path expanded with home, the machine's home directory. ok is
// false when there is no row and the project path cannot be expanded: it is home-relative and the home is not known
// yet, or the URL names no owner and repository.
func (q *Queries) RepositoryCheckoutPath(ctx context.Context, r Repository, machineID, home string) (string, bool, error) {
	var explicit string
	err := q.db.QueryRow(ctx, "SELECT path FROM repository_checkouts WHERE repository_id = $1 AND machine_id = $2",
		r.ID, machineID).Scan(&explicit)
	switch {
	case err == nil:
		return explicit, true, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", false, mapErr(err)
	}
	paths, err := q.ProjectCheckoutPaths(ctx, r.ProjectID)
	if err != nil {
		return "", false, err
	}
	p, ok := ExpandCheckoutPath(paths[r.ID].Path, home)
	return p, ok, nil
}
