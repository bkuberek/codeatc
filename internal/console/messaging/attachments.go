package messaging

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bkuberek/codeatc/internal/console"
	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/store"
)

// The timing of attachments.
const (
	// DefaultAttachmentSweepEvery is how often the module deletes the files whose time is up.
	DefaultAttachmentSweepEvery = 10 * time.Minute
	// transferFor bounds one upload or download: a file of 10 MiB from a phone takes longer than the request
	// budget of the other routes.
	transferFor = 5 * time.Minute
	// orphanAge is how old a file with no row must be before the sweep deletes it: a file is written before its
	// row commits.
	orphanAge = time.Hour
)

// files keeps the bytes of attachments: one file per attachment, named by its ID, in a directory only the console's
// user can enter (messaging.md, "Attachments").
type files struct{ dir string }

func (f files) enabled() bool { return f.dir != "" }

func (f files) path(id string) string { return filepath.Join(f.dir, id) }

// ensure makes the directory, private.
func (f files) ensure() error {
	if !f.enabled() {
		return protocol.NewError(protocol.CodeUnavailable, "the console has no data directory for attachments: set %s", console.EnvDataDir)
	}
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return fmt.Errorf("make the attachments directory: %w", err)
	}
	return os.Chmod(f.dir, 0o700)
}

// received is a file as the console read it.
type received struct {
	id, filename, media, sha string
	size                     int64
	sourcePath               *string
}

// receive writes one part to the directory under a new ID, and refuses a file over the limit or of a type that no
// attachment may have. Nothing of a refused file stays.
func (f files) receive(id, filename string, part io.Reader) (received, error) {
	tmp, err := os.CreateTemp(f.dir, ".upload-*")
	if err != nil {
		return received{}, fmt.Errorf("store an attachment: %w", err)
	}
	keep := false
	defer func() {
		_ = tmp.Close()
		if !keep {
			_ = os.Remove(tmp.Name())
		}
	}()
	hash := sha256.New()
	var head bytes.Buffer
	n, err := io.Copy(io.MultiWriter(tmp, hash, &capped{buf: &head, max: 512}), io.LimitReader(part, protocol.MaxAttachmentBytes+1))
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		return received{}, protocol.NewError(protocol.CodeTooLarge, "the upload is larger than its files may be")
	case err != nil:
		return received{}, fmt.Errorf("read an attachment: %w", err)
	case n > protocol.MaxAttachmentBytes:
		return received{}, protocol.NewError(protocol.CodeTooLarge, "%s is larger than %d MiB", filename, protocol.MaxAttachmentBytes>>20)
	case n == 0:
		return received{}, protocol.Invalid("%s is empty", filename)
	}
	media, ok := protocol.MediaTypeOf(head.Bytes(), filename)
	if !ok {
		return received{}, protocol.Invalid("%s is not %s", filename, protocol.AttachmentTypesText)
	}
	if err := tmp.Chmod(0o600); err != nil {
		return received{}, err
	}
	if err := tmp.Close(); err != nil {
		return received{}, err
	}
	if err := os.Rename(tmp.Name(), f.path(id)); err != nil {
		return received{}, fmt.Errorf("store an attachment: %w", err)
	}
	keep = true
	return received{id: id, filename: filename, media: media, sha: hex.EncodeToString(hash.Sum(nil)), size: n}, nil
}

