package drive

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"hnd/clouddrive/journal"
)

const RecoveryVaultFolderName = "HND CloudDrive Recovery"

// CreateRecoveryVault creates an ordinary Google Drive folder inside the
// generated mutation scope. It is deliberately NOT Google Drive Trash:
// recovered items do not inherit the 30-day trash expiration.
//
// The general personal My Drive writer is not enrolled here; generating
// and verifying a scope remains mandatory for all cloud mutations.
func (s *MutationScope) CreateRecoveryVault(ctx context.Context) (File, error) {
	id, err := s.Reserve(ctx)
	if err != nil {
		return File{}, err
	}
	created, err := s.Apply(ctx, NamespaceMutation{
		Kind: "create", ID: id, Parent: s.Root.ID,
		Name: RecoveryVaultFolderName, Directory: true,
	}, nil)
	if err != nil {
		return File{}, err
	}
	if created.File.MimeType != FolderMime || created.File.ID != id ||
		created.Parent != s.Root.ID || created.File.Trashed {
		return File{}, errors.New("generated recovery folder not verified")
	}
	return created.File, nil
}

// Personal Z: may only move an empty folder; a nonempty or incomplete
// server listing must not hide remotely-added children in Recovery.
func requireEmptyRecoveryFolder(nodes []NamespaceNode, next string) error {
	if len(nodes) != 0 || next != "" {
		return fmt.Errorf("%w: Google folder has children or an incomplete listing", journal.ErrConflict)
	}
	return nil
}
func (s *MutationScope) verifyEmptyRecoveryFolder(ctx context.Context, id string) error {
	nodes, next, err := s.client.NamespaceChildren(ctx, id, "")
	if err != nil {
		return err
	}
	return requireEmptyRecoveryFolder(nodes, next)
}

// MoveEmptyFolderToRecovery is for personal Google Z: only. A generated-scope
// tree test still uses MoveToRecovery for its deliberate subtree fixture.
// Guard membership before AND after the same-ID cloud move. If a concurrent
// cloud writer adds a child, try to put the folder back where it was.
// No permanent cloud delete occurs even if that restoration cannot finish.
func (s *MutationScope) MoveEmptyFolderToRecovery(ctx context.Context, before NamespaceNode, vaultID string) (NamespaceNode, error) {
	if s == nil || s.client == nil || before.File.MimeType != FolderMime ||
		before.File.Size != nil || !validID(before.File.ID) {
		return NamespaceNode{}, errors.New("invalid empty-folder recovery request")
	}
	current, err := s.node(ctx, before.File.ID)
	if err != nil {
		return NamespaceNode{}, err
	}
	if err = s.verifyEmptyRecoveryFolder(ctx, before.File.ID); err != nil {
		// Previous cloud PATCH could succeed before its C: receipt was saved.
		if current.Parent == vaultID && current.File.Name == before.File.Name &&
			sameContent(current.File, before.File) {
			_, restoreErr := s.RestoreFromRecovery(ctx, before, current, vaultID)
			return NamespaceNode{}, errors.Join(err, restoreErr)
		}
		return NamespaceNode{}, err
	}
	after, err := s.MoveToRecovery(ctx, before, vaultID)
	if err != nil {
		return NamespaceNode{}, err
	}
	if err = s.verifyEmptyRecoveryFolder(ctx, before.File.ID); err != nil {
		_, restoreErr := s.RestoreFromRecovery(ctx, before, after, vaultID)
		return NamespaceNode{}, errors.Join(err, restoreErr)
	}
	return after, nil
}

// MoveToRecovery transfers an enrolled item into a verified recovery folder
// without removing its bytes or changing its Google Drive ID. This is a
// metadata-only, strongly conditional server mutation. A stale version,
// changed content, changed parent, shared/unauthorized target or conflicting
// destination name *holds the local job* and never deletes any cloud content.
//
// Replay after an ambiguous network timeout is idempotent: if the SAME ID
// already resides in recovery with the original content and name it succeeds.
// Folders may be moved together with their children as a single Drive item.
func (s *MutationScope) MoveToRecovery(ctx context.Context, before NamespaceNode, vaultID string) (NamespaceNode, error) {
	return s.recoveryMove(ctx, before, before.Parent, vaultID, false)
}

// RestoreFromRecovery returns the SAME file or folder identity, preserving
// content and original name/parent. afterVault is the confirmed outcome of
// MoveToRecovery, not a user-provided path. An external update to the item
// inside the vault becomes a held conflict rather than a hidden overwrite.
func (s *MutationScope) RestoreFromRecovery(ctx context.Context, before, afterVault NamespaceNode, vaultID string) (NamespaceNode, error) {
	if afterVault.File.ID != before.File.ID || afterVault.Parent != vaultID ||
		afterVault.File.Name != before.File.Name || !sameContent(afterVault.File, before.File) {
		return NamespaceNode{}, journal.ErrConflict
	}
	return s.recoveryMove(ctx, afterVault, vaultID, before.Parent, true)
}

