//go:build windows && amd64

package wincloud

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
)

const deleteSnapshotLimit = 5_000_000

// deletionRecord is a durable, exact-content preimage for a reversible
// Explorer deletion. It is never created from a missing filename alone:
// only previously enrolled, authorized, verified *binary file IDs* qualify.
// Keep this record even after remote trash so the user can restore the
// original cloud identity (not a newly uploaded lookalike).
type deletionRecord struct {
	Schema            int
	Account           string
	RootID            uint64
	Before            drive.NamespaceNode
	Relative          string
	Data              []byte
	Trashed, Restored bool
}

func (p *dynamicProjection) deletionFile() string {
	return filepath.Join(filepath.Dir(p.file), "reversible-delete.json")
}

func (p *dynamicProjection) validDeletion(d deletionRecord) error {
	n := d.Before
	if d.Schema != 1 || d.RootID != p.state.LocalRoot || d.Account != p.state.Account ||
		d.Account == "" || !eligibleProjection(n) || n.File.MimeType == drive.FolderMime ||
		n.File.Size == nil || *n.File.Size > deleteSnapshotLimit || int64(len(d.Data)) != *n.File.Size ||
		namespaceHash(string(d.Data)) != n.File.SHA256 || d.Relative == "" || (d.Restored && !d.Trashed) {
		return errors.New("invalid reversible deletion checkpoint")
	}
	index := copyProjection(p.state.Applied)
	if old, exists := index.Nodes[n.File.ID]; exists {
		if old.Parent != n.Parent || old.LocalName != n.LocalName ||
			old.File.SHA256 != n.File.SHA256 || (!d.Restored && old.File.Version != n.File.Version) {
			return errors.New("deletion checkpoint differs from enrolled baseline")
		}
	} else if !d.Trashed {
		return errors.New("unacknowledged delete must retain enrolled baseline")
	}
	index.Nodes[n.File.ID] = n
	full, e := projectionPath(p.fs.path, index, n.File.ID)
	if e != nil {
		return e
	}
	rel, e := filepath.Rel(p.fs.path, full)
	if e != nil || !strings.EqualFold(rel, d.Relative) {
		return errors.New("deletion path changed")
	}
	return nil
}
func (p *dynamicProjection) loadDeletion() (d deletionRecord, err error) {
	st, e := os.Lstat(p.deletionFile())
	if e != nil {
		return d, e
	}
	if !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 8<<20 {
		return d, errors.New("invalid deletion journal object")
	}
	b, e := os.ReadFile(p.deletionFile())
	if e != nil {
		return d, e
	}
	if e = json.Unmarshal(b, &d); e != nil {
		return d, e
	}
	return d, p.validDeletion(d)
}
func (p *dynamicProjection) saveDeletion(d deletionRecord) error {
	if e := p.validDeletion(d); e != nil {
		return e
	}
	raw, e := json.Marshal(d)
	if e != nil {
		return e
	}
	if len(raw) > 8<<20 {
		return errors.New("reversible snapshot budget exceeded")
	}
	f, e := os.CreateTemp(filepath.Dir(p.file), ".reversible-delete-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(raw); e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	a, e := windows.UTF16PtrFromString(f.Name())
	if e != nil {
		return e
	}
	b, e := windows.UTF16PtrFromString(p.deletionFile())
	if e != nil {
		return e
	}
	e = windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
	runtime.KeepAlive(a)
	runtime.KeepAlive(b)
	return e
}
func deletionAuthorized(scope *drive.MutationScope, n drive.NamespaceNode) bool {
	enrollment := scope.Enrollment()
	for _, id := range enrollment.Issued {
		if id == n.File.ID && enrollment.Root.ID != id {
			return true
		}
	}
	return false
}
func (p *dynamicProjection) missingDeletionPath(n drive.NamespaceNode) (string, error) {
	full, e := projectionPath(p.fs.path, p.state.Applied, n.File.ID)
	if e != nil {
		return "", e
	}
	if e = p.parents(p.state.Applied, n.Parent); e != nil {
		return "", e
	}
	present, e := pathExists(full)
	if e != nil {
		return "", e
	}
	if present {
		return "", errProjectionDeferred
	}
	return full, nil
}

// Protect renames from being mistaken for deletes. A missing enrolled file
// can be trashed only if its exact cloud identity is not present elsewhere
// in the root. Do not follow symlinks or fetch user content here.
func (p *dynamicProjection) noRelocatedIdentity(id string) error {
	return filepath.WalkDir(p.fs.path, func(full string, entry os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if entry.IsDir() {
			return nil
		}
		f, info, e := p.openLocal(full, false, false)
		if e != nil {
			// Unknown or inaccessible objects make deletion unsafe.
			return errors.Join(errProjectionDeferred, e)
		}
		f.Close()
		if info.ID == id {
			return errProjectionDeferred
		}
		return nil
	})
}

// Stage one deletion only within an issued, generated mutation scope.
// The private local snapshot is copied and fsynced BEFORE any remote trash.
func (p *dynamicProjection) stageMissingDeletion(ctx context.Context, scope *drive.MutationScope, id string) error {
	if scope == nil || scope.Root.ID != p.state.Applied.RootID || p.state.Pending != nil || p.state.Incoming != nil {
		return errProjectionDeferred
	}
	if _, e := p.loadDeletion(); e == nil {
		return errProjectionDeferred
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	n, ok := p.state.Applied.Nodes[id]
	if !ok || !deletionAuthorized(scope, n) || !eligibleProjection(n) || n.File.MimeType == drive.FolderMime ||
		n.File.Size == nil || *n.File.Size > deleteSnapshotLimit {
		return errProjectionDeferred
	}
	full, e := p.missingDeletionPath(n)
	if e != nil {
		return e
	}
	if e = p.noRelocatedIdentity(id); e != nil {
		return e
	}
	if e = scope.Verify(ctx); e != nil {
		return e
	}
	// Verify the remote baseline and immutable snapshot through the same
	// content-addressed cache used by ordinary hydration.
	snapshot, e := p.fs.provider.cache.Open(ctx, n.File, p.source)
	if e != nil {
		return e
	}
	data, e := io.ReadAll(io.LimitReader(snapshot, deleteSnapshotLimit+1))
	e = errors.Join(e, snapshot.Close())
	if e != nil {
		return e
	}
	if len(data) > deleteSnapshotLimit || int64(len(data)) != *n.File.Size || namespaceHash(string(data)) != n.File.SHA256 {
		return drive.ErrRemoteChanged
	}
	// A move/undo during the network download must never become a trash.
	if _, e = p.missingDeletionPath(n); e != nil {
		return e
	}
	if e = p.noRelocatedIdentity(id); e != nil {
		return e
	}
	rel, e := filepath.Rel(p.fs.path, full)
	if e != nil {
		return e
	}
	d := deletionRecord{Schema: 1, Account: p.state.Account, RootID: p.state.LocalRoot, Before: n, Relative: rel, Data: data}
	return p.saveDeletion(d)
}

// The server's strong ETag is the final arbiter. If remote content, title,
// version or parent changed, neither this code nor a restart overwrites it.
func (p *dynamicProjection) commitMissingDeletion(ctx context.Context, scope *drive.MutationScope) error {
	d, e := p.loadDeletion()
	if e != nil {
		return e
	}
	if d.Restored {
		return errors.New("previous deletion already restored")
	}
	if scope == nil || scope.Root.ID != p.state.Applied.RootID || !deletionAuthorized(scope, d.Before) {
		return errors.New("deletion scope is not enrolled")
	}
	if !d.Trashed {
		if _, e = p.missingDeletionPath(d.Before); e != nil {
			return e
		}
		if e = p.noRelocatedIdentity(d.Before.File.ID); e != nil {
			return e
		}
		if _, e = scope.Trash(ctx, d.Before, d.Data); e != nil {
			return e
		}
		d.Trashed = true
		if e = p.saveDeletion(d); e != nil {
			return e
		}
	} else {
		// Replaying an already acknowledged trash must verify that Google
		// still has the same content in Trash, not assume earlier success.
		f, e := scope.Trash(ctx, d.Before, d.Data)
		if e != nil {
			return e
		}
		if !f.Trashed || f.SHA256 != d.Before.File.SHA256 {
			return drive.ErrRemoteChanged
		}
	}
	if current, ok := p.state.Applied.Nodes[d.Before.File.ID]; ok {
		if current.Parent != d.Before.Parent || current.File.Version != d.Before.File.Version ||
			current.File.SHA256 != d.Before.File.SHA256 {
			return journal.ErrConflict
		}
		next := p.state
		next.Applied = copyProjection(p.state.Applied)
		delete(next.Applied.Nodes, d.Before.File.ID)
		if e = p.save(next); e != nil {
			return e
		}
		p.fs.provider.mu.Lock()
		delete(p.fs.provider.byID, d.Before.File.ID)
		p.fs.provider.mu.Unlock()
	}
	return nil
}

// Explicit restore is reversible with the same original Google file ID.
// A local collision defers restoration instead of overwriting the user.
func (p *dynamicProjection) restoreMissingDeletion(ctx context.Context, scope *drive.MutationScope) (drive.File, error) {
	d, e := p.loadDeletion()
	if e != nil {
		return drive.File{}, e
	}
	if !d.Trashed || d.Restored || scope == nil || !deletionAuthorized(scope, d.Before) {
		return drive.File{}, errProjectionDeferred
	}
	index := copyProjection(p.state.Applied)
	index.Nodes[d.Before.File.ID] = d.Before
	full, e := projectionPath(p.fs.path, index, d.Before.File.ID)
	if e != nil {
		return drive.File{}, e
	}
	present, e := pathExists(full)
	if e != nil {
		return drive.File{}, e
	}
	if present {
		return drive.File{}, errProjectionDeferred
	}
	restored, e := scope.RestoreTrash(ctx, d.Before, d.Data)
	if e != nil {
		return drive.File{}, e
	}
	node := d.Before
	node.File = restored
	if !eligibleProjection(node) {
		return drive.File{}, errors.New("restored cloud object is no longer eligible")
	}
	if _, e = p.reconcile(drive.NamespaceIndex{
		RootID: p.state.Applied.RootID, Cursor: p.state.Applied.Cursor,
		Nodes: func() map[string]drive.NamespaceNode {
			nodes := copyProjection(p.state.Applied).Nodes
			nodes[node.File.ID] = node
			return nodes
		}(),
		Departed: copyProjection(p.state.Applied).Departed,
	}, false); e != nil {
		return restored, e
	}
	d.Restored = true
	// A finished restore still retains the exact snapshot for forensics.
	if e = p.saveDeletion(d); e != nil {
		return restored, e
	}
	return restored, nil
}
