//go:build windows

package workspace

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Apply materializes a verified pull into the enrolled file name only. It
// never uses a replace flag: preserve the exact locked previous inode first,
// then publish the stage into an absent name. If an editor creates a file in
// that gap, keep editor bytes and both generated copies, and hold for review.
func (d *ProductDocument) Apply(ctx context.Context, decision Decision, body io.Reader) error {
	return d.withState(ctx, func(o productOpen, doc *guardedDir, l *ReceiptLedger) error {
		if body == nil || !validGuardedDecision(l, decision) {
			return ErrProductLocal
		}
		if _, e := productPending(doc); !os.IsNotExist(e) {
			return errProductIntent
		}
		cur, count, e := productCurrent(l)
		if e != nil {
			return e
		}
		if count >= MaxRevisions {
			return ErrCapacity
		}
		if cur.ID != decision.ExpectedApplied || cur.Content != decision.Expected || cur.ID == decision.Head.ID {
			return ErrProductLocal
		}
		if e = d.p.reserveRecovery(o, decision.Expected.Size+decision.Head.Content.Size); e != nil {
			return e
		}
		name, stage, e := stageGuarded(ctx, guardedOpen{state: doc}, body, decision.Head.Content)
		if e != nil {
			return e
		}
		keep := false
		defer func() {
			if !keep {
				_ = os.Remove(filepath.Join(doc.path, name))
			}
		}()
		x := guardedIntent{Before: cur.ID, Decision: decision, Stage: name, Staged: stage}
		target := filepath.Join(o.work.path, d.claim.Name)
		f, id, e := openGuardedFile(target, true)
		if decision.RequireAbsent {
			if e == nil {
				_ = f.Close()
			}
			if !os.IsNotExist(e) {
				return ErrProductLocal
			}
		} else {
			if e != nil {
				return e
			}
			e = productReadExact(ctx, f, decision.Expected)
			_ = f.Close()
			if e != nil {
				return e
			}
			x.Original = id
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		keep = true // keep a stage whose durable intent result might be ambiguous
		if e = writeGuardedRecord(filepath.Join(doc.path, "pending.json"), x); e != nil {
			return e
		}
		if e = d.stopAt("intent"); e != nil {
			return e
		}
		return d.finish(ctx, o, doc, l, x)
	})
}

// Resume reconciles the exact previously prepared pull without a provider
// request. A missing or unrelated replacement, corruption, stale receipt, or
// access failure never grants permission to overwrite or advance state.
func (d *ProductDocument) Resume(ctx context.Context) error {
	return d.withState(ctx, func(o productOpen, doc *guardedDir, l *ReceiptLedger) error {
		x, e := productPending(doc)
		if os.IsNotExist(e) {
			return nil
		}
		if e != nil {
			return e
		}
		return d.finish(ctx, o, doc, l, x)
	})
}

func (d *ProductDocument) stopAt(point string) error {
	if d.stop != nil {
		return d.stop(point)
	}
	return nil
}

func productReadExact(ctx context.Context, f *os.File, want Content) error {
	got, _, e := guardedSnapshot(ctx, f)
	if e != nil {
		return e
	}
	if got != want {
		return ErrProductLocal
	}
	return nil
}

func (d *ProductDocument) finish(ctx context.Context, o productOpen, doc *guardedDir, l *ReceiptLedger, x guardedIntent) error {
	decision := x.Decision
	if !validGuardedDecision(l, decision) || decision.ExpectedApplied != x.Before ||
		!strings.HasPrefix(x.Stage, "stage-") || !strings.HasSuffix(x.Stage, ".tmp") ||
		filepath.Base(x.Stage) != x.Stage || strings.ContainsAny(x.Stage, ":*?") ||
		x.Staged == (guardedFileID{}) || decision.RequireAbsent != (x.Original == (guardedFileID{})) {
		return ErrProductLocal
	}
	deleteMarker := func() error { return os.Remove(filepath.Join(doc.path, "pending.json")) }
	cur, count, e := productCurrent(l)
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if cur == decision.Head {
		return deleteMarker() // work may already have been edited again
	}
	if cur.ID != x.Before || cur.Content != decision.Expected {
		return ErrProductLocal
	}
	if count >= MaxRevisions {
		return ErrCapacity
	}
	target := filepath.Join(o.work.path, d.claim.Name)
	backup := filepath.Join(doc.path, "previous-"+decision.Head.ID+".bak")
	f, targetID, e := openGuardedFile(target, true)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	if f != nil {
		defer f.Close()
	}
	verifyBackup := func() error {
		saved, id, e := openGuardedFile(backup, false)
		if e != nil {
			return e
		}
		defer saved.Close()
		if id != x.Original {
			return ErrProductLocal
		}
		return productReadExact(ctx, saved, decision.Expected)
	}

	inPlace := f
	if f != nil && targetID == x.Staged {
		if !decision.RequireAbsent {
			if e = verifyBackup(); e != nil {
				return e
			}
		}
	} else {
		staged, stagedID, e := openGuardedFile(filepath.Join(doc.path, x.Stage), true)
		if e != nil {
			return e
		}
		defer staged.Close()
		if stagedID != x.Staged {
			return ErrProductLocal
		}
		if e = productReadExact(ctx, staged, decision.Head.Content); e != nil {
			return e
		}
		switch {
		case decision.RequireAbsent:
			if f != nil {
				return ErrProductLocal
			}
		case f == nil:
			if e = verifyBackup(); e != nil {
				return e
			}
		default:
			if targetID != x.Original {
				return ErrProductLocal
			}
			if e = productReadExact(ctx, f, decision.Expected); e != nil {
				return e
			}
			if e = guardedRename(f, backup); e != nil {
				return e
			}
			if e = d.stopAt("displaced"); e != nil {
				return e
			}
		}
		if e = ctx.Err(); e != nil {
			return e
		}
		if e = guardedRename(staged, target); e != nil {
			return e
		}
		inPlace = staged
		if e = d.stopAt("promoted"); e != nil {
			return e
		}
	}
	if e = productReadExact(ctx, inPlace, decision.Head.Content); e != nil {
		return e
	}
	if e = l.ConfirmApply(ctx, x.Before, decision.Head); e != nil {
		return e
	}
	if e = d.stopAt("receipt"); e != nil {
		return e
	}
	return deleteMarker()
}
