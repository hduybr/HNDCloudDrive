//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
)

// VaultRecord is the durable C: preimage for an Explorer Delete. It contains
// Google IDs and the last acknowledged version, but NEVER OAuth credentials
// or file contents; already-hydrated bytes remain in the separate C: cache.
//
// Missing network never discards this record. A remote edit results in a
// conflict state, never in an unguarded overwrite or permanent cloud delete.
type VaultRecord struct {
	Schema        int                 `json:"schema"`
	TransactionID string              `json:"transaction_id"`
	Account       string              `json:"account"`
	RootID        string              `json:"root_id"`
	VaultID       string              `json:"vault_id"`
	Before        drive.NamespaceNode `json:"before"`
	After         drive.NamespaceNode `json:"after"`
	State         string              `json:"state"`
	CreatedAt     string              `json:"created_at"`
}

type VaultQueue struct {
	dir, account, root, vault string
	mu                        sync.Mutex
	worker                    sync.Mutex
}

const vaultMaxRecords = 4096

func OpenVaultQueue(dir, account, rootID, vaultID string) (*VaultQueue, error) {
	if !vaultSafeID(account) || !vaultSafeID(rootID) || !vaultSafeID(vaultID) ||
		account == rootID || rootID == vaultID || dir == "" || !filepath.IsAbs(dir) {
		return nil, errors.New("invalid account-bound recovery queue")
	}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	if e := privateDir(dir); e != nil {
		return nil, e
	}
	return &VaultQueue{dir: dir, account: account, root: rootID, vault: vaultID}, nil
}
func vaultSafeID(s string) bool {
	if s == "" || len(s) > 512 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func (q *VaultQueue) validate(r VaultRecord) error {
	b := r.Before
	if r.Schema != 1 || !vaultSafeID(r.TransactionID) ||
		r.Account != q.account || r.RootID != q.root || r.VaultID != q.vault ||
		!vaultSafeID(b.File.ID) || !vaultSafeID(b.Parent) ||
		b.File.ID == q.root || b.File.ID == q.vault ||
		b.Parent == q.vault || b.File.Version == "" ||
		b.File.Name == "" || strings.ContainsAny(b.File.Name, "\\/\x00") ||
		b.File.Trashed || b.File.MimeType == "" ||
		r.CreatedAt == "" {
		return errors.New("invalid or cross-account recovery intent")
	}
	switch r.State {
	case "pending", "conflict", "cancelled":
		if r.After.File.ID != "" {
			return errors.New("pending vault receipt cannot claim an acknowledged move")
		}
	case "moved", "restored":
		if r.After.File.ID != b.File.ID || r.After.File.Name != b.File.Name ||
			r.After.File.MimeType != b.File.MimeType || r.After.File.Trashed {
			return errors.New("recovery receipt changed the original cloud identity")
		}
		if r.State == "moved" && r.After.Parent != q.vault {
			return errors.New("recovery receipt does not point to vault")
		}
		if r.State == "restored" && r.After.Parent != b.Parent {
			return errors.New("recovery receipt does not point to original parent")
		}
	default:
		return errors.New("invalid recovery queue state")
	}
	return nil
}
func (q *VaultQueue) recordFile(id string) string { return filepath.Join(q.dir, id+".json") }

func (q *VaultQueue) Stage(before drive.NamespaceNode) (VaultRecord, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	records, e := q.pendingLocked()
	if e != nil {
		return VaultRecord{}, e
	}
	if len(records) >= vaultMaxRecords {
		return VaultRecord{}, errors.New("recovery queue full; do not delete locally")
	}
	for _, r := range records {
		if r.Before.File.ID == before.File.ID && r.State != "restored" && r.State != "cancelled" {
			return VaultRecord{}, errors.New("cloud file already queued for recovery")
		}
	}
	var entropy [16]byte
	if _, e = rand.Read(entropy[:]); e != nil {
		return VaultRecord{}, e
	}
	record := VaultRecord{Schema: 1, TransactionID: fmt.Sprintf("%020d-%s", time.Now().UnixNano(), hex.EncodeToString(entropy[:])),
		Account: q.account, RootID: q.root, VaultID: q.vault, Before: before, State: "pending", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	if e = q.validate(record); e != nil {
		return VaultRecord{}, e
	}
	b, e := json.Marshal(record)
	if e != nil {
		return VaultRecord{}, e
	}
	if len(b) > 64<<10 {
		return VaultRecord{}, errors.New("recovery record too large")
	}
	f, e := os.OpenFile(q.recordFile(record.TransactionID), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return VaultRecord{}, e
	}
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	} // committed on C: before Explorer delete is approved
	e = errors.Join(e, f.Close())
	if e != nil {
		return VaultRecord{}, e
	}
	return record, nil
}
func (q *VaultQueue) pendingLocked() ([]VaultRecord, error) {
	entries, e := os.ReadDir(q.dir)
	if e != nil {
		return nil, e
	}
	if len(entries) > vaultMaxRecords+50 {
		return nil, errors.New("recovery queue unexpectedly large")
	}
	records := make([]VaultRecord, 0)
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".pending-") {
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".json") {
			return nil, errors.New("unexpected file in recovery queue")
		}
		info, e := entry.Info()
		if e != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 64<<10 {
			return nil, errors.New("invalid local recovery manifest")
		}
		b, e := os.ReadFile(filepath.Join(q.dir, entry.Name()))
		if e != nil {
			return nil, e
		}
		var rec VaultRecord
		if e = json.Unmarshal(b, &rec); e != nil {
			return nil, e
		}
		if rec.TransactionID+".json" != entry.Name() {
			return nil, errors.New("tampered recovery manifest name")
		}
		if e = q.validate(rec); e != nil {
			return nil, e
		}
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].TransactionID < records[j].TransactionID })
	return records, nil
}
func (q *VaultQueue) Pending() ([]VaultRecord, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.pendingLocked()
}
func (q *VaultQueue) saveLocked(r VaultRecord) error {
	if e := q.validate(r); e != nil {
		return e
	}
	b, e := json.Marshal(r)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(q.dir, ".pending-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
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
	dst, e := windows.UTF16PtrFromString(q.recordFile(r.TransactionID))
	if e != nil {
		return e
	}
	return windows.MoveFileEx(src, dst, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

// FlushOne is called by a *background worker*, never from a CFAPI callback.
// The callback may approve removal only after Stage succeeded and C: fsync
// completed. Cloud v2 conditional ETag checks happen separately here.
// On network outage, timeout or content conflict the journal stays intact.
func (q *VaultQueue) FlushOne(ctx context.Context, scope *drive.MutationScope) (bool, error) {
	return q.flushOne(ctx, scope, false, "")
}

// FlushTransactionPersonal prevents a multi-delete race: the personal worker
// must never check local removal of receipt B then accidentally move receipt A
// simply because A sorts first in the persistent C: journal.
func (q *VaultQueue) FlushTransactionPersonal(ctx context.Context, scope *drive.MutationScope, transactionID string) (bool, error) {
	if !vaultSafeID(transactionID) {
		return false, errors.New("invalid personal Google recovery transaction")
	}
	return q.flushOne(ctx, scope, true, transactionID)
}
func (q *VaultQueue) flushOne(ctx context.Context, scope *drive.MutationScope, emptyFolderOnly bool, transactionID string) (bool, error) {
	q.worker.Lock()
	defer q.worker.Unlock()
	q.mu.Lock()
	records, e := q.pendingLocked()
	q.mu.Unlock()
	if e != nil {
		return false, e
	}
	for _, r := range records {
		if r.State != "pending" || (transactionID != "" && r.TransactionID != transactionID) {
			continue
		}
		if scope == nil || scope.Root.ID != q.root {
			return false, errors.New("recovery worker scope changed")
		}
		var after drive.NamespaceNode
		var e error
		if emptyFolderOnly && r.Before.File.MimeType == drive.FolderMime {
			after, e = scope.MoveEmptyFolderToRecovery(ctx, r.Before, r.VaultID)
		} else {
			after, e = scope.MoveToRecovery(ctx, r.Before, r.VaultID)
		}
		if e != nil {
			if errors.Is(e, journal.ErrConflict) {
				q.mu.Lock()
				r.State = "conflict"
				saveErr := q.saveLocked(r)
				q.mu.Unlock()
				return false, errors.Join(e, saveErr)
			}
			return false, e
		}
		q.mu.Lock()
		r.State = "moved"
		r.After = after
		e = q.saveLocked(r)
		q.mu.Unlock()
		return e == nil, e
	}
	return false, nil
}

// CancelPendingExact records a verified Windows Delete cancellation without
// calling Google. The sole caller must already have confirmed the enrolled
// original still exists after the grace period. A separate independent
// subsequent Delete can then create a new durable C: intent for the same ID.
func (q *VaultQueue) CancelPendingExact(transactionID string, before drive.NamespaceNode) error {
	if !vaultSafeID(transactionID) {
		return errors.New("invalid cancelled recovery identity")
	}
	q.worker.Lock()
	defer q.worker.Unlock()
	q.mu.Lock()
	defer q.mu.Unlock()
	records, err := q.pendingLocked()
	if err != nil {
		return err
	}
	for _, r := range records {
		if r.TransactionID != transactionID {
			continue
		}
		if r.State != "pending" ||
			r.Before.File.ID != before.File.ID ||
			r.Before.Parent != before.Parent ||
			r.Before.LocalName != before.LocalName ||
			r.Before.File.Name != before.File.Name ||
			r.Before.File.MimeType != before.File.MimeType ||
			r.Before.File.Version != before.File.Version ||
			r.Before.File.SHA256 != before.File.SHA256 ||
			(r.Before.File.Size == nil) != (before.File.Size == nil) {
			return journal.ErrConflict
		}
		if r.Before.File.Size != nil && *r.Before.File.Size != *before.File.Size {
			return journal.ErrConflict
		}
		r.State = "cancelled" // After remains empty: no cloud operation occurred.
		return q.saveLocked(r)
	}
	return os.ErrNotExist
}

func (q *VaultQueue) Restore(ctx context.Context, scope *drive.MutationScope, transactionID string) (VaultRecord, error) {
	q.worker.Lock()
	defer q.worker.Unlock()
	q.mu.Lock()
	records, e := q.pendingLocked()
	q.mu.Unlock()
	if e != nil {
		return VaultRecord{}, e
	}
	if scope == nil || scope.Root.ID != q.root {
		return VaultRecord{}, errors.New("recovery restore scope changed")
	}
	for _, r := range records {
		if r.TransactionID != transactionID {
			continue
		}
		if r.State != "moved" {
			return VaultRecord{}, errors.New("recovery is not yet confirmed in cloud vault")
		}
		after, e := scope.RestoreFromRecovery(ctx, r.Before, r.After, r.VaultID)
		if e != nil {
			return VaultRecord{}, e
		}
		q.mu.Lock()
		r.State = "restored"
		r.After = after
		e = q.saveLocked(r)
		q.mu.Unlock()
		return r, e
	}
	return VaultRecord{}, os.ErrNotExist
}
