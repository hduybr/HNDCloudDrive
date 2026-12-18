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

// MultiPersonalDeleteReport runs exclusively on freshly generated Google
// folders. Pending A remains physically present (simulated cancelled Delete),
// while normal Windows RMDIR removes B. Verify cloud move targets ONLY B.
type MultiPersonalDeleteReport struct {
	Fixture, A, B                                                                    string
	FirstUnchanged, SecondMoved, CancelledVisible, SecondRestored, FirstStillPresent bool
}

func CheckPersonalMultiDeleteSynthetic(ctx context.Context, c *drive.Client, store *auth.WindowsStore) (out MultiPersonalDeleteReport, err error) {
	if err = workerAccount(ctx, c, store); err != nil {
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
	ids := make([]string, 0, 2)
	for _, name := range []string{"Pending-Cancelled-A", "Deleted-B"} {
		id, reserveErr := scope.Reserve(ctx)
		if reserveErr != nil {
			return out, reserveErr
		}
		_, applyErr := scope.Apply(ctx, drive.NamespaceMutation{Kind: "create", ID: id, Parent: scope.Root.ID, Name: name, Directory: true}, nil)
		if applyErr != nil {
			return out, applyErr
		}
		ids = append(ids, id)
	}
	out.A, out.B = ids[0], ids[1]
	raw, err := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return out, err
	}
	visible, err := visiblePersonalGoogleIndex(raw, vault.ID, nil)
	if err != nil {
		return out, err
	}
	dir, err := os.MkdirTemp("", "hnd-multi-delete-")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(dir)
	projection, err := openProjectionNamed(dir, account, visible, personalHydration{c, account}, true, "My Drive (Read Only)")
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, projection.fs.Disconnect()) }()
	report, err := projection.reconcile(visible, false)
	if err != nil || report.Created != 2 {
		return out, errors.Join(err, errors.New("two empty Google folders not projected"))
	}
	q, err := OpenVaultQueue(filepath.Join(dir, "recovery-journal"), account, scope.Root.ID, vault.ID)
	if err != nil {
		return out, err
	}
	w := &personalWriter{p: projection, c: c, scope: scope, vault: q, vaultID: vault.ID, account: account}
	if err = ConfigurePersonalVaultDelete(w); err != nil {
		return out, err
	}
	first := projection.state.Applied.Nodes[ids[0]]
	second := projection.state.Applied.Nodes[ids[1]]
	firstPath, err := projectionPath(projection.fs.path, projection.state.Applied, ids[0])
	if err != nil {
		return out, err
	}
	secondPath, err := projectionPath(projection.fs.path, projection.state.Applied, ids[1])
	if err != nil {
		return out, err
	}
	if !projection.cleanEmptyPersonalFolder(first, firstPath) || !projection.cleanEmptyPersonalFolder(second, secondPath) {
		return out, errors.New("new Google directories not clean")
	}
	firstRec, err := q.Stage(first)
	if err != nil {
		return out, err
	} // simulate cancelled Windows callback
	runCtx, cancel := context.WithTimeout(ctx, 9*time.Second)
	output, deleteErr := exec.CommandContext(runCtx, "cmd.exe", "/d", "/c", "rmdir", secondPath).CombinedOutput()
	cancel()
	if deleteErr != nil {
		return out, errors.Join(deleteErr, errors.New("second Windows RMDIR failed: "+string(output)))
	}
	records, err := q.Pending()
	if err != nil || len(records) != 2 {
		return out, errors.Join(err, errors.New("two durable Delete receipts expected"))
	}
	moved, err := w.syncPersonalDeletes(ctx)
	if err != nil || moved != 1 {
		return out, errors.Join(err, errors.New("second deletion was not independently moved"))
	}
	records, err = q.Pending()
	if err != nil {
		return out, err
	}
	var secondRec VaultRecord
	firstPending, secondDone := false, false
	for _, r := range records {
		if r.Before.File.ID == ids[0] {
			firstPending = r.State == "pending"
		}
		if r.Before.File.ID == ids[1] {
			secondDone = r.State == "moved"
			secondRec = r
		}
	}
	if !firstPending || !secondDone {
		return out, errors.New("wrong queued Google Delete transaction selected")
	}
	remoteA, err := scopeVerifyParent(ctx, c, ids[0], scope.Root.ID)
	if err != nil {
		return out, err
	}
	remoteB, err := scopeVerifyParent(ctx, c, ids[1], vault.ID)
	if err != nil {
		return out, err
	}
	out.FirstUnchanged = remoteA
	out.SecondMoved = remoteB
	if !out.FirstUnchanged || !out.SecondMoved {
		return out, errors.New("Google A/B folder parents were changed incorrectly")
	}
	// Simulate the normal grace period without waiting for wall clock.
	firstRec.CreatedAt = time.Now().UTC().Add(-2 * cancelledDeleteGrace).Format(time.RFC3339Nano)
	q.mu.Lock()
	err = q.saveLocked(firstRec)
	q.mu.Unlock()
	if err != nil {
		return out, err
	}
	cancelled, err := w.maybeCancelIntactDelete(firstRec, first)
	if err != nil || !cancelled {
		return out, errors.Join(err, errors.New("original intact pending receipt did not cancel"))
	}
	records, err = q.Pending()
	if err != nil {
		return out, err
	}
	raw, err = drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return out, err
	}
	visible, err = visiblePersonalGoogleIndex(raw, vault.ID, records)
	if err != nil {
		return out, err
	}
	_, out.CancelledVisible = visible.Nodes[ids[0]]
	if _, err = q.Restore(ctx, scope, secondRec.TransactionID); err != nil {
		return out, err
	}
	out.SecondRestored, err = scopeVerifyParent(ctx, c, ids[1], scope.Root.ID)
	if err != nil {
		return out, err
	}
	_, statErr := os.Lstat(firstPath)
	out.FirstStillPresent = statErr == nil
	if !out.CancelledVisible || !out.SecondRestored || !out.FirstStillPresent {
		return out, errors.New("multi-Delete cancellation and Restore acceptance failed")
	}
	return out, nil
}

func scopeVerifyParent(ctx context.Context, c *drive.Client, id, parent string) (bool, error) {
	index, err := drive.BootstrapNamespace(ctx, c, parent, drive.DefaultNamespaceLimits())
	if err != nil {
		return false, err
	}
	n, ok := index.Nodes[id]
	return ok && n.Parent == parent, nil
}
