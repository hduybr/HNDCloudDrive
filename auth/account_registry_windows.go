//go:build windows

package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
)

var ErrAccountExists = errors.New("Google account already enrolled")

// GoogleAccount is non-secret metadata, but the whole registry is still
// DPAPI-sealed to avoid leaking associated email addresses in local files.
type GoogleAccount struct {
	ID    string `json:"id"`
	Email string `json:"email"`
}

type WindowsAccountRegistry struct {
	path     string
	clientID string
}

type accountIndexRecord struct {
	Schema   int             `json:"schema"`
	ClientID string          `json:"client_id"`
	Accounts []GoogleAccount `json:"accounts"`
}

func NewWindowsAccountRegistry(clientID string) (*WindowsAccountRegistry, error) {
	if clientID == "" || len(clientID) > 512 {
		return nil, errors.New("invalid Google OAuth client for account registry")
	}
	root, e := os.UserConfigDir()
	if e != nil {
		return nil, errors.New("cannot find Google account registry directory")
	}
	sum := sha256.Sum256([]byte(clientID))
	return &WindowsAccountRegistry{
		path:     filepath.Join(root, "HNDCloudDrive", "auth", "accounts", hex.EncodeToString(sum[:]), "accounts-index.dpapi"),
		clientID: clientID,
	}, nil
}
func validateAccountIndex(record accountIndexRecord, clientID string) error {
	if record.Schema != 1 || record.ClientID != clientID || len(record.Accounts) > 20 {
		return errors.New("untrusted Google account registry")
	}
	seen := make(map[string]bool)
	for _, a := range record.Accounts {
		if !validAccountID(a.ID) || len(a.Email) > 180 || strings.ContainsAny(a.Email, "\r\n\x00") || seen[a.ID] {
			return errors.New("invalid or duplicate Google account record")
		}
		seen[a.ID] = true
	}
	return nil
}
func (r *WindowsAccountRegistry) load() (accountIndexRecord, error) {
	record := accountIndexRecord{Schema: 1, ClientID: r.clientID}
	st, e := os.Lstat(r.path)
	if errors.Is(e, os.ErrNotExist) {
		return record, nil
	}
	if e != nil {
		return accountIndexRecord{}, e
	}
	if !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 64<<10 {
		return accountIndexRecord{}, errors.New("unsafe account registry object")
	}
	encrypted, e := os.ReadFile(r.path)
	if e != nil {
		return accountIndexRecord{}, e
	}
	raw, e := protect(encrypted, false)
	if e != nil {
		return accountIndexRecord{}, e
	}
	defer clear(raw)
	if e = json.Unmarshal(raw, &record); e != nil {
		return accountIndexRecord{}, errors.New("Google account registry could not be decoded")
	}
	if e = validateAccountIndex(record, r.clientID); e != nil {
		return accountIndexRecord{}, e
	}
	return record, nil
}
func (r *WindowsAccountRegistry) List() ([]GoogleAccount, error) {
	record, e := r.load()
	if e != nil {
		return nil, e
	}
	return append([]GoogleAccount(nil), record.Accounts...), nil
}
func (r *WindowsAccountRegistry) Contains(id string) (bool, error) {
	if !validAccountID(id) {
		return false, errors.New("invalid Google account identity")
	}
	entries, e := r.List()
	if e != nil {
		return false, e
	}
	for _, item := range entries {
		if item.ID == id {
			return true, nil
		}
	}
	return false, nil
}
func (r *WindowsAccountRegistry) Add(account GoogleAccount) error {
	if !validAccountID(account.ID) || len(account.Email) > 180 || strings.ContainsAny(account.Email, "\r\n\x00") {
		return errors.New("invalid verified Google account")
	}
	if e := os.MkdirAll(filepath.Dir(r.path), 0700); e != nil {
		return e
	}
	lockPath := filepath.Join(filepath.Dir(r.path), "accounts-index.lock")
	p, e := windows.UTF16PtrFromString(lockPath)
	if e != nil {
		return e
	}
	lock, e := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if e != nil {
		return fmt.Errorf("Google account enrollment busy or inaccessible: %w", e)
	}
	defer windows.CloseHandle(lock)
	record, e := r.load()
	if e != nil {
		return e
	}
	for _, other := range record.Accounts {
		if other.ID == account.ID {
			return ErrAccountExists
		}
	}
	if len(record.Accounts) >= 20 {
		return errors.New("maximum 20 Google accounts reached")
	}
	record.Accounts = append(record.Accounts, account)
	if e = validateAccountIndex(record, r.clientID); e != nil {
		return e
	}
	raw, e := json.Marshal(record)
	if e != nil {
		return e
	}
	defer clear(raw)
	encrypted, e := protect(raw, true)
	if e != nil {
		return e
	}
	tmp, e := os.CreateTemp(filepath.Dir(r.path), ".accounts-index-")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	if _, e = tmp.Write(encrypted); e == nil {
		e = tmp.Sync()
	}
	e = errors.Join(e, tmp.Close())
	if e != nil {
		return e
	}
	from, e := windows.UTF16PtrFromString(tmp.Name())
	if e != nil {
		return e
	}
	to, e := windows.UTF16PtrFromString(r.path)
	if e != nil {
		return e
	}
	e = windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
	runtime.KeepAlive(from)
	runtime.KeepAlive(to)
	return e
}
