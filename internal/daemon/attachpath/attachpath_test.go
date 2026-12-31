package attachpath

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// machine is a disposable home with atcd's state directory in it, and the rules of a Linux machine that has them.
type machine struct {
	home, state string
	rules       Rules
}

func newMachine(t *testing.T) machine {
	t.Helper()
	home := t.TempDir()
	state := filepath.Join(home, ".local", "state", "atcd")
	m := machine{home: home, state: state, rules: Rules{
		Home: home, StateDir: state, AttachmentsDir: filepath.Join(state, "attachments"), GOOS: "linux",
	}}
	return m
}

func write(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func symlink(t *testing.T, target, link string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link
}

var text = []byte("a note for the owner\n")

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if !protocol.IsCode(err, code) {
		t.Fatalf("error = %v, want %s", err, code)
	}
}

// Every secret-looking name is refused wherever the file is, and an ordinary name is not.
func TestSecretLookingNamesAreRefused(t *testing.T) {
	m := newMachine(t)
	for _, name := range []string{".env", ".env.local", "x.key", "cert.pem", "auth.json", ".credentials.json", "id_ed25519", "id_rsa.pub"} {
		t.Run(name, func(t *testing.T) {
			path := write(t, filepath.Join(m.home, "work", name), text)
			_, err := m.rules.Snapshot(path, false)
			wantCode(t, err, protocol.CodeForbidden)
			if !strings.Contains(err.Error(), path) {
				t.Errorf("the refusal does not name the path: %v", err)
			}
		})
	}
	for _, name := range []string{"env.txt", "environment", "keyboard.txt", "pem.txt", "identity.txt", "notes.md"} {
		path := write(t, filepath.Join(m.home, "work", name), text)
		if _, err := m.rules.Snapshot(path, false); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A file under each refused directory is refused, the secret names or not.
func TestFilesUnderRefusedDirectoriesAreRefused(t *testing.T) {
	m := newMachine(t)
	for _, dir := range protocol.RefusedDirectories {
		t.Run(dir, func(t *testing.T) {
			path := write(t, filepath.Join(m.home, dir, "deep", "notes.txt"), text)
			_, err := m.rules.Snapshot(path, false)
			wantCode(t, err, protocol.CodeForbidden)
			if !strings.Contains(err.Error(), "~/"+dir) {
				t.Errorf("the refusal does not name the rule: %v", err)
			}
		})
	}
}

// atcd's configured state directory is refused when it is not the one below the home.
func TestTheConfiguredStateDirectoryIsRefused(t *testing.T) {
	m := newMachine(t)
	elsewhere := t.TempDir()
	rules := m.rules
	rules.StateDir, rules.AttachmentsDir = elsewhere, filepath.Join(elsewhere, "attachments")
	path := write(t, filepath.Join(elsewhere, "journal.txt"), text)
	_, err := rules.Snapshot(path, false)
	wantCode(t, err, protocol.CodeForbidden)
	delivered := write(t, filepath.Join(elsewhere, "attachments", protocol.NewULID(), "shot.txt"), text)
	if _, err := rules.Snapshot(delivered, true); err != nil {
		t.Fatalf("a delivered file of the configured state directory: %v", err)
	}
}

// A link to a refused file, and a link to a refused directory, are refused by their real path, whatever the link
// and the path through it are called.
func TestLinksToRefusedPlacesAreRefused(t *testing.T) {
	m := newMachine(t)
	outside := filepath.Join(t.TempDir(), "links")
	secrets := map[string]string{
		"a refused name":      write(t, filepath.Join(m.home, "work", "id_rsa"), text),
		"a refused directory": write(t, filepath.Join(m.home, ".ssh", "known_hosts.txt"), text),
		"a state directory":   write(t, filepath.Join(m.state, "credential.txt"), text),
	}
	for what, target := range secrets {
		t.Run("to the file, "+what, func(t *testing.T) {
			link := symlink(t, target, filepath.Join(outside, "innocent.txt"))
			_, err := m.rules.Snapshot(link, false)
			wantCode(t, err, protocol.CodeForbidden)
			os.Remove(link)
		})
		t.Run("to the directory, "+what, func(t *testing.T) {
			link := symlink(t, filepath.Dir(target), filepath.Join(outside, "dir"))
			_, err := m.rules.Snapshot(filepath.Join(link, filepath.Base(target)), false)
			wantCode(t, err, protocol.CodeForbidden)
			os.Remove(link)
		})
	}
	// A link in the refused directory to an ordinary file is refused by the path as given.
	ordinary := write(t, filepath.Join(outside, "ordinary.txt"), text)
	inside := symlink(t, ordinary, filepath.Join(m.home, ".aws", "link.txt"))
	_, err := m.rules.Snapshot(inside, false)
	wantCode(t, err, protocol.CodeForbidden)
	// A home reached through a link is the same home.
	linked := symlink(t, m.home, filepath.Join(outside, "home"))
	_, err = m.rules.Snapshot(filepath.Join(linked, ".gnupg", "x.txt"), false)
	wantCode(t, err, protocol.CodeInvalid) // it does not exist: nothing there to refuse yet
	write(t, filepath.Join(m.home, ".gnupg", "x.txt"), text)
	_, err = m.rules.Snapshot(filepath.Join(linked, ".gnupg", "x.txt"), false)
	wantCode(t, err, protocol.CodeForbidden)
}

// The home reached through a link is refused when the rules name the link and the file the real home.
func TestARulesHomeThatIsALinkIsStillTheHome(t *testing.T) {
	m := newMachine(t)
	linked := symlink(t, m.home, filepath.Join(t.TempDir(), "home"))
	rules := m.rules
	rules.Home = linked
	path := write(t, filepath.Join(m.home, ".kube", "x.txt"), text)
	_, err := rules.Snapshot(path, false)
	wantCode(t, err, protocol.CodeForbidden)
}

// Only a send may attach what atcd delivered, and only below the attachments directory.
func TestDeliveredAttachmentsAreForSendsOnly(t *testing.T) {
	m := newMachine(t)
	delivered := write(t, filepath.Join(m.rules.AttachmentsDir, protocol.NewULID(), "screenshot.txt"), text)
	file, err := m.rules.Snapshot(delivered, true)
	if err != nil || !bytes.Equal(file.Data, text) {
		t.Fatalf("a send of a delivered file: %v", err)
	}
	_, err = m.rules.Snapshot(delivered, false)
	wantCode(t, err, protocol.CodeForbidden)

	// Neither the rest of the state directory nor a secret name inside the attachments directory is let through.
	other := write(t, filepath.Join(m.state, "credential.txt"), text)
	_, err = m.rules.Snapshot(other, true)
	wantCode(t, err, protocol.CodeForbidden)
	secret := write(t, filepath.Join(m.rules.AttachmentsDir, protocol.NewULID(), ".env"), text)
	_, err = m.rules.Snapshot(secret, true)
	wantCode(t, err, protocol.CodeForbidden)
	// A link inside the attachments directory to the credential is refused by its real path.
	link := symlink(t, other, filepath.Join(m.rules.AttachmentsDir, protocol.NewULID(), "link.txt"))
	_, err = m.rules.Snapshot(link, true)
	wantCode(t, err, protocol.CodeForbidden)
}

// On macOS names and places compare ignoring case; on Linux they are different names.
func TestMacOSComparesIgnoringCase(t *testing.T) {
	m := newMachine(t)
	mac := m.rules
	mac.GOOS = "darwin"
	for _, rel := range []string{"work/.ENV", "work/Cert.PEM", "work/ID_RSA", "work/AUTH.JSON", ".SSH/notes.txt", ".Local/State/Atcd/x.txt", "Work/.Env.Local"} {
		path := write(t, filepath.Join(m.home, rel), text)
		_, err := mac.Snapshot(path, false)
		wantCode(t, err, protocol.CodeForbidden)
		if _, err := m.rules.Snapshot(path, false); rel != ".Local/State/Atcd/x.txt" && rel != ".SSH/notes.txt" && err != nil {
			// A Linux machine has no such rule for a name of another case.
			t.Errorf("linux %s: %v", rel, err)
		}
	}
}

// A path that is not a regular file of a size a message may carry is refused before anything is read.
func TestOnlyARegularFileOfTheRightSizeIsTaken(t *testing.T) {
	m := newMachine(t)
	dir := filepath.Join(m.home, "work")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	wantCode(t, second(m.rules.Snapshot(dir, false)), protocol.CodeInvalid)

	fifo := filepath.Join(dir, "pipe.txt")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	wantCode(t, second(m.rules.Snapshot(fifo, false)), protocol.CodeInvalid) // returns, never blocks on the pipe

	wantCode(t, second(m.rules.Snapshot(write(t, filepath.Join(dir, "empty.txt"), nil), false)), protocol.CodeInvalid)
	wantCode(t, second(m.rules.Snapshot(filepath.Join(dir, "missing.txt"), false)), protocol.CodeInvalid)
	wantCode(t, second(m.rules.Snapshot("relative.txt", false)), protocol.CodeInvalid)

	big := write(t, filepath.Join(dir, "big.txt"), bytes.Repeat([]byte("a"), 11<<20))
	wantCode(t, second(m.rules.Snapshot(big, false)), protocol.CodeTooLarge)
	exact := write(t, filepath.Join(dir, "exact.txt"), bytes.Repeat([]byte("a"), protocol.MaxAttachmentBytes))
	if file, err := m.rules.Snapshot(exact, false); err != nil || len(file.Data) != protocol.MaxAttachmentBytes {
		t.Fatalf("a file of exactly 10 MiB: %v", err)
	}
}

func second[T any](_ T, err error) error { return err }

// The type is the content's, refined by the name for text, and a type off the list is refused.
func TestTheTypeIsTheContents(t *testing.T) {
	m := newMachine(t)
	dir := filepath.Join(m.home, "work")
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)
	for _, tc := range []struct {
		name    string
		content []byte
		media   string
	}{
		{"shot.png", png, protocol.MediaPNG},
		{"note.txt", text, protocol.MediaPlainText},
		{"note.md", text, protocol.MediaMarkdown},
		{"page.html", text, protocol.MediaHTML},
		{"page.txt", []byte("<!DOCTYPE html><html><body>hi</body></html>"), protocol.MediaHTML},
		{"renamed.md", png, protocol.MediaPNG},
		{"doc.pdf", []byte("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n"), protocol.MediaPDF},
	} {
		file, err := m.rules.Snapshot(write(t, filepath.Join(dir, tc.name), tc.content), false)
		if err != nil || file.Media != tc.media || file.Name != tc.name || file.SHA256 != sha256.Sum256(tc.content) {
			t.Errorf("%s: %+v, %v (want %s)", tc.name, file.Media, err, tc.media)
		}
	}
	for _, name := range []string{"program.txt", "blob.bin"} {
		_, err := m.rules.Snapshot(write(t, filepath.Join(dir, name), []byte("\x00\x01\x02\x03binary\xff\xfe")), false)
		wantCode(t, err, protocol.CodeInvalid)
		if !strings.Contains(err.Error(), protocol.AttachmentTypesText) {
			t.Errorf("the refusal does not list the types: %v", err)
		}
	}
}

// A file swapped for another between the check and the open is not the file that was checked.
func TestAFileSwappedBetweenTheCheckAndTheOpenIsRefused(t *testing.T) {
	m := newMachine(t)
	dir := filepath.Join(m.home, "work")
	t.Cleanup(func() { beforeOpen = nil })

	t.Run("another file in its place", func(t *testing.T) {
		path := write(t, filepath.Join(dir, "a.txt"), text)
		beforeOpen = func(target string) {
			other := write(t, filepath.Join(dir, "swap.txt"), []byte("somebody else's file\n"))
			if err := os.Rename(other, target); err != nil {
				t.Fatal(err)
			}
		}
		_, err := m.rules.Snapshot(path, false)
		wantCode(t, err, protocol.CodeInvalid)
		if !strings.Contains(err.Error(), "changed while it was read") && !strings.Contains(err.Error(), "cannot be read") {
			t.Errorf("error = %v", err)
		}
	})
	t.Run("a link in its place", func(t *testing.T) {
		path := write(t, filepath.Join(dir, "b.txt"), text)
		secret := write(t, filepath.Join(t.TempDir(), "elsewhere.txt"), []byte("not for the owner\n"))
		beforeOpen = func(target string) {
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(secret, target); err != nil {
				t.Fatal(err)
			}
		}
		file, err := m.rules.Snapshot(path, false)
		wantCode(t, err, protocol.CodeInvalid)
		if len(file.Data) != 0 {
			t.Error("bytes of the linked file were read")
		}
	})
	t.Run("no swap", func(t *testing.T) {
		beforeOpen = nil
		if _, err := m.rules.Snapshot(write(t, filepath.Join(dir, "c.txt"), text), false); err != nil {
			t.Fatal(err)
		}
	})
}

// The same inode with other bytes (an edit in place) is the same file: the snapshot is what was read.
func TestTheSnapshotIsTheBytesReadOnce(t *testing.T) {
	m := newMachine(t)
	path := write(t, filepath.Join(m.home, "work", "n.txt"), text)
	file, err := m.rules.Snapshot(path, false)
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, []byte("changed afterwards\n"))
	if !bytes.Equal(file.Data, text) || file.SHA256 != sha256.Sum256(text) {
		t.Fatalf("the snapshot follows the file: %q", file.Data)
	}
}

