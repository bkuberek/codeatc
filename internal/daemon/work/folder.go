package work

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/coder/websocket"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// serveFolder answers a folder relay (folders.md, "Check"): one folder_check frame with what is at the folder's path,
// or not_found for a path that is not one of the project's folders in atcd's registry, then exit. It reads files only
// and runs no git.
func (h *Handler) serveFolder(ctx context.Context, conn *websocket.Conn, item protocol.RelayItem) {
	s := &server{conn: conn}
	known := false
	for _, p := range h.host.Projects() {
		if p.ID == item.ProjectID && h.knownFolder(p, item.Folder.Path) {
			known = true
		}
	}
	if !known {
		s.send(ctx, protocol.NewErrorFrame("", protocol.CodeNotFound, "the path "+item.Folder.Path+" is not one of the project's folders on this machine"))
	} else {
		root := protocol.WorktreeRoot(h.cfg.Home)
		if provider, ok := h.host.(interface{ WorktreeRoot() string }); ok {
			if configured := provider.WorktreeRoot(); configured != "" {
				root = configured
			}
		}
		s.send(ctx, CheckFolder(item.Folder.Path, h.cfg.Home, runtime.GOOS, root))
	}
	s.exit(ctx)
}

// CheckFolder looks at a folder's path on this machine: whether it exists and is a directory, its real path, the rule
// of the folder paths it breaks, given or real, under the home or its real path, and, when the folder holds .git
// itself, its branch and its origin remote without credentials.
func CheckFolder(path, home, goos string, configured ...string) protocol.FolderCheck {
	root := protocol.WorktreeRoot(home, configured...)
	roots := []string{root}
	if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != root {
		roots = append(roots, resolved)
	}
	check := protocol.NewFolderCheck(path)
	fold := protocol.FoldsCase(goos)
	homes := []string{home}
	if resolved, err := filepath.EvalSymlinks(home); err == nil && resolved != home {
		homes = append(homes, resolved)
	}
	refused := func(p string) string {
		for _, h := range homes {
			for _, root := range roots {
				if rule, ok := protocol.RefusedFolderPlaceAtRoot(p, h, fold, root); ok {
					return rule
				}
			}
		}
		return ""
	}
	check.Refused = refused(path)
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return check
	}
	check.Exists, check.RealPath = true, resolved
	if check.Refused == "" {
		check.Refused = refused(resolved)
	}
	if check.Refused == "" {
		// Another name for a refused directory, such as the Data volume's firmlink on macOS, is refused by what it is.
		check.Refused = attachpath.PlaceRefusal(resolved, home)
	}
	info, err := os.Stat(resolved)
	check.Dir = err == nil && info.IsDir()
	if check.Dir && check.Refused == "" {
		check.Git = folderGit(resolved)
	}
	return check
}

// folderGit reads the branch and the origin remote of a directory that holds .git itself: a .git directory, or a
// .git file that points to a worktree's git directory, whose commondir holds the config. Nil when it holds none.
func folderGit(dir string) *protocol.FolderGit {
	dot := filepath.Join(dir, ".git")
	info, err := os.Lstat(dot)
	if err != nil {
		return nil
	}
	gitDir, common := dot, dot
	if !info.IsDir() {
		raw, err := readSmall(dot)
		target, ok := strings.CutPrefix(strings.TrimSpace(raw), "gitdir: ")
		if err != nil || !ok {
			return nil
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(dir, target)
		}
		gitDir, common = target, target
		if rel, err := readSmall(filepath.Join(target, "commondir")); err == nil {
			common = strings.TrimSpace(rel)
			if !filepath.IsAbs(common) {
				common = filepath.Join(target, common)
			}
		}
	}
	g := &protocol.FolderGit{}
	if head, err := readSmall(filepath.Join(gitDir, "HEAD")); err == nil {
		// A detached HEAD holds a commit, not a branch: the branch stays empty.
		if branch, ok := strings.CutPrefix(strings.TrimSpace(head), "ref: refs/heads/"); ok {
			g.Branch = branch
		}
	}
	g.Remote = protocol.StripURLCredentials(originURL(filepath.Join(common, "config")))
	return g
}

// originURL reads the url of [remote "origin"] from a Git config file, "" when there is none.
func originURL(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	in := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") {
			in = strings.EqualFold(strings.Join(strings.Fields(line), " "), `[remote "origin"]`)
			continue
		}
		if !in {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(key) == "url" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// readSmall reads a file of at most 4 KiB, as .git files, HEAD and commondir are.
func readSmall(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return "", errors.New("not a small file")
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	return string(raw), err
}
