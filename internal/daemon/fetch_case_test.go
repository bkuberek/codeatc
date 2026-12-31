package daemon_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/bkuberek/codeatc/internal/daemon"
	"github.com/bkuberek/codeatc/internal/protocol"
)

type mapFetcher map[string][]byte

func (f mapFetcher) FetchAttachment(_ context.Context, id string, w io.Writer) error {
	_, err := w.Write(f[id])
	return err
}

func plainAttachment(id, name string, data []byte) protocol.Attachment {
	sum := sha256.Sum256(data)
	return protocol.Attachment{ID: id, Filename: name, MediaType: protocol.MediaPlainText, SizeBytes: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
}

// messaging.md, "Attachments", Delivery: "a second file of the message with the same name gets 2- in front". Two
// names that differ only by case are the same name: on macOS they would be one file.
func TestLocalNamesNumberANameThatDiffersOnlyByCase(t *testing.T) {
	files := []protocol.Attachment{
		{Filename: "Notes.txt"}, {Filename: "notes.txt"}, {Filename: "NOTES.TXT"}, {Filename: "2-notes.txt"}, {Filename: "note\u017f.txt"},
	}
	want := []string{"Notes.txt", "2-notes.txt", "3-NOTES.TXT", "2-2-notes.txt", "4-note\u017f.txt"}
	if got := daemon.LocalNames(files); !slices.Equal(got, want) {
		t.Errorf("LocalNames = %q, want %q", got, want)
	}
}

// On macOS the two files of the message are two files, each holding its own bytes.
func TestTwoNamesThatDifferByCaseAreTwoFiles(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("case-insensitive file system only")
	}
	root := t.TempDir()
	dir := filepath.Join(root, protocol.NewULID())
	first, second := []byte("the first file\n"), []byte("the second file, another one\n")
	a := plainAttachment(protocol.NewULID(), "Notes.txt", first)
	b := plainAttachment(protocol.NewULID(), "notes.txt", second)
	got, err := daemon.FetchFiles(context.Background(), mapFetcher{a.ID: first, b.ID: second}, root, dir, []protocol.Attachment{a, b})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]byte{first, second} {
		data, err := os.ReadFile(got[i].Path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(data, want) {
			t.Errorf("file %d at %s holds %q, want %q", i, got[i].Path, data, want)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Errorf("the message directory holds %d files for 2 attachments", len(entries))
	}
}
