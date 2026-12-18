//go:build windows

package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// BindCache binds the single saved session to a stable Drive account identity.
// A different account must never inherit the previous account's cached data.
func (s *WindowsStore) BindCache(permissionID string) (string, error) {
	if permissionID == "" || len(permissionID) > 512 {
		return "", errors.New("invalid Drive account identity")
	}
	if _, err := s.Load(); err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(permissionID))
	id := hex.EncodeToString(h[:])
	binding := s.path + ".account"
	if existing, err := s.cacheBinding(); err == nil {
		if existing != id {
			return "", errors.New("Drive account changed; refusing to reuse existing cache")
		}
		return s.cacheDir(id), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	encrypted, err := protect([]byte(id), true)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(binding, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", errors.New("cannot create account cache binding")
	}
	_, err = f.Write(encrypted)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", errors.New("cannot persist account binding")
	}
	return s.cacheDir(id), nil
}
func (s *WindowsStore) cacheBinding() (string, error) {
	b, err := os.ReadFile(s.path + ".account")
	if err != nil {
		return "", err
	}
	raw, err := protect(b, false)
	if err != nil {
		return "", err
	}
	defer clear(raw)
	decoded, err := hex.DecodeString(string(raw))
	if err != nil || len(decoded) != 32 {
		return "", errors.New("invalid account cache binding")
	}
	return hex.EncodeToString(decoded), nil
}
func (s *WindowsStore) cacheDir(id string) string {
	return filepath.Join(filepath.Dir(filepath.Dir(s.path)), "cache", filepath.Base(s.path), id)
}

// VerifyBoundAccount accepts an existing encrypted session and account-cache
// binding without contacting Google or creating a new binding. This is the
// only permitted path for opening a previously enrolled Cloud Files root
// while offline. A missing, invalid or switched account fails closed.
func (s *WindowsStore) VerifyBoundAccount(permissionID string) error {
	if !validAccountID(permissionID) {
		return errors.New("invalid offline Google account identity")
	}
	if _, err := s.Load(); err != nil {
		return err
	}
	if s.accountID != "" && s.accountID != permissionID {
		return errors.New("account-scoped Google session identity mismatch")
	}
	hash := sha256.Sum256([]byte(permissionID))
	expected := hex.EncodeToString(hash[:])
	current, err := s.cacheBinding()
	if err != nil {
		return err
	}
	if current != expected {
		return errors.New("offline Google account binding mismatch")
	}
	return nil
}

// OfflineCache needs only the protected local session and account binding.
// It does not contact Google, even when the access token has expired.
func (s *WindowsStore) OfflineCache() (string, error) {
	if _, err := s.Load(); err != nil {
		return "", err
	}
	id, err := s.cacheBinding()
	if err != nil {
		return "", err
	}
	return s.cacheDir(id), nil
}
