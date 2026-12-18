//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"os"
	"time"

	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
)

// syncPersonalDeletes is a quiet, bounded worker. The CFAPI callback has
// already fsynced a C: intent before Explorer returned from Delete. Here we
// check that Windows actually removed the intended ID, use a conditional
// Google metadata-only move to Recovery, and finalize the local catalog.
//
// No permanent deletion is possible; the Google original survives under
// its same immutable file ID. Crash between remote ACK and local commit is
// resolved by the persistent C: journal on the next cycle.
const cancelledDeleteGrace = 30 * time.Second

// A Delete may have reached the CFAPI callback and been journalled before
// Windows subsequently cancelled the operation. Do not hide or hold an intact
// original forever. A quiet *local-only* cancellation requires the exact
// same enrolled identity, valid directory ancestors and a grace interval.
// Any uncertainty leaves the original receipt pending and Google untouched.
func (w *personalWriter) maybeCancelIntactDelete(rec VaultRecord, before drive.NamespaceNode) (bool, error) {
	if rec.State != "pending" || w == nil || w.p == nil || w.vault == nil {
		return false, nil
	}
	created, err := time.Parse(time.RFC3339Nano, rec.CreatedAt)
	if err != nil {
		return false, err
	}
	if time.Since(created) < cancelledDeleteGrace {
		return false, nil
	}
	if err := w.p.parents(w.p.state.Applied, before.Parent); err != nil {
		return false, nil
	}
	full, err := projectionPath(w.p.fs.path, w.p.state.Applied, before.File.ID)
	if err != nil {
		return false, nil
	}
	exists, err := pathExists(full)
	if err != nil || !exists {
		return false, err
	}
	if _, err = w.p.inspect(full, before, false); err != nil {
		return false, nil
	}
	if err = w.vault.CancelPendingExact(rec.TransactionID, before); err != nil {
		return false, err
	}
	return true, nil
}

func (w *personalWriter) syncPersonalDeletes(ctx context.Context) (int, error) {
	if w.vault == nil || w.scope == nil {
		return 0, nil
	}
	if e := w.scope.Verify(ctx); e != nil {
		return 0, e
	}
	moved := 0
	records, e := w.vault.Pending()
	if e != nil {
		return 0, e
	}
	for _, rec := range records {
		if rec.State != "pending" {
			continue
		}
		before := w.p.state.Applied.Nodes[rec.Before.File.ID]
		if before.File.ID != rec.Before.File.ID || before.Parent != rec.Before.Parent ||
			before.File.SHA256 != rec.Before.File.SHA256 {
			return moved, journal.ErrConflict
		}
		// CFAPI sent an explicit DELETE notification that was already
		// committed to C:, not a guessed deletion from a missing path.
		// If Windows cancelled the Delete, its original path still exists
		// and the Google original must stay in place. No global scan of
		// unrelated files is needed; it can defer valid user Deletes.
		if _, e = w.p.missingDeletionPath(before); e != nil {
			if errors.Is(e, errProjectionDeferred) {
				if _, cancelErr := w.maybeCancelIntactDelete(rec, before); cancelErr != nil {
					return moved, cancelErr
				}
				continue
			}
			return moved, e
		}
		advanced, e := w.vault.FlushTransactionPersonal(ctx, w.scope, rec.TransactionID)
		if e != nil {
			return moved, e
		}
		if advanced {
			moved++
		}
		break // at most one network mutation per routine worker cycle
	}
	// Persist the local namespace acknowledgement after the cloud journal
	// confirms a move. This is metadata-only; never invoke os.Remove here.
	records, e = w.vault.Pending()
	if e != nil {
		return moved, e
	}
	for _, rec := range records {
		if rec.State != "moved" {
			continue
		}
		node, known := w.p.state.Applied.Nodes[rec.Before.File.ID]
		if !known {
			continue
		} // already removed before previous crash
		if node.Parent != rec.Before.Parent || node.File.SHA256 != rec.Before.File.SHA256 ||
			node.File.ID != rec.Before.File.ID || node.LocalName != rec.Before.LocalName {
			return moved, journal.ErrConflict
		}
		path, e := projectionPath(w.p.fs.path, w.p.state.Applied, node.File.ID)
		if e != nil {
			return moved, e
		}
		exists, e := pathExists(path)
		if e != nil {
			return moved, e
		}
		if exists {
			// The user may have restored the local file before the
			// asynchronous cloud move was acknowledged (Ctrl+Z). If the
			// exact Cloud Files identity survived, undo the cloud move.
			if _, e = w.p.inspect(path, node, true); e != nil {
				return moved, errors.Join(e, journal.ErrConflict)
			}
			if _, e = w.vault.Restore(ctx, w.scope, rec.TransactionID); e != nil {
				return moved, e
			}
			continue
		}
		// The C: record originated in the exact CFAPI Delete callback,
		// and Google has now confirmed a move of that same ID into vault.
		// Finalize the missing NTFS path immediately; do not make this
		// dependent on opening every unrelated file in the user's drive.
		next := copyProjection(w.p.state.Applied)
		delete(next.Nodes, node.File.ID)
		if e = next.Validate(drive.DefaultNamespaceLimits()); e != nil {
			return moved, e
		}
		state := w.p.state
		state.Applied = next
		if e = w.p.save(state); e != nil {
			return moved, e
		}
		w.p.fs.provider.mu.Lock()
		delete(w.p.fs.provider.byID, node.File.ID)
		delete(w.p.fs.provider.blocked, node.File.ID)
		w.p.fs.provider.mu.Unlock()
	}
	return moved, nil
}

// PendingPersonalVaultInfo returns only private journal state to the viewer;
// no filenames or activity telemetry leave the current Windows user.
func (w *personalWriter) PendingPersonalVaultInfo() ([]VaultRecord, error) {
	if w.vault == nil {
		return nil, nil
	}
	return w.vault.Pending()
}

var _ = os.ErrNotExist
