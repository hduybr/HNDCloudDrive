//go:build windows && amd64

package wincloud

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The local kernel watcher must handle bursty/nested changes without growing
// memory, creating extra cloud workers, or keeping handles open on cancellation.
func TestNTFSChangeWatcherNestedWritesCoalesceAndStop(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "nested")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	wake := make(chan struct{}, 1)
	ready := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- watchPersonalRootChanges(ctx, root, wake, ready) }()
	select {
	case <-ready:
	case err := <-done:
		cancel()
		t.Fatalf("Windows NTFS watcher failed to start: %v", err)
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("Windows watcher startup timeout")
	}
	for n := 0; n < 120; n++ {
		if err := os.WriteFile(filepath.Join(sub, "updated.txt"), []byte{byte(n)}, 0600); err != nil {
			cancel()
			t.Fatal(err)
		}
	}
	select {
	case <-wake:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("native recursive Windows change event was lost")
	}
	if len(wake) > 1 {
		cancel()
		t.Fatalf("notification burst exceeded coalesced channel capacity: %d", len(wake))
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("watcher did not exit cleanly: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Windows watcher failed to close kernel handle promptly")
	}
}
func TestPersonalChangeWatcherRejectsUnboundRoot(t *testing.T) {
	if err := watchPersonalRootChanges(context.Background(), "relative-path", make(chan struct{}, 1), nil); err == nil {
		t.Fatal("relative unbound path could register NTFS watcher")
	}
	if err := watchPersonalRootChanges(context.Background(), t.TempDir(), nil, nil); err == nil {
		t.Fatal("unbuffered/no queue watcher accepted without a C: wake destination")
	}
}
