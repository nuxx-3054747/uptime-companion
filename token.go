package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/zalando/go-keyring"
)

const (
	// privateDirectoryMode lets only this user open the directory.
	privateDirectoryMode = 0o700
	// privateFileMode lets only this user read and write the file.
	privateFileMode = 0o600
)

// TokenStore keeps this computer's token in the system keychain. Where there is none, such as
// a Linux server, it uses a file only this user can read.
type TokenStore struct {
	service string // the service address, so a test server and the real one don't share a token
	dir     string // the directory for the file that is used when there is no keychain
}

func newTokenStore(service string) (*TokenStore, error) {
	configDirectory, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	return &TokenStore{
		service: service,
		dir:     filepath.Join(configDirectory, appName),
	}, nil
}

// unsafeInFileName matches the parts of a service address that can't go in a file name.
var unsafeInFileName = regexp.MustCompile(`[^A-Za-z0-9.-]+`)

// file is the path of the file that is used when there is no keychain.
func (t *TokenStore) file() string {
	return filepath.Join(t.dir, "token-"+unsafeInFileName.ReplaceAllString(t.service, "_"))
}

// Load returns the saved token, or "" when this computer isn't paired.
func (t *TokenStore) Load() (string, error) {
	token, err := keyring.Get(appName, t.service)
	if err == nil && token != "" {
		return token, nil
	}

	// Nothing in the keychain, or no keychain at all, so the token may be in the file.
	contents, err := os.ReadFile(t.file())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return strings.TrimSpace(string(contents)), err
}

// Save keeps the token in the keychain, or in the file when the keychain can't be used.
func (t *TokenStore) Save(token string) error {
	if err := keyring.Set(appName, t.service, token); err == nil {
		// An old file would otherwise outlive the token it held.
		return ignoreMissing(os.Remove(t.file()))
	}

	if err := os.MkdirAll(t.dir, privateDirectoryMode); err != nil {
		return err
	}
	// Written beside and renamed, so a crash never leaves half a token.
	temporaryFile := t.file() + ".new"
	if err := os.WriteFile(temporaryFile, []byte(token+"\n"), privateFileMode); err != nil {
		return err
	}
	return os.Rename(temporaryFile, t.file())
}

// Clear forgets the token, wherever it is kept.
func (t *TokenStore) Clear() error {
	// The error is ignored on purpose: there may be no keychain, or nothing in it.
	_ = keyring.Delete(appName, t.service)
	return ignoreMissing(os.Remove(t.file()))
}

// ignoreMissing drops the error from removing a file that wasn't there.
func ignoreMissing(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
