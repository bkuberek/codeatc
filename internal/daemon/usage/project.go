package usage

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Unassigned is the project label of a session that no rule places.
const Unassigned = "unassigned"

// Project is where a working directory belongs. Label is what labels a data point (`ropeshift.project`) and what
// `usage_minute.project_id` holds: the registry slug, a project name from the directory layout or the Git
// remote, or Unassigned. ID is the registry project's ULID, and is set only when rule 1 or 2 matched, or when the
// component rule 3 found is the slug of a registry project (rules 4 and 5 name no registry project).
type Project struct {
	ID    string
	Label string
}

// ProjectResolver resolves a session's working directory to a project (metrics.md, "Project resolution").
// The first matching rule wins:
//
//  1. the origin remote of the enclosing Git repository is the URL of a repository of a registry project;
//  2. the longest path prefix, of any repository's checkout, any folder or any persisted lane worktree of a project,
//     in the console's project registry;
//  3. a worktree path <worktree root>/<project>/..., below the machine's root of desired state, whose <project>
//     component is the answer;
//  4. the origin remote of the enclosing Git repository, as <owner>/<repo>;
//  5. the base name of the Git top-level directory;
//  6. unassigned.
//
// The Git rules read .git and its config as files; no process runs. What they read is cached for a minute, and
// the registry is matched against it on every call, because the registry changes more often than a checkout's
// remote does. It is the one resolver of atcd: the usage collector labels points with it, and session discovery
// takes its ID as Config.Project, so a session's row and its rollups name the same project. It is safe for
// concurrent use.
type ProjectResolver struct {
	// WorktreeRoot returns the machine's worktree root, "" while it has none, which rule 3 then reads nothing below;
	// nil takes the default root below the home.
	WorktreeRoot func() string
	registry     func() []protocol.ProjectRef
	home         string
	now          func() time.Time

	mu    sync.Mutex
	cache map[string]cachedGit
}

// cachedGit is what the Git rules read for a directory: the origin as <owner>/<repo> and the top-level base name,
// both empty outside a repository.
type cachedGit struct {
	origin string
	base   string
	at     time.Time
}

// gitCacheTTL is how long what the Git rules read is kept.
const gitCacheTTL = time.Minute

// NewProjectResolver returns a resolver over the registry that registry returns on each call (the registry of
// the last desired state) and the home directory that rule 3 is relative to.
func NewProjectResolver(registry func() []protocol.ProjectRef, home string, now func() time.Time) *ProjectResolver {
	if now == nil {
		now = time.Now
	}
	return &ProjectResolver{registry: registry, home: home, now: now, cache: map[string]cachedGit{}}
}

// Resolve applies the rules to a working directory. An empty or relative directory is unassigned.
func (r *ProjectResolver) Resolve(cwd string) Project {
	cwd = filepath.Clean(cwd)
	if cwd == "" || cwd == "." || !filepath.IsAbs(cwd) {
		return Project{Label: Unassigned}
	}
	git := r.gitInfo(cwd)
	if p, ok := r.fromRegistryRules(cwd, git.origin); ok {
		return p
	}
	if git.origin != "" {
		return Project{Label: git.origin}
	}
	if git.base != "" {
		return Project{Label: git.base}
	}
	return Project{Label: Unassigned}
}

// ID returns the registry project ID a directory resolves to, or "" for none. It is the function that session
// discovery's Config.Project takes. Only rules 1 to 3 name a registry project.
func (r *ProjectResolver) ID(cwd string) string {
	cwd = filepath.Clean(cwd)
	if !filepath.IsAbs(cwd) {
		return ""
	}
	p, _ := r.fromRegistryRules(cwd, r.gitInfo(cwd).origin)
	return p.ID
}

// fromRegistryRules is rules 1 to 3, the ones that can name a registry project.
func (r *ProjectResolver) fromRegistryRules(cwd, origin string) (Project, bool) {
	if p, ok := r.fromRemote(cwd, origin); ok {
		return p, true
	}
	if p, ok := r.fromRegistry(cwd); ok {
		return p, true
	}
	if name := r.fromWorktreePath(cwd); name != "" {
		return Project{ID: r.registrySlug(name), Label: name}, true
	}
	return Project{}, false
}

// registrySlug returns the ID of the registry project with a slug, or "".
func (r *ProjectResolver) registrySlug(slug string) string {
	for _, p := range r.registry() {
		if p.Slug == slug {
			return p.ID
		}
	}
	return ""
}

// fromRemote is rule 1: the project one of whose repositories has the URL of the directory's origin remote,
// compared as <owner>/<repo> without regard to case, so a checkout belongs to its project wherever it lives. When
// several projects list the repository, the one with a checkout path that holds the directory wins, and otherwise
// the first in the registry.
func (r *ProjectResolver) fromRemote(cwd, origin string) (Project, bool) {
	if origin == "" {
		return Project{}, false
	}
	var first Project
	for _, p := range r.registry() {
		if !hasRepo(p, origin) {
			continue
		}
		for _, checkout := range p.CheckoutPaths() {
			if checkout != "" && within(filepath.Clean(checkout), cwd) {
				return Project{ID: p.ID, Label: p.Slug}, true
			}
		}
		if first.ID == "" {
			first = Project{ID: p.ID, Label: p.Slug}
		}
	}
	return first, first.ID != ""
}

