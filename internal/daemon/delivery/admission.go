package delivery

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bkuberek/codeatc/internal/discovery/claude"
	"github.com/bkuberek/codeatc/internal/discovery/codex"
	"github.com/bkuberek/codeatc/internal/protocol"
)

// maxScan bounds what one poll reads of a file, so a session that writes a great deal does not make the poll read
// all of it at once. What is left is read at the next poll.
const maxScan = 1 << 20

// Admits says whether one line of a session's transcript (Claude Code) or rollout (Codex) shows that the
// recipient started a turn on the message with this ID (messaging.md, "Delivery by provider"):
//
//   - Claude Code writes the message as a record of type user, and the ID is in the content of its message.
//   - Codex writes it as an event_msg item_completed record whose item is a UserMessage, and the ID is in the
//     item. (The queue ID that `codex queue` prints is not in the rollout: the message ID in the wrapped text is.)
//
// Every other record that holds the ID is no admission: an assistant record that quotes it, or a tool result,
// can only come after the message was read.
func Admits(provider string, line []byte, id string) bool {
	if !bytes.Contains(line, []byte(id)) {
		return false
	}
	switch provider {
	case protocol.ProviderClaude:
		var record struct {
			Type    string `json:"type"`
			Message *struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &record) != nil || record.Type != "user" || record.Message == nil {
			return false
		}
		return bytes.Contains(record.Message.Content, []byte(id))
	case protocol.ProviderCodex:
		var record struct {
			Type    string `json:"type"`
			Payload struct {
				Type string          `json:"type"`
				Item json.RawMessage `json:"item"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &record) != nil || record.Type != "event_msg" || record.Payload.Type != "item_completed" {
			return false
		}
		var item struct {
			Type string `json:"type"`
		}
		return json.Unmarshal(record.Payload.Item, &item) == nil && item.Type == "UserMessage" &&
			bytes.Contains(record.Payload.Item, []byte(id))
	}
	return false
}

// tail follows one file of a session from an offset, and reads each complete line that was appended.
type tail struct {
	path   string
	offset int64
}

// read returns the complete lines appended since the last read, and moves the offset past them. A file that is
// smaller than the offset was replaced, and is read from its start. A missing file is no error: the provider may
// not have written it yet.
func (t *tail) read() ([][]byte, error) {
	f, err := os.Open(t.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() < t.offset {
		t.offset = 0
	}
	if info.Size() == t.offset {
		return nil, nil
	}
	if _, err := f.Seek(t.offset, io.SeekStart); err != nil {
		return nil, err
	}
	chunk, err := io.ReadAll(io.LimitReader(f, maxScan))
	if err != nil {
		return nil, err
	}
	end := bytes.LastIndexByte(chunk, '\n')
	if end < 0 {
		if int64(len(chunk)) >= maxScan {
			// One line longer than a poll reads is skipped whole, so the poll cannot stand still on it.
			t.offset += int64(len(chunk))
		}
		return nil, nil
	}
	t.offset += int64(end + 1)
	return bytes.Split(chunk[:end], []byte{'\n'}), nil
}

// sizeOf returns the size of a file, and false when there is none.
func sizeOf(path string) (int64, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return 0, false
	}
	return info.Size(), true
}

// transcriptPath finds a Claude Code session's transcript: ~/.claude/projects/<working directory>/<session>.jsonl,
// where the working directory is encoded as Claude Code names its project folders, and failing that any project
// folder that holds a file of that name.
func transcriptPath(home, cwd, sessionID string) string {
	if sessionID == "" {
		return ""
	}
	name := sessionID + ".jsonl"
	root := filepath.Join(home, ".claude", "projects")
	if cwd != "" {
		if path := filepath.Join(root, claude.EncodeProjectDir(cwd), name); isFile(path) {
			return path
		}
	}
	dirs, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	for _, dir := range dirs {
		if path := filepath.Join(root, dir.Name(), name); dir.IsDir() && isFile(path) {
			return path
		}
	}
	return ""
}

// rolloutPath finds a Codex thread's rollout: ~/.codex/sessions/YYYY/MM/DD/rollout-<time>-<thread>.jsonl, in the
// newest day directories first.
func rolloutPath(home, thread string) string {
	if !codex.ValidThreadID(thread) {
		return ""
	}
	suffix := "-" + thread + ".jsonl"
	root := filepath.Join(home, ".codex", "sessions")
	for _, day := range dateDirs(root) {
		entries, err := os.ReadDir(day)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasPrefix(entry.Name(), "rollout-") && strings.HasSuffix(entry.Name(), suffix) {
				return filepath.Join(day, entry.Name())
			}
		}
	}
	return ""
}

// dateDirs lists the YYYY/MM/DD directories under a root, newest first.
func dateDirs(root string) []string {
	var days []string
	for _, year := range datePart(root) {
		for _, month := range datePart(year) {
			days = append(days, datePart(month)...)
		}
	}
	slices.Sort(days)
	slices.Reverse(days)
	return days
}

func datePart(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if entry.IsDir() && codex.IsDatePart(entry.Name()) {
			out = append(out, filepath.Join(dir, entry.Name()))
		}
	}
	return out
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
