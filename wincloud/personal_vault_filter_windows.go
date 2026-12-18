//go:build windows && amd64

package wincloud

import (
	"errors"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
	"path/filepath"
)

// Account-bound C: recovery records control only what Explorer displays.
// The raw Google catalog and its change cursor are never rewritten here.
func visiblePersonalForAccount(dir string, s *auth.WindowsStore, account string,
	raw drive.NamespaceIndex) (drive.NamespaceIndex, string, error) {
	id, e := readPersonalVault(dir, s, account, raw.RootID)
	if e != nil {
		return raw, "", e
	}
	if id == "" {
		return raw, "", nil
	}
	q, e := OpenVaultQueue(filepath.Join(dir, "recovery-journal"), account, raw.RootID, id)
	if e != nil {
		return raw, "", e
	}
	receipts, e := q.Pending()
	if e != nil {
		return raw, "", e
	}
	visible, e := visiblePersonalGoogleIndex(raw, id, receipts)
	return visible, id, e
}

// Raw Google change tokens/catalog are always kept intact. Only the Windows
// CFAPI projection omits the private recovery folder and every child in it;
// otherwise a user's deleted file could reappear under Z:\Recovery.
// A locally-deleted ID with a durable pending/conflict/moved intent also
// stays invisible during Drive's eventual change-feed propagation.
func visiblePersonalGoogleIndex(raw drive.NamespaceIndex, vaultID string,
	receipts []VaultRecord) (drive.NamespaceIndex, error) {
	if e := raw.Validate(drive.DefaultNamespaceLimits()); e != nil {
		return raw, e
	}
	if vaultID == "" {
		return raw, nil
	}
	if vaultID == raw.RootID || !vaultSafeID(vaultID) {
		return raw, errors.New("invalid account-bound recovery projection")
	}
	hidden := map[string]bool{vaultID: true}
	for _, r := range receipts {
		if r.VaultID != vaultID || r.RootID != raw.RootID {
			return raw, errors.New("cross-root recovery manifest in projection")
		}
		if r.State != "restored" && r.State != "cancelled" {
			hidden[r.Before.File.ID] = true
		}
	}
	// Parent-first propagation independent of Google listing order.
	changed := true
	for changed {
		changed = false
		for id, n := range raw.Nodes {
			if !hidden[id] && hidden[n.Parent] {
				hidden[id] = true
				changed = true
			}
		}
	}
	result := raw
	result.Nodes = make(map[string]drive.NamespaceNode, len(raw.Nodes))
	for id, n := range raw.Nodes {
		if !hidden[id] {
			result.Nodes[id] = n
		}
	}
	result.Departed = make(map[string]drive.NamespaceNode, len(raw.Departed))
	for id, n := range raw.Departed {
		if !hidden[id] {
			result.Departed[id] = n
		}
	}
	if e := result.Validate(drive.DefaultNamespaceLimits()); e != nil {
		return raw, e
	}
	return result, nil
}
