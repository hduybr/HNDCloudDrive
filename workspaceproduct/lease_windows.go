//go:build windows

package workspaceproduct

import (
	"context"
	"errors"
	"path/filepath"
	"sync"

	"golang.org/x/sys/windows"

	"hnd/clouddrive/workspace"
)

const ownerFilename = "hnd-sync-owner.lock"

// NTFSLease takes one process-wide owner slot by opening an empty lock file
// without sharing. Dir is the enrolled app-owned state directory, not its
// working folders. RootKey pins that exact state directory. The file remains
// after close but no stale PID, timestamp, or delete override is ever needed.
type NTFSLease struct {
	Dir     string
	RootKey string
}

func (l NTFSLease) Acquire(ctx context.Context) (func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	path, key, unlockDir, e := workspace.LockGuardedNTFSDirectory(l.Dir)
	if e != nil {
		return nil, ErrScope
	}
	if key != l.RootKey {
		unlockDir()
		return nil, ErrScope
	}
	n, e := windows.UTF16PtrFromString(filepath.Join(path, ownerFilename))
	if e != nil {
		unlockDir()
		return nil, ErrScope
	}
	h, e := windows.CreateFile(n, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		unlockDir()
		if errors.Is(e, windows.ERROR_SHARING_VIOLATION) {
			return nil, ErrBusy
		}
		return nil, ErrScope
	}
	var info windows.ByHandleFileInformation
	kind, typeErr := windows.GetFileType(h)
	if e = windows.GetFileInformationByHandle(h, &info); e != nil || typeErr != nil || kind != windows.FILE_TYPE_DISK ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 ||
		info.NumberOfLinks != 1 || info.FileSizeHigh != 0 || info.FileSizeLow != 0 {
		_ = windows.CloseHandle(h)
		unlockDir()
		return nil, ErrScope
	}
	var once sync.Once
	closeLease := func() { once.Do(func() { _ = windows.CloseHandle(h); unlockDir() }) }
	if e = ctx.Err(); e != nil {
		closeLease()
		return nil, e
	}
	return closeLease, nil
}
