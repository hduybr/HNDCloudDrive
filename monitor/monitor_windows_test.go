//go:build windows

package monitor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"hnd/clouddrive/journal"
)

func track(name, content string) Track {
	h := sha256.Sum256([]byte(content))
	return Track{Name: name, BaseVersion: "1", BaselineSHA256: hex.EncodeToString(h[:])}
}
func setup(t *testing.T) (string, *journal.Journal) {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	if e := os.Mkdir(root, 0700); e != nil {
		t.Fatal(e)
	}
	q, e := journal.Open(filepath.Join(dir, "queue"))
	if e != nil {
		t.Fatal(e)
	}
	return root, q
}
func write(t *testing.T, path, content string) {
	t.Helper()
	// The stable snapshot handle temporarily excludes writers. Exercise
	// another save after it releases, retrying only sharing violations.
	deadline := time.Now().Add(2 * time.Second)
	for {
		e := os.WriteFile(path, []byte(content), 0600)
		if e == nil {
			return
		}
		if !errors.Is(e, syscall.Errno(32)) || time.Now().After(deadline) {
			t.Fatal(e)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func start(t *testing.T, root string, q *journal.Journal, tr Track) (chan journal.Job, func()) {
	t.Helper()
	m, e := New(root, q, []Track{tr})
	if e != nil {
		t.Fatal(e)
	}
	events := make(chan journal.Job, 32)
	m.OnStage = func(j journal.Job) { events <- j }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(5 * time.Second):
			t.Error("monitor did not stop")
		}
	}
	t.Cleanup(stop)
	return events, stop
}
func expect(t *testing.T, events chan journal.Job, content string) {
	t.Helper()
	select {
	case j := <-events:
		h := sha256.Sum256([]byte(content))
		if j.SHA256 != hex.EncodeToString(h[:]) || j.Size != int64(len(content)) {
			t.Fatal("wrong staged content", j)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("no automatic stage")
	}
}
func none(t *testing.T, events chan journal.Job) {
	t.Helper()
	select {
	case j := <-events:
		t.Fatal("unexpected duplicate stage", j)
	case <-time.After(650 * time.Millisecond):
	}
}
func TestWatchSaveAndAtomicReplace(t *testing.T) {
	root, q := setup(t)
	p := filepath.Join(root, "book.xlsx")
	write(t, p, "original")
	events, stop := start(t, root, q, track("book.xlsx", "original"))
	none(t, events)
	write(t, p, "edited")
	expect(t, events, "edited")
	write(t, p, "edited")
	none(t, events)
	tmp := filepath.Join(root, "temporary-save")
	write(t, tmp, "replacement")
	none(t, events)
	if e := os.Rename(tmp, p); e != nil {
		t.Fatal(e)
	}
	expect(t, events, "replacement")
	stop()
	jobs, e := q.Pending()
	if e != nil || len(jobs) != 2 {
		t.Fatal("wrong queue", jobs, e)
	}
}
func TestStartupRecoveryAndRevert(t *testing.T) {
	root, q := setup(t)
	p := filepath.Join(root, "report.docx")
	write(t, p, "changed while app closed")
	tr := track("report.docx", "base")
	events, stop := start(t, root, q, tr)
	expect(t, events, "changed while app closed")
	stop()
	events, stop = start(t, root, q, tr)
	none(t, events)
	write(t, p, "base")
	expect(t, events, "base")
	stop()
	jobs, e := q.Pending()
	if e != nil || len(jobs) != 2 {
		t.Fatal("lost offline revert", jobs, e)
	}
}
func TestOpenWriterDefersUntilClosed(t *testing.T) {
	root, q := setup(t)
	p := filepath.Join(root, "draft.txt")
	write(t, p, "base")
	events, stop := start(t, root, q, track("draft.txt", "base"))
	none(t, events)
	ptr, e := syscall.UTF16PtrFromString(p)
	if e != nil {
		t.Fatal(e)
	}
	h, e := syscall.CreateFile(ptr, syscall.GENERIC_WRITE, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.CREATE_ALWAYS, 0, 0)
	if e != nil {
		t.Fatal(e)
	}
	w := os.NewFile(uintptr(h), p)
	if w == nil {
		syscall.CloseHandle(h)
		t.Fatal("writer handle")
	}
	defer w.Close()
	if _, e = w.WriteString("complete"); e != nil {
		t.Fatal(e)
	}
	if e = w.Sync(); e != nil {
		t.Fatal(e)
	}
	none(t, events)
	if e = w.Close(); e != nil {
		t.Fatal(e)
	}
	expect(t, events, "complete")
	stop()
}
func TestRejectUntrackedAndMissingFiles(t *testing.T) {
	root, q := setup(t)
	p := filepath.Join(root, "tracked.txt")
	write(t, p, "base")
	events, stop := start(t, root, q, track("tracked.txt", "base"))
	none(t, events)
	write(t, filepath.Join(root, "~$tracked.txt"), "temporary")
	if e := os.Remove(p); e != nil {
		t.Fatal(e)
	}
	none(t, events)
	stop()
	jobs, e := q.Pending()
	if e != nil || len(jobs) != 0 {
		t.Fatal("unexpected upload/deletion")
	}
}
