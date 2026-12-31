package console

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const EnvSecretsFile = "ATC_TOWER_SECRETS_FILE"

// DefaultSecretsFile names the console's private bootstrap secrets.
func DefaultSecretsFile(home string) string {
	return filepath.Join(home, ".config", "atc-tower", "secrets")
}

// ReadSecretsFile reads only the two bootstrap secrets. Errors never include file contents.
func ReadSecretsFile(path string) (map[string]string, error) {
	refused := func(reason string) (map[string]string, error) {
		return nil, fmt.Errorf("%w: %s %s", ErrConfig, EnvSecretsFile, reason)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return refused("must name a regular file (no symlink)")
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return refused("cannot be opened")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return refused("changed while opening")
	}
	if !ownedByConsole(opened) {
		return refused("must be owned by the console user")
	}
	if opened.Mode() != 0o600 {
		return refused("must have mode 0600")
	}
	values := map[string]string{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || (key != EnvDatabaseURL && key != EnvOwnerTokenHash) {
			return refused("contains an invalid assignment or unsupported key")
		}
		if len(value) < 2 || value[0] != '\'' || value[len(value)-1] != '\'' || strings.ContainsAny(value[1:len(value)-1], "'\x00\r") {
			return refused("requires KEY='value' assignments")
		}
		values[key] = value[1 : len(value)-1]
	}
	if scanner.Err() != nil {
		return refused("cannot be read")
	}
	return values, nil
}

// SecretsFilePath names the secrets file: ATC_TOWER_SECRETS_FILE, which explicit reports, or the default below HOME.
// It is empty when neither is set, and an error when the variable is not an absolute path.
func SecretsFilePath(getenv func(string) string) (path string, explicit bool, err error) {
	path = strings.TrimSpace(getenv(EnvSecretsFile))
	explicit = path != ""
	if !explicit && getenv("HOME") != "" {
		path = DefaultSecretsFile(getenv("HOME"))
	}
	if path != "" && !filepath.IsAbs(path) {
		return "", explicit, fmt.Errorf("%w: %s must be an absolute path", ErrConfig, EnvSecretsFile)
	}
	return path, explicit, nil
}

// LoadStartupConfig reads secrets directly, keeping them out of the process environment.
// Environment secrets remain supported for one release, with a warning even when overridden.
func LoadStartupConfig(getenv func(string) string) (Config, error) {
	path, explicit, err := SecretsFilePath(getenv)
	if err != nil {
		return Config{}, err
	}
	values := map[string]string{}
	if path != "" {
		read, err := ReadSecretsFile(path)
		if err != nil && (explicit || !errors.Is(err, os.ErrNotExist)) {
			if errors.Is(err, ErrConfig) {
				return Config{}, err
			}
			return Config{}, fmt.Errorf("%w: %s could not be loaded: %w", ErrConfig, EnvSecretsFile, err)
		}
		if err == nil {
			values = read
		}
	}
	cfg, err := LoadConfig(func(name string) string {
		if value, ok := values[name]; ok {
			return value
		}
		return getenv(name)
	})
	if err != nil {
		return Config{}, err
	}
	for _, name := range []string{EnvDatabaseURL, EnvOwnerTokenHash} {
		if getenv(name) != "" {
			cfg.Warnings = append(cfg.Warnings, name+" is present in the environment; move it to ATC_TOWER_SECRETS_FILE and remove it from the service environment before the next release")
		}
	}
	return cfg, nil
}

func ownedByConsole(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}
