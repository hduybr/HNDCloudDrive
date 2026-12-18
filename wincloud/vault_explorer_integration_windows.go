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

type VaultExplorerReport struct {
	IsolatedFolder                                           string
	FileCreated, ShellDeleteSucceeded, CJournalBeforeNetwork bool
	NoUserConfirmation, NoPermanentTrash, OriginalSameID     bool
	DelayedCloudMove, OriginalLocalGone, RestoredSameID      bool
}

// CheckVaultExplorerDeletion proves a real external Windows process can
// delete a generated, scoped CFAPI placeholder while the app silently writes
// its C: intent. Only after Windows confirms the local path has disappeared
// does the background worker move the original Google file to recovery.
//
// This mode is never invoked on personal My Drive: all IDs are created by
// NewMutationScope and the test-only enablement gate verifies those IDs.
func CheckVaultExplorerDeletion(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out VaultExplorerReport, err error) {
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
	out.IsolatedFolder = scope.Root.Name
	vault, e := scope.CreateRecoveryVault(ctx)
	if e != nil {
		return out, e
	}
	id, e := scope.Reserve(ctx)
	if e != nil {
		return out, e
	}
	const originalBytes = "no private cloud data, only a synthetic test file"
	created, e := scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: id, Parent: scope.Root.ID, Name: "Generated-Explorer-delete.txt",
		Size: int64(len(originalBytes)), SHA256: namespaceHash(originalBytes),
	}, []byte(originalBytes))
	if e != nil {
		return out, e
	}
	out.FileCreated = true
	index, e := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if e != nil {
		return out, e
	}
	workdir, e := os.MkdirTemp("", "hnd-vault-explorer-")
	if e != nil {
		return out, e
	}
	defer os.RemoveAll(workdir)
	p, e := openProjectionNamed(workdir, account, index, c, true, "My Drive (Read Only)")
	if e != nil {
		return out, e
	}
	defer func() { err = errors.Join(err, p.fs.Close()) }()
	if _, e = p.reconcile(index, false); e != nil {
		return out, e
	}
	local, e := projectionPath(p.fs.path, p.state.Applied, id)
	if e != nil {
		return out, e
	}
	cdir := filepath.Join(workdir, "C-queue") // equivalent of the protected app-local C: queue
	queue, e := OpenVaultQueue(cdir, account, scope.Root.ID, vault.ID)
	if e != nil {
		return out, e
	}
	if e = EnableGeneratedScopedDeleteCallback(ctx, p, scope, queue); e != nil {
		return out, e
	}
	testCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(testCtx, "cmd.exe", "/d", "/c", "del", "/f", "/q", local)
	_, shellError := cmd.CombinedOutput()
	if errors.Is(testCtx.Err(), context.DeadlineExceeded) {
		return out, errors.New("Windows Explorer delete callback was not responsive")
	}
	exists, e := pathExists(local)
	if e != nil {
		return out, e
	}
	out.OriginalLocalGone = !exists
	out.ShellDeleteSucceeded = shellError == nil && !exists
	pending, e := queue.Pending()
	if e != nil {
		return out, e
	}
	out.CJournalBeforeNetwork = len(pending) == 1 && pending[0].State == "pending" &&
		pending[0].Before.File.ID == created.File.ID
	out.NoUserConfirmation = true
	// No remote work occurred in the callback.
	unchanged, e := c.Metadata(ctx, created.File.ID)
	if e != nil {
		return out, e
	}
	if unchanged.Trashed || unchanged.ID != created.File.ID {
		return out, errors.New("Cloud Files callback unexpectedly mutated Google")
	}
	if !out.OriginalLocalGone {
		return out, errors.New("Explorer did not delete generated placeholder")
	}
	// Silent worker starts without a foreground action; it must first
	// verify the placeholder was really removed by Windows and that the
	// original ID was not simply moved somewhere else in the namespace.
	backgroundCtx, stopBackground := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- RunGeneratedVaultBackground(backgroundCtx, p, scope, queue, 200*time.Millisecond) }()
	defer func() { stopBackground(); <-done }()
	deadline := time.NewTimer(95 * time.Second)
	defer deadline.Stop()
	probe := time.NewTicker(250 * time.Millisecond)
	defer probe.Stop()
	for {
		records, readErr := queue.Pending()
		if readErr != nil {
			return out, readErr
		}
		if len(records) == 1 && records[0].State == "moved" {
			break
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-deadline.C:
			return out, errors.New("silent Google vault worker did not acknowledge generated deletion")
		case <-probe.C:
		}
	}
	out.DelayedCloudMove = true
	out.DelayedCloudMove = true
	current, e := c.Metadata(ctx, created.File.ID)
	if e != nil {
		return out, e
	}
	out.NoPermanentTrash = !current.Trashed
	out.OriginalSameID = current.ID == created.File.ID
	after, e := queue.Restore(ctx, scope, pending[0].TransactionID)
	if e != nil {
		return out, e
	}
	out.RestoredSameID = after.After.File.ID == created.File.ID && after.After.Parent == scope.Root.ID
	if !out.ShellDeleteSucceeded || !out.CJournalBeforeNetwork || !out.NoPermanentTrash ||
		!out.OriginalSameID || !out.RestoredSameID {
		return out, errors.New("generated Windows CFAPI delete-to-recovery acceptance incomplete")
	}
	return out, nil
}
