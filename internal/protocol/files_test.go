package protocol_test

import (
	"strings"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestValidBrowsePath(t *testing.T) {
	for _, ok := range []string{"", "a", "docs/design.html", ".github/workflows/ci.yml", "a b/c.md", ".env.example.md"} {
		if err := protocol.ValidBrowsePath(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"/etc/passwd", "a/", "a//b", "./a", "a/../b", "..", ".git/config", "x/.git", "a\nb", "a\x00b", strings.Repeat("a", 1025)} {
		if err := protocol.ValidBrowsePath(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

func TestBrowseMediaType(t *testing.T) {
	cases := []struct {
		head []byte
		name string
		want string
	}{
		{[]byte("# Plan\n"), "plan.md", protocol.MediaMarkdown},
		{[]byte("<!doctype html><title>x</title>"), "design.html", protocol.MediaHTML},
		{[]byte("package main\n"), "main.go", protocol.MediaPlainText},
		{[]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), "icon.svg", protocol.MediaPlainText},
		{[]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), "a.png", protocol.MediaPNG},
		{[]byte{0x7f, 'E', 'L', 'F', 0, 0, 1}, "bin", protocol.MediaOctetStream},
		{append([]byte("caf"), 0xc3), "cut.txt", protocol.MediaPlainText}, // a rune split at the end of the head
	}
	for _, c := range cases {
		if got := protocol.BrowseMediaType(c.head, c.name); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

func TestFilesFramesRoundTrip(t *testing.T) {
	frames := []protocol.Frame{
		protocol.NewRoots("r1"),
		protocol.NewList("r2", "codeatc", "spec-f2", "docs", "pro"),
		protocol.NewRead("r3", "notes", "", "a.md", 1024),
	}
	for _, f := range frames {
		data, err := protocol.EncodeFrame(f)
		if err != nil {
			t.Fatalf("%s: %v", f.FrameType(), err)
		}
		if _, err := protocol.DecodeConsoleFrame(data); err != nil {
			t.Fatalf("%s: %v", f.FrameType(), err)
		}
	}
	daemon := []protocol.Frame{
		protocol.NewRootsResult("r1", []protocol.Root{{Slug: "codeatc", Kind: protocol.RootRepository, Path: "/w/codeatc", Exists: true}}),
		protocol.NewListResult("r2", "docs", []protocol.Entry{{Name: "a.md", Kind: protocol.EntryFile, Size: 3}}, 0),
		protocol.FileHead{Type: protocol.FrameFileHead, ReqID: "r3", Name: "a.md", Size: 3, Media: protocol.MediaMarkdown, SHA256: strings.Repeat("0", 64)},
		protocol.FileChunk{Type: protocol.FrameFileChunk, ReqID: "r3", Data: []byte("abc"), Last: true},
	}
	for _, f := range daemon {
		data, err := protocol.EncodeFrame(f)
		if err != nil {
			t.Fatalf("%s: %v", f.FrameType(), err)
		}
		if _, err := protocol.DecodeDaemonFrame(data); err != nil {
			t.Fatalf("%s: %v", f.FrameType(), err)
		}
	}
	for _, bad := range []protocol.Frame{
		protocol.NewList("r", "Not A Slug", "", "", ""),
		protocol.NewList("r", "ok", "../x", "", ""),
		protocol.NewList("r", "ok", "", "../etc", ""),
		protocol.NewList("r", "ok", "", "", "a/b"),
		protocol.NewRead("r", "ok", "", "", 10),
		protocol.NewRead("r", "ok", "", "a", protocol.MaxBrowseFileBytes+1),
		protocol.FileChunk{Type: protocol.FrameFileChunk, ReqID: "r", Data: make([]byte, protocol.FileChunkBytes+1)},
	} {
		if _, err := protocol.EncodeFrame(bad); err == nil {
			t.Errorf("%+v: accepted", bad)
		}
	}
}

func TestFilesRelayItem(t *testing.T) {
	item := protocol.RelayItem{RelayID: protocol.NewULID(), Kind: protocol.RelayFiles, ProjectID: protocol.NewULID(), ReadOnly: true, ExpiresAt: 1}
	if err := item.Validate(); err != nil {
		t.Fatal(err)
	}
	noProject := item
	noProject.ProjectID = ""
	if noProject.Validate() == nil {
		t.Error("a files relay without a project was accepted")
	}
	withLane := item
	withLane.LaneID, withLane.Generation = protocol.NewULID(), 1
	if withLane.Validate() == nil {
		t.Error("a files relay naming a lane was accepted")
	}
}
