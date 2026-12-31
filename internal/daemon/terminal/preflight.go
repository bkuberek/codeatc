package terminal

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// Conversations is what a Discovery may also offer: the live session of discovery's current snapshot that holds a
// provider's conversation. A resume launch asks it before it creates its tmux session (terminal.md, "Launch flow",
// step 3), so two processes never write one transcript or rollout. It answers from memory.
type Conversations interface {
	ConversationHolder(provider, providerSessionID string) (lane string, held bool)
}

// resolveAddDirs is the preflight of a launch's extra directories (terminal.md, "Launch options"): each path's
// symbolic links are resolved, a path that does not exist or is not a directory fails with add_dir_missing, and one
// whose given or resolved path is a place no launch may name fails with add_dir_refused. It returns the resolved paths, which
// the CLI is given, so a link changed after the check points nowhere new.
func (h *Handler) resolveAddDirs(item protocol.LaunchItem) ([]string, *failure) {
	out := make([]string, 0, len(item.AddDirs))
	for _, dir := range item.AddDirs {
		resolved, failed := h.resolveDir(dir, "the extra directory", protocol.RefusedPlace)
		if failed != nil {
			return nil, failed
		}
		if len(item.AddDirRoots) > 0 {
			held := false
			for _, root := range item.AddDirRoots {
				if !protocol.Holds(root, dir) {
					continue
				}
				realRoot, err := filepath.EvalSymlinks(root)
				if err == nil && protocol.Holds(realRoot, resolved) {
					held = true
					break
				}
			}
			if !held {
				return nil, fail(protocol.LaunchAddDirRefused, "extra directory resolves outside the project roots")
			}
		}
		out = append(out, resolved)
	}
	return out, nil
}

// resolveFolders is the preflight of a launch's folders (folders.md, "Launches"): each folder's path, and the
// working folder's, is resolved and checked by the folder path rules, with add_dir_missing and add_dir_refused as
// for add_dirs. It returns the real path of the working folder ("" for none), the real paths of the folders the
// CLI is given (every one for Claude Code, and for Codex only those the session may write), and for Codex the real
// paths of the folders it may not write, whose sandbox roots atcd narrows.
func (h *Handler) resolveFolders(item protocol.LaunchItem) (string, []string, []string, *failure) {
	var workdir string
	if item.Folder != nil {
		resolved, failed := h.resolveDir(item.Folder.Path, "the folder "+item.Folder.Slug, h.refusedFolderPlace)
		if failed != nil {
			return "", nil, nil, failed
		}
		workdir = resolved
	}
	var dirs, readOnly []string
	for _, f := range item.Folders {
		resolved, failed := h.resolveDir(f.Path, "the folder "+f.Slug, h.refusedFolderPlace)
		if failed != nil {
			return "", nil, nil, failed
		}
		if item.Provider == protocol.ProviderCodex && !f.Write {
			// Codex writes where --add-dir points: a folder the session may not write is read through the sandbox's
			// reading of the whole disk instead (folders.md, "Who writes").
			readOnly = append(readOnly, resolved)
			continue
		}
		dirs = append(dirs, resolved)
	}
	return workdir, dirs, readOnly, nil
}

// resolveDir resolves one directory a launch names and checks it, given and resolved, against a rule of places
// (protocol.RefusedPlace for add_dirs, protocol.RefusedFolderPlace for folders) under the machine's home and its real
// path: a path that does not exist or is not a directory fails with add_dir_missing, one the rule refuses with
// add_dir_refused. It returns the real path.
func (h *Handler) resolveDir(dir, what string, rule func(p, home string, fold bool) (string, bool)) (string, *failure) {
	fold := protocol.FoldsCase(runtime.GOOS)
	homes := []string{h.cfg.Home}
	if resolved, err := filepath.EvalSymlinks(h.cfg.Home); err == nil && resolved != h.cfg.Home {
		homes = append(homes, resolved)
	}
	refused := func(p string) (string, bool) {
		for _, home := range homes {
			if why, ok := rule(p, home, fold); ok {
				return why, true
			}
		}
		return "", false
	}
	if why, ok := refused(dir); ok {
		return "", fail(protocol.LaunchAddDirRefused, "%s %s is %s, which no launch may name", what, dir, why)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", fail(protocol.LaunchAddDirMissing, "%s %s does not exist on this machine", what, dir)
		}
		return "", fail(protocol.LaunchAddDirMissing, "%s %s cannot be resolved: %v", what, dir, err)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fail(protocol.LaunchAddDirMissing, "%s %s is not a directory", what, dir)
	}
	if why, ok := refused(resolved); ok {
		return "", fail(protocol.LaunchAddDirRefused, "%s %s leads to %s, which is %s, which no launch may name", what, dir, resolved, why)
	}
	// Another name for a refused directory, such as the Data volume's firmlink on macOS, is refused by what it is.
	if why := attachpath.PlaceRefusal(resolved, h.cfg.Home); why != "" {
		return "", fail(protocol.LaunchAddDirRefused, "%s %s is %s, which no launch may name", what, dir, why)
	}
	return resolved, nil
}

// checkConversation fails a resume launch whose conversation a live session of discovery's snapshot holds, with
// conversation_in_use naming that session's lane. A Discovery that cannot say lets the launch go on: the console
// checked when the request arrived.
func (h *Handler) checkConversation(item protocol.LaunchItem) *failure {
	if item.ResumeProviderSessionID == "" {
		return nil
	}
	c, ok := h.cfg.Discovery.(Conversations)
	if !ok {
		return nil
	}
	if lane, held := c.ConversationHolder(item.Provider, item.ResumeProviderSessionID); held {
		holder := "a session the console has not seen yet"
		if lane != "" {
			holder = "lane:" + lane
		}
		return fail(protocol.LaunchConversationInUse, "the %s conversation %s is held by a live session (%s): end it before resuming",
			item.Provider, item.ResumeProviderSessionID, holder)
	}
	return nil
}

func (h *Handler) refusedFolderPlace(p, home string, fold bool) (string, bool) {
	root := protocol.WorktreeRoot(home)
	if provider, ok := h.host.(interface{ WorktreeRoot() string }); ok {
		if configured := provider.WorktreeRoot(); configured != "" {
			root = configured
		}
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != root {
		if why, refused := protocol.RefusedFolderPlaceAtRoot(p, home, fold, resolved); refused {
			return why, true
		}
	}
	return protocol.RefusedFolderPlaceAtRoot(p, home, fold, root)
}