func (s *MutationScope) recoveryMove(ctx context.Context, baseline NamespaceNode, from, to string, restoring bool) (NamespaceNode, error) {
	var empty NamespaceNode
	if s == nil || s.client == nil || !s.issued[baseline.File.ID] ||
		!validID(from) || !validID(to) || from == to ||
		!s.issued[to] && to != s.Root.ID ||
		!validID(baseline.File.ID) || baseline.File.ID == s.Root.ID ||
		baseline.Parent != from || baseline.File.Trashed ||
		baseline.File.Name == "" || !portableName(baseline.File.Name) ||
		baseline.File.Version == "" {
		return empty, errors.New("unsafe or unenrolled recovery move")
	}
	if restoring && !s.issued[from] {
		return empty, errors.New("recovery vault not enrolled")
	}
	if err := s.verifyParent(ctx, from); err != nil {
		return empty, err
	}
	if err := s.verifyParent(ctx, to); err != nil {
		return empty, err
	}
	if !restoring {
		folder, err := s.client.namespaceMetadata(ctx, to)
		if err != nil {
			return empty, err
		}
		if folder.MimeType != FolderMime || folder.Name != RecoveryVaultFolderName ||
			folder.Parents[0] != s.Root.ID || folder.Trashed {
			return empty, errors.New("recovery destination is not the verified vault")
		}
	} else {
		folder, err := s.client.namespaceMetadata(ctx, from)
		if err != nil {
			return empty, err
		}
		if folder.MimeType != FolderMime || folder.Name != RecoveryVaultFolderName ||
			folder.Parents[0] != s.Root.ID || folder.Trashed {
			return empty, errors.New("restore source is not the verified vault")
		}
	}
	current, err := s.node(ctx, baseline.File.ID)
	if err != nil {
		return empty, err
	}
	if current.Parent == to {
		// Ambiguous network response on the preceding attempt: only an
		// identical file now in the intended folder counts as acknowledged.
		if current.File.Name == baseline.File.Name &&
			sameContent(current.File, baseline.File) &&
			current.File.MimeType == baseline.File.MimeType &&
			!current.File.Trashed {
			return current, nil
		}
		return empty, journal.ErrConflict
	}
	if current.Parent != from || !sameMutationBaseline(current, baseline) {
		return empty, fmt.Errorf("%w: recovery original parent/name/content changed", journal.ErrConflict)
	}
	// Drive v2/v3 Version also advances for metadata-only changes. The
	// original file ID, parent, name, SHA256/MD5, revision and size have
	// already matched exactly. A fresh strong v2 ETag provides the final
	// atomic condition at the server, so metadata-only version drift must
	// not manufacture an unsafe delete failure.
	if _, err = s.client.checkNamespaceDestination(ctx, to, baseline.File.Name, baseline.File.ID); err != nil {
		return empty, err
	}
	v, err := s.client.namespaceV2Metadata(ctx, baseline.File.ID)
	if err != nil {
		return empty, err
	}
	// v2 and v3 metadata versions can differ momentarily even when binary
	// content is unchanged. Check the independent v2 name/parent/MD5 and
	// use its strong ETag for the conditional PATCH instead.
	if v.Title != current.File.Name || len(v.Parents) != 1 || v.Parents[0].ID != from || v.Labels.Trashed ||
		(v.MD5Checksum != "" && current.File.MD5 != "" && !strings.EqualFold(v.MD5Checksum, current.File.MD5)) {
		return empty, fmt.Errorf("%w: recovery metadata parent/name/content mismatch", journal.ErrConflict)
	}
	old := namespaceIntent{ID: baseline.File.ID, Parent: from, Name: baseline.File.Name}
	next := old
	next.Parent = to
	// The reusable conditional move helper does not upload media content.
	code, err := s.client.patchNamespace(ctx, old, next, v.ETag)
	if err != nil {
		return empty, err
	}
	if code == 409 || code == 412 {
		return empty, journal.ErrConflict
	}
	if code != 200 {
		return empty, statusError("recovery folder move", code)
	}
	after, err := s.node(ctx, baseline.File.ID)
	if err != nil {
		return empty, err
	}
	if after.Parent != to || after.File.ID != baseline.File.ID ||
		after.File.Name != baseline.File.Name ||
		!sameContent(after.File, baseline.File) || after.File.Trashed {
		return empty, fmt.Errorf("%w: recovery move acknowledgement differs from original", journal.ErrConflict)
	}
	if n, err := s.client.checkNamespaceDestination(ctx, to, baseline.File.Name, baseline.File.ID); err != nil || n != 1 {
		return empty, errors.Join(err, journal.ErrConflict)
	}
	return after, nil
}
