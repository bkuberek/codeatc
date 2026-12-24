// Package notifications owns outbound alerts and their encrypted configuration.
package notifications

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

type keyring struct {
	Active int            `json:"active"`
	Keys   map[int][]byte `json:"keys"`
}
type vault struct {
	path string
	ring keyring
}
type sealed struct {
	Version int    `json:"version"`
	Data    []byte `json:"data"`
}

var errKey = errors.New("notification master key unavailable; restore the separate key backup")

func openVault(dir string, existing bool) (*vault, error) {
	if dir == "" {
		return nil, errKey
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, errKey
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, errKey
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, errKey
	}
	v := &vault{path: filepath.Join(dir, "notification-keys.json")}
	info, err = os.Lstat(v.path)
	if errors.Is(err, os.ErrNotExist) {
		if existing {
			return nil, errKey
		}
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, errKey
		}
		v.ring = keyring{Active: 1, Keys: map[int][]byte{1: key}}
		if err := v.persist(v.ring, true); err != nil {
			return nil, err
		}
		return v, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errKey
	}
	f, err := os.Open(v.path)
	if err != nil {
		return nil, errKey
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errKey
	}
	b, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(b) > 65536 || json.Unmarshal(b, &v.ring) != nil {
		return nil, errKey
	}
	if len(v.ring.Keys[v.ring.Active]) != 32 {
		return nil, errKey
	}
	for version, key := range v.ring.Keys {
		if version < 1 || len(key) != 32 {
			return nil, errKey
		}
	}
	return v, nil
}
func (v *vault) seal(id, provider string, plain []byte) (string, error) {
	block, err := aes.NewCipher(v.ring.Keys[v.ring.Active])
	if err != nil {
		return "", errKey
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", errKey
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", errKey
	}
	data := gcm.Seal(nonce, nonce, plain, []byte(id+"/"+provider+"/"+strconv.Itoa(v.ring.Active)))
	b, err := json.Marshal(sealed{v.ring.Active, data})
	return string(b), err
}
func (v *vault) open(id, provider, secret string) ([]byte, error) {
	var s sealed
	if json.Unmarshal([]byte(secret), &s) != nil || len(v.ring.Keys[s.Version]) != 32 {
		return nil, errKey
	}
	block, err := aes.NewCipher(v.ring.Keys[s.Version])
	if err != nil {
		return nil, errKey
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(s.Data) < gcm.NonceSize() {
		return nil, errKey
	}
	plain, err := gcm.Open(nil, s.Data[:gcm.NonceSize()], s.Data[gcm.NonceSize():], []byte(id+"/"+provider+"/"+strconv.Itoa(s.Version)))
	if err != nil {
		return nil, errKey
	}
	return plain, nil
}

// addVersion persists both key generations before any ciphertext changes.
func (v *vault) addVersion() error {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return errKey
	}
	next := v.ring.Active + 1
	for version := range v.ring.Keys {
		if version >= next {
			next = version + 1
		}
	}
	candidate := keyring{Active: next, Keys: make(map[int][]byte, len(v.ring.Keys)+1)}
	for version, oldKey := range v.ring.Keys {
		candidate.Keys[version] = oldKey
	}
	candidate.Keys[next] = key
	if err := v.persist(candidate, false); err != nil {
		return err
	}
	v.ring = candidate
	return nil
}

// A fully synced temporary file becomes visible atomically. Initial installation never replaces an existing key.
func (v *vault) persist(ring keyring, initial bool) error {
	b, err := json.Marshal(ring)
	if err != nil || len(b) > 65536 {
		return errKey
	}
	f, err := os.CreateTemp(filepath.Dir(v.path), ".notification-keys-*")
	if err != nil {
		return errKey
	}
	name := f.Name()
	defer func() { _ = os.Remove(name) }()
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errKey
	}
	if initial {
		err = os.Link(name, v.path)
	} else {
		err = os.Rename(name, v.path)
	}
	if err != nil {
		return errKey
	}
	dir, err := os.Open(filepath.Dir(v.path))
	if err != nil {
		return errKey
	}
	defer func() { _ = dir.Close() }()
	if dir.Sync() != nil {
		return errKey
	}
	return nil
}

func validateSubscriptionKeys(p256dh, auth string) error {
	pub, err := base64.RawURLEncoding.DecodeString(p256dh)
	if err != nil || len(pub) != 65 || pub[0] != 4 {
		return fmt.Errorf("invalid push public key")
	}
	secret, err := base64.RawURLEncoding.DecodeString(auth)
	if err != nil || len(secret) != 16 {
		return fmt.Errorf("invalid push authentication")
	}
	return nil
}
