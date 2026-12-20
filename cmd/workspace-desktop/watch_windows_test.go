//go:build windows && amd64

package main

import (
	"context"
	"hnd/clouddrive/workspace"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScopedDesktopWatcherInvalidatesNativeSave(t *testing.T) {
	root := t.TempDir()
	key, err := workspace.GuardedLocalRootKey(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hit := make(chan struct{}, 1)
	w := &desktopWatcher{}
	notify := func() {
		select {
		case hit <- struct{}{}:
		default:
		}
	}
	if err = w.attach(ctx, root, key+"wrong", notify); err == nil {
		t.Fatal("wrong scope accepted")
	}
	if err = w.attach(ctx, root, key, notify); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "paper.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-hit:
	case <-time.After(4 * time.Second):
		t.Fatal("native save did not invalidate status")
	}
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w.mu.Lock()
		active := w.watcher != nil
		w.mu.Unlock()
		if !active {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("watch did not close on cancellation")
}
