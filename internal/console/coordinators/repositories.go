package coordinators

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The owner's routes of a project's repositories (console-api.md, "Projects, approvals and switches").
// {repository} is a repository's ID or its slug within the project.
const (
	PathRepositories = "/v1/projects/{project}/repositories"
	PathRepository   = "/v1/projects/{project}/repositories/{repository}"
	PathCheckout     = "/v1/projects/{project}/repositories/{repository}/checkouts/{machine}"
)

// repositoryInput is the body of a repository's creation and of its edit. A nil field is left as it is, or takes
// the default at creation: the slug from the URL, the name from the slug, the branch main. home makes it the
// project's home repository.
type repositoryInput struct {
	Slug          *string `json:"slug"`
	Name          *string `json:"name"`
	RepoURL       *string `json:"repo_url"`
	DefaultBranch *string `json:"default_branch"`
	Home          *bool   `json:"home"`
	// CheckoutPath is the owner's path on every machine (data-model.md, "Checkout paths"): "" or null clears it.
	CheckoutPath optionalString `json:"checkout_path"`
}

// optionalString is a JSON field that may be absent, null or a string: Set says it was there, and null is "".
type optionalString struct {
	Set   bool
	Value string
}

func (o *optionalString) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Value = ""
		return nil
	}
	return json.Unmarshal(data, &o.Value)
}

// check refuses values the table would refuse, with a message the owner can act on. Each field is checked on its
// own, so a valid one never hides another.
func (in repositoryInput) check() error {
	if in.CheckoutPath.Set && strings.TrimSpace(in.CheckoutPath.Value) != "" {
		if err := store.ValidateCheckoutPath(strings.TrimSpace(in.CheckoutPath.Value)); err != nil {
			return protocol.Invalid("checkout_path: %s", strings.TrimPrefix(err.Error(), "invalid: "))
		}
	}
	switch {
	case in.Slug != nil && !store.ValidSlug(*in.Slug):
		return protocol.Invalid("a repository's slug is lowercase letters, digits and hyphens, up to 63 characters")
	case in.Name != nil && strings.TrimSpace(*in.Name) == "":
		return protocol.Invalid("a repository's name is not empty")
	case in.DefaultBranch != nil && strings.TrimSpace(*in.DefaultBranch) == "":
		return protocol.Invalid("default_branch is not empty")
	case in.RepoURL != nil:
		if _, err := store.DefaultCheckoutPath(*in.RepoURL); err != nil {
			return protocol.Invalid("repo_url is a Git URL with an owner and a repository")
		}
		if in.Slug == nil && store.SlugFromURL(*in.RepoURL) == "" {
			return protocol.Invalid("no slug can be made from repo_url; give the repository a slug")
		}
	}
	return nil
}

func (in repositoryInput) newRepository() store.NewRepository {
	return store.NewRepository{
		Slug: deref(in.Slug), Name: deref(in.Name), RepoURL: deref(in.RepoURL), DefaultBranch: deref(in.DefaultBranch),
	}
}

// repository finds a repository of the project by its ID or slug.
func (m *Module) repository(ctx context.Context, p store.Project, idOrSlug string) (store.Repository, error) {
	r, err := m.st.FindRepository(ctx, p.ID, idOrSlug)
	if errors.Is(err, store.ErrNotFound) {
		return r, protocol.NewError(protocol.CodeNotFound, "the project %s has no repository %s", p.Slug, idOrSlug)
	}
	return r, err
}

// repositoryOf finds the live project and the repository a route names.
func (m *Module) repositoryOf(r *http.Request) (store.Project, store.Repository, error) {
	p, err := m.liveProject(r.Context(), r.PathValue("project"))
	if err != nil {
		return p, store.Repository{}, err
	}
	repo, err := m.repository(r.Context(), p, r.PathValue("repository"))
	return p, repo, err
}

// writeRepository answers {"repository": ...}, read again with the project, so home is current.
func (m *Module) writeRepository(w http.ResponseWriter, r *http.Request, status int, projectID, repositoryID string) error {
	ctx := r.Context()
	p, err := m.st.GetProject(ctx, projectID)
	if err != nil {
		return err
	}
	repo, err := m.st.GetRepository(ctx, repositoryID)
	if err != nil {
		return err
	}
	names, err := m.machineNames(ctx)
	if err != nil {
		return err
	}
	places, err := m.checkoutPlaces(ctx, p.ID)
	if err != nil {
		return err
	}
	v, err := m.repositoryView(ctx, p, repo, names, places)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, status, map[string]any{"repository": v})
	return nil
}

// listRepositories is `GET /v1/projects/{project}/repositories`: the project's repositories, oldest first.
func (m *Module) listRepositories(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	p, err := m.project(r.Context(), r.PathValue("project"))
	if err != nil {
		return err
	}
	names, err := m.machineNames(r.Context())
	if err != nil {
		return err
	}
	v, err := m.baseProjectView(r.Context(), p, names)
	if err != nil {
		return err
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"repositories": v.Repositories})
	return nil
}

