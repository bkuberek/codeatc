package protocol_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestSniffMediaTypeReadsTheContent(t *testing.T) {
	for _, tc := range []struct {
		name, head, want string
		ok               bool
	}{
		{"png", "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR", protocol.MediaPNG, true},
		{"jpeg", "\xff\xd8\xff\xe0\x00\x10JFIF", protocol.MediaJPEG, true},
		{"heic", "\x00\x00\x00\x18ftypheic\x00\x00\x00\x00", protocol.MediaHEIC, true},
		{"pdf", "%PDF-1.7\n", protocol.MediaPDF, true},
		{"text", "all tests pass\n", protocol.MediaPlainText, true},
		{"html", "<!DOCTYPE html><html>", protocol.MediaHTML, true},
		{"mp4", "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00", "", false},
		{"zip", "PK\x03\x04\x14\x00", "", false},
	} {
		if got, ok := protocol.SniffMediaType([]byte(tc.head)); got != tc.want || ok != tc.ok {
			t.Errorf("%s: %q %v, want %q %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestSanitizeFilenameKeepsAPlainNameAndIsStable(t *testing.T) {
	for in, want := range map[string]string{
		"../../etc/passwd":                "passwd",
		`C:\Users\b\shot.png`:             "shot.png",
		". .hidden":                       "hidden",
		"a\nb.txt":                        "a_b.txt",
		"":                                "attachment",
		strings.Repeat("é", 100) + ".png": strings.Repeat("é", 62) + ".png",
	} {
		got := protocol.SanitizeFilename(in)
		if got != want || protocol.SanitizeFilename(got) != got {
			t.Errorf("SanitizeFilename(%q) = %q, want %q and stable", in, got, want)
		}
	}
}
