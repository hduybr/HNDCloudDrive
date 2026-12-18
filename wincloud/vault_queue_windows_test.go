//go:build windows && amd64

package wincloud

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hnd/clouddrive/drive"
)

func exampleVaultNode() drive.NamespaceNode {
	size := int64(5)
	return drive.NamespaceNode{
		File: drive.File{ID: "file-generated-01", Name: "safe.txt", MimeType: "text/plain",
			Version: "4", Size: &size, SHA256: "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"},
		Parent: "fixture-root-01", LocalName: "safe.txt",
	}
}

func TestVaultJournalOnCStageReopenOfflineAndNeverEraseOnFailure(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VaultQueue")
	q, e := OpenVaultQueue(dir, "google-account-01", "fixture-root-01", "safe-vault-01")
	if e != nil {
		t.Fatal(e)
	}
	record, e := q.Stage(exampleVaultNode())
	if e != nil {
		t.Fatal(e)
	}
	if record.State != "pending" {
		t.Fatal("newly staged delete isn't pending")
	}
	// Stage commits and fsyncs before any CFAPI operation can be allowed.
	info, e := os.Stat(q.recordFile(record.TransactionID))
	if e != nil || info.Size() == 0 {
		t.Fatal("staged delete did not reach local disk")
	}
	reopened, e := OpenVaultQueue(dir, "google-account-01", "fixture-root-01", "safe-vault-01")
	if e != nil {
		t.Fatal(e)
	}
	jobs, e := reopened.Pending()
	if e != nil || len(jobs) != 1 || jobs[0].Before.File.ID != "file-generated-01" {
		t.Fatalf("offline crash recovery lost intent: %+v %v", jobs, e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if flushed, e := reopened.FlushOne(ctx, nil); e == nil || flushed {
		t.Fatal("queue flushed without an authorized cloud session")
	}
	jobs, e = reopened.Pending()
	if e != nil || len(jobs) != 1 || jobs[0].State != "pending" {
		t.Fatal("lost pending intent after absent network/cloud session")
	}
	if _, e = q.Stage(exampleVaultNode()); e == nil {
		t.Fatal("duplicate delete overwrote an existing local intent")
	}
	changed := exampleVaultNode()
	changed.File.ID = "other-file-02"
	changed.File.Name = "other.txt"
	changed.LocalName = "other.txt"
	if _, e = q.Stage(changed); e != nil {
		t.Fatal(e)
	}
	jobs, e = q.Pending()
	if e != nil || len(jobs) != 2 {
		t.Fatalf("multiple pending operations weren't retained: %+v %v", jobs, e)
	}
}

// A deferred/cancelled first Delete must never be cloud-moved when the worker
// has verified only a different later transaction's local disappearance.
func TestPersonalVaultFlushSelectsExactJournalTransaction(t *testing.T) {
	q, err := OpenVaultQueue(filepath.Join(t.TempDir(), "VaultQueue"),
		"account", "root-bound", "vault-bound")
	if err != nil {
		t.Fatal(err)
	}
	first := exampleVaultNode()
	first.Parent = "root-bound"
	firstRecord, err := q.Stage(first)
	if err != nil {
		t.Fatal(err)
	}
	second := first
	second.File.ID = "second-file"
	second.File.Name = "second.txt"
	second.LocalName = "second.txt"
	secondRecord, err := q.Stage(second)
	if err != nil {
		t.Fatal(err)
	}
	scope := &drive.MutationScope{Root: drive.File{ID: "root-bound"}}
	ctx := context.Background()
	// A nonexistent transaction is a strict no-op even if two other pending
	// receipts exist: the queue cannot silently pick its first item.
	if moved, err := q.FlushTransactionPersonal(ctx, scope, "different-transaction"); err != nil || moved {
		t.Fatalf("wrong recovery transaction selected pending item: moved=%v err=%v", moved, err)
	}
	// Null scope still proves a matching second transaction was selected;
	// no network call can occur before the root check.
	if moved, err := q.FlushTransactionPersonal(ctx, nil, secondRecord.TransactionID); err == nil || moved {
		t.Fatalf("matching transaction bypassed scope authorization: moved=%v err=%v", moved, err)
	}
	for _, bad := range []string{"", "../unsafe", "slashes/not-allowed"} {
		if moved, err := q.FlushTransactionPersonal(ctx, scope, bad); err == nil || moved {
			t.Fatalf("unsafe transaction was not rejected: %q", bad)
		}
	}
	reopened, err := q.Pending()
	if err != nil || len(reopened) != 2 {
		t.Fatalf("exact transaction test lost immutable receipts: %v %+v", err, reopened)
	}
	if reopened[0].State != "pending" || reopened[1].State != "pending" ||
		firstRecord.TransactionID == secondRecord.TransactionID {
		t.Fatal("transaction selection unexpectedly mutated an unrelated record")
	}
}

func TestCancelledVaultReceiptIsDurableVisibleAndAllowsRetry(t *testing.T) {
	q, err := OpenVaultQueue(filepath.Join(t.TempDir(), "VaultQueue"),
		"account-cancel", "fixture-root-01", "safe-vault-01")
	if err != nil {
		t.Fatal(err)
	}
	before := exampleVaultNode()
	rec, err := q.Stage(before)
	if err != nil {
		t.Fatal(err)
	}
	wrong := before
	wrong.File.Version = "changed"
	if err := q.CancelPendingExact(rec.TransactionID, wrong); err == nil {
		t.Fatal("recovery cancellation accepted a changed Google baseline")
	}
	still, err := q.Pending()
	if err != nil || len(still) != 1 || still[0].State != "pending" {
		t.Fatalf("denied cancellation modified durable C: receipt: %+v %v", still, err)
	}
	if err := q.CancelPendingExact(rec.TransactionID, before); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenVaultQueue(q.dir, q.account, q.root, q.vault)
	if err != nil {
		t.Fatal(err)
	}
	records, err := reopened.Pending()
	if err != nil || len(records) != 1 || records[0].State != "cancelled" ||
		records[0].After.File.ID != "" {
		t.Fatalf("cancellation was not durably recorded as a non-cloud action: %+v %v", records, err)
	}
	raw := drive.NamespaceIndex{
		RootID: "fixture-root-01", Cursor: "fixture",
		Nodes:    map[string]drive.NamespaceNode{before.File.ID: before},
		Departed: map[string]drive.NamespaceNode{},
	}
	visible, err := visiblePersonalGoogleIndex(raw, q.vault, records)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := visible.Nodes[before.File.ID]; !exists {
		t.Fatal("cancelled Delete silently hid the still-existing Google original")
	}
	if _, err := reopened.Stage(before); err != nil {
		t.Fatalf("a fresh later Delete was permanently blocked by the cancellation: %v", err)
	}
}
func TestVaultQueueRejectsCrossAccountTamperAndInvalidRequests(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VaultQueue")
	q, e := OpenVaultQueue(dir, "account-A", "root-B", "vault-C")
	if e != nil {
		t.Fatal(e)
	}
	for _, bad := range []drive.NamespaceNode{
		{File: drive.File{ID: "invalid/../path", Version: "1", Name: "bad.txt", MimeType: "text/plain"}, Parent: "root-B"},
		{File: drive.File{ID: "root-B", Version: "1", Name: "myroot", MimeType: "text/plain"}, Parent: "root-B"},
		{File: drive.File{ID: "ok-name", Version: "1", Name: "escape/parent.txt", MimeType: "text/plain"}, Parent: "root-B"},
	} {
		if _, e = q.Stage(bad); e == nil {
			t.Fatalf("unsafe recovery intent accepted: %+v", bad)
		}
	}
	record, e := q.Stage(exampleVaultNode())
	if e != nil {
		t.Fatal(e)
	}
	file := q.recordFile(record.TransactionID)
	b, e := os.ReadFile(file)
	if e != nil {
		t.Fatal(e)
	}
	var modified VaultRecord
	if e = json.Unmarshal(b, &modified); e != nil {
		t.Fatal(e)
	}
	modified.Account = "not-my-google-account"
	tampered, e := json.Marshal(modified)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(file, tampered, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = q.Pending(); e == nil {
		t.Fatal("cross-account local recovery manifest was trusted")
	}
	second, e := OpenVaultQueue(dir, "other-account", "root-B", "vault-C")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = second.Pending(); e == nil {
		t.Fatal("other account adopted first Google delete journal")
	}
}

func TestVaultQueueFailClosedOnInvalidBaseDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VaultQueue")
	for _, bad := range [][3]string{{"google/name", "root", "vault"}, {"account", "root", "root"}, {"account", "", "vault"}} {
		if _, e := OpenVaultQueue(dir, bad[0], bad[1], bad[2]); e == nil {
			t.Fatalf("unsafe account/vault binding was accepted: %+v", bad)
		}
	}
	if _, e := OpenVaultQueue("relative/path", "account", "root", "vault"); e == nil {
		t.Fatal("relative journal path accepted")
	}
	if !errors.Is(context.Canceled, context.Canceled) {
		t.Fatal("context sanity")
	}
}
