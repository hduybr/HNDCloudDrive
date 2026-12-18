//go:build windows && amd64

package wincloud

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

const personalVaultSchema = 39

type personalVaultEnrollment struct {
	Schema                   int
	Account, RootID, VaultID string
}

func personalVaultFile(dir string) string { return filepath.Join(dir, "personal-recovery.dpapi") }
func readPersonalVault(dir string, s *auth.WindowsStore, account, root string) (string, error) {
	st, e := os.Lstat(personalVaultFile(dir))
	if errors.Is(e, os.ErrNotExist) {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	if !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 1<<20 {
		return "", errors.New("invalid Google recovery enrollment")
	}
	ciphertext, e := os.ReadFile(personalVaultFile(dir))
	if e != nil {
		return "", e
	}
	clear, e := s.UnsealFixtureScope(ciphertext)
	if e != nil {
		return "", e
	}
	var r personalVaultEnrollment
	if e = json.Unmarshal(clear, &r); e != nil {
		return "", e
	}
	if r.Schema != personalVaultSchema || r.Account != account || r.RootID != root ||
		!vaultSafeID(r.VaultID) || r.VaultID == root {
		return "", errors.New("Google vault enrollment not bound to account/root")
	}
	return r.VaultID, nil
}
func savePersonalVault(dir string, s *auth.WindowsStore, account, root, id string) error {
	if !vaultSafeID(account) || !vaultSafeID(root) || !vaultSafeID(id) || root == id {
		return errors.New("invalid Google vault identity")
	}
	raw, e := json.Marshal(personalVaultEnrollment{
		Schema: personalVaultSchema, Account: account, RootID: root, VaultID: id,
	})
	if e != nil {
		return e
	}
	ciphertext, e := s.SealFixtureScope(raw)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".personal-recovery-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(ciphertext); e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	src, e := windows.UTF16PtrFromString(f.Name())
	if e != nil {
		return e
	}
	dst, e := windows.UTF16PtrFromString(personalVaultFile(dir))
	if e != nil {
		return e
	}
	return windows.MoveFileEx(src, dst, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

// Called only after a live OAuth account/root check. The folder's chosen ID
// is DPAPI sealed on C: BEFORE the first cloud Create is attempted. A crash
// after successful Drive creation but before our acknowledgement replays
// safely against the exact SAME ID, never creates a duplicate recovery vault.
func (w *personalWriter) ensureRecoveryVault(ctx context.Context) (string, error) {
	if w.scope == nil {
		return "", errors.New("personal Google writer not connected")
	}
	if w.vault != nil {
		return w.vaultID, nil
	}
	id, e := readPersonalVault(w.dir, w.store, w.account, w.p.state.Applied.RootID)
	if e != nil {
		return "", e
	}
	if id == "" {
		id, e = w.scope.Reserve(ctx)
		if e != nil {
			return "", e
		}
		if e = savePersonalWriter(w.dir, w.store, w.account, w.p.state.Applied.RootID, w.scope); e != nil {
			return "", e
		}
		if e = savePersonalVault(w.dir, w.store, w.account, w.p.state.Applied.RootID, id); e != nil {
			return "", e
		}
	}
	node, e := w.scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: id, Parent: w.p.state.Applied.RootID,
		Name: drive.RecoveryVaultFolderName, Directory: true,
	}, nil)
	if e != nil {
		return "", e
	}
	if node.File.ID != id || node.Parent != w.p.state.Applied.RootID ||
		node.File.Name != drive.RecoveryVaultFolderName || node.File.MimeType != drive.FolderMime {
		return "", errors.New("personal Google recovery folder not confirmed")
	}
	// This directory is NOT under the CFAPI root or inside the Google tree.
	// Keep its queue private to the current Windows user on C:.
	q, e := OpenVaultQueue(filepath.Join(w.dir, "recovery-journal"), w.account,
		w.p.state.Applied.RootID, id)
	if e != nil {
		return "", e
	}
	w.vault = q
	w.vaultID = id
	return id, nil
}
