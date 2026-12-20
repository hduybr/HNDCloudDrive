//go:build windows && amd64

package wincloud

import (
	"context"
	"golang.org/x/sys/windows"
	"hnd/clouddrive/workspace"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// WorkspaceLetter is a convenience alias only. The worker never reads or
// writes through the drive letter, even if another program redirects it.
type WorkspaceLetter struct {
	mu     sync.Mutex
	unmap  func()
	closed bool
}

func (l *WorkspaceLetter) Attach(ctx context.Context, path, key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || ctx.Err() != nil {
		return false
	}
	root, actual, release, e := workspace.LockGuardedNTFSDirectory(path)
	if e != nil {
		return false
	}
	defer release()
	if actual != key {
		return false
	}
	old, used, e := currentDosTarget('Z')
	if e != nil {
		return false
	}
	if used {
		return workspaceAliasMatches(old, root, path)
	}
	mask, e := windows.GetLogicalDrives()
	if e != nil || cloudLetterOccupied('Z', mask) {
		return false
	}
	sys, e := windows.GetSystemDirectory()
	if e != nil {
		return false
	}
	// SUBST refuses an already assigned letter instead of stacking mappings.
	cmd := exec.CommandContext(ctx, filepath.Join(sys, "subst.exe"), "Z:", path)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	if cmd.Run() != nil {
		return false
	}
	dev, _ := windows.UTF16PtrFromString("Z:")
	raw, _ := windows.UTF16PtrFromString("\\??\\" + path)
	l.unmap = func() {
		_ = windows.DefineDosDevice(windows.DDD_REMOVE_DEFINITION|windows.DDD_EXACT_MATCH_ON_REMOVE|windows.DDD_RAW_TARGET_PATH, dev, raw)
	}
	target, occupied, e := currentDosTarget('Z')
	return e == nil && occupied && workspaceAliasMatches(target, root, path)
}
func (l *WorkspaceLetter) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.unmap != nil {
		l.unmap()
		l.unmap = nil
	}
}

// QueryDosDevice returns a native prefix, even when the original SUBST
// used a Win32 volume GUID. Compare only the exact two pinned spellings.
func workspaceAliasMatches(target, canonical, path string) bool {
	if !strings.HasPrefix(canonical, "\\\\?\\Volume{") {
		return false
	}
	return strings.EqualFold(target, "\\??\\"+strings.TrimPrefix(canonical, "\\\\?\\")) || strings.EqualFold(target, "\\??\\"+path)
}
