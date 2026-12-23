package files

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// transferFor bounds one file's transfer to a phone: 10 MiB takes longer than the request budget of other routes.
const transferFor = 5 * time.Minute

// place is one root of a project on a machine, as the stored rows give it.
type place struct {
	slug, kind, path string
}

// places are a project's roots on a machine: each repository's checkout (the stored path, else the default below the
// machine's home), then each folder's path.
func (m *Module) places(ctx context.Context, p store.Project, machine store.Machine) ([]place, error) {
	repos, err := m.st.ListRepositories(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	var out []place
	for _, r := range repos {
		checkout, ok, err := m.st.RepositoryCheckoutPath(ctx, r, machine.ID, machine.Home())
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, place{slug: r.Slug, kind: protocol.RootRepository, path: checkout})
		}
	}
	folders, err := m.st.FolderPlaces(ctx, machine.ID, p.ID)
	if err != nil {
		return nil, err
	}
	for _, f := range folders {
		out = append(out, place{slug: f.Slug, kind: protocol.RootFolder, path: f.Path})
	}
	return out, nil
}

// MachineView is one machine of a project's Files view.
type MachineView struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Files   bool   `json:"files"`
	Default bool   `json:"default"`
}

// machines is `GET /v1/projects/{project}/files/machines`: the machines where the project has a checkout or a folder
// path, from the stored rows, and the one the view opens on. It opens no relay.
func (m *Module) machines(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	ctx := r.Context()
	p, err := m.project(ctx, r.PathValue("project"))
	if err != nil {
		return err
	}
	all, err := m.st.ListMachines(ctx, false)
	if err != nil {
		return err
	}
	slices.SortFunc(all, func(a, b store.Machine) int { return strings.Compare(a.Name, b.Name) })
	out := []MachineView{}
	for _, machine := range all {
		roots, err := m.places(ctx, p, machine)
		if err != nil {
			return err
		}
		if len(roots) == 0 {
			continue
		}
		out = append(out, MachineView{
			ID: machine.ID, Name: machine.Name, Status: machineStatus(machine),
			Files: protocol.HasFeature(protocol.ManifestFeatures(machine.Manifest), protocol.FeatureFiles),
		})
	}
	chosen := -1
	for i, v := range out {
		if p.CoordinatorMachineID != nil && v.ID == *p.CoordinatorMachineID {
			chosen = i
		}
	}
	if chosen < 0 && len(out) > 0 {
		chosen = 0
	}
	if chosen >= 0 {
		out[chosen].Default = true
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"machines": out})
	return nil
}

// target is what a request of the view names: the project, the machine, the root, the worktree and the path.
type target struct {
	project              store.Project
	machine              store.Machine
	root, worktree, path string
}

// parse reads the project and the machine of a request, and the root, worktree and path of its query.
func (m *Module) parse(r *http.Request, needRoot bool) (target, error) {
	ctx := r.Context()
	var t target
	var err error
	if t.project, err = m.project(ctx, r.PathValue("project")); err != nil {
		return t, err
	}
	q := r.URL.Query()
	if t.machine, err = m.machine(ctx, q.Get("machine")); err != nil {
		return t, err
	}
	if !protocol.HasFeature(protocol.ManifestFeatures(t.machine.Manifest), protocol.FeatureFiles) {
		return t, protocol.NewError(protocol.CodeFilesUnsupported, "atcd on %s browses no files: upgrade it to release F2 or later", t.machine.Name)
	}
	t.root, t.worktree, t.path = q.Get("root"), q.Get("worktree"), q.Get("path")
	if !needRoot {
		return t, nil
	}
	if !protocol.ValidRootSlug(t.root) {
		return t, protocol.Invalid("root is a repository's or a folder's slug")
	}
	if t.worktree != "" && !protocol.ValidWorktreeName(t.worktree) {
		return t, protocol.Invalid("worktree is a worktree's name")
	}
	if err := protocol.ValidBrowsePath(t.path); err != nil {
		return t, protocol.Invalid("path: %s", err.Error())
	}
	return t, nil
}

// roots is `GET /v1/projects/{project}/files/roots?machine=`: the project's roots on the machine, as atcd finds them.
func (m *Module) roots(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	t, err := m.parse(r, false)
	if err != nil {
		return err
	}
	f, err := m.once(r.Context(), t, func(id string) protocol.Frame { return protocol.NewRoots(id) })
	if err != nil {
		return err
	}
	res, ok := f.(protocol.RootsResult)
	if !ok {
		return protocol.NewError(protocol.CodeMachineUnreachable, "the machine answered something else")
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{
		"machine": map[string]string{"id": t.machine.ID, "name": t.machine.Name, "status": machineStatus(t.machine)},
		"roots":   res.Roots,
	})
	return nil
}

