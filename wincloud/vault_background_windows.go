//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"time"

	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
)

// FlushGeneratedVaultIfLocallyDeleted verifies a real OS deletion actually
// occurred AFTER the C: manifest was fsynced. CFAPI may approve a delete
// notification that Windows ultimately cancels (open handles, undo, etc.).
// A queued intent alone must never move Google data.
//
// This is deliberately scoped to the generated integration root. General
// My Drive deletion requires a separate, explicit and audited writer
// enrollment; existing personal Z: is not writable through this function.
func FlushGeneratedVaultIfLocallyDeleted(ctx context.Context, p *dynamicProjection,
	scope *drive.MutationScope, q *VaultQueue) (bool, error) {
	if p == nil || p.fs == nil || scope == nil || q == nil ||
		scope.Root.ID != p.state.Applied.RootID ||
		p.state.Account != q.account || q.root != scope.Root.ID ||
		!p.fs.provider.denyChanges.Load() ||
		p.state.Pending != nil || p.state.Incoming != nil {
		return false, errors.New("generated recovery root is not stable/authorized")
	}
	records, e := q.Pending()
	if e != nil {
		return false, e
	}
	for _, record := range records {
		if record.State != "pending" {
			continue
		}
		n, ok := p.state.Applied.Nodes[record.Before.File.ID]
		if !ok || n.Parent != record.Before.Parent ||
			n.File.ID != record.Before.File.ID ||
			n.File.SHA256 != record.Before.File.SHA256 ||
			n.File.Name != record.Before.File.Name ||
			n.LocalName != record.Before.LocalName {
			return false, journal.ErrConflict
		}
		if _, e = p.missingDeletionPath(n); e != nil {
			if errors.Is(e, errProjectionDeferred) {
				return false, nil
			}
			return false, e
		}
		if e = p.noRelocatedIdentity(n.File.ID); e != nil {
			if errors.Is(e, errProjectionDeferred) {
				return false, nil
			}
			return false, e
		}
		return q.FlushOne(ctx, scope)
	}
	return false, nil
}

// RunGeneratedVaultBackground is an app-owned quiet worker. Startup always
// scans durable C: records; it never depends on the foreground UI. Every
// interval it processes at most one validated job. Outages leave the journal
// untouched and are retried without popups. Conflicts stay held on disk.
// Fatal local journal integrity errors abort rather than guessing at cloud
// mutations. The caller controls worker lifetime with the app context.
func RunGeneratedVaultBackground(ctx context.Context, p *dynamicProjection,
	scope *drive.MutationScope, q *VaultQueue, interval time.Duration) error {
	if interval < 100*time.Millisecond || interval > time.Hour {
		return errors.New("invalid silent cloud recovery polling interval")
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return nil
		}
		_, e := FlushGeneratedVaultIfLocallyDeleted(ctx, p, scope, q)
		if e != nil {
			if errors.Is(e, journal.ErrConflict) {
				// Durable conflict receipt is handled separately. Never
				// perform automatic permanent delete or blind overwrite.
			} else if errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
				if ctx.Err() != nil {
					return nil
				}
			} else if errors.Is(e, drive.ErrRemoteChanged) {
				// Hold the source; a separate safe reconciliation is needed.
			} else if records, readErr := q.Pending(); readErr != nil || len(records) > vaultMaxRecords {
				return errors.Join(e, readErr)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
