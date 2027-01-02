package demo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// TestTheQuestionsFilesAreOneOfEachType proves the demo's questions to the owner carry a file of every type the
// artifact viewer shows, each sniffing as a type an attachment may have (demo.md, messaging.md "The artifact
// viewer").
func TestTheQuestionsFilesAreOneOfEachType(t *testing.T) {
	cases := []struct {
		retention bool
		want      map[string]string
	}{
		{true, map[string]string{
			"retention.md":          "text/plain",
			"storage-by-window.png": protocol.MediaPNG,
			"retention-cost.pdf":    protocol.MediaPDF,
			"retention.html":        protocol.MediaHTML,
		}},
		{false, map[string]string{"backfill-dry-run.log": "text/plain"}},
	}
	for _, c := range cases {
		dir := t.TempDir()
		paths := askFiles(dir, c.retention)
		if len(paths) != len(c.want) {
			t.Fatalf("retention=%v: %d files, want %d: %v", c.retention, len(paths), len(c.want), paths)
		}
		for _, p := range paths {
			if filepath.Dir(p) != filepath.Join(dir, "docs") {
				t.Errorf("%s is not under the checkout's docs", p)
			}
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if len(data) == 0 || len(data) > protocol.MaxAttachmentBytes {
				t.Errorf("%s: %d bytes", p, len(data))
			}
			media, ok := protocol.SniffMediaType(data)
			want := c.want[filepath.Base(p)]
			if !ok || !strings.HasPrefix(media, want) {
				t.Errorf("%s sniffs as %q (%v), want %s", filepath.Base(p), media, ok, want)
			}
		}
	}
}
