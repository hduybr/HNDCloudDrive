//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type PersonalRenameAcceptance struct {
	Folder                                                              string
	WindowsRename, JournaledOnC, MetadataOnly, NoDownload, RemoteSameID bool
	RemoteNameCorrect, LocalInSync, QueueDrained, Silent                bool
}

// A real external Windows process renames an UNHYDRATED Google Drive
// placeholder in a new synthetic folder. C: captures an immutable metadata
// intent; only conditional Google Drive metadata is patched. No file bytes
// are downloaded or uploaded. Never touches real personal Drive files.
func CheckPersonalRenameSynthetic(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out PersonalRenameAcceptance, err error) {
	if err = workerAccount(ctx, c, s); err != nil {
		return
	}
	account, e := c.AccountID(ctx)
	if e != nil {
		return out, e
	}
	scope, e := drive.NewMutationScope(ctx, c)
	if e != nil {
		return out, e
	}
	out.Folder = scope.Root.Name
	id, e := scope.Reserve(ctx)
	if e != nil {
		return out, e
	}
	bytes := []byte("metadata-only operation never needs to hydrate these original Google bytes")
	created, e := scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: id, Parent: scope.Root.ID, Name: "Before-rename.txt",
		Size: int64(len(bytes)), SHA256: namespaceHash(string(bytes)),
	}, bytes)
	if e != nil {
		return out, e
	}
	index, e := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if e != nil {
		return out, e
	}
	dir, e := os.MkdirTemp("", "hnd-personal-metadata-rename-")
	if e != nil {
		return out, e
	}
	defer os.RemoveAll(dir)
	p, e := openProjectionNamed(dir, account, index, personalHydration{c, account}, true, "My Drive (Read Only)")
	if e != nil {
		return out, e
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	report, e := p.reconcile(index, false)
	if e != nil || report.Created != 1 {
		return out, errors.Join(e, errors.New("unhydrated Google fixture placeholder missing"))
	}
	before, e := projectionPath(p.fs.path, p.state.Applied, id)
	if e != nil {
		return out, e
	}
	if e = AllowLocalRenameOnBoundRoot(p); e != nil {
		return out, e
	}
	runCtx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	cmd := exec.CommandContext(runCtx, "cmd.exe", "/d", "/c", "ren", before, "After-rename.txt")
	_, e = cmd.CombinedOutput()
	if e != nil {
		return out, e
	}
	after := filepath.Join(filepath.Dir(before), "After-rename.txt")
	if _, e = os.Lstat(after); e != nil {
		return out, e
	}
	out.WindowsRename = true
	q, e := p.queue()
	if e != nil {
		return out, e
	}
	count, e := q.capture()
	if e != nil || count != 1 {
		return out, errors.Join(e, errors.New("unhydrated Windows rename not queued"))
	}
	queued, e := q.pending()
	if e != nil || len(queued) != 1 {
		return out, errors.New("C: rename intent unreadable")
	}
	out.JournaledOnC = true
	out.MetadataOnly = queued[0].Intent.MetadataOnly && len(queued[0].Intent.Data) == 0 &&
		queued[0].Intent.Mutation.Kind == "move"
	if !out.MetadataOnly {
		return out, errors.New("rename unexpectedly captured/uploaded original Google bytes")
	}
	done, e := q.drain(ctx, scope)
	if e != nil || done.Applied != 1 {
		return out, errors.Join(e, errors.New("Google metadata-only rename not acknowledged"))
	}
	status, e := c.Metadata(ctx, created.File.ID)
	if e != nil {
		return out, e
	}
	out.RemoteSameID = status.ID == created.File.ID
	out.RemoteNameCorrect = status.Name == "After-rename.txt" && !status.Trashed
	out.NoDownload = p.fs.Fetches() == 0
	acknowledged := p.state.Applied.Nodes[created.File.ID]
	info, e := p.inspect(after, acknowledged, true)
	out.LocalInSync = e == nil && !info.dirty
	queued, e = q.pending()
	out.QueueDrained = e == nil && len(queued) == 0
	out.Silent = true
	if !out.RemoteSameID || !out.RemoteNameCorrect || !out.NoDownload ||
		!out.LocalInSync || !out.QueueDrained {
		return out, errors.New("metadata-only Explorer rename acceptance incomplete")
	}
	return out, nil
}
