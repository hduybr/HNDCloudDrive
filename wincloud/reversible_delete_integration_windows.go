//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type ReversibleDeleteReport struct {
	Folder, Workspace                                                                                                        string
	RenameProtected, StagedSnapshot, RestartedMissing, TrashedSameID, ReplaySafe, RestoredSameID, RecoveredContent, NoUpload bool
}

func CheckReversibleDelete(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out ReversibleDeleteReport, err error) {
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
	const content = "HND CloudDrive irreversible delete is forbidden; saved data restored."
	created, err := scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: id, Parent: scope.Root.ID, Name: "Safe-delete.txt",
		Size: int64(len(content)), SHA256: namespaceHash(content),
	}, []byte(content))
	if err != nil {
		return
	}
	desired, err := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return
	}
	dir, err := os.MkdirTemp("", "hnd-reversible-delete-")
	if err != nil {
		return
	}
	out.Workspace = dir
	p, err := openProjection(dir, account, desired, c, true)
	if err != nil {
		return
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	proj, err := p.reconcile(desired, false)
	if err != nil || proj.Created != 1 {
		return out, errors.Join(err, fmt.Errorf("delete fixture projection not initialized: %+v", proj))
	}
	local, err := projectionPath(p.fs.path, p.state.Applied, id)
	if err != nil {
		return
	}
	got, e := os.ReadFile(local)
	if e != nil || string(got) != content {
		return out, errors.Join(e, errors.New("original data not hydrated"))
	}
	// A moved enrolled placeholder must not be mistaken for a delete,
	// even though the original path is temporarily missing.
	relocated := filepath.Join(p.fs.path, "Temporarily-moved.txt")
	if e = os.Rename(local, relocated); e != nil {
		return out, e
	}
	if e = p.stageMissingDeletion(ctx, scope, id); !errors.Is(e, errProjectionDeferred) {
		return out, errors.Join(e, errors.New("renamed cloud file misclassified as deletion"))
	}
	remoteBefore, e := c.Metadata(ctx, id)
	if e != nil || remoteBefore.Trashed {
		return out, errors.Join(e, errors.New("remote renamed file unexpectedly trashed"))
	}
	if e = os.Rename(relocated, local); e != nil {
		return out, e
	}
	out.RenameProtected = true
	if e = os.Remove(local); e != nil {
		return out, e
	}
	if e = p.stageMissingDeletion(ctx, scope, id); e != nil {
		return out, e
	}
	d, e := p.loadDeletion()
	if e != nil || string(d.Data) != content || d.Before.File.ID != id || d.Trashed {
		return out, errors.Join(e, errors.New("deletion checkpoint not durable"))
	}
	out.StagedSnapshot = true

	// Emulate a stop/crash between fsync of the preimage and the remote mutation.
	if e = p.fs.Disconnect(); e != nil {
		return out, e
	}
	reopened, e := openProjection(dir, account, desired, c, false)
	if e != nil {
		return out, e
	}
	p = reopened
	if present, e := pathExists(local); e != nil || present {
		return out, errors.Join(e, errors.New("missing file incorrectly recreated on restart"))
	}
	out.RestartedMissing = true
	if e = p.commitMissingDeletion(ctx, scope); e != nil {
		return out, e
	}
	remote, e := c.Metadata(ctx, id)
	if e != nil || !remote.Trashed || remote.SHA256 != created.File.SHA256 {
		return out, errors.Join(e, errors.New("conditional trash acknowledgement missing"))
	}
	if _, present := p.state.Applied.Nodes[id]; present {
		return out, errors.New("acknowledged trashed file still applied")
	}
	out.TrashedSameID = true
	if e = p.commitMissingDeletion(ctx, scope); e != nil {
		return out, e
	}
	out.ReplaySafe = true
	restored, e := p.restoreMissingDeletion(ctx, scope)
	if e != nil {
		return out, e
	}
	if restored.ID != id || restored.Trashed {
		return out, errors.New("remote restore lost original Drive ID")
	}
	out.RestoredSameID = true
	got, e = os.ReadFile(local)
	if e != nil || string(got) != content {
		return out, errors.Join(e, errors.New("restored original content does not match"))
	}
	out.RecoveredContent = true
	_, e = os.Lstat(filepath.Join(dir, "local-queue"))
	out.NoUpload = errors.Is(e, os.ErrNotExist)
	if !out.NoUpload {
		return out, errors.New("trash/restore unexpectedly created upload queue")
	}
	return
}