// list is `GET /v1/projects/{project}/files/list`: a directory's entries.
func (m *Module) list(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	t, err := m.parse(r, true)
	if err != nil {
		return err
	}
	prefix := r.URL.Query().Get("prefix")
	f, err := m.once(r.Context(), t, func(id string) protocol.Frame {
		return protocol.NewList(id, t.root, t.worktree, t.path, prefix)
	})
	if err != nil {
		return err
	}
	res, ok := f.(protocol.ListResult)
	if !ok {
		return protocol.NewError(protocol.CodeMachineUnreachable, "the machine answered something else")
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{
		"root": t.root, "worktree": t.worktree, "path": t.path, "entries": res.Entries, "more": res.More,
	})
	return nil
}

// once asks one request whose answer is one frame.
func (m *Module) once(ctx context.Context, t target, build func(string) protocol.Frame) (protocol.Frame, error) {
	rel, err := m.acquire(ctx, t.project.ID, t.machine)
	if err != nil {
		return nil, err
	}
	defer rel.release()
	ch, stop, err := rel.ask(ctx, build)
	if err != nil {
		return nil, err
	}
	defer stop()
	return rel.next(ctx, ch)
}

// raw is `GET /v1/projects/{project}/files/raw`: a file's bytes, an image inline and anything else, and everything
// with download=1, as a download, under the policy of every attachment.
func (m *Module) raw(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	download := r.URL.Query().Get("download") == "1"
	return m.serveFile(w, r, func(media, name string) (map[string]string, bool) {
		disposition := "attachment"
		if protocol.IsImage(media) && !download {
			disposition = "inline"
		}
		return map[string]string{
			"Content-Disposition":     mime.FormatMediaType(disposition, map[string]string{"filename": name}),
			"Content-Security-Policy": console.AttachmentPolicy,
		}, true
	})
}

// artifact is `GET /v1/projects/{project}/files/artifact`: an HTML file to run, under the artifact sandbox (files.md,
// "HTML artifacts"). Any other type is not found.
func (m *Module) artifact(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	return m.serveFile(w, r, func(media, name string) (map[string]string, bool) {
		if media != protocol.MediaHTML {
			return nil, false
		}
		return console.ArtifactHeaders(name), true
	})
}

// serveFile reads a file through the relay and streams it as it arrives. headers decides from the type the console
// sniffed itself what the answer carries, or refuses it as not found. The headers go out with the first chunk, so a
// refusal before it is the error envelope.
func (m *Module) serveFile(w http.ResponseWriter, r *http.Request, headers func(media, name string) (map[string]string, bool)) error {
	t, err := m.parse(r, true)
	if err != nil {
		return err
	}
	if t.path == "" {
		return protocol.Invalid("name a file")
	}
	ctx := r.Context()
	rel, err := m.acquire(ctx, t.project.ID, t.machine)
	if err != nil {
		return err
	}
	defer rel.release()
	ch, stop, err := rel.ask(ctx, func(id string) protocol.Frame {
		return protocol.NewRead(id, t.root, t.worktree, t.path, protocol.MaxBrowseFileBytes)
	})
	if err != nil {
		return err
	}
	defer stop()
	f, err := rel.next(ctx, ch)
	if err != nil {
		return err
	}
	head, ok := f.(protocol.FileHead)
	if !ok {
		return protocol.NewError(protocol.CodeMachineUnreachable, "the machine answered something else")
	}
	if f, err = rel.next(ctx, ch); err != nil {
		return err
	}
	chunk, ok := f.(protocol.FileChunk)
	if !ok || chunk.Seq != 0 {
		return protocol.NewError(protocol.CodeMachineUnreachable, "the machine answered something else")
	}
	name := protocol.SanitizeFilename(path.Base(t.path))
	sniff := chunk.Data
	if len(sniff) > 512 {
		sniff = sniff[:512]
	}
	media := protocol.BrowseMediaType(sniff, name)
	set, ok := headers(media, name)
	if !ok {
		return protocol.NewError(protocol.CodeNotFound, "%s is no HTML file", t.path)
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(transferFor))
	content := media
	if protocol.IsText(content) {
		content += "; charset=utf-8"
	}
	h := w.Header()
	for k, v := range set {
		h.Set(k, v)
	}
	h.Set("Content-Type", content)
	h.Set("Content-Length", strconv.FormatInt(head.Size, 10))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	sum := sha256.New()
	var sent int64
	for {
		if chunk.Seq != int(sent/protocol.FileChunkBytes) && len(chunk.Data) > 0 {
			panic(http.ErrAbortHandler)
		}
		sum.Write(chunk.Data)
		sent += int64(len(chunk.Data))
		if _, err := w.Write(chunk.Data); err != nil {
			return nil
		}
		if chunk.Last {
			break
		}
		if f, err = rel.next(ctx, ch); err != nil {
			panic(http.ErrAbortHandler) // the headers are out: only a cut answer says it failed
		}
		if chunk, ok = f.(protocol.FileChunk); !ok {
			panic(http.ErrAbortHandler)
		}
	}
	if sent != head.Size || hex.EncodeToString(sum.Sum(nil)) != head.SHA256 {
		m.log.Warn("a file's bytes did not match the hash atcd sent", "machine", t.machine.Name)
		panic(http.ErrAbortHandler)
	}
	return nil
}
