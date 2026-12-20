//go:build windows

package workspaceproduct

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"hnd/clouddrive/workspace"
)

// NTFSScanner inventories only a freshly app-created, enrolled work directory.
// Lock verifies canonical no-reparse ancestry, fixed NTFS, and exact identity.
// It never opens candidates; document access rechecks link and root identity.
type NTFSScanner struct {
	Dir     string
	RootKey string
}

func (s NTFSScanner) Scan(ctx context.Context) (Listing, error) {
	var out Listing
	if e := ctx.Err(); e != nil {
		return out, e
	}
	path, key, release, e := workspace.LockGuardedNTFSDirectory(s.Dir)
	if e != nil {
		return out, e
	}
	defer release()
	if key != s.RootKey {
		return out, ErrScope
	}
	f, e := os.Open(path)
	if e != nil {
		return out, e
	}
	defer f.Close()
	entries, e := f.ReadDir(maxScanEntries + 1)
	if e != nil && !errors.Is(e, io.EOF) {
		return out, e
	}
	if len(entries) > maxScanEntries {
		return out, ErrLimit
	}
	out.RootKey = key
	out.Stamps = make(map[string]FileStamp)
	for _, entry := range entries {
		if e := ctx.Err(); e != nil {
			return Listing{}, e
		}
		n := entry.Name()
		if _, e := DocumentForName(n); e != nil || isTransientName(n) || !entry.Type().IsRegular() {
			out.Skipped++
			continue
		}
		stamp, e := nativeStamp(filepath.Join(path, n))
		if e != nil {
			// Active editor or untrusted hardlink/reparse point. Do not
			// claim this candidate as a stable file.
			out.Skipped++
			continue
		}
		out.Names = append(out.Names, n)
		out.Stamps[n] = stamp
	}
	out.Complete = true
	return out, nil
}

func nativeStamp(path string) (FileStamp, error) {
	var result FileStamp
	name, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return result, ErrScope
	}
	h, e := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return result, e
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &info); e != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return result, ErrScope
	}
	return FileStamp{Volume: uint64(info.VolumeSerialNumber), FileID: uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow),
		Size:      uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow),
		LastWrite: uint64(info.LastWriteTime.HighDateTime)<<32 | uint64(info.LastWriteTime.LowDateTime)}, nil
}
