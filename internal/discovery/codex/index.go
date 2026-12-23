package codex

import (
	"encoding/json"
	"time"
)

// IndexEntry is one line of ~/.codex/session_index.jsonl.
type IndexEntry struct {
	ID        string
	Name      string
	UpdatedAt time.Time
}

// ParseIndexLine reads a session index line: `id` is required, and the name is `thread_name`, or `name` as
// the parser also accepts. An update time that is missing or not RFC 3339 is left zero.
func ParseIndexLine(data []byte) (IndexEntry, error) {
	var raw struct {
		ID         string `json:"id"`
		ThreadName string `json:"thread_name"`
		Name       string `json:"name"`
		UpdatedAt  string `json:"updated_at"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return IndexEntry{}, &Rejection{RejectBadType, "index line"}
	}
	if raw.ID == "" {
		return IndexEntry{}, &Rejection{RejectMissingField, "id"}
	}
	entry := IndexEntry{ID: raw.ID, Name: raw.ThreadName}
	if entry.Name == "" {
		entry.Name = raw.Name
	}
	if t, err := time.Parse(time.RFC3339Nano, raw.UpdatedAt); err == nil {
		entry.UpdatedAt = t.UTC()
	}
	return entry, nil
}

// Index keeps the newest name of each thread.
type Index struct {
	names map[string]IndexEntry
}

// Apply folds one entry in; an entry older than the one held loses.
func (i *Index) Apply(e IndexEntry) {
	if i.names == nil {
		i.names = map[string]IndexEntry{}
	}
	if old, ok := i.names[e.ID]; ok && e.UpdatedAt.Before(old.UpdatedAt) {
		return
	}
	i.names[e.ID] = e
}

// Name returns the name of a thread.
func (i *Index) Name(threadID string) string { return i.names[threadID].Name }

// Len returns the number of threads named.
func (i *Index) Len() int { return len(i.names) }
