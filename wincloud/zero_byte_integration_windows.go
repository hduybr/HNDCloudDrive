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

type ZeroByteReport struct {
	FixtureFolder, Workspace                                                                        string
	CloudEmptyProjected, OfflineEmptyRead, LocalEmptyUploaded, RenamedSameID, ReopenedEmpty, NoEcho bool
}

// Generated Google fixture only; all new objects are uniquely enrolled.
// Retains the evidence and never deletes or changes an existing Drive item.
func CheckZeroByteIntegration(ctx context.Context, c *drive.Client, store *auth.WindowsStore) (out ZeroByteReport, err error) {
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
	out.FixtureFolder = scope.Root.Name

	remoteID, err := scope.Reserve(ctx)
	if err != nil {
		return
	}
	emptyHash := namespaceHash("")
	original, err := scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: remoteID, Parent: scope.Root.ID, Name: "Cloud-empty.txt",
		Size: 0, SHA256: emptyHash,
	}, nil)
	if err != nil {
		return
	}
	if original.File.Size == nil || *original.File.Size != 0 || original.File.SHA256 != emptyHash {
		return out, errors.New("Google did not verify empty remote file metadata")
	}

	desired, err := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return
	}
	dir, err := os.MkdirTemp("", "hnd-zero-byte-")
	if err != nil {
		return
	}
	out.Workspace = dir
	p, err := openProjection(dir, account, desired, c, true)
	if err != nil {
		return
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()

	projection, err := p.reconcile(desired, false)
	if err != nil {
		return
	}
	if projection.Created != 1 || projection.Unsupported != 0 {
		return out, fmt.Errorf("empty cloud projection deferred: %+v", projection)
	}
	remotePath := filepath.Join(p.fs.path, "Cloud-empty.txt")
	data, e := os.ReadFile(remotePath)
	if e != nil || len(data) != 0 {
		return out, errors.Join(e, errors.New("zero byte cloud placeholder unreadable"))
	}
	out.CloudEmptyProjected = true
	p.fs.SetOffline(true)
	data, e = os.ReadFile(remotePath)
	if e != nil || len(data) != 0 {
		return out, errors.Join(e, errors.New("empty cloud file unavailable offline"))
	}
	out.OfflineEmptyRead = true

	p.reserveCheckpoint = func(s *drive.MutationScope) error { return saveQueueEnrollment(dir, store, account, s) }
	localPath := filepath.Join(p.fs.path, "Local-empty.txt")
	f, e := os.OpenFile(localPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return out, e
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return out, e
	}
	if e = f.Close(); e != nil {
		return out, e
	}
	staged, e := p.captureLocal()
	if e != nil || !staged {
		return out, errors.Join(e, errors.New("local empty create not captured"))
	}
	i, e := p.loadLocal()
	if e != nil {
		return out, e
	}
	if i.Mutation.Kind != "create" || i.Mutation.Size != 0 || i.Mutation.SHA256 != emptyHash || len(i.Data) != 0 {
		return out, errors.New("empty local snapshot checksum incorrect")
	}
	p.fs.SetOffline(false)
	uploaded, e := p.applyLocal(ctx, scope, true)
	if e != nil {
		return out, e
	}
	if uploaded.File.Size == nil || *uploaded.File.Size != 0 || uploaded.File.SHA256 != emptyHash {
		return out, errors.New("cloud empty upload acknowledgement mismatch")
	}
	out.LocalEmptyUploaded = true

	renamed := filepath.Join(p.fs.path, "Renamed-empty.txt")
	if e = os.Rename(localPath, renamed); e != nil {
		return out, e
	}
	staged, e = p.captureLocal()
	if e != nil || !staged {
		return out, errors.Join(e, errors.New("empty rename not captured"))
	}
	moved, e := p.applyLocal(ctx, scope, true)
	if e != nil {
		return out, e
	}
	out.RenamedSameID = moved.File.ID == uploaded.File.ID && moved.File.Size != nil && *moved.File.Size == 0
	if !out.RenamedSameID {
		return out, errors.New("empty rename lost cloud identity")
	}

	staged, e = p.captureLocal()
	if e != nil || staged {
		return out, errors.Join(e, errors.New("zero bytes created unexpected local echo"))
	}
	out.NoEcho = true
	if e = p.fs.Disconnect(); e != nil {
		return out, e
	}
	reopened, e := openProjection(dir, account, desired, c, false)
	if e != nil {
		return out, e
	}
	p = reopened
	p.fs.SetOffline(true)
	for _, name := range []string{"Cloud-empty.txt", "Renamed-empty.txt"} {
		b, e := os.ReadFile(filepath.Join(p.fs.path, name))
		if e != nil || len(b) != 0 {
			return out, errors.Join(e, errors.New("empty file lost on offline reopen"))
		}
	}
	out.ReopenedEmpty = true
	return
}