// share gives a copy of an attachment's file its own name: a hard link, or a copy where links fail.
func (f files) share(from, to string) error {
	if err := os.Link(f.path(from), f.path(to)); err == nil {
		return nil
	}
	src, err := os.Open(f.path(from))
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(f.path(to), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}

func (f files) remove(id string) {
	if f.enabled() && protocol.ValidULID(id) {
		_ = os.Remove(f.path(id))
	}
}

// capped keeps the first max bytes written to it.
type capped struct {
	buf *bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// postOwnerAttachments takes the owner's files: the parts named "file" of a multipart form, at most
// protocol.MaxAttachments. Each waits for the send that names it.
func (m *Module) postOwnerAttachments(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	return m.upload(w, r, func(string) (sender, error) { return sender{kind: protocol.FromOwner, id: m.owner}, nil })
}

// postMachineAttachments takes the files of a send that atcd forwards. The part "from" comes first and names the
// sender as atcd found it; the console checks it as it checks the send.
func (m *Module) postMachineAttachments(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	return m.upload(w, r, func(raw string) (sender, error) {
		var from protocol.SendFrom
		if err := json.Unmarshal([]byte(raw), &from); err != nil {
			return sender{}, protocol.Invalid("the part %q is the sender of the upload", protocol.FormFrom)
		}
		if err := from.Validate(); err != nil {
			return sender{}, protocol.Invalid("%s", err)
		}
		return m.senderOf(r.Context(), machine, from)
	})
}

// upload reads the multipart body of an upload. who answers the sender: from the "from" part of a machine's
// upload, which comes before the files, or at once for the owner's.
func (m *Module) upload(w http.ResponseWriter, r *http.Request, who func(from string) (sender, error)) error {
	if err := m.files.ensure(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), transferFor)
	defer cancel()
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(transferFor))
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "multipart/form-data" {
		return protocol.Invalid("an upload is multipart/form-data")
	}
	r.Body = http.MaxBytesReader(w, r.Body, multipartLimit)
	reader, err := r.MultipartReader()
	if err != nil {
		return protocol.Invalid("an upload is multipart/form-data")
	}
	var from *sender
	var stored []received
	fail := func(err error) error {
		for _, s := range stored {
			m.files.remove(s.id)
		}
		return err
	}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fail(protocol.Invalid("the upload's body is not a multipart form that can be read"))
		}
		switch part.FormName() {
		case protocol.FormFrom:
			raw, err := io.ReadAll(io.LimitReader(part, 4096))
			if err != nil {
				return fail(protocol.Invalid("the upload's body is not a multipart form that can be read"))
			}
			s, err := who(string(raw))
			if err != nil {
				return fail(err)
			}
			from = &s
		case protocol.FormFile:
			if from == nil {
				s, err := who("")
				if err != nil {
					return fail(err)
				}
				from = &s
			}
			if len(stored) == protocol.MaxAttachments {
				return fail(protocol.Invalid("a message carries at most %d attachments", protocol.MaxAttachments))
			}
			got, err := m.files.receive(m.st.NewID(), protocol.SanitizeFilename(part.FileName()), part)
			if err != nil {
				return fail(err)
			}
			source := part.Header.Get("Atc-Source-Path")
			if source != "" && len(source) <= protocol.MaxAttachmentSourcePathBytes && strings.HasPrefix(r.URL.Path, "/v1/machines/") {
				if !path.IsAbs(source) || protocol.AttachmentSourcePathForHeader(source) == "" {
					m.files.remove(got.id)
					return fail(protocol.Invalid("source_path must be an absolute path without control characters"))
				}
				got.sourcePath = &source
			}
			stored = append(stored, got)
		}
		_ = part.Close()
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
	}
	if len(stored) == 0 {
		return protocol.Invalid("an upload holds at least one part %q", protocol.FormFile)
	}
	out := protocol.Attachments{Attachments: make([]protocol.Attachment, 0, len(stored))}
	for _, s := range stored {
		row, err := m.st.CreateAttachment(ctx, store.NewAttachment{
			ID: s.id, Filename: s.filename, MediaType: s.media, SizeBytes: s.size, SHA256: s.sha,
			UploadedByKind: from.kind, UploadedByID: from.id, SourcePath: s.sourcePath,
		})
		if err != nil {
			return fail(err)
		}
		out.Attachments = append(out.Attachments, attachmentOf(row))
	}
	protocol.WriteJSON(w, http.StatusCreated, out)
	return nil
}

func attachmentOf(a store.Attachment) protocol.Attachment {
	return protocol.Attachment{ID: a.ID, Filename: a.Filename, MediaType: a.MediaType, SizeBytes: a.SizeBytes, SHA256: a.SHA256}
}

