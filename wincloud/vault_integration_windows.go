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

type VaultIntegrationReport struct {
	IsolatedFolder                                               string
	StagedOnC, OfflineQueued, Restarted, SameCloudID, NotTrashed bool
	MovedToVault, DuplicateReplaySafe, RestoredSameID            bool
	ConflictHeld, OriginalCloudUnchanged, NoPersonalCloudWrites  bool
	FolderSubtreeRetained                                        bool
	LocalIntents                                                 int
}

// CheckVaultIntegration is the only live backend acceptance for this stage.
// NewMutationScope creates an entirely new Google Drive test folder; no
// personal My Drive root/ID, user file or account credential is mutated.
// It exercises actual Google conditional moves, offline durable C: intents,
// ambiguous response replay, same-ID restoration and remote-change conflict.
func CheckVaultIntegration(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out VaultIntegrationReport, err error) {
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
	userCache, e := os.UserCacheDir()
	if e != nil {
		return out, e
	}
	parent := filepath.Join(userCache, "HNDCloudDrive", "VaultIntegration")
	if e = os.MkdirAll(parent, 0700); e != nil {
		return out, e
	}
	temp, e := os.MkdirTemp(parent, "fixture-")
	if e != nil {
		return out, e
	}
	defer os.RemoveAll(temp) // only the newly-generated local integration directory
	queue, e := OpenVaultQueue(temp, account, scope.Root.ID, vault.ID)
	if e != nil {
		return out, e
	}
	addFile := func(name, body string, parent string) (drive.NamespaceNode, error) {
		id, e := scope.Reserve(ctx)
		if e != nil {
			return drive.NamespaceNode{}, e
		}
		return scope.Apply(ctx, drive.NamespaceMutation{
			Kind: "create", ID: id, Parent: parent, Name: name,
			Size: int64(len(body)), SHA256: namespaceHash(body),
		}, []byte(body))
	}
	original, e := addFile("Local-delete-preserves-cloud.txt",
		"generated fixture: deleted locally, durable on C then moved to recovery", scope.Root.ID)
	if e != nil {
		return out, e
	}
	rec, e := queue.Stage(original)
	if e != nil {
		return out, e
	}
	out.StagedOnC = true
	out.LocalIntents = 1

	// Artificial no-network state: cancel before any HTTP request; C:
	// intent must persist and cloud file remain in its original folder.
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, e = queue.FlushOne(stopped, scope); e == nil {
		return out, errors.New("offline queue falsely acknowledged")
	}
	reopened, e := OpenVaultQueue(temp, account, scope.Root.ID, vault.ID)
	if e != nil {
		return out, e
	}
	jobs, e := reopened.Pending()
	if e != nil || len(jobs) != 1 || jobs[0].State != "pending" {
		return out, errors.New("crash/offline recovery journal missing")
	}
	out.OfflineQueued = true
	out.Restarted = true
	f, e := c.Metadata(ctx, original.File.ID)
	if e != nil || f.Trashed || f.ID != original.File.ID {
		return out, errors.New("offline delete changed original cloud file")
	}

	moved, e := reopened.FlushOne(ctx, scope)
	if e != nil || !moved {
		return out, errors.Join(e, errors.New("recovery vault move not acknowledged"))
	}
	jobs, e = reopened.Pending()
	if e != nil || len(jobs) != 1 || jobs[0].State != "moved" {
		return out, errors.New("durable vault acknowledgement missing")
	}
	out.MovedToVault = true
	out.SameCloudID = jobs[0].After.File.ID == original.File.ID
	f, e = c.Metadata(ctx, original.File.ID)
	if e != nil || f.Trashed || f.ID != original.File.ID {
		return out, errors.New("Google file trashed or changed identity")
	}
	out.NotTrashed = true
	if did, e := reopened.FlushOne(ctx, scope); e != nil || did {
		return out, errors.New("completed recovery retried or duplicated cloud operation")
	}
	out.DuplicateReplaySafe = true
	restored, e := reopened.Restore(ctx, scope, rec.TransactionID)
	if e != nil {
		return out, e
	}
	out.RestoredSameID = restored.State == "restored" && restored.After.File.ID == original.File.ID &&
		restored.After.Parent == scope.Root.ID

	// Simulate server committed, process crashed before C: acknowledgement.
	second, e := addFile("Ambiguous-network-response.txt", "never make a duplicate", scope.Root.ID)
	if e != nil {
		return out, e
	}
	secondRec, e := reopened.Stage(second)
	if e != nil {
		return out, e
	}
	out.LocalIntents++
	if _, e = scope.MoveToRecovery(ctx, second, vault.ID); e != nil {
		return out, e
	}
	reconnected, e := OpenVaultQueue(temp, account, scope.Root.ID, vault.ID)
	if e != nil {
		return out, e
	}
	moved, e = reconnected.FlushOne(ctx, scope)
	if e != nil || !moved {
		return out, errors.New("ambiguous acknowledgement replay lost source identity")
	}
	if _, e = reconnected.Restore(ctx, scope, secondRec.TransactionID); e != nil {
		return out, e
	}

	// Independent remote metadata conflict: same file ID, but different
	// name/version. Our pending local delete MUST NOT move it to the vault.
	third, e := addFile("Conflict-before-delete.txt", "another client renamed this", scope.Root.ID)
	if e != nil {
		return out, e
	}
	if _, e = reconnected.Stage(third); e != nil {
		return out, e
	}
	out.LocalIntents++
	_, e = scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "move", ID: third.File.ID, Parent: third.Parent,
		Name: "Changed-by-another-client.txt", Before: third,
		Size: *third.File.Size, SHA256: third.File.SHA256,
	}, []byte("another client renamed this"))
	if e != nil {
		return out, e
	}
	if _, e = reconnected.FlushOne(ctx, scope); !errors.Is(e, journal.ErrConflict) {
		return out, errors.New("stale local deletion did not hold a cloud conflict")
	}
	pending, e := reconnected.Pending()
	if e != nil {
		return out, e
	}
	for _, candidate := range pending {
		if candidate.Before.File.ID == third.File.ID && candidate.State == "conflict" {
			out.ConflictHeld = true
		}
	}
	current, e := c.Metadata(ctx, third.File.ID)
	if e != nil {
		return out, e
	}
	out.OriginalCloudUnchanged = !current.Trashed && current.Name == "Changed-by-another-client.txt"

	// A folder move is one conditional metadata operation: the child
	// retains its Google ID and parent. Restore gives the subtree back.
	dirID, e := scope.Reserve(ctx)
	if e != nil {
		return out, e
	}
	folder, e := scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: dirID, Parent: scope.Root.ID, Name: "Folder-with-child", Directory: true,
	}, nil)
	if e != nil {
		return out, e
	}
	child, e := addFile("child.txt", "child data is never uploaded again", folder.File.ID)
	if e != nil {
		return out, e
	}
	if _, e = reconnected.Stage(folder); e != nil {
		return out, e
	}
	out.LocalIntents++
	moved, e = reconnected.FlushOne(ctx, scope)
	if e != nil || !moved {
		return out, errors.Join(e, errors.New("folder recovery move failed"))
	}
	current, e = c.Metadata(ctx, child.File.ID)
	if e != nil || current.Trashed || current.ID != child.File.ID {
		return out, errors.New("recovery folder lost nested child")
	}
	after, e := reconnected.Pending()
	if e != nil {
		return out, e
	}
	for _, r := range after {
		if r.Before.File.ID == folder.File.ID && r.State == "moved" {
			if _, e = reconnected.Restore(ctx, scope, r.TransactionID); e != nil {
				return out, e
			}
			out.FolderSubtreeRetained = true
		}
	}
	out.NoPersonalCloudWrites = true
	if !out.StagedOnC || !out.OfflineQueued || !out.Restarted || !out.SameCloudID ||
		!out.NotTrashed || !out.MovedToVault || !out.DuplicateReplaySafe ||
		!out.RestoredSameID || !out.ConflictHeld || !out.OriginalCloudUnchanged ||
		!out.FolderSubtreeRetained {
		return out, errors.New("isolated recovery acceptance incomplete")
	}
	return out, nil
}
