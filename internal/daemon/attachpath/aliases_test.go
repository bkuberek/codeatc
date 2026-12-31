package attachpath

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bkuberek/codeatc/internal/protocol"
	"github.com/bkuberek/codeatc/internal/testos"
)

var placeholderCredentials = []byte("[default]\naws_access_key_id = PLACEHOLDER\n")

// macMachine is newMachine with the rules of the machine the test runs on, which must be macOS.
func macMachine(t *testing.T) machine {
	t.Helper()
	testos.Only(t, "darwin")
	m := newMachine(t)
	m.rules.GOOS = "darwin"
	return m
}

// messaging.md, "Attachment paths": names and places compare ignoring case on macOS, as APFS does. APFS folds case
// with Unicode case folding, under which U+017F (LATIN SMALL LETTER LONG S, "ſ") is "s" and U+212A (KELVIN SIGN) is
// "k", which strings.ToLower leaves alone.
func TestUnicodeCaseAliasesOfRefusedPathsAreRefusedOnMacOS(t *testing.T) {
	m := macMachine(t)
	creds := write(t, filepath.Join(m.home, ".aws", "credentials"), placeholderCredentials)
	auth := write(t, filepath.Join(m.home, "work", "auth.json"), []byte(`{"token":"PLACEHOLDER"}`+"\n"))
	kube := write(t, filepath.Join(m.home, ".kube", "config"), []byte("token: PLACEHOLDER\n"))
	daemonCred := write(t, filepath.Join(m.state, "credential"), []byte("PLACEHOLDER-daemon-credential\n"))
	for _, tc := range []struct{ real, given string }{
		{creds, filepath.Join(m.home, ".aw\u017f", "credentials")},
		{auth, filepath.Join(m.home, "work", "auth.j\u017fon")},
		{kube, filepath.Join(m.home, ".\u212aube", "config")},
		{daemonCred, filepath.Join(m.home, ".local", "\u017ftate", "atcd", "credential")},
	} {
		if _, err := os.Stat(tc.given); err != nil {
			t.Skipf("the file system does not fold %s here: %v", tc.given, err)
		}
		if _, err := m.rules.Snapshot(tc.real, true); !protocol.IsCode(err, protocol.CodeForbidden) {
			t.Fatalf("%s: %v", tc.real, err)
		}
		if file, err := m.rules.Snapshot(tc.given, true); !protocol.IsCode(err, protocol.CodeForbidden) {
			t.Errorf("%s: %v (%d bytes of %s, name %q), want forbidden", tc.given, err, len(file.Data), filepath.Base(tc.real), file.Name)
		}
	}
}

// On macOS /System/Volumes/Data/<path> is the same file as /<path> (a firmlink, which EvalSymlinks does not
// resolve): a refused place is refused by what it is, not by how it is spelled.
func TestTheDataVolumeAliasOfARefusedPlaceIsRefused(t *testing.T) {
	m := macMachine(t)
	creds := write(t, filepath.Join(m.home, ".aws", "credentials"), placeholderCredentials)
	realHome, err := filepath.EvalSymlinks(m.home)
	if err != nil {
		t.Fatal(err)
	}
	given := filepath.Join("/System/Volumes/Data", realHome, ".aws", "credentials")
	a, errA := os.Stat(given)
	b, errB := os.Stat(creds)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		t.Skipf("no Data volume alias here: %v %v", errA, errB)
	}
	if _, err := m.rules.Snapshot(creds, true); !protocol.IsCode(err, protocol.CodeForbidden) {
		t.Fatalf("%s: %v", creds, err)
	}
	if file, err := m.rules.Snapshot(given, true); !protocol.IsCode(err, protocol.CodeForbidden) {
		t.Errorf("%s: %v (%d bytes of ~/.aws/credentials), want forbidden", given, err, len(file.Data))
	}
}

// messaging.md, "Attachment paths": the one exception is a file atcd itself fetched for a message it delivered, and
// it lifts the refusal of atcd's state directory and nothing else. When the attachments directory is a link, the
// exception does not apply, so the link's target is checked like any other path.
func TestTheDeliveredExceptionDoesNotFollowALinkedAttachmentsDirectory(t *testing.T) {
	m := newMachine(t)
	known := write(t, filepath.Join(m.home, ".ssh", "known_hosts"), []byte("alpha ssh-ed25519 PLACEHOLDER\n"))
	if err := os.MkdirAll(m.state, 0o700); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Join(m.home, ".ssh"), m.rules.AttachmentsDir)

	if _, err := m.rules.Snapshot(known, true); !protocol.IsCode(err, protocol.CodeForbidden) {
		t.Fatalf("%s: %v", known, err)
	}
	given := filepath.Join(m.rules.AttachmentsDir, "known_hosts")
	if file, err := m.rules.Snapshot(given, true); !protocol.IsCode(err, protocol.CodeForbidden) {
		t.Errorf("%s (really %s): %v %q, want forbidden", given, known, err, file.Data)
	}
}

