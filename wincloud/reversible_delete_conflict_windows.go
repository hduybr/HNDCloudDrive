//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
)

type DeleteConflictReport struct {
	Folder                                                                               string
	SnapshotRetained, CloudNotTrashed, CompetingEditUnchanged, RestartRetained, NoUpload bool
}

// A different remote editor must win against a stale Explorer trash request.
// Both original immutable deletion preimage and changed cloud data survive.
func CheckReversibleDeleteConflict(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out DeleteConflictReport, err error) {
	if err = workerAccount(ctx, c, s); err != nil {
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
	out.Folder = scope.Root.Name
	id, err := scope.Reserve(ctx)
	if err != nil {
		return
	}
	const original = "local deleted version kept in private preimage"
	const competitor = "independent remote edit must never be trashed"
	initial, err := scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: id, Parent: scope.Root.ID, Name: "Conflict-delete.txt",
		Size: int64(len(original)), SHA256: namespaceHash(original),
	}, []byte(original))
	if err != nil {
		return
	}
	desired, err := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return
	}
	dir, err := os.MkdirTemp("", "hnd-delete-conflict-")
	if err != nil {
		return
	}
	p, err := openProjection(dir, account, desired, c, true)
	if err != nil {
		return
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	if _, err = p.reconcile(desired, false); err != nil {
		return
	}
	target, err := projectionPath(p.fs.path, p.state.Applied, id)
	if err != nil {
		return
	}
	b, e := os.ReadFile(target)
	if e != nil || string(b) != original {
		return out, errors.Join(e, errors.New("original not hydrated"))
	}
	if e = os.Remove(target); e != nil {
		return out, e
	}
	if e = p.stageMissingDeletion(ctx, scope, id); e != nil {
		return out, e
	}
	remoteEdit, e := scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "update", ID: id, Parent: initial.Parent, Name: initial.File.Name, Before: initial,
		Size: int64(len(competitor)), SHA256: namespaceHash(competitor),
	}, []byte(competitor))
	if e != nil {
		return out, e
	}
	if e = p.commitMissingDeletion(ctx, scope); !errors.Is(e, journal.ErrConflict) {
		return out, errors.Join(e, errors.New("stale deletion was not rejected"))
	}
	verified, e := c.Metadata(ctx, id)
	if e != nil {
		return out, e
	}
	out.CloudNotTrashed = !verified.Trashed
	out.CompetingEditUnchanged = verified.SHA256 == remoteEdit.File.SHA256
	d, e := p.loadDeletion()
	if e != nil {
		return out, e
	}
	out.SnapshotRetained = string(d.Data) == original && !d.Trashed
	if !out.CloudNotTrashed || !out.CompetingEditUnchanged || !out.SnapshotRetained {
		return out, errors.New("conditional trash failed to retain both versions")
	}
	if e = p.fs.Disconnect(); e != nil {
		return out, e
	}
	newer, e := openProjection(dir, account, desired, c, false)
	if e != nil {
		return out, e
	}
	p = newer
	d, e = p.loadDeletion()
	if e != nil {
		return out, e
	}
	out.RestartRetained = string(d.Data) == original
	_, e = os.Lstat(filepath.Join(dir, "local-queue"))
	out.NoUpload = errors.Is(e, os.ErrNotExist)
	if !out.RestartRetained || !out.NoUpload {
		return out, errors.New("deleted conflict recovery failed")
	}
	return
}
