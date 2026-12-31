package coordinators

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/store"
)

// A brief longer than a message is sent in parts: each part, with its heading, fits a message body, the parts start at
// a section where one fits, and together they carry the whole brief. A cut at a section leaves part of a message
// unused, so the longest brief an adoption takes can need more than eight parts: checkAdoptBrief refuses it then.
func TestSplitBrief(t *testing.T) {
	var b strings.Builder
	for i := 0; b.Len() < maxAdoptBriefBytes-2000; i++ {
		fmt.Fprintf(&b, "## Section %d\n\n", i)
		for j := range 3 + i%7 {
			fmt.Fprintf(&b, "Line %d of section %d: %s\n", j, i, strings.Repeat("word ", 10+(i*j)%40))
		}
		b.WriteString("\n")
	}
	long := strings.TrimRight(b.String(), "\n")
	flat := func(s string) string { return strings.ReplaceAll(s, "\n", "") }
	for _, tc := range []struct {
		name      string
		brief     string
		maxParts  int
		atSection bool
	}{
		{name: "short", brief: "You coordinate the project Lab.\n\n## Work\n\nStart with the open pull requests.", maxParts: 1},
		{name: "the longest an adoption takes", brief: long[:min(len(long), maxAdoptBriefBytes)], atSection: true},
		{name: "a line longer than a part", brief: strings.Repeat("x", briefPartBytes*2+10), maxParts: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parts := splitBrief(tc.brief, briefPartBytes)
			if len(parts) == 0 || tc.maxParts > 0 && len(parts) > tc.maxParts {
				t.Fatalf("%d parts, want 1 to %d", len(parts), tc.maxParts)
			}
			for i, part := range parts {
				sent := part
				if len(parts) > 1 {
					sent = fmt.Sprintf("(Coordinator brief, part %d of %d.)\n\n%s", i+1, len(parts), part)
				}
				if len(sent) > store.MaxBodyBytes {
					t.Errorf("part %d is %d bytes with its heading, over %d", i+1, len(sent), store.MaxBodyBytes)
				}
				if tc.atSection && i > 0 && !strings.HasPrefix(part, "## ") {
					t.Errorf("part %d starts %q, not at a section", i+1, part[:min(len(part), 20)])
				}
			}
			if flat(strings.Join(parts, "")) != flat(tc.brief) {
				t.Error("the parts do not carry the whole brief")
			}
		})
	}
}

// sectionsBrief is a brief of n sections of about 5,000 bytes each: two never fit one part, so it goes in n parts
// although it is far below maxAdoptBriefBytes.
func sectionsBrief(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "## Section %d\n\n", i)
		for j := range 50 {
			fmt.Fprintf(&b, "Line %d: %s\n", j, strings.Repeat("w", 90))
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// The longest brief an adoption takes goes in at most eight parts, counted on the split itself: a brief of eight
// sections is taken, one section more is refused with its bytes and its parts, though it is well under the byte
// bound.
func TestCheckAdoptBriefCountsParts(t *testing.T) {
	ok := sectionsBrief(maxAdoptBriefParts)
	got, err := checkAdoptBrief("\n" + ok + "\n")
	if err != nil || got != ok {
		t.Fatalf("a brief of %d parts: %v", maxAdoptBriefParts, err)
	}
	if n := len(splitBrief(got, briefPartBytes)); n != maxAdoptBriefParts {
		t.Fatalf("the accepted brief splits in %d parts, want %d", n, maxAdoptBriefParts)
	}
	over := sectionsBrief(maxAdoptBriefParts + 1)
	if len(over) > maxAdoptBriefBytes {
		t.Fatalf("the test brief is %d bytes, over the byte bound: it would not show the part count", len(over))
	}
	_, err = checkAdoptBrief(over)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("goes in %d parts", maxAdoptBriefParts+1)) ||
		!strings.Contains(err.Error(), fmt.Sprintf("%d bytes", len(over))) {
		t.Fatalf("a brief of %d parts: %v", maxAdoptBriefParts+1, err)
	}
	if _, err = checkAdoptBrief(strings.Repeat("x", maxAdoptBriefBytes+1)); err == nil {
		t.Error("a brief over the byte bound was taken")
	}
}