// createRepository is `POST /v1/projects/{project}/repositories`: repo_url is required. The first repository of a
// project, and one posted with home true, becomes its home repository.
func (m *Module) createRepository(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in repositoryInput
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if in.RepoURL == nil {
		return protocol.Invalid("a repository needs a repo_url")
	}
	if err := in.check(); err != nil {
		return err
	}
	ctx := r.Context()
	p, err := m.liveProject(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	slug := deref(in.Slug)
	if slug == "" {
		slug = store.SlugFromURL(*in.RepoURL)
	}
	if _, err := m.st.FindRepository(ctx, p.ID, slug); err == nil {
		return protocol.Invalid("the project %s has a repository with the slug %s", p.Slug, slug)
	}
	repo, err := m.st.CreateRepository(ctx, p.ID, in.newRepository(), owner.Login)
	if err != nil {
		return err
	}
	if v := strings.TrimSpace(in.CheckoutPath.Value); v != "" {
		if _, err := m.st.SetRepositoryCheckoutPath(ctx, repo.ID, v, owner.Login); err != nil {
			return err
		}
	}
	if deref(in.Home) {
		if _, err := m.st.SetHomeRepository(ctx, p.ID, repo.ID, owner.Login); err != nil {
			return err
		}
	}
	m.hub.Poke()
	m.kick()
	return m.writeRepository(w, r, http.StatusCreated, p.ID, repo.ID)
}

// getRepository is `GET /v1/projects/{project}/repositories/{repository}`.
func (m *Module) getRepository(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	p, err := m.project(r.Context(), r.PathValue("project"))
	if err != nil {
		return err
	}
	repo, err := m.repository(r.Context(), p, r.PathValue("repository"))
	if err != nil {
		return err
	}
	return m.writeRepository(w, r, http.StatusOK, p.ID, repo.ID)
}

// updateRepository is `PATCH /v1/projects/{project}/repositories/{repository}`: name, repo_url, default_branch, and
// home true to make it the project's home repository. A slug never changes.
func (m *Module) updateRepository(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in repositoryInput
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if in.Slug != nil {
		return protocol.Invalid("a repository's slug cannot change: worktree paths and launches name it")
	}
	if in.Home != nil && !*in.Home {
		return protocol.Invalid("a project always has a home repository: make another one the home instead")
	}
	if err := in.check(); err != nil {
		return err
	}
	p, repo, err := m.repositoryOf(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	if _, err := m.st.UpdateRepository(ctx, repo.ID, store.RepositoryUpdate{
		Name: in.Name, RepoURL: in.RepoURL, DefaultBranch: in.DefaultBranch,
	}, owner.Login); err != nil {
		return err
	}
	if in.CheckoutPath.Set {
		if _, err := m.st.SetRepositoryCheckoutPath(ctx, repo.ID, strings.TrimSpace(in.CheckoutPath.Value), owner.Login); err != nil {
			return err
		}
	}
	if deref(in.Home) {
		if _, err := m.st.SetHomeRepository(ctx, p.ID, repo.ID, owner.Login); err != nil {
			return err
		}
		m.kick()
	}
	m.hub.Poke()
	return m.writeRepository(w, r, http.StatusOK, p.ID, repo.ID)
}

// removeRepository is `DELETE /v1/projects/{project}/repositories/{repository}`. The sessions in it run on; when it
// was the home repository, the oldest one left becomes the home.
func (m *Module) removeRepository(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	_, repo, err := m.repositoryOf(r)
	if err != nil {
		return err
	}
	if err := m.st.DeleteRepository(r.Context(), repo.ID, owner.Login); err != nil {
		return err
	}
	m.hub.Poke()
	m.kick()
	protocol.WriteJSON(w, http.StatusOK, map[string]string{"id": repo.ID})
	return nil
}

// setCheckout is `PUT /v1/projects/{project}/repositories/{repository}/checkouts/{machine}` with
// {"path": "/abs/path"}.
func (m *Module) setCheckout(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	var in struct {
		Path string `json:"path"`
	}
	if err := protocol.DecodeBody(w, r, &in); err != nil {
		return err
	}
	if !strings.HasPrefix(in.Path, "/") || strings.ContainsAny(in.Path, "\x00\n") {
		return protocol.Invalid("path is an absolute path")
	}
	return m.changeCheckout(w, r, func(ctx context.Context, repo store.Repository, machine store.Machine) error {
		return m.st.SetRepositoryCheckout(ctx, repo.ID, machine.ID, in.Path, owner.Login)
	})
}

// deleteCheckout is `DELETE /v1/projects/{project}/repositories/{repository}/checkouts/{machine}`: the default path
// applies again.
func (m *Module) deleteCheckout(w http.ResponseWriter, r *http.Request, owner console.Owner) error {
	return m.changeCheckout(w, r, func(ctx context.Context, repo store.Repository, machine store.Machine) error {
		return m.st.DeleteRepositoryCheckout(ctx, repo.ID, machine.ID, owner.Login)
	})
}

func (m *Module) changeCheckout(w http.ResponseWriter, r *http.Request, change func(context.Context, store.Repository, store.Machine) error) error {
	p, repo, err := m.repositoryOf(r)
	if err != nil {
		return err
	}
	machine, err := m.machine(r.Context(), r.PathValue("machine"))
	if err != nil {
		return err
	}
	if err := change(r.Context(), repo, machine); err != nil {
		return err
	}
	m.hub.Poke()
	return m.writeRepository(w, r, http.StatusOK, p.ID, repo.ID)
}
