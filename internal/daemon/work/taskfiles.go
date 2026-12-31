package work

import (
	"context"
	"errors"
	"io/fs"
	"strconv"
	"time"

	"github.com/bkuberek/codeatc/internal/daemon/work/files"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// filesReader reads a project's task files (work.md, "Task files"), one file per item or one table, through the
// read-only file reader. Between reads a file whose size and modification time did not change is not parsed again.
type filesReader struct {
	files  *files.Reader
	ref    string
	config protocol.TrackerConfig
	states states

	cache map[string]cachedFile
}

// cachedFile is a file's parse, kept while its size and modification time stay the same.
type cachedFile struct {
	size    int64
	modTime time.Time
	records []record
}

func (r *filesReader) cached(e files.Entry) ([]record, bool) {
	c, ok := r.cache[e.Rel]
	if !ok || c.size != e.Size || !c.modTime.Equal(e.ModTime) {
		return nil, false
	}
	return c.records, true
}

func (r *filesReader) keep(e files.Entry, records []record) {
	if r.cache == nil {
		r.cache = map[string]cachedFile{}
	}
	r.cache[e.Rel] = cachedFile{size: e.Size, modTime: e.ModTime, records: records}
}

// read parses every file, from the cache where it can, and answers the records in the tracker's order.
func (r *filesReader) read() ([]record, []files.Refused, error) {
	r.files.Reset()
	if r.config.TableLayout() {
		entry, data, err := r.files.File(r.ref)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, nil, readErr(protocol.WorkErrNothingMatched, "no file "+r.ref+" in the checkout")
		case err != nil:
			return nil, nil, readErr(protocol.WorkErrFileRefused, err.Error())
		}
		if records, ok := r.cached(entry); ok {
			return records, nil, nil
		}
		var records []record
		for _, row := range parseTable(data, deref(r.config.Columns), r.states) {
			row.item.Path = entry.Rel
			records = append(records, row.record)
		}
		r.cache = nil
		r.keep(entry, records)
		return records, nil, nil
	}
	entries, refused, err := r.files.Glob(r.ref)
	switch {
	case errors.Is(err, files.ErrTooManyFiles), errors.Is(err, files.ErrTooManyBytes):
		return nil, nil, readErr(protocol.WorkErrTooManyFiles, err.Error())
	case err != nil:
		return nil, nil, readErr(protocol.WorkErrParseFailed, err.Error())
	case len(entries) == 0 && len(refused) > 0:
		return nil, nil, readErr(protocol.WorkErrFileRefused, shownPath(refused[0].Rel)+" is refused: "+refused[0].Why)
	case len(entries) == 0:
		return nil, nil, readErr(protocol.WorkErrNothingMatched, "no file matches "+r.ref+" in the checkout")
	}
	seen := map[string]bool{}
	var out []record
	for _, e := range entries {
		seen[e.Rel] = true
		if records, ok := r.cached(e); ok {
			out = append(out, records...)
			continue
		}
		data, err := r.files.Read(e)
		if err != nil {
			if errors.Is(err, files.ErrTooManyBytes) {
				return nil, nil, readErr(protocol.WorkErrTooManyFiles, err.Error())
			}
			return nil, nil, readErr(protocol.WorkErrParseFailed, e.Rel+": "+err.Error())
		}
		rec := parseRecord(e.Rel, data, r.states)
		rec.item.UpdatedAt = e.ModTime.UnixMilli()
		r.keep(e, []record{rec})
		out = append(out, rec)
	}
	for rel := range r.cache {
		if !seen[rel] {
			delete(r.cache, rel)
		}
	}
	return out, refused, nil
}

// shownPath is a path as an error message shows it: quoted, with its escapes, when the wire would refuse it as a path.
func shownPath(rel string) string {
	if protocol.ValidBrowsePath(rel) != nil {
		return strconv.Quote(rel)
	}
	return rel
}

// Snapshot reads every record, without bodies, and computes ready from what each depends on.
func (r *filesReader) Snapshot(context.Context) (snapshot, error) {
	records, refused, err := r.read()
	if err != nil {
		return snapshot{}, err
	}
	var snap snapshot
	ids := map[string]bool{}
	for _, rec := range records {
		if ids[rec.item.ID] {
			continue
		}
		ids[rec.item.ID] = true
		snap.addRecord(rec)
	}
	snap.blockers(true)
	// A match the path check refused is an item the board cannot show: count it, and keep the first for the log.
	snap.dropped += len(refused)
	if len(refused) > 0 {
		snap.firstDrop = errors.New(shownPath(refused[0].Rel) + " is refused: " + refused[0].Why)
	}
	return snap, nil
}

// Item reads one record with its body and checklist.
func (r *filesReader) Item(ctx context.Context, id string) (protocol.WorkItem, error) {
	records, _, err := r.read()
	if err != nil {
		return protocol.WorkItem{}, err
	}
	snap, err := r.Snapshot(ctx)
	if err != nil {
		return protocol.WorkItem{}, err
	}
	for i, rec := range records {
		if rec.item.ID != id {
			continue
		}
		item := snap.items[indexOf(snap.items, id, i)]
		item.Body, item.Checklist = rec.body, rec.checklist
		return item, nil
	}
	return protocol.WorkItem{}, readErr(protocol.CodeNotFound, "no such item")
}

// indexOf finds an item by ID, looking at the hint first.
func indexOf(items []protocol.WorkItem, id string, hint int) int {
	if hint < len(items) && items[hint].ID == id {
		return hint
	}
	for i, item := range items {
		if item.ID == id {
			return i
		}
	}
	return 0
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
