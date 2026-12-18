//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type AtomicSaveReport struct {
	TestFolder, Workspace                                                      string
	OriginalCreated, SameIDUpdated, OfflineRecovered, ConflictRetained, NoEcho bool
}

// A disposable enrolled root emulates an Office-style save: write a new
// regular file, close it, then replace a pre-existing hydrated placeholder.
// All remote mutations are confined to a newly generated Google test folder.
func CheckAtomicSave(ctx context.Context, c *drive.Client, store *auth.WindowsStore) (out AtomicSaveReport, err error) {
	if err = workerAccount(ctx, c, store); err != nil {
		return
	}
	account, err := c.AccountID(ctx)
	if err != nil {
		return
	}
	scope, err := drive.NewMutationScope(ctx, c)
	if err != nil {
		return
	}
	out.TestFolder = scope.Root.Name
	index, err := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return
	}
	dir, err := os.MkdirTemp("", "hnd-atomic-save-")
	if err != nil {
		return
	}
	out.Workspace = dir
	p, err := openProjection(dir, account, index, c, true)
	if err != nil {
		return
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	p.reserveCheckpoint = func(s *drive.MutationScope) error { return saveQueueEnrollment(dir, store, account, s) }

	originalBody := "original file content"
	localPath := filepath.Join(p.fs.path, "Document.docx")
	if err = os.WriteFile(localPath, []byte(originalBody), 0600); err != nil {
		return
	}
	created, err := p.captureLocal()
	if err != nil || !created {
		return out, errors.Join(err, errors.New("initial document not captured"))
	}
	baseline, err := p.applyLocal(ctx, scope, true)
	if err != nil {
		return
	}
	out.OriginalCreated = true

	// Replacements are never allowed to replace an original cloud ID by an
	// unverified create. An immutable snapshot must be committed first.
	replace := func(body string) error {
		tmp := filepath.Join(p.fs.path, "Document.docx.newtmp")
		f, e := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		if _, e = f.WriteString(body); e == nil {
			e = f.Sync()
		}
		e = errors.Join(e, f.Close())
		if e != nil {
			return e
		}
		if e = os.Remove(localPath); e != nil {
			return e
		}
		if e = os.Rename(tmp, localPath); e != nil {
			return e
		}
		// The scheduler's stability window prevents a write still in flight
		// from being uploaded as a finished editor document.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1350 * time.Millisecond):
			return nil
		}
	}
	updatedBody := "new document content saved by Office-style atomic rename"
	if err = replace(updatedBody); err != nil {
		return
	}
	q, e := p.queue()
	if e != nil {
		return out, e
	}
	captured, e := q.capture()
	if e != nil || captured != 1 {
		return out, errors.Join(e, errors.New("replaced file not captured as update"))
	}
	jobs, e := q.pending()
	if e != nil || len(jobs) != 1 {
		return out, errors.Join(e, errors.New("one atomic update expected"))
	}
	pending := jobs[0].Intent
	if pending.Mutation.Kind != "update" || pending.Mutation.ID != baseline.File.ID ||
		pending.Mutation.Before.File.ID != baseline.File.ID || pending.Mutation.SHA256 != namespaceHash(updatedBody) {
		return out, fmt.Errorf("atomic replacement lost remote identity: kind=%s", pending.Mutation.Kind)
	}
	var updated drive.NamespaceNode
	e = q.withPath(jobs[0].Path, func() error { var callErr error; updated, callErr = p.applyLocal(ctx, scope, true); return callErr })
	if e != nil {
		return out, e
	}
	out.SameIDUpdated = updated.File.ID == baseline.File.ID && updated.File.SHA256 == namespaceHash(updatedBody)
	if !out.SameIDUpdated {
		return out, errors.New("atomic save created duplicate Drive file")
	}
	unchanged, e := q.capture()
	if e != nil || unchanged != 0 {
		return out, errors.Join(e, errors.New("atomic save generated upload echo"))
	}
	out.NoEcho = true

	// Stage another local snapshot; meanwhile a separate Google edit lands.
	// Conditional writers MUST reject stale updates and retain both copies.
	conflictLocal := "local draft preserved after competing cloud edit"
	conflictCloud := "independent remote revision"
	if err = replace(conflictLocal); err != nil {
		return
	}
	captured, e = q.capture()
	if e != nil || captured != 1 {
		return out, errors.Join(e, errors.New("conflicting local snapshot not captured"))
	}
	_, e = scope.Apply(ctx, drive.NamespaceMutation{Kind: "update", ID: baseline.File.ID,
		Parent: updated.Parent, Name: updated.File.Name, Before: updated,
		Size: int64(len(conflictCloud)), SHA256: namespaceHash(conflictCloud)}, []byte(conflictCloud))
	if e != nil {
		return out, e
	}
	cycle, e := q.drain(ctx, scope)
	if e != nil || cycle.Conflicts != 1 || cycle.Pending != 1 {
		return out, errors.Join(e, errors.New("stale atomic save was not retained as a queue conflict"))
	}
	jobs, e = q.pending()
	if e != nil || len(jobs) != 1 || jobs[0].Intent.HoldReason != "conflict" {
		return out, errors.New("atomic conflict evidence not held")
	}
	evidence := jobs[0].Intent
	disk, e := os.ReadFile(localPath)
	if e != nil || string(disk) != conflictLocal || string(evidence.Data) != conflictLocal {
		return out, errors.Join(e, errors.New("offline draft lost during conflict"))
	}
	out.ConflictRetained = true
	if e = p.fs.Disconnect(); e != nil {
		return out, e
	}
	next, e := openProjection(dir, account, index, c, false)
	if e != nil {
		return out, e
	}
	p = next
	p.fs.SetOffline(true)
	disk, e = os.ReadFile(localPath)
	if e != nil || string(disk) != conflictLocal {
		return out, errors.Join(e, errors.New("atomic replacement lost on offline reopen"))
	}
	out.OfflineRecovered = true
	return
}
