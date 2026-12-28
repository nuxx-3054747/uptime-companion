package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zalando/go-keyring"
)

// TokenStore keeps this computer's token in the system keychain. Where there is none, such as
// a Linux server, it uses a file only this user can read.
type TokenStore struct {
	service string // the service address, so a test server and the real one don't share a token
	dir     string
}

func newTokenStore(service string) (*TokenStore, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return &TokenStore{service, filepath.Join(dir, appName)}, nil
}

var unsafeInFileName = regexp.MustCompile(`[^A-Za-z0-9.-]+`)

func (t *TokenStore) file() string {
	return filepath.Join(t.dir, "token-"+unsafeInFileName.ReplaceAllString(t.service, "_"))
}

// Load returns "" when this computer isn't paired.
func (t *TokenStore) Load() (string, error) {
	if token, err := keyring.Get(appName, t.service); err == nil && token != "" {
		return token, nil
	}
	body, err := os.ReadFile(t.file())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(body)), err
}

func (t *TokenStore) Save(token string) error {
	if err := keyring.Set(appName, t.service, token); err == nil {
		// An old file would otherwise outlive the token it held.
		return ignoreMissing(os.Remove(t.file()))
	}
	if err := os.MkdirAll(t.dir, 0o700); err != nil {
		return err
	}
	// Written beside and renamed, so a crash never leaves half a token.
	tmp := t.file() + ".new"
	if err := os.WriteFile(tmp, []byte(token+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, t.file())
}

func (t *TokenStore) Clear() error {
	_ = keyring.Delete(appName, t.service)
	return ignoreMissing(os.Remove(t.file()))
}

func ignoreMissing(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