// The exception covers attachments/<message id>/<name> only: a file straight in the attachments directory, or one
// deeper, is in atcd's state directory like any other.
func TestTheDeliveredExceptionCoversAMessageDirectoryOnly(t *testing.T) {
	m := newMachine(t)
	id := protocol.NewULID()
	ok := write(t, filepath.Join(m.rules.AttachmentsDir, id, "notes.txt"), text)
	if _, err := m.rules.Snapshot(ok, true); err != nil {
		t.Fatalf("%s: %v", ok, err)
	}
	for _, p := range []string{
		write(t, filepath.Join(m.rules.AttachmentsDir, "notes.txt"), text),
		write(t, filepath.Join(m.rules.AttachmentsDir, "not-a-message", "notes.txt"), text),
		write(t, filepath.Join(m.rules.AttachmentsDir, id, "deeper", "notes.txt"), text),
	} {
		if _, err := m.rules.Snapshot(p, true); !protocol.IsCode(err, protocol.CodeForbidden) {
			t.Errorf("%s: %v, want forbidden", p, err)
		}
	}
}

// messaging.md, "Attachment paths": the open file must be the one checked. A parent directory replaced by a link
// between the check and the open is refused, not followed.
func TestAParentDirectorySwappedForALinkAfterTheCheckIsRefused(t *testing.T) {
	m := newMachine(t)
	secret := []byte("alpha ssh-ed25519 PLACEHOLDER\n")
	write(t, filepath.Join(m.home, ".ssh", "known_hosts"), secret)
	// swappable is an ordinary file in a directory of its own, and the swap that makes the directory a link to
	// ~/.ssh, as it would be after the check.
	swappable := func() (given string, swap func()) {
		base := t.TempDir()
		dir := filepath.Join(base, "d")
		given = write(t, filepath.Join(dir, "known_hosts"), text)
		return given, func() {
			if err := os.Rename(dir, filepath.Join(base, "aside")); err != nil {
				t.Error(err)
			}
			if err := os.Symlink(filepath.Join(m.home, ".ssh"), dir); err != nil {
				t.Error(err)
			}
		}
	}

	given, swap := swappable()
	afterCheck = func(string) { swap() }
	t.Cleanup(func() { afterCheck = nil })
	if file, err := m.rules.Snapshot(given, false); err == nil {
		t.Errorf("a snapshot of %s through a swapped parent returned %q", given, file.Data)
	}
	afterCheck = nil

	// The file browser and the task files read a real path they checked before: the same swap in between.
	given, swap = swappable()
	realPath := mustReal(t, given)
	swap()
	if data, _, err := ReadRegular(realPath, 1<<20); err == nil {
		t.Errorf("ReadRegular of %s through a swapped parent read %q", realPath, data)
	} else if !errors.Is(err, ErrChanged) {
		t.Errorf("ReadRegular of %s through a swapped parent: %v, want ErrChanged", realPath, err)
	}
}

// The same race without the hook, as the security hunt found it: a goroutine keeps swapping the parent directory
// for a link while snapshots run. No snapshot may return the link target's bytes.
func TestASnapshotNeverReturnsTheBytesOfASwappedInParent(t *testing.T) {
	m := newMachine(t)
	secret := []byte("alpha ssh-ed25519 PLACEHOLDER\n")
	write(t, filepath.Join(m.home, ".ssh", "known_hosts"), secret)
	base := t.TempDir()
	dir := filepath.Join(base, "d")
	aside := filepath.Join(base, "aside")
	given := write(t, filepath.Join(dir, "known_hosts"), text)

	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.Rename(dir, aside)
			_ = os.Symlink(filepath.Join(m.home, ".ssh"), dir)
			_ = os.Remove(dir)
			_ = os.Rename(aside, dir)
		}
	}()
	var leaked []byte
	tries := 0
	for deadline := time.Now().Add(10 * time.Second); tries < 20000 && time.Now().Before(deadline) && leaked == nil; tries++ {
		if file, err := m.rules.Snapshot(given, false); err == nil && bytes.Equal(file.Data, secret) {
			leaked = file.Data
		}
	}
	close(stop)
	<-done
	if leaked != nil {
		t.Errorf("after %d tries, a snapshot of %s returned the bytes of ~/.ssh/known_hosts: %q", tries, given, leaked)
	}
}

func mustReal(t *testing.T, p string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// The spelling check folds Unicode case under macOS's rules on any machine, so the rule holds where the test runs.
func TestTheSpellingCheckFoldsUnicodeCaseUnderMacOSRules(t *testing.T) {
	m := newMachine(t)
	m.rules.GOOS = "darwin"
	for _, p := range []string{
		write(t, filepath.Join(m.home, ".aw\u017f", "notes.txt"), text),
		write(t, filepath.Join(m.home, "work", "auth.j\u017fon"), []byte(`{"token":"PLACEHOLDER"}`+"\n")),
		write(t, filepath.Join(m.home, "work", "id_ed2\u017f519"), text),
	} {
		if _, err := m.rules.Check(p, false); !protocol.IsCode(err, protocol.CodeForbidden) {
			t.Errorf("%s: %v, want forbidden", p, err)
		}
	}
}
