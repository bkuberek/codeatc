package files

import (
	"context"
	"errors"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// Resolved is where an absolute path opens in the Files view.
type Resolved struct {
	Project  string `json:"project"`
	Machine  string `json:"machine"`
	Root     string `json:"root"`
	Worktree string `json:"worktree,omitempty"`
	Path     string `json:"path"`
}

// candidate is a directory that may hold the path: a root, or a worktree of a repository.
type candidate struct {
	project  store.Project
	root     string
	worktree string
	dir      string
}

// resolve is `GET /v1/files/resolve`: the project, root, worktree and relative path that hold a path on a machine
// (files.md, "Links"). With lane, the machine is the session's, and a relative path is read against its working
// directory; with machine, the path is absolute. project narrows the search to one project.
func (m *Module) resolve(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	q := r.URL.Query()
	p := q.Get("path")
	if p == "" || len(p) > protocol.MaxBrowsePath*2 || strings.ContainsFunc(p, unicode.IsControl) {
		return protocol.Invalid("name a path")
	}
	if id := q.Get("attachment"); id != "" {
		a, err := m.st.GetAttachment(ctx, id)
		if err != nil {
			return err
		}
		if a.SourcePath != nil && !path.IsAbs(p) {
			p = path.Join(path.Dir(*a.SourcePath), p)
		}
		if a.UploadedByKind == store.FromSession {
			q.Set("lane", a.UploadedByID)
		}
	}
	var machine store.Machine
	var err error
	switch {
	case q.Get("lane") != "":
		s, err := m.st.GetSession(ctx, q.Get("lane"))
		if errors.Is(err, store.ErrNotFound) {
			return protocol.NewError(protocol.CodeNotFound, "no such session")
		}
		if err != nil {
			return err
		}
		if machine, err = m.st.GetMachine(ctx, s.MachineID); err != nil {
			return err
		}
		if !path.IsAbs(p) {
			if s.CWD == nil || *s.CWD == "" {
				return protocol.NewError(protocol.CodeNotFound, "the session's working directory is unknown: name the file by its absolute path")
			}
			p = path.Join(*s.CWD, p)
		}
	default:
		if machine, err = m.machine(ctx, q.Get("machine")); err != nil {
			return err
		}
	}
	if !path.IsAbs(p) {
		return protocol.Invalid("the path is relative: name the session it is relative to")
	}
	p = path.Clean(p)
	var projects []store.Project
	if ref := q.Get("project"); ref != "" {
		one, err := m.project(ctx, ref)
		if err != nil {
			return err
		}
		projects = []store.Project{one}
	} else if projects, err = m.st.ListProjects(ctx, false); err != nil {
		return err
	}
	var best *candidate
	for _, project := range projects {
		cands, err := m.candidates(ctx, project, machine)
		if err != nil {
			return err
		}
		for _, c := range cands {
			if c, ok := match(c, p, cands); ok && (best == nil || len(c.dir) > len(best.dir)) {
				best = &c
			}
		}
	}
	if best == nil {
		return protocol.NewError(protocol.CodeNotFound, "%s is not inside a project's files on %s", p, machine.Name)
	}
	rel := strings.TrimPrefix(strings.TrimPrefix(p, best.dir), "/")
	if err := protocol.ValidBrowsePath(rel); err != nil {
		return protocol.NewError(protocol.CodeNotFound, "%s cannot be shown: %s", p, err.Error())
	}
	protocol.WriteJSON(w, http.StatusOK, Resolved{
		Project: best.project.Slug, Machine: machine.Name, Root: best.root, Worktree: best.worktree, Path: rel,
	})
	return nil
}

// candidates are the directories of a project on a machine that may hold a path: its roots; the worktrees of its
// launches below the machine's worktree root (<root>/<project>/<repository>/<name>, and <root>/<project>/<name> for
// the home repository, the form of v0.1.0 and of worktrees made by hand there); and the persisted worktree of each
// of its lanes there that is not removed, live or ended (store.PersistedWorktreePaths).
func (m *Module) candidates(ctx context.Context, p store.Project, machine store.Machine) ([]candidate, error) {
	roots, err := m.places(ctx, p, machine)
	if err != nil {
		return nil, err
	}
	var out []candidate
	repos := map[string]bool{}
	home := ""
	for _, pl := range roots {
		out = append(out, candidate{project: p, root: pl.slug, dir: path.Clean(pl.path)})
		if pl.kind == protocol.RootRepository {
			repos[pl.slug] = true
			if home == "" {
				home = pl.slug
			}
		}
	}
	if p.HomeRepositoryID != nil {
		if list, err := m.st.ListRepositories(ctx, p.ID); err == nil {
			for _, r := range list {
				if r.ID == *p.HomeRepositoryID && repos[r.Slug] {
					home = r.Slug
				}
			}
		}
	}
	if home == "" {
		return out, nil
	}
	root, err := m.st.MachineWorktreeRoot(ctx, machine)
	if err != nil {
		return nil, err
	}
	if root != "" {
		base := path.Join(root, p.Slug)
		for slug := range repos {
			out = append(out, candidate{project: p, root: slug, dir: path.Join(base, slug), worktree: anyWorktree})
		}
		out = append(out, candidate{project: p, root: home, dir: base, worktree: anyWorktree})
	}
	paths, err := m.st.PersistedWorktreePaths(ctx, p.ID, machine.ID)
	if err != nil {
		return nil, err
	}
	for _, persisted := range paths {
		dir := path.Clean(filepath.ToSlash(persisted))
		if name := path.Base(dir); protocol.ValidWorktreeName(name) {
			slug := home
			if repository := path.Base(path.Dir(dir)); repos[repository] {
				slug = repository
			}
			out = append(out, candidate{project: p, root: slug, worktree: name, dir: dir})
		}
	}

	return out, nil
}

// anyWorktree marks a candidate that stands for every directory below it, each a worktree named by its directory.
const anyWorktree = "*"

// match says whether a candidate holds a path, and answers the candidate the path is in: for a directory of
// worktrees, the worktree named by the path's next element, unless that element is a repository whose own directory
// of worktrees is a candidate too.
func match(c candidate, p string, all []candidate) (candidate, bool) {
	if !protocol.Holds(c.dir, p) {
		return c, false
	}
	if c.worktree != anyWorktree {
		return c, true
	}
	rel, ok := strings.CutPrefix(p, c.dir+"/")
	if !ok {
		return c, false
	}
	name, _, _ := strings.Cut(rel, "/")
	for _, other := range all {
		if other.worktree == anyWorktree && other.dir == c.dir+"/"+name {
			return c, false
		}
	}
	if !protocol.ValidWorktreeName(name) {
		return c, false
	}
	c.worktree, c.dir = name, c.dir+"/"+name
	return c, true
}
