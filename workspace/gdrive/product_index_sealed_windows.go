//go:build windows

package gdrive

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
)

// OpenIndexedSealedDocument is part of the opted-in indexed native factory.
// The caller holds the workspace owner lease. discovered is an exact entry
// from the protected current index, not an arbitrary Drive folder ID.
// The bool result permits the creation of an initial **revision**, not a
// second folder. It is true only for a document originated by this owner.
func OpenIndexedSealedDocument(ctx context.Context, src oauth2.TokenSource, registry string, anchor Binding, name string,
	discovered *IndexedDocument, localOrigin bool) (*SealedDocument, bool, error) {
	key, e := workspace.ProductDocumentKey(name)
	if src == nil || e != nil || workspace.ProductTransientName(name) || !validProductIndexAnchor(anchor) {
		return nil, false, ErrProductIndex
	}
	_, _, release, e := workspace.LockGuardedNTFSDirectory(registry)
	if e != nil {
		return nil, false, ErrProductIndexState
	}
	defer release()
	if discovered != nil && (!validIndexedDocument(*discovered) || discovered.Folder.Anchor != anchor || discovered.Name != name) {
		return nil, false, ErrProductIndex
	}
	scope := workspace.Scope{Workspace: anchor.Scope.Workspace, Document: key}
	ownerDir, followDir := filepath.Join(registry, "owner-"+key), filepath.Join(registry, "follow-"+key)
	_, ownerErr := os.Lstat(ownerDir)
	_, followErr := os.Lstat(followDir)
	haveOwner, haveFollower := ownerErr == nil, followErr == nil
	if (ownerErr != nil && !errors.Is(ownerErr, os.ErrNotExist)) || (followErr != nil && !errors.Is(followErr, os.ErrNotExist)) || haveOwner && haveFollower {
		return nil, false, ErrProductIndexState
	}
	var st *TrialState
	var a *Adapter
	switch {
	case haveOwner || haveFollower:
		if discovered == nil || haveOwner && !localOrigin {
			return nil, false, ErrProductIndexState
		}
		dir := followDir
		if haveOwner {
			dir = ownerDir
		}
		st, e = OpenTrialState(dir, scope, anchor.PermissionID)
		if e != nil || st.Binding() != discovered.Folder.Document {
			return nil, false, ErrProductIndexState
		}
		a, e = OpenIndexedDocument(ctx, src, *discovered)
	case discovered != nil:
		// A current protected index entry can only become a follower; it
		// is never relabelled as locally originated to adopt existing bytes.
		a, e = OpenIndexedDocument(ctx, src, *discovered)
		if e != nil {
			return nil, false, e
		}
		st, e = CreateTrialState(followDir, discovered.Folder.Document)
	case localOrigin:
		reserved, e1 := PrepareIndexedDocument(ctx, src, anchor, name)
		if e1 != nil {
			return nil, false, e1
		}
		st, e = CreateTrialState(ownerDir, reserved.Folder.Document)
		if e != nil {
			return nil, false, e
		}
		// On an ambiguous create the protected ID remains. The next cycle
		// only reopens if that ID appears in the independently verified index.
		a, e = ActivateIndexedDocument(ctx, src, reserved)
		haveOwner = true
	default:
		return nil, false, ErrEnrollment
	}
	if e != nil {
		return nil, false, e
	}
	catalog, e := st.LoadCatalog()
	if e != nil {
		return nil, false, e
	}
	if e = a.RestoreCatalog(catalog); e != nil {
		return nil, false, e
	}
	return &SealedDocument{adapter: a, state: st}, haveOwner, nil
}
