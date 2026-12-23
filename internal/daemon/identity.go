package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// Identity is what `atcd join` records of the machine and its console: identity.json
// (worker-protocol.md, "Register"). It holds no secret; the credential is a file of its own.
type Identity struct {
	ConsoleURL string `json:"console_url"`
	CASHA256   string `json:"ca_sha256,omitempty"`
	MachineID  string `json:"machine_id"`
	Name       string `json:"name"`
}

// Validate checks every field, as atcd needs them to reach the console.
func (i Identity) Validate() error {
	switch {
	case !protocol.ValidULID(i.MachineID):
		return errors.New("machine_id is not a ULID")
	case !protocol.ValidMachineName(i.Name):
		return errors.New("name is not a short host name")
	}
	if _, err := protocol.CheckConsoleURL(i.ConsoleURL); err != nil {
		return fmt.Errorf("console_url: %w", err)
	}
	return nil
}

// ErrNotJoined says this machine has no credential: it never joined a console.
var ErrNotJoined = errors.New("this machine has not joined a console: run `atcd join <join-string>` with the join string from the console")

// errIncompleteJoin says one of the two files of a join is there and the other is not.
func errIncompleteJoin(p Paths) error {
	return fmt.Errorf("the state directory holds only part of a join: remove %s and %s, then run `atcd join <join-string>` again", p.Identity, p.Credential)
}

// Joined says whether either file of a join is there. A machine that holds either has joined, and `atcd join`
// changes nothing on it.
func (p Paths) Joined() (bool, error) {
	identity, err := exists(p.Identity)
	if err != nil {
		return false, err
	}
	credential, err := exists(p.Credential)
	if err != nil {
		return false, err
	}
	return identity || credential, nil
}

// LoadIdentity reads the files of a join: the identity and the credential. It refuses a credential that other
// users can read, and returns ErrNotJoined for a machine that holds neither file.
func (p Paths) LoadIdentity() (Identity, string, error) {
	rawIdentity, identityErr := os.ReadFile(p.Identity)
	rawCredential, credentialErr := os.ReadFile(p.Credential)
	identityMissing, credentialMissing := errors.Is(identityErr, fs.ErrNotExist), errors.Is(credentialErr, fs.ErrNotExist)
	switch {
	case identityMissing && credentialMissing:
		return Identity{}, "", ErrNotJoined
	case identityMissing || credentialMissing:
		return Identity{}, "", errIncompleteJoin(p)
	case identityErr != nil:
		return Identity{}, "", fmt.Errorf("read %s: %w", p.Identity, identityErr)
	case credentialErr != nil:
		return Identity{}, "", fmt.Errorf("read %s: %w", p.Credential, credentialErr)
	}
	if info, err := os.Stat(p.Credential); err == nil && info.Mode().Perm()&0o077 != 0 {
		return Identity{}, "", fmt.Errorf("%s is mode %04o and other users could read the credential: run `chmod 600 %s`", p.Credential, info.Mode().Perm(), p.Credential)
	}
	var identity Identity
	if err := json.Unmarshal(rawIdentity, &identity); err != nil {
		return Identity{}, "", fmt.Errorf("%s is not valid JSON: %w", p.Identity, err)
	}
	if err := identity.Validate(); err != nil {
		return Identity{}, "", fmt.Errorf("%s: %w", p.Identity, err)
	}
	credential := strings.TrimSpace(string(rawCredential))
	if !protocol.ValidSecret(credential) {
		// The message names the file and never what it holds.
		return Identity{}, "", fmt.Errorf("%s does not hold a machine credential", p.Credential)
	}
	return identity, credential, nil
}

// saveJoin writes the two files of a join, each with mode 0600 and each only where no file is yet, so that a
// second join, or two at once, change nothing that is there.
func (p Paths) saveJoin(identity Identity, credential string) error {
	if err := writeNew(p.Credential, []byte(credential+"\n")); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(identity, "", "  ")
	if err != nil {
		return err
	}
	if err := writeNew(p.Identity, append(raw, '\n')); err != nil {
		_ = os.Remove(p.Credential)
		return err
	}
	return nil
}

// errExists says a file is there already.
var errExists = errors.New("the file exists")

// writeNew writes a file with mode 0600 that appears whole or not at all, and only where none is. It writes a
// temporary file in the same directory and links it into place, which fails when the name is taken.
func writeNew(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".join-*")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer os.Remove(temp.Name())
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := temp.Sync(); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Link(temp.Name(), path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("write %s: %w", path, errExists)
		}
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
