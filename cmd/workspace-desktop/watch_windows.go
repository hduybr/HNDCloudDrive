//go:build windows && amd64

package main

import (
	"context"
	"sync"

	"github.com/fsnotify/fsnotify"
	"hnd/clouddrive/workspace"
)

// desktopWatcher only invalidates past UI evidence. The normal worker still
// opens and verifies actual bytes under its native scope and owner lease.
type desktopWatcher struct {
	mu        sync.Mutex
	path, key string
	watcher   *fsnotify.Watcher
}

func (w *desktopWatcher) attach(ctx context.Context, path, key string, onChange func()) error {
	if ctx.Err() != nil || onChange == nil {
		return errDesktopState
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.watcher != nil && w.path == path && w.key == key {
		return nil
	}
	_, observed, release, err := workspace.LockGuardedNTFSDirectory(path)
	if err != nil || observed != key {
		if release != nil {
			release()
		}
		return errDesktopState
	}
	defer release()
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return errDesktopState
	}
	if err = watcher.Add(path); err != nil {
		_ = watcher.Close()
		return errDesktopState
	}
	if prior := w.watcher; prior != nil {
		_ = prior.Close()
	}
	w.watcher, w.path, w.key = watcher, path, key
	go w.run(ctx, watcher, onChange)
	return nil
}

func (w *desktopWatcher) run(ctx context.Context, watcher *fsnotify.Watcher, onChange func()) {
	defer func() {
		_ = watcher.Close()
		w.mu.Lock()
		if w.watcher == watcher {
			w.watcher = nil
			w.path = ""
			w.key = ""
		}
		w.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-watcher.Events:
			if !ok {
				return
			}
			onChange()
		case _, ok := <-watcher.Errors:
			if !ok {
				return
			}
			// Overflow means state may have changed without an individual event.
			onChange()
		}
	}
}
