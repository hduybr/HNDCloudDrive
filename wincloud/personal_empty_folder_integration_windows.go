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

// PersonalEmptyFolderReport tests a brand-new synthetic Google folder only.
// No existing personal My Drive file or folder is modified or deleted.
type PersonalEmptyFolderReport struct {
	Fixture, FolderID                                                   string
	ExplorerRemoved, CJournalBeforeCloud, CloudMovedToRecovery, NoTrash bool
	SameGoogleID, LocalLedgerPruned, CloudRestored, LocalFolderReturned bool
}

func CheckPersonalEmptyFolderSynthetic(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out PersonalEmptyFolderReport, err error) {
	if err = workerAccount(ctx, c, s); err != nil {
		return
	}
	account, err := c.AccountID(ctx)
	if err != nil {
		return out, err
	}
	scope, err := drive.NewMutationScope(ctx, c)
	if err != nil {
		return out, err
	}
	out.Fixture = scope.Root.Name
	vault, err := scope.CreateRecoveryVault(ctx)
	if err != nil {
		return out, err
	}
	folderID, err := scope.Reserve(ctx)
	if err != nil {
		return out, err
	}
	out.FolderID = folderID
	created, err := scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: folderID, Parent: scope.Root.ID,
		Name: "Empty-Folder-Only-Test", Directory: true,
	}, nil)
	if err != nil {
		return out, err
	}
	if created.File.MimeType != drive.FolderMime {
		return out, errors.New("synthetic Google folder MIME mismatch")
	}
	raw, err := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return out, err
	}
	visible, err := visiblePersonalGoogleIndex(raw, vault.ID, nil)
	if err != nil {
		return out, err
	}
	dir, err := os.MkdirTemp("", "hnd-personal-empty-folder-")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(dir)
	projection, err := openProjectionNamed(dir, account, visible, personalHydration{c, account}, true, "My Drive (Read Only)")
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, projection.fs.Disconnect()) }()
	placed, err := projection.reconcile(visible, false)
	if err != nil || placed.Created != 1 {
		return out, errors.Join(err, errors.New("synthetic empty Google directory was not projected"))
	}
	q, err := OpenVaultQueue(filepath.Join(dir, "recovery-journal"), account, scope.Root.ID, vault.ID)
	if err != nil {
		return out, err
	}
	w := &personalWriter{p: projection, c: c, scope: scope, vault: q, vaultID: vault.ID, account: account}
	if err = ConfigurePersonalVaultDelete(w); err != nil {
		return out, err
	}
	local, err := projectionPath(projection.fs.path, projection.state.Applied, folderID)
	if err != nil {
		return out, err
	}
	if !projection.cleanEmptyPersonalFolder(created, local) {
		return out, errors.New("synthetic clean empty Google folder was not eligible")
	}
	runCtx, cancel := context.WithTimeout(ctx, 9*time.Second)
	cmd := exec.CommandContext(runCtx, "cmd.exe", "/d", "/c", "rmdir", local)
	output, delErr := cmd.CombinedOutput()
	cancel()
	if delErr != nil {
		return out, errors.Join(delErr, errors.New("Windows RMDIR failed: "+string(output)))
	}
	visiblePath, e := pathExists(local)
	if e != nil || visiblePath {
		return out, errors.Join(e, errors.New("Windows RMDIR did not remove Cloud Files folder"))
	}
	out.ExplorerRemoved = true
	records, err := q.Pending()
	if err != nil || len(records) != 1 || records[0].State != "pending" || records[0].Before.File.ID != folderID {
		return out, errors.Join(err, errors.New("C: recovery journal missing for folder Delete"))
	}
	out.CJournalBeforeCloud = true
	moved, err := w.syncPersonalDeletes(ctx)
	if err != nil || moved != 1 {
		return out, errors.Join(err, errors.New("empty Google folder did not move into Recovery"))
	}
	records, err = q.Pending()
	if err != nil || len(records) != 1 || records[0].State != "moved" {
		return out, errors.Join(err, errors.New("cloud folder move was not acknowledged"))
	}
	remote, err := c.Metadata(ctx, folderID)
	if err != nil {
		return out, err
	}
	out.SameGoogleID = remote.ID == folderID
	out.NoTrash = !remote.Trashed
	raw, err = drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return out, err
	}
	movedFolder, present := raw.Nodes[folderID]
	out.CloudMovedToRecovery = present && movedFolder.Parent == vault.ID
	_, retained := projection.state.Applied.Nodes[folderID]
	out.LocalLedgerPruned = !retained
	if _, err = q.Restore(ctx, scope, records[0].TransactionID); err != nil {
		return out, err
	}
	out.CloudRestored = true
	raw, err = drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return out, err
	}
	records, err = q.Pending()
	if err != nil {
		return out, err
	}
	visible, err = visiblePersonalGoogleIndex(raw, vault.ID, records)
	if err != nil {
		return out, err
	}
	if _, err = projection.reconcile(visible, false); err != nil {
		return out, err
	}
	st, stErr := os.Stat(local)
	out.LocalFolderReturned = stErr == nil && st.IsDir()
	if !out.ExplorerRemoved || !out.CJournalBeforeCloud || !out.CloudMovedToRecovery ||
		!out.NoTrash || !out.SameGoogleID || !out.LocalLedgerPruned || !out.CloudRestored ||
		!out.LocalFolderReturned {
		return out, errors.New("synthetic empty folder Delete-to-Recovery acceptance incomplete")
	}
	return out, nil
}
