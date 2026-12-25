// Package remote provides bounded, host-bound read requests for API tracker readers.
package remote

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/bkuberek/codeatc/internal/daemon/attachpath"
)

const MaxCredentialBytes = 16 << 10

// Credential stays on the tracker machine. URL binds the token to a single HTTPS
// host. Username is optional for APIs that use Basic authentication.
type Credential struct {
	Kind     string `json:"kind"`
	URL      string `json:"url"`
	Token    string `json:"token"`
	Username string `json:"username,omitempty"`
}

// ReadCredential accepts a flat TOML file with quoted string values.
// An optional expectedKind requires an exact kind match.
// The file must be regular, mode 0600, in a non-symlink mode 0700 directory.
// Neither errors nor formatting a Credential disclose its contents.
func ReadCredential(filename, host string, expectedKind ...string) (Credential, error) {
	refused := &Error{Code: "credential_refused"}
	if !filepath.IsAbs(filename) || filepath.Clean(filename) != filename {
		return Credential{}, refused
	}
	dir := filepath.Dir(filename)
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return Credential{}, &Error{Code: "credential_missing"}
	}
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return Credential{}, refused
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return Credential{}, refused
	}
	before, err := os.Lstat(filename)
	if errors.Is(err, os.ErrNotExist) {
		return Credential{}, &Error{Code: "credential_missing"}
	}
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm() != 0600 {
		return Credential{}, refused
	}
	data, after, err := attachpath.ReadRegular(filepath.Join(resolved, filepath.Base(filename)), MaxCredentialBytes)
	if err != nil || after.Mode().Perm() != 0600 || !os.SameFile(before, after) {
		return Credential{}, refused
	}
	credential, err := parseCredential(data)
	if err != nil || credential.Token == "" || strings.ContainsAny(credential.Token, "\r\n") {
		return Credential{}, refused
	}
	switch credential.Kind {
	case "github", "linear", "youtrack", "jira", "gitlab":
	default:
		return Credential{}, refused
	}
	if len(expectedKind) > 1 || len(expectedKind) == 1 && credential.Kind != expectedKind[0] {
		return Credential{}, refused
	}
	bound, err := httpsURL(credential.URL)
	target, targetErr := httpsURL(host)
	if err != nil || targetErr != nil || (!strings.EqualFold(bound.Host, target.Host) || strings.TrimRight(bound.Path, "/") != strings.TrimRight(target.Path, "/")) {
		return Credential{}, refused
	}
	return credential, nil
}

// String and GoString deliberately redact every credential field.
func (Credential) String() string   { return "[tracker credential]" }
func (Credential) GoString() string { return "[tracker credential]" }

func parseCredential(data []byte) (Credential, error) {
	var c Credential
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !ok || hasKey(values, key) {
			return c, errors.New("invalid credential")
		}
		switch key {
		case "kind", "url", "token", "username", "email":
		default:
			return c, errors.New("invalid credential")
		}
		if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
			values[key] = value[1 : len(value)-1]
		} else {
			parsed, err := strconv.Unquote(value)
			if err != nil || !strings.HasPrefix(value, `"`) {
				return c, errors.New("invalid credential")
			}
			values[key] = parsed
		}
	}
	if values["email"] != "" {
		if values["username"] != "" && values["username"] != values["email"] {
			return c, errors.New("invalid credential")
		}
		values["username"] = values["email"]
	}
	return Credential{Kind: values["kind"], URL: values["url"], Token: values["token"], Username: values["username"]}, nil
}

func httpsURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return nil, errors.New("invalid HTTPS endpoint")
	}
	return u, nil
}

func hasKey(values map[string]string, key string) bool { _, ok := values[key]; return ok }

// CredentialClient loads and validates a credential before binding a new client to
// the file's exact API URL. Call it for every read so credential rotation is seen.
func CredentialClient(filename, host, kind string) (*Client, error) {
	credential, err := ReadCredential(filename, host, kind)
	if err != nil {
		return nil, err
	}
	return NewClient(credential)
}
