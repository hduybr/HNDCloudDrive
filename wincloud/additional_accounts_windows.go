//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

// Every additional Google Drive receives its own identity-hashed directory,
// ledger, cache, provider lock, and Windows drive letter. No user-facing
// email address or cloud file ID is used as an on-disk folder name.
func additionalGoogleDir(accountID string) (string, error) {
	if _, e := auth.NewWindowsStoreForAccount("google-client", accountID); e != nil {
		return "", e
	}
	base, e := AppStateDir()
	if e != nil {
		return "", e
	}
	hash := sha256.Sum256([]byte(accountID))
	return filepath.Join(filepath.Dir(base), "GoogleAccounts", hex.EncodeToString(hash[:])), nil
}
func additionalGoogleRoot(accountID string) (string, error) {
	dir, e := additionalGoogleDir(accountID)
	if e != nil {
		return "", e
	}
	return filepath.Join(dir, "My Drive (Read Only)"), nil
}
func validateAdditionalRoot(root, accountID string, registered uint64) error {
	expected, e := additionalGoogleRoot(accountID)
	if e != nil {
		return e
	}
	if !strings.EqualFold(filepath.Clean(root), expected) {
		return errors.New("additional Google Drive root is not owned by this account")
	}
	raw, e := os.ReadFile(filepath.Join(filepath.Dir(root), "applied.json"))
	if e != nil {
		return e
	}
	if len(raw) == 0 || len(raw) > projectionLimit {
		return errors.New("invalid additional Google Drive ledger size")
	}
	var ledger projectionLedger
	if e = json.Unmarshal(raw, &ledger); e != nil {
		return errors.New("invalid additional Google Drive ledger")
	}
	if ledger.Schema != 1 || ledger.LocalRoot != registered || ledger.Account != accountID || ledger.Applied.RootID == "" {
		return errors.New("additional Google Drive ledger/account mismatch")
	}
	if e = ledger.Applied.Validate(drive.DefaultNamespaceLimits()); e != nil {
		return e
	}
	actual, e := rootIdentity(root)
	if e != nil || actual != registered {
		return errors.New("additional Google Drive root registration changed")
	}
	return nil
}

func CheckAdditionalMyDriveMount(ctx context.Context, c *drive.Client, s *auth.WindowsStore, clientID, accountID string) (MyDriveMountReport, error) {
	registry, e := auth.NewWindowsAccountRegistry(clientID)
	if e != nil {
		return MyDriveMountReport{}, e
	}
	enrolled, e := registry.Contains(accountID)
	if e != nil {
		return MyDriveMountReport{}, e
	}
	if !enrolled {
		return MyDriveMountReport{}, errors.New("Google account not enrolled")
	}
	actual, e := c.AccountID(ctx)
	if e != nil {
		return MyDriveMountReport{}, e
	}
	if actual != accountID {
		return MyDriveMountReport{}, errors.New("Google account identity changed")
	}
	dir, e := additionalGoogleDir(accountID)
	if e != nil {
		return MyDriveMountReport{}, e
	}
	return checkMyDriveMountAt(ctx, c, s, dir)
}
