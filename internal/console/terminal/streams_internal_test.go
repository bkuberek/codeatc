package terminal

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/bkuberek/codeatc/internal/store"
)

// The stream block's head, without the paths, is at most 600 bytes. The notes sentence goes whole or not at all, so a
// long name never leaves a cut file name or loses "never write them"; a name cut to fit stays valid UTF-8
// (coordinators.md, "Opening prompts").
func TestStreamBlockCap(t *testing.T) {
	project := store.Project{Slug: "shop"}
	root, path := "shop", "docs/streams/"+strings.Repeat("b", 250)+".md"
	stream := func(name string) *store.Stream {
		return &store.Stream{Slug: "billing", Name: name, NotesRoot: &root, NotesPath: &path, Paths: []string{"services/api/billing/"}}
	}
	head := func(block string) string { h, _, _ := strings.Cut(block, "\nThe stream owns these paths"); return h }
	notes := " Read the stream's notes first: " + path + " in " + root + " (atc_project lists where it is); read them, never write them."

	short := head(StreamBlock(project, stream("Billing")))
	if !strings.HasSuffix(short, notes) || len(short) > maxStreamBlock {
		t.Fatalf("a short name's block (%d bytes) =\n%s", len(short), short)
	}
	// A name of 200 bytes leaves no room for the notes sentence: it goes whole.
	long := head(StreamBlock(project, stream(strings.Repeat("é", 100))))
	if len(long) > maxStreamBlock || strings.Contains(long, "Read the stream's notes") || !strings.HasSuffix(long, "Report to coordinator:shop/billing.") {
		t.Fatalf("a long name's block (%d bytes) =\n%s", len(long), long)
	}
	// The sentence before the notes fits exactly: the notes go in only when the whole of them fits.
	for n := 1; n <= 200; n++ {
		got := head(StreamBlock(project, stream(strings.Repeat("x", n))))
		if len(got) > maxStreamBlock || !utf8.ValidString(got) {
			t.Fatalf("name of %d bytes: %d bytes, valid %v", n, len(got), utf8.ValidString(got))
		}
		if i := strings.Index(got, " Read the stream's notes"); i >= 0 && got[i:] != notes {
			t.Fatalf("name of %d bytes: the notes are cut:\n%s", n, got[i:])
		}
	}
	if paths := StreamBlock(project, stream("Billing")); !strings.HasSuffix(paths, "\n- services/api/billing/") {
		t.Fatalf("the paths follow the head:\n%s", paths)
	}
}

// restream swaps the block for the stream's as it is now, or takes it out with the blank line that set it apart, and
// leaves a prompt that holds no block alone.
func TestRestream(t *testing.T) {
	old, block := "You work for the stream Billing.", "You work for the stream Payments."
	for _, c := range []struct{ prompt, block, want, holds string }{
		{"Run the tests.\n\n" + old + "\n\nFix it.", block, "Run the tests.\n\n" + block + "\n\nFix it.", block},
		{"Run the tests.\n\n" + old + "\n\nFix it.", "", "Run the tests.\n\nFix it.", ""},
		{old + "\n\nFix it.", "", "Fix it.", ""},
		{old, "", "", ""},
		{"A prompt of its own.", block, "A prompt of its own.", ""},
	} {
		got, holds := restream(c.prompt, old, c.block)
		if got != c.want || holds != c.holds {
			t.Errorf("restream(%q, %q) = %q, %q; want %q, %q", c.prompt, c.block, got, holds, c.want, c.holds)
		}
	}
	if got, holds := restream("Fix it.", "", block); got != "Fix it." || holds != "" {
		t.Errorf("no old block = %q, %q", got, holds)
	}
}
