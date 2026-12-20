package workspace

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"hnd/clouddrive/journal"
)

func testBinding() LedgerBinding {
	return LedgerBinding{scope, bytesOf("session-account").SHA256, "folder", bytesOf("local-dir").SHA256}
}

func TestVerifiedUploadReceiptPrecedesJournalAck(t *testing.T) {
	ctx := context.Background()
	ld := filepath.Join(t.TempDir(), "ledger")
	bind := testBinding()
	l, e := OpenReceiptLedger(ld, bind, true)
	if e != nil {
		t.Fatal(e)
	}
	qdir, idir := t.TempDir(), t.TempDir()
	q, e := journal.Open(qdir)
	if e != nil {
		t.Fatal(e)
	}
	j, e := q.Stage("note.txt", "", strings.NewReader("saved"))
	if e != nil {
		t.Fatal(e)
	}
	remote := &fakeStore{objects: map[string]savedObject{}}
	stop := errors.New("stopped after durable receipt")
	p := Publisher{Scope: scope, DocumentName: "note.txt", IntentDir: idir, Provider: remote, BeforePublish: l.CanPublish, BeforeAck: func(c context.Context, r Revision) error {
		if e := l.ConfirmUpload(c, r); e != nil {
			return e
		}
		return stop
	}}
	if ok, e := q.FlushOne(ctx, p); ok || !errors.Is(e, stop) {
		t.Fatal(ok, e)
	}
	l, e = OpenReceiptLedger(ld, bind, false)
	if e != nil {
		t.Fatal(e)
	}
	known, e := l.Current()
	if e != nil || known.ID != j.ID {
		t.Fatal(known, e)
	}
	q, e = journal.Open(qdir)
	if e != nil {
		t.Fatal(e)
	}
	p.BeforePublish = l.CanPublish
	p.BeforeAck = l.ConfirmUpload
	if ok, e := q.FlushOne(ctx, p); !ok || e != nil {
		t.Fatal(ok, e)
	}
	pending, e := q.Pending()
	if remote.posts != 1 || remote.reserve != 1 || len(pending) != 0 || e != nil {
		t.Fatal(pending, e)
	}
}
func TestReceiptRejectsMismatchedEnrollmentAndCannotGoBack(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "ledger")
	b := testBinding()
	l, e := OpenReceiptLedger(dir, b, true)
	if e != nil {
		t.Fatal(e)
	}
	r0, r1 := rev("a", "", "old"), rev("b", "a", "new")
	if e = l.ConfirmApply(ctx, "", r0); e != nil {
		t.Fatal(e)
	}
	if e = l.ConfirmApply(ctx, r0.ID, r1); e != nil {
		t.Fatal(e)
	}
	if e = l.ConfirmApply(ctx, "", r0); !errors.Is(e, ErrReceipt) {
		t.Fatal("receipt rolled back", e)
	}
	for _, other := range []LedgerBinding{
		{b.Scope, bytesOf("other-account").SHA256, b.FolderID, b.LocalRootKey},
		{b.Scope, b.AccountKey, "other-folder", b.LocalRootKey},
		{b.Scope, b.AccountKey, b.FolderID, bytesOf("other-root").SHA256},
	} {
		if _, e = OpenReceiptLedger(dir, other, false); !errors.Is(e, ErrReceipt) {
			t.Fatal("binding crossed", e)
		}
	}
	if got, e := l.Current(); e != nil || got != r1 {
		t.Fatal(got, e)
	}
}
