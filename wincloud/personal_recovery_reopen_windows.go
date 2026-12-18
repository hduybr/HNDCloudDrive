//go:build windows && amd64

package wincloud

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"hnd/clouddrive/drive"
)

// A user-approved Windows Cloud Files Delete can leave the previous
// projection ledger on disk when power/network drops after NTFS removal.
// Accept a missing enrolled file ONLY when an account/root-bound C: intent
// proves this exact Google ID/name/parent/content was deleted. This is not
// permission to erase or infer deletion from missing filesystem entries.
func missingPersonalFileHasRecoveryReceipt(dir, account, root string, n drive.NamespaceNode) (bool, error) {
	path := filepath.Join(dir, "recovery-journal")
	entries, e := os.ReadDir(path)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if len(entries) > vaultMaxRecords+50 {
		return false, errors.New("unexpected number of private recovery records")
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		b, e := os.ReadFile(filepath.Join(path, entry.Name()))
		if e != nil {
			return false, e
		}
		var candidate VaultRecord
		if e = json.Unmarshal(b, &candidate); e != nil {
			return false, e
		}
		if candidate.Before.File.ID != n.File.ID {
			continue
		}
		if candidate.Account != account || candidate.RootID != root ||
			candidate.State == "restored" ||
			candidate.Before.Parent != n.Parent ||
			candidate.Before.LocalName != n.LocalName ||
			candidate.Before.File.Name != n.File.Name ||
			candidate.Before.File.Version != n.File.Version ||
			candidate.Before.File.MimeType != n.File.MimeType ||
			candidate.Before.File.SHA256 != n.File.SHA256 ||
			!sameOptionalFileSize(candidate.Before.File.Size, n.File.Size) {
			return false, errors.New("missing file differs from durable C: Delete baseline")
		}
		q, e := OpenVaultQueue(path, account, root, candidate.VaultID)
		if e != nil {
			return false, e
		}
		receipts, e := q.Pending()
		if e != nil {
			return false, e
		}
		for _, rec := range receipts {
			if rec.TransactionID == candidate.TransactionID &&
				rec.Before.File.ID == n.File.ID &&
				(rec.State == "pending" || rec.State == "moved" || rec.State == "conflict") {
				return true, nil
			}
		}
		return false, errors.New("unverified C: Delete journal entry")
	}
	return false, nil
}
func sameOptionalFileSize(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}
