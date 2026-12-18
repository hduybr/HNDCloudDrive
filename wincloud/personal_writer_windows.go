//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

// personalWriter runs the same proven C: snapshot -> reserved Google ID ->
// conditional cloud apply -> CFAPI in-sync acknowledgement as the isolated
// writable X: engine. No per-file dialogs. It is bound to one actual MyDrive
// root and account, not a user-selected local path.
type personalWriter struct {
	p            *dynamicProjection
	q            *projectionQueue
	c            *drive.Client
	store        *auth.WindowsStore
	dir, account string
	scope        *drive.MutationScope
	vault        *VaultQueue
	vaultID      string
	localWake    chan struct{} // buffered CFAPI close wake, never blocks the callback
}

func newPersonalWriter(p *dynamicProjection, c *drive.Client, s *auth.WindowsStore,
	dir, account string) (*personalWriter, error) {
	if p == nil || p.fs == nil || p.state.Account != account || p.state.Applied.RootID == "" ||
		filepath.Base(p.fs.path) != "My Drive (Read Only)" || !p.fs.provider.denyChanges.Load() {
		return nil, errors.New("personal writer is not attached to its verified Google Cloud Files root")
	}
	if id, e := rootIdentity(p.fs.path); e != nil || id != p.state.LocalRoot {
		return nil, errors.New("personal writer local root changed")
	}
	q, e := p.queue()
	if e != nil {
		return nil, e
	}
	w := &personalWriter{p: p, q: q, c: c, store: s, dir: dir, account: account, localWake: make(chan struct{}, 1)}
	p.largeStore = s // encrypted resumable session for safe large new files
	p.reserveCheckpoint = func(scope *drive.MutationScope) error {
		return savePersonalWriter(dir, s, account, p.state.Applied.RootID, scope)
	}
	return w, nil
}
func (w *personalWriter) connect(ctx context.Context, index drive.NamespaceIndex) error {
	if w.scope != nil {
		if e := w.scope.IncludePersonalIndex(index); e != nil {
			return e
		}
		return w.scope.Verify(ctx)
	}
	durable, e := loadPersonalWriter(w.dir, w.store, w.account, index.RootID)
	if e != nil {
		return e
	}
	scope, e := drive.NewPersonalMutationScope(ctx, w.c, w.account, index, durable)
	if e != nil {
		return e
	}
	if e = scope.Verify(ctx); e != nil {
		return e
	}
	w.scope = scope
	return nil
}
func (w *personalWriter) protect() (pending, conflicts int, err error) {
	jobs, e := w.q.pending()
	if e != nil {
		return 0, 0, e
	}
	protected := map[string]bool{}
	mark := func(id string) {
		for id != "" && id != w.p.state.Applied.RootID && !protected[id] {
			protected[id] = true
			n, ok := w.p.state.Applied.Nodes[id]
			if !ok {
				break
			}
			id = n.Parent
		}
	}
	for _, j := range jobs {
		m := j.Intent.Mutation
		mark(m.ID)
		mark(m.Parent)
		mark(m.Before.File.ID)
		mark(m.Before.Parent)
		if j.Intent.HoldReason == "conflict" {
			conflicts++
		}
	}
	if w.vault != nil {
		records, vaultErr := w.vault.Pending()
		if vaultErr != nil {
			return 0, 0, vaultErr
		}
		for _, r := range records {
			if r.State == "restored" || r.State == "cancelled" {
				continue
			}
			mark(r.Before.File.ID)
			mark(r.Before.Parent)
			if r.State == "conflict" {
				conflicts++
			}
		}
	}
	w.p.protected = protected
	return len(jobs), conflicts, nil
}

// SyncOneCycle always captures immutable C: snapshots before network. If
// offline, Stage still succeeds and the worker returns without cloud I/O.
// Remote modifications never overwrite a queued local file or conflict.
func (w *personalWriter) SyncOneCycle(ctx context.Context, index drive.NamespaceIndex, online bool) (QueueCycleReport, error) {
	var out QueueCycleReport
	n, e := w.q.capture()
	out.Captured = n
	if e != nil {
		return out, e
	}
	out.Pending, out.Conflicts, e = w.protect()
	if e != nil {
		return out, e
	}
	if !online || out.Pending == 0 {
		return out, nil
	}
	if e = w.connect(ctx, index); e != nil {
		return out, e
	}
	drain, e := w.q.drain(ctx, w.scope)
	out.Applied = drain.Applied
	out.Conflicts += drain.Conflicts
	out.Deferred += drain.Deferred
	if e != nil {
		return out, e
	}
	out.Pending, out.Conflicts, e = w.protect()
	return out, e
}
func (w *personalWriter) HasPendingFile(path string) bool {
	jobs, e := w.q.pending()
	if e != nil {
		return false
	}
	for _, j := range jobs {
		if strings.EqualFold(j.Intent.Relative, path) {
			return true
		}
	}
	return false
}
