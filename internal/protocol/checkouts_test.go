package protocol_test

import (
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

func TestRepositoryPath(t *testing.T) {
	for in, want := range map[string]string{
		"git@github.com:Example/Acme.git":                  "example/acme",
		"https://github.com/example/acme":                  "example/acme",
		"https://user:secret@github.com/example/acme.git":  "example/acme",
		"ssh://git@gitlab.example.com:2222/group/sub/repo": "group/sub/repo",
		"git@alias-host:example/acme":                      "example/acme",
		"/srv/git/acme.git":                                "srv/git/acme",
		"file:///srv/git/acme.git/":                        "srv/git/acme",
		"":                                                 "",
	} {
		if got := protocol.RepositoryPath(in); got != want {
			t.Errorf("RepositoryPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestURLHasCredentials(t *testing.T) {
	for in, want := range map[string]bool{
		"git@github.com:example/acme.git":                       false,
		"ssh://git@github.com/example/acme.git":                 false,
		"https://github.com/example/acme.git":                   false,
		"https://token@github.com/example/acme.git":             true,
		"https://user:secret@github.com/example/acme":           true,
		"ssh://git:secret@github.com/example/acme":              true,
		"/srv/git/acme.git":                                     false,
		"git+https://token@github.com/example/acme":             true,
		"https://github.com/example/acme.git?private_token=abc": true,
		"https://github.com/example/acme.git?":                  true,
		"git+ssh://git@github.com/example/acme.git":             false,
	} {
		if got := protocol.URLHasCredentials(in); got != want {
			t.Errorf("URLHasCredentials(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestCloneFramesAndItems(t *testing.T) {
	id := protocol.NewULID()
	ok := protocol.RelayItem{RelayID: protocol.NewULID(), Kind: protocol.RelayClone, ReadOnly: true, ExpiresAt: 1, ProjectID: id, RepositoryID: id}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	noRepo := ok
	noRepo.RepositoryID = ""
	if noRepo.Validate() == nil {
		t.Fatal("a clone relay with no repository validated")
	}
	files := ok
	files.Kind = protocol.RelayFiles
	if files.Validate() == nil {
		t.Fatal("a files relay that names a repository validated")
	}
	for _, f := range []protocol.Frame{
		protocol.NewCloneProgress("Receiving objects", 45), protocol.NewCloneResult(protocol.CloneCloned, "", ""),
		protocol.NewCloneResult(protocol.CloneRefused, protocol.CloneReasonExists, "the path holds files"),
	} {
		data, err := protocol.EncodeFrame(f)
		if err != nil {
			t.Fatalf("%T: %v", f, err)
		}
		back, err := protocol.DecodeDaemonFrame(data)
		if err != nil || back.FrameType() != f.FrameType() {
			t.Fatalf("decode %s = %v, %v", data, back, err)
		}
	}
	for _, bad := range []protocol.Frame{
		protocol.NewCloneProgress("", 1), protocol.NewCloneProgress("x", 101),
		protocol.NewCloneResult(protocol.CloneFailed, "", ""), protocol.NewCloneResult("done", "", ""),
	} {
		if bad.Validate() == nil {
			t.Errorf("%+v validated", bad)
		}
	}
	status := protocol.CheckoutStatus{ProjectID: id, RepositoryID: id, Path: "/home/user/development/acme", State: protocol.CheckoutReady}
	if err := status.Validate(); err != nil {
		t.Fatal(err)
	}
	status.State = "cloned"
	if status.Validate() == nil {
		t.Fatal("an unknown state validated")
	}
}
