//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"hnd/clouddrive/drive"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"
)

func TestPersonalCloseWakeCoalescesWithoutBlocking(t *testing.T) {
	wake := make(chan struct{}, 1)
	start := time.Now()
	for i := 0; i < 100000; i++ {
		notifyPersonalLocalClose(wake)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("Cloud Files close callback was delayed by wake signaling")
	}
	if len(wake) != 1 {
		t.Fatalf("close notifications did not coalesce: got %d", len(wake))
	}
	<-wake
	notifyPersonalLocalClose(nil)
	if len(wake) != 0 {
		t.Fatal("nil wake produced an unexpected event")
	}
}

func TestPersonalCloseWakeIsWiredToBoundCFAPICallback(t *testing.T) {
	p, _ := isolatedPersonalEmptyFolder(t)
	q, err := OpenVaultQueue(filepath.Join(filepath.Dir(p.file), "recovery-journal"),
		p.state.Account, p.state.Applied.RootID, "isolated-recovery-vault")
	if err != nil {
		t.Fatal(err)
	}
	writer := &personalWriter{
		p: p, vault: q, vaultID: "isolated-recovery-vault",
		scope:   &drive.MutationScope{Root: drive.File{ID: p.state.Applied.RootID}},
		account: p.state.Account, localWake: make(chan struct{}, 1),
	}
	if err := ConfigurePersonalVaultDelete(writer); err != nil {
		t.Fatal(err)
	}
	p.fs.provider.mu.Lock()
	onClose := p.fs.provider.onFileClose
	p.fs.provider.mu.Unlock()
	if onClose == nil {
		t.Fatal("no CFAPI file-close callback registered")
	}
	id := []byte("isolated-empty-folder")
	onClose(&callbackInfo{Identity: unsafe.Pointer(&id[0]), IdentityLength: uint32(len(id))})
	if len(writer.localWake) != 1 {
		t.Fatal("registered Cloud Files close did not wake private C: capture")
	}
	<-writer.localWake
	invalid := []byte("HND1|not-a-real-id|bad-checksum")
	onClose(&callbackInfo{Identity: unsafe.Pointer(&invalid[0]), IdentityLength: uint32(len(invalid))})
	if len(writer.localWake) != 0 {
		t.Fatal("invalid Cloud Files identity woke the worker")
	}
	onClose(nil)
	if len(writer.localWake) != 0 {
		t.Fatal("nil Windows file-close callback woke the worker")
	}
}

func TestActualEditedCFAPIRootWatchCanWakeAndSaveExactCBytes(t *testing.T) {
	p, full := isolatedCFAPIMutationDocument(t, "My Drive (Read Only)")
	defer p.fs.Close()
	node := p.state.Applied.Nodes["safe-isolated-file"]
	p.source.mu.Lock()
	p.source.source = verifiedBytes{meta: node.File, data: []byte("generated isolated Cloud Files fixture")}
	p.source.mu.Unlock()
	queue, err := p.queue()
	if err != nil {
		t.Fatal(err)
	}
	vault, err := OpenVaultQueue(filepath.Join(filepath.Dir(p.file), "recovery-journal"),
		p.state.Account, p.state.Applied.RootID, "isolated-recovery-vault")
	if err != nil {
		t.Fatal(err)
	}
	writer := &personalWriter{
		p: p, q: queue, vault: vault, vaultID: "isolated-recovery-vault",
		scope:   &drive.MutationScope{Root: drive.File{ID: p.state.Applied.RootID}},
		account: p.state.Account, localWake: make(chan struct{}, 1),
	}
	if err := ConfigurePersonalVaultDelete(writer); err != nil {
		t.Fatal(err)
	}
	// Prove that the NTFS watcher works independently of optional CFAPI
	// FILE_CLOSE_COMPLETION callbacks (which may not fire on this Windows build).
	p.fs.provider.mu.Lock()
	p.fs.provider.onFileClose = nil
	p.fs.provider.mu.Unlock()
	// Verify actual Windows NTFS notification instead of assuming a
	// Cloud Files close callback always fires for ordinary editors.
	watchCtx, stopWatch := context.WithCancel(context.Background())
	ready := make(chan struct{})
	watchErr := make(chan error, 1)
	go func() { watchErr <- watchPersonalRootChanges(watchCtx, p.fs.path, writer.localWake, ready) }()
	select {
	case <-ready:
	case err := <-watchErr:
		stopWatch()
		t.Fatalf("Windows native root watcher could not start: %v", err)
	case <-time.After(3 * time.Second):
		stopWatch()
		t.Fatal("Windows native root watcher did not initialize")
	}
	defer func() {
		stopWatch()
		select {
		case err := <-watchErr:
			if err != nil {
				t.Errorf("Windows root watcher failed on shutdown: %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Error("Windows root watcher did not close its handle")
		}
	}()
	edited := bytes.Repeat([]byte("W"), int(*node.File.Size))
	if err := os.WriteFile(full, edited, 0600); err != nil {
		t.Fatalf("cannot edit isolated native Cloud Files document: %v", err)
	}
	// The real NTFS notification must wake after an actual file write.
	// A mocked CFAPI close callback is not sufficient for acceptance.
	select {
	case <-writer.localWake:
	case <-time.After(3 * time.Second):
		t.Fatal("real Windows NTFS changed file did not wake C: capture")
	}
	report, err := writer.SyncOneCycle(context.Background(), p.state.Applied, false)
	if err != nil || report.Captured != 1 || report.Pending != 1 {
		t.Fatalf("event-triggered offline C: capture not durable: %+v %v", report, err)
	}
	jobs, err := queue.pending()
	if err != nil || len(jobs) != 1 || !bytes.Equal(jobs[0].Intent.Data, edited) {
		t.Fatalf("offline C: snapshot mismatch after real native file-close: %v", err)
	}
	got, err := os.ReadFile(full)
	if err != nil || !bytes.Equal(got, edited) {
		t.Fatalf("event-driven capture altered original local bytes: %v", err)
	}
}