// getOwnerAttachment serves a file to the owner's browser: an image inline, anything else as a download, never
// sniffed, under a policy that runs nothing. A file's bytes never change, so the browser may keep it.
func (m *Module) getOwnerAttachment(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	a, err := m.st.GetAttachment(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	disposition := "attachment"
	if protocol.IsImage(a.MediaType) {
		disposition = "inline"
	}
	return m.serve(w, r, a, map[string]string{
		"Content-Disposition":     mime.FormatMediaType(disposition, map[string]string{"filename": a.Filename}),
		"Content-Security-Policy": console.AttachmentPolicy,
		"Cache-Control":           "private, max-age=86400, immutable",
	})
}

// getArtifact serves an HTML attachment for running in the UI's sandboxed frame or in a tab of its own: inline,
// under a policy that gives it an opaque origin and no network. Any other type is not found here; every file, HTML
// included, is still a download at getOwnerAttachment.
func (m *Module) getArtifact(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	a, err := m.st.GetAttachment(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if a.MediaType != protocol.MediaHTML {
		return store.ErrNotFound
	}
	headers := console.ArtifactHeaders(a.Filename)
	headers["Cache-Control"] = "private, max-age=86400, immutable"
	return m.serve(w, r, a, headers)
}

// getView serves a PDF or an image inline, for a tab of its own, under ViewPolicy (messaging.md, "The artifact
// viewer"). Any other type is not found here: text is read from getOwnerAttachment and drawn by the UI, HTML runs only
// at getArtifact. The route hands the browser nothing but bytes the console sniffed as a PDF or an image, which is what
// keeps a PDF from running as the owner: the header's sandbox holds for an image only.
func (m *Module) getView(w http.ResponseWriter, r *http.Request, _ console.Owner) error {
	a, err := m.st.GetAttachment(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if !protocol.IsViewable(a.MediaType) {
		return store.ErrNotFound
	}
	headers := console.ViewHeaders(a.Filename)
	headers["Cache-Control"] = "private, max-age=86400, immutable"
	return m.serve(w, r, a, headers)
}

// getMachineAttachment serves a file of a message to a session of the machine, and nothing else.
func (m *Module) getMachineAttachment(w http.ResponseWriter, r *http.Request, machine store.Machine) error {
	a, err := m.st.MachineAttachment(r.Context(), r.PathValue("attachment_id"), machine.ID)
	if err != nil {
		return err
	}
	return m.serve(w, r, a, nil)
}

// serve writes a file's bytes with the headers, which are set only once the file is open: a refusal goes out as
// the error envelope, with none of them.
func (m *Module) serve(w http.ResponseWriter, r *http.Request, a store.Attachment, headers map[string]string) error {
	if !m.files.enabled() {
		return store.ErrNotFound
	}
	f, err := os.Open(m.files.path(a.ID))
	if errors.Is(err, fs.ErrNotExist) {
		return store.ErrNotFound
	}
	if err != nil {
		return err
	}
	defer f.Close()
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(transferFor))
	content := a.MediaType
	if protocol.IsText(content) {
		content += "; charset=utf-8"
	}
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", content)
	w.Header().Set("Content-Length", strconv.FormatInt(a.SizeBytes, 10))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, io.LimitReader(f, a.SizeBytes))
	}
	return nil
}

// attach gives the stored rows of a send the files it names: the first row the uploads themselves, every other
// recipient of a broadcast a copy of each.
func (m *Module) attach(ctx context.Context, tx *store.Tx, from sender, ids []string, stored []store.Message) error {
	if len(ids) == 0 || len(stored) == 0 {
		return nil
	}
	if from.kind == protocol.FromSystem {
		return protocol.Invalid("the console attaches no files")
	}
	first, err := tx.AttachToMessage(ctx, ids, from.kind, from.id, stored[0].ID)
	if errors.Is(err, store.ErrInvalid) {
		return protocol.Invalid("%s", strings.TrimPrefix(err.Error(), store.ErrInvalid.Error()+": "))
	}
	if err != nil {
		return err
	}
	for _, msg := range stored[1:] {
		copies, err := tx.CopyAttachments(ctx, first, msg.ID)
		if err != nil {
			return err
		}
		for i := range copies {
			if err := m.files.share(first[i].ID, copies[i].ID); err != nil {
				return fmt.Errorf("copy an attachment for a recipient: %w", err)
			}
		}
	}
	return nil
}

// sweepLoop deletes the files whose time is up until the console closes.
func (m *Module) sweepLoop(ctx context.Context) {
	if m.sweepEvery <= 0 || !m.files.enabled() {
		return
	}
	tick := time.NewTicker(m.sweepEvery)
	defer tick.Stop()
	for {
		if _, err := m.SweepAttachments(ctx); err != nil && ctx.Err() == nil {
			m.log.Warn("expired attachments could not be deleted", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// SweepAttachments is the retention of attachments (messaging.md, "Attachments"): it deletes the rows and files of
// the uploads that no send named within the hour and of the files kept their seven days, then the files that no
// row names (a row deleted with its message, an upload whose send failed). It returns how many files it deleted.
func (m *Module) SweepAttachments(ctx context.Context) (int, error) {
	if !m.files.enabled() {
		return 0, nil
	}
	deleted := 0
	for {
		ids, err := m.st.DeleteExpiredAttachments(ctx)
		if err != nil {
			return deleted, err
		}
		for _, id := range ids {
			m.files.remove(id)
		}
		deleted += len(ids)
		if len(ids) < store.RetentionBatch {
			break
		}
	}
	entries, err := os.ReadDir(m.files.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return deleted, nil
	}
	if err != nil {
		return deleted, err
	}
	cutoff := m.now().Add(-orphanAge)
	var old []string
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() || info.ModTime().After(cutoff) {
			continue
		}
		old = append(old, e.Name())
	}
	known, err := m.st.ExistingAttachments(ctx, old)
	if err != nil {
		return deleted, err
	}
	for _, name := range old {
		if !known[name] {
			_ = os.Remove(filepath.Join(m.files.dir, name))
			deleted++
		}
	}
	return deleted, nil
}

// multipartLimit is the most an upload's body may be: the files and the parts' headers.
const multipartLimit = protocol.MaxAttachments*(protocol.MaxAttachmentBytes+64<<10) + 64<<10
