//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"hnd/clouddrive/drive"
)

func isolatedPersonalEmptyFolder(t *testing.T) (*dynamicProjection, string) {
	t.Helper()
	const folderID = "isolated-empty-folder"
	index := drive.NamespaceIndex{
		RootID: "isolated-personal-folder-root",
		Cursor: "test",
		Nodes: map[string]drive.NamespaceNode{
			folderID: {
				File:   drive.File{ID: folderID, Name: "EmptyFolder", MimeType: drive.FolderMime, Version: "1"},
				Parent: "isolated-personal-folder-root", LocalName: "EmptyFolder",
			},
		},
		Departed: map[string]drive.NamespaceNode{},
	}
	p, err := openProjectionNamed(t.TempDir(), "isolated-folder-account", index, nil, true, "My Drive (Read Only)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if p.fs != nil {
			if e := p.fs.Close(); e != nil {
				t.Errorf("isolated Cloud Files cleanup: %v", e)
			}
		}
	})
	report, err := p.reconcile(index, false)
	if err != nil || report.Created != 1 {
		t.Fatalf("isolated empty Google folder projection failed: %+v %v", report, err)
	}
	full, err := projectionPath(p.fs.path, p.state.Applied, folderID)
	if err != nil {
		t.Fatal(err)
	}
	return p, full
}

func TestPersonalEmptyFolderRequiresBothEmptyLedgerAndEmptyNTFS(t *testing.T) {
	p, full := isolatedPersonalEmptyFolder(t)
	node := p.state.Applied.Nodes["isolated-empty-folder"]
	if !p.cleanEmptyPersonalFolder(node, full) {
		t.Fatal("clean isolated CFAPI folder was not eligible for safe recovery")
	}
	withChild := copyProjection(p.state.Applied)
	withChild.Nodes["cloud-child"] = drive.NamespaceNode{
		File:   drive.File{ID: "cloud-child", Name: "child.txt", MimeType: "text/plain", Version: "1"},
		Parent: node.File.ID, LocalName: "child.txt",
	}
	if emptyEnrolledFolder(withChild, node.File.ID) {
		t.Fatal("Google folder with registered descendants was incorrectly eligible")
	}
	unknown := filepath.Join(full, "unregistered.txt")
	if e := os.WriteFile(unknown, []byte("not yet uploaded"), 0600); e != nil {
		t.Fatal(e)
	}
	defer os.Remove(unknown)
	if p.cleanEmptyPersonalFolder(node, full) {
		t.Fatal("Google folder containing unknown local data was eligible for Delete")
	}
}

func TestMyDriveReopensJournalledEmptyFolderAfterWindowsExplorerDelete(t *testing.T) {
	p, full := isolatedPersonalEmptyFolder(t)
	node := p.state.Applied.Nodes["isolated-empty-folder"]
	q, err := OpenVaultQueue(filepath.Join(filepath.Dir(p.file), "recovery-journal"),
		p.state.Account, p.state.Applied.RootID, "isolated-recovery-vault")
	if err != nil {
		t.Fatal(err)
	}
	w := &personalWriter{
		p: p, scope: &drive.MutationScope{Root: drive.File{ID: p.state.Applied.RootID}},
		vault: q, vaultID: "isolated-recovery-vault", account: p.state.Account,
	}
	if err = ConfigurePersonalVaultDelete(w); err != nil {
		t.Fatal(err)
	}
	if !p.cleanEmptyPersonalFolder(node, full) {
		t.Fatal("folder not accepted by local metadata preflight")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "cmd.exe", "/d", "/c", "rmdir", full)
	raw, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("Windows RMDIR hung in CFAPI callback: %s, %v", raw, ctx.Err())
	}
	if err != nil {
		t.Fatalf("Windows could not delete registered empty folder: %s, %v", raw, err)
	}
	if _, err = os.Lstat(full); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Windows did not remove empty folder after journalled callback: %v", err)
	}
	receipts, err := q.Pending()
	if err != nil || len(receipts) != 1 || receipts[0].State != "pending" ||
		receipts[0].Before.File.ID != node.File.ID {
		t.Fatalf("CFAPI Delete did not durably stage original directory ID: %+v %v", receipts, err)
	}
	if err = p.fs.Disconnect(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openProjectionNamed(filepath.Dir(p.file), p.state.Account, p.state.Applied,
		nil, false, "My Drive (Read Only)")
	if err != nil {
		t.Fatalf("reconnect refused legitimate empty-folder Delete receipt: %v", err)
	}
	// Cleanup owns registration. Transfer it to the live connection.
	p.fs = reopened.fs
	if _, err = os.Lstat(full); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("offline reconnect silently resurrected folder: %v", err)
	}
}

// When Windows notified Delete but did not actually remove the folder,
// the private receipt must become a visible cancellation only AFTER grace
// and exact original CFAPI identity verification; no Google call occurs.
func TestPersonalCancelledDeleteReleasesOriginalAfterGrace(t *testing.T) {
	p, full := isolatedPersonalEmptyFolder(t)
	before := p.state.Applied.Nodes["isolated-empty-folder"]
	q, err := OpenVaultQueue(filepath.Join(filepath.Dir(p.file), "recovery-journal"),
		p.state.Account, p.state.Applied.RootID, "isolated-recovery-vault")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := q.Stage(before)
	if err != nil {
		t.Fatal(err)
	}
	w := &personalWriter{p: p, vault: q}
	if cancelled, err := w.maybeCancelIntactDelete(rec, before); err != nil || cancelled {
		t.Fatalf("recent Delete was cancelled before Windows could finish: cancelled=%v err=%v", cancelled, err)
	}
	records, err := q.Pending()
	if err != nil || records[0].State != "pending" {
		t.Fatal("recent receipt did not remain pending")
	}
	rec.CreatedAt = time.Now().UTC().Add(-2 * cancelledDeleteGrace).Format(time.RFC3339Nano)
	q.mu.Lock()
	err = q.saveLocked(rec)
	q.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if cancelled, err := w.maybeCancelIntactDelete(rec, before); err != nil || !cancelled {
		t.Fatalf("intact aged Delete could not be cancelled locally: cancelled=%v err=%v", cancelled, err)
	}
	if _, err := os.Lstat(full); err != nil {
		t.Fatalf("local original was touched during cancellation: %v", err)
	}
	records, err = q.Pending()
	if err != nil || len(records) != 1 || records[0].State != "cancelled" {
		t.Fatalf("cancelled receipt not durable: %+v %v", records, err)
	}
	if _, err := q.Stage(before); err != nil {
		t.Fatalf("new future Delete cannot stage after prior cancellation: %v", err)
	}
}
func TestMyDriveRefusesMissingEmptyFolderWithoutExactCRecoveryReceipt(t *testing.T) {
	p, full := isolatedPersonalEmptyFolder(t)
	p.fs.provider.mu.Lock()
	p.fs.provider.stageScopedDelete = func(*callbackInfo) error { return nil }
	p.fs.provider.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "cmd.exe", "/d", "/c", "rmdir", full).CombinedOutput()
	if err != nil {
		t.Fatalf("isolated directory removal failed: %s: %v", raw, err)
	}
	if _, err = os.Lstat(full); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unregistered Delete did not remove isolated test folder: %v", err)
	}
	if err = p.fs.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if reopened, err := openProjectionNamed(filepath.Dir(p.file), p.state.Account,
		p.state.Applied, nil, false, "My Drive (Read Only)"); err == nil {
		_ = reopened.fs.Close()
		t.Fatal("Google Z: reopened a missing directory without a durable C: Delete receipt")
	}
}
