//go:build windows

package workspaceproduct

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
)

const indexedFactoryMark = "index-factory.dpapi"

type indexedNativeMode struct {
	Anchor                           gdrive.Binding
	RemoteKey, RegistryKey, IndexKey string
	AllowEnrollment                  bool
}

// Pin role and authorization before anyone can reinterpret a legacy registry
// as indexed or promote a secondary device to a concurrent enrolling owner.
func checkNativeIndexMode(n NativeWorkspace, anchor gdrive.Binding, lease NTFSLease, local NTFSRegistry) error {
	dir, key, unlock, e := workspace.LockGuardedNTFSDirectory(n.RemoteDir)
	if e != nil {
		return ErrScope
	}
	defer unlock()
	if key != n.RemoteKey {
		return ErrScope
	}
	path := filepath.Join(dir, indexedFactoryMark)
	if n.RemoteIndex == nil {
		if n.AllowIndexedEnrollment {
			return ErrScope
		}
		if _, e := os.Lstat(path); errors.Is(e, os.ErrNotExist) {
			return nil
		}
		return ErrScope // never silently downgrade an indexed workspace
	}
	if n.RemoteIndex.Binding() != anchor {
		return ErrScope
	}
	release, e := lease.Acquire(context.Background())
	if e != nil {
		return e
	}
	defer release()
	target := nativeIndexIdentity(n, anchor)
	var current indexedNativeMode
	if e = readDesktopSeal(path, n.RemoteKey, &current); e == nil {
		if current != target {
			return ErrScope
		}
		return nil
	} else if !os.IsNotExist(e) {
		return ErrScope
	}
	if docs, e := local.List(context.Background()); e != nil || len(docs) != 0 {
		return ErrInventory
	}
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	rows, e := f.Readdirnames(1)
	e = errors.Join(e, f.Close())
	if !errors.Is(e, io.EOF) || len(rows) != 0 {
		return ErrInventory
	}
	return writeDesktopSeal(path, n.RemoteKey, target)
}

func nativeIndexIdentity(n NativeWorkspace, b gdrive.Binding) indexedNativeMode {
	return indexedNativeMode{Anchor: b, RemoteKey: n.RemoteKey, RegistryKey: n.RegistryKey, IndexKey: n.RemoteIndex.StorageKey(), AllowEnrollment: n.AllowIndexedEnrollment}
}

type indexedNativeRegistry struct {
	Native NativeWorkspace
	Anchor gdrive.Binding
	Local  NTFSRegistry
	known  map[string]gdrive.IndexedDocument
	origin map[string]Document
}

func (r *indexedNativeRegistry) List(ctx context.Context) ([]Document, error) {
	r.known, r.origin = nil, nil // A failed refresh never leaves a usable stale view.
	dir, key, unlock, e := workspace.LockGuardedNTFSDirectory(r.Native.RemoteDir)
	if e != nil {
		return nil, e
	}
	defer unlock()
	var mode indexedNativeMode
	if key != r.Native.RemoteKey || readDesktopSeal(filepath.Join(dir, indexedFactoryMark), key, &mode) != nil ||
		mode != nativeIndexIdentity(r.Native, r.Anchor) {
		return nil, ErrScope
	}
	if _, e = r.Native.Anchor.LoadCatalog(); e != nil {
		return nil, e
	}
	local, e := r.Local.List(ctx)
	if e != nil {
		return nil, e
	}
	if !r.Native.AllowIndexedEnrollment && len(local) > 0 {
		return nil, ErrInventory
	}
	remote, e := r.Native.RemoteIndex.Refresh(ctx, r.Native.Source)
	if e != nil {
		return nil, e
	}
	known := make(map[string]gdrive.IndexedDocument, len(remote))
	origin := make(map[string]Document, len(local))
	mapped := make(map[string]Document, len(local)+len(remote))
	for _, d := range local {
		mapped[d.Key] = d
		origin[d.Key] = d
	}
	for _, d := range remote {
		b, e := DocumentForName(d.Name)
		if e != nil || b.Key != d.Folder.Document.Scope.Document || d.Folder.Anchor != r.Anchor {
			return nil, ErrInventory
		}
		if cur, ok := mapped[b.Key]; ok && cur != b {
			return nil, ErrInventory
		}
		mapped[b.Key] = b
		known[b.Key] = d
	}
	if len(mapped) > MaxDocuments {
		return nil, ErrLimit
	}
	r.known, r.origin = known, origin
	out := make([]Document, 0, len(mapped))
	for _, d := range mapped {
		out = append(out, d)
	}
	return out, nil
}

func (r *indexedNativeRegistry) Bind(ctx context.Context, d Document) error {
	if !r.Native.AllowIndexedEnrollment || r.origin == nil || r.known == nil {
		return ErrScope
	}
	if _, present := r.known[d.Key]; present {
		return ErrInventory
	}
	if e := r.Local.Bind(ctx, d); e != nil {
		return e
	}
	r.origin[d.Key] = d
	return nil
}

func (r *indexedNativeRegistry) open(ctx context.Context, d Document) (*gdrive.SealedDocument, bool, error) {
	visible, present := r.known[d.Key]
	var discovered *gdrive.IndexedDocument
	if present {
		discovered = &visible
	}
	orig := r.Native.AllowIndexedEnrollment && r.origin[d.Key] == d
	p, maySeed, e := gdrive.OpenIndexedSealedDocument(ctx, r.Native.Source, r.Native.RemoteDir, r.Anchor, d.Name, discovered, orig)
	if e != nil {
		return nil, false, e
	}
	if !present {
		// New folder acknowledgments don't authorize a revision until this
		// installation's protected index also durably records the exact ID.
		if _, e = r.List(ctx); e != nil {
			return nil, false, e
		}
		if b, ok := r.known[d.Key]; !ok || b.Folder.Document != p.Binding() {
			return nil, false, ErrInventory
		}
	}
	return p, maySeed, nil
}