// fromRegistry is rule 2: the longest path, of any repository's checkout, any folder or any persisted lane worktree of
// any project, that is the directory or a parent of it. A repository nested in another project's checkout wins inside its own directory. When
// one path is a folder of several projects, the project with write access to it wins, else the first in the registry,
// which lists projects oldest first (folders.md, "Project resolution").
func (r *ProjectResolver) fromRegistry(cwd string) (Project, bool) {
	var best Project
	longest, bestWrites := 0, false
	consider := func(p protocol.ProjectRef, root string, writes bool) {
		path := filepath.Clean(root)
		if root == "" || !within(path, cwd) {
			return
		}
		if len(path) > longest || (len(path) == longest && writes && !bestWrites) {
			best, longest, bestWrites = Project{ID: p.ID, Label: p.Slug}, len(path), writes
		}
	}
	for _, p := range r.registry() {
		for _, root := range p.WorktreePaths {
			consider(p, root, false)
		}
		for _, checkout := range p.CheckoutPaths() {
			consider(p, checkout, false)
		}
		for _, f := range p.Folders {
			consider(p, f.Path, f.Access == protocol.FolderAccessWrite)
		}
	}
	return best, best.ID != ""
}

// within says whether dir is root or below it, on a path boundary: /a/bc is not below /a/b.
func within(root, dir string) bool {
	if dir == root {
		return true
	}
	if !strings.HasSuffix(root, string(filepath.Separator)) {
		root += string(filepath.Separator)
	}
	return strings.HasPrefix(dir, root)
}

// fromWorktreePath is rule 3: <worktree root>/<project>/<repository>/<lane>/, or the <project>/<lane>/ of a worktree
// made before projects had repositories.
func (r *ProjectResolver) fromWorktreePath(cwd string) string {
	root := protocol.WorktreeRoot(r.home)
	if r.WorktreeRoot != nil {
		root = r.WorktreeRoot()
	}
	if root == "" || !within(root, cwd) || cwd == root {
		return ""
	}
	rest := strings.TrimPrefix(cwd, root+string(filepath.Separator))
	name, _, _ := strings.Cut(rest, string(filepath.Separator))
	return name
}

// gitInfo reads, through the cache, what the Git rules need of a directory.
func (r *ProjectResolver) gitInfo(cwd string) cachedGit {
	r.mu.Lock()
	if hit, ok := r.cache[cwd]; ok && r.now().Sub(hit.at) < gitCacheTTL {
		r.mu.Unlock()
		return hit
	}
	r.mu.Unlock()
	info := readGit(cwd)
	info.at = r.now()
	r.mu.Lock()
	if len(r.cache) > 1024 {
		clear(r.cache)
	}
	r.cache[cwd] = info
	r.mu.Unlock()
	return info
}

// readGit finds the enclosing repository of a directory and reads its origin remote and top-level base name.
func readGit(cwd string) cachedGit {
	top, gitDir := findGit(cwd)
	if top == "" {
		return cachedGit{}
	}
	return cachedGit{origin: originRepo(filepath.Join(commonDir(gitDir), "config")), base: filepath.Base(top)}
}

// hasRepo says whether a registry project lists a repository whose URL is origin, as <owner>/<repo>, ignoring case.
func hasRepo(p protocol.ProjectRef, origin string) bool {
	urls := []string{p.RepoURL}
	for _, repo := range p.Repositories {
		urls = append(urls, repo.RepoURL)
	}
	for _, u := range urls {
		if u != "" && strings.EqualFold(ownerRepo(u), origin) {
			return true
		}
	}
	return false
}

// findGit walks up from dir to the directory that holds .git, and returns it with the git directory that .git
// is or points to. A worktree has a .git file that says `gitdir: <path>`.
func findGit(dir string) (top, gitDir string) {
	for {
		dot := filepath.Join(dir, ".git")
		info, err := os.Lstat(dot)
		if err == nil {
			if info.IsDir() {
				return dir, dot
			}
			if info.Mode().IsRegular() && info.Size() < 4096 {
				if target := readGitdirFile(dot); target != "" {
					return dir, target
				}
			}
			return dir, dot
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", ""
		}
		dir = parent
	}
}

func readGitdirFile(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return ""
	}
	target = strings.TrimSpace(target)
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return filepath.Clean(target)
}

// commonDir is the git directory that holds the config: a worktree's own git directory names it in `commondir`.
func commonDir(gitDir string) string {
	raw, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return gitDir
	}
	common := strings.TrimSpace(string(raw))
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitDir, common)
	}
	return filepath.Clean(common)
}

// originRepo reads the url of remote "origin" from a git config and returns it as <owner>/<repo>.
func originRepo(configPath string) string {
	file, err := os.Open(configPath)
	if err != nil {
		return ""
	}
	defer file.Close()
	inOrigin := false
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 4096), 64<<10)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case strings.HasPrefix(line, "["):
			inOrigin = strings.EqualFold(strings.Join(strings.Fields(line), " "), `[remote "origin"]`)
		case inOrigin:
			key, value, ok := strings.Cut(line, "=")
			if ok && strings.EqualFold(strings.TrimSpace(key), "url") {
				return ownerRepo(strings.TrimSpace(value))
			}
		}
	}
	return ""
}

// ownerRepo reduces a remote URL to <owner>/<repo>: the last two path segments, without a .git suffix. It
// accepts https, ssh and scp-like (git@host:owner/repo.git) forms.
func ownerRepo(remote string) string {
	remote = strings.TrimSuffix(strings.TrimSpace(remote), "/")
	remote = strings.TrimSuffix(remote, ".git")
	if i := strings.Index(remote, "://"); i >= 0 {
		remote = remote[i+3:]
		if slash := strings.Index(remote, "/"); slash >= 0 {
			remote = remote[slash+1:]
		}
	} else if colon := strings.LastIndex(remote, ":"); colon >= 0 {
		remote = remote[colon+1:]
	}
	parts := strings.FieldsFunc(remote, func(r rune) bool { return r == '/' })
	if len(parts) < 2 {
		return ""
	}
	return parts[len(parts)-2] + "/" + parts[len(parts)-1]
}
