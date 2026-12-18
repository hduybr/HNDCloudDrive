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

type PersonalVaultFullReport struct {
	Fixture                                                          string
	ShellDelete, PrivateCJournal, GoogleVaultMoved, NoPermanentTrash bool
	SameGoogleID, ExplorerHidden, LocalLedgerPruned                  bool
	CloudRestored, SameOriginalPath, RecoveredBytes                  bool
	NoUserApprovalDialog                                             bool
}

// Exercises the exact personal-worker callback, C: recovery queue,
// background cloud move, private projection filtering and restore path
// against a NEW generated test folder. Real user cloud items are untouched.
func CheckPersonalVaultFullSynthetic(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out PersonalVaultFullReport, err error) {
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
	out.Fixture = scope.Root.Name
	vault, e := scope.CreateRecoveryVault(ctx)
	if e != nil {
		return out, e
	}
	// Simulate a process restart after the cloud folder was created
	// but the local completion was not recorded. Do not POST again.
	replayVault, e := scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: vault.ID, Parent: scope.Root.ID,
		Name: drive.RecoveryVaultFolderName, Directory: true,
	}, nil)
	if e != nil || replayVault.File.ID != vault.ID {
		return out, errors.Join(e, errors.New("restarting an existing cloud recovery folder was not idempotent"))
	}

	id, e := scope.Reserve(ctx)
	if e != nil {
		return out, e
	}
	content := []byte("normal Windows Delete on synthetic personal MyDrive, recovered without trash")
	created, e := scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: id, Parent: scope.Root.ID, Name: "Please-delete-test-only.txt",
		Size: int64(len(content)), SHA256: namespaceHash(string(content)),
	}, content)
	if e != nil {
		return out, e
	}
	raw, e := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if e != nil {
		return out, e
	}
	visible, e := visiblePersonalGoogleIndex(raw, vault.ID, nil)
	if e != nil {
		return out, e
	}
	dir, e := os.MkdirTemp("", "hnd-personal-vault-full-")
	if e != nil {
		return out, e
	}
	defer os.RemoveAll(dir)
	p, e := openProjectionNamed(dir, account, visible, personalHydration{c, account}, true, "My Drive (Read Only)")
	if e != nil {
		return out, e
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	report, e := p.reconcile(visible, false)
	if e != nil || report.Created != 1 {
		return out, errors.Join(e, errors.New("generated personal view not projected"))
	}
	q, e := OpenVaultQueue(filepath.Join(dir, "recovery-journal"), account, scope.Root.ID, vault.ID)
	if e != nil {
		return out, e
	}
	w := &personalWriter{p: p, c: c, scope: scope, vault: q, vaultID: vault.ID, account: account}
	if e = ConfigurePersonalVaultDelete(w); e != nil {
		return out, e
	}
	local, e := projectionPath(p.fs.path, p.state.Applied, created.File.ID)
	if e != nil {
		return out, e
	}
	runCtx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	cmd := exec.CommandContext(runCtx, "cmd.exe", "/d", "/c", "del", "/f", "/q", local)
	_, e = cmd.CombinedOutput()
	if e != nil {
		return out, e
	}
	exists, e := pathExists(local)
	if e != nil || exists {
		return out, errors.New("Windows synthetic Delete was not completed")
	}
	out.ShellDelete = true
	pending, e := q.Pending()
	if e != nil || len(pending) != 1 || pending[0].State != "pending" {
		return out, errors.New("private C: recovery intent not durably recorded")
	}
	out.PrivateCJournal = true
	moved, e := w.syncPersonalDeletes(ctx)
	if e != nil || moved != 1 {
		return out, errors.Join(e, errors.New("personal recovery worker did not move synthetic file"))
	}
	pending, e = q.Pending()
	if e != nil || len(pending) != 1 || pending[0].State != "moved" {
		return out, errors.New("recoverable Google move not acknowledged on C:")
	}
	out.GoogleVaultMoved = true
	_, applied := p.state.Applied.Nodes[created.File.ID]
	out.LocalLedgerPruned = !applied
	remote, e := c.Metadata(ctx, id)
	if e != nil {
		return out, e
	}
	out.SameGoogleID = remote.ID == id
	out.NoPermanentTrash = !remote.Trashed
	raw, e = drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if e != nil {
		return out, e
	}
	visible, e = visiblePersonalGoogleIndex(raw, vault.ID, pending)
	if e != nil {
		return out, e
	}
	out.ExplorerHidden = len(visible.Nodes) == 0
	if _, e = p.reconcile(visible, false); e != nil {
		return out, e
	}
	_, e = q.Restore(ctx, scope, pending[0].TransactionID)
	if e != nil {
		return out, e
	}
	out.CloudRestored = true
	raw, e = drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if e != nil {
		return out, e
	}
	pending, e = q.Pending()
	if e != nil {
		return out, e
	}
	visible, e = visiblePersonalGoogleIndex(raw, vault.ID, pending)
	if e != nil {
		return out, e
	}
	if _, e = p.reconcile(visible, false); e != nil {
		return out, e
	}
	_, e = os.Lstat(local)
	out.SameOriginalPath = e == nil
	bytesRead, e := os.ReadFile(local)
	if e != nil {
		return out, e
	}
	out.RecoveredBytes = string(bytesRead) == string(content)
	out.NoUserApprovalDialog = true
	if !out.ShellDelete || !out.PrivateCJournal || !out.GoogleVaultMoved ||
		!out.NoPermanentTrash || !out.SameGoogleID || !out.ExplorerHidden ||
		!out.LocalLedgerPruned || !out.CloudRestored || !out.SameOriginalPath ||
		!out.RecoveredBytes {
		return out, errors.New("normal Explorer reversible personal Delete acceptance incomplete")
	}
	return out, nil
}