// Open hands a send its file open, at the start, for the upload to read.
func TestOpenReturnsTheFileAtItsStart(t *testing.T) {
	m := newMachine(t)
	opened, err := m.rules.Open(write(t, filepath.Join(m.home, "work", "n.md"), text), false)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.File.Close()
	buf := make([]byte, len(text))
	if _, err := opened.File.Read(buf); err != nil || !bytes.Equal(buf, text) || opened.Media != protocol.MediaMarkdown || opened.Size != int64(len(text)) {
		t.Fatalf("opened %+v, read %q: %v", opened, buf, err)
	}
}

// ReadRegular, the task files' read, refuses a file swapped for another or for a link between its lstat and its
// open, and a file over its limit; an empty file is read.
func TestReadRegularRefusesASwappedFile(t *testing.T) {
	dir := mustReal(t, t.TempDir()) // a real path, as ReadRegular takes
	t.Cleanup(func() { beforeOpen = nil })
	path := write(t, filepath.Join(dir, "a.md"), []byte("# a\n"))
	beforeOpen = func(target string) {
		other := write(t, filepath.Join(dir, "swap.md"), []byte("# other\n"))
		if err := os.Rename(other, target); err != nil {
			t.Fatal(err)
		}
	}
	if data, _, err := ReadRegular(path, 1024); !errors.Is(err, ErrChanged) || data != nil {
		t.Errorf("a swapped file = %q, %v", data, err)
	}
	link := write(t, filepath.Join(dir, "b.md"), []byte("# b\n"))
	secret := write(t, filepath.Join(t.TempDir(), "secret.md"), []byte("not this\n"))
	beforeOpen = func(target string) {
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secret, target); err != nil {
			t.Fatal(err)
		}
	}
	if data, _, err := ReadRegular(link, 1024); err == nil || data != nil {
		t.Errorf("a link in its place = %q, %v", data, err)
	}
	beforeOpen = nil
	if _, _, err := ReadRegular(write(t, filepath.Join(dir, "big.md"), []byte("12345")), 4); !errors.Is(err, ErrTooLarge) {
		t.Errorf("over the limit = %v", err)
	}
	if data, _, err := ReadRegular(write(t, filepath.Join(dir, "empty.md"), nil), 4); err != nil || len(data) != 0 {
		t.Errorf("empty = %q, %v", data, err)
	}
}
