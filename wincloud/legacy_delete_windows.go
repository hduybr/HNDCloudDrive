//go:build windows && amd64

package wincloud

import (
	"errors"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// On some Windows 10 Cloud Files builds, CfExecute accepts a negative
// ACK_DELETE but NTFS still removes the file. Keep the file read-only
// through disposition processing on these builds. Never hydrate a file,
// reopen it by name to restore attributes, or override an approved delete.
type legacyDeleteFence struct {
	mu    sync.Mutex
	files map[int64]*deleteHold
}

type deleteHold struct {
	handle windows.Handle
	owners map[uint32]int
	timer  *time.Timer
}

func mutationPID(info *callbackInfo) uint32 {
	p := (*mutationProcessInfo)(info.Process)
	if p == nil || p.StructSize < 8 {
		return 0
	}
	return p.ProcessID
}

func updateReadOnly(h windows.Handle, attrs uint32, protect bool) error {
	if protect {
		attrs = attrs&^windows.FILE_ATTRIBUTE_NORMAL | windows.FILE_ATTRIBUTE_READONLY
	} else {
		attrs &^= windows.FILE_ATTRIBUTE_READONLY
		if attrs == 0 {
			attrs = windows.FILE_ATTRIBUTE_NORMAL
		}
	}
	b := fileBasicInfo{Attributes: attrs}
	return windows.SetFileInformationByHandle(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&b)), uint32(unsafe.Sizeof(b)))
}

func (p *treeProvider) holdDelete(info *callbackInfo) error {
	if info.VolumeDOS == nil || info.NormalizedPath == nil || info.FileID == 0 {
		return errDeleteUnverified
	}
	path := windows.UTF16PtrToString(info.VolumeDOS) + windows.UTF16PtrToString(info.NormalizedPath)
	ptr, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return errDeleteUnverified
	}
	h, e := windows.CreateFile(ptr, windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if e != nil {
		return e
	}
	defer func() {
		if h != windows.InvalidHandle {
			windows.CloseHandle(h)
		}
	}()
	f := &p.legacyFence
	f.mu.Lock()
	defer f.mu.Unlock()
	var d windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &d); e != nil {
		return e
	}
	id := int64(uint64(d.FileIndexHigh)<<32 | uint64(d.FileIndexLow))
	if id != info.FileID || d.VolumeSerialNumber != info.VolumeSerial || d.NumberOfLinks != 1 {
		return errDeleteUnverified
	}
	if d.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		return nil
	}
	hold := f.files[id]
	if d.FileAttributes&windows.FILE_ATTRIBUTE_READONLY == 0 {
		if e = updateReadOnly(h, d.FileAttributes, true); e != nil {
			return e
		}
	} else if hold == nil {
		return nil
	} // The read-only bit belongs to the user.
	if hold == nil {
		if f.files == nil {
			f.files = make(map[int64]*deleteHold)
		}
		hold = &deleteHold{handle: h, owners: make(map[uint32]int)}
		h = windows.InvalidHandle
		f.files[id] = hold
	}
	hold.owners[mutationPID(info)]++
	// A missing close notification must not strand a handle or silently
	// leave the file read-only. A timeout also fails the platform probe.
	if hold.timer != nil {
		hold.timer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(5*time.Second, func() {
		f.mu.Lock()
		if f.files[id] != hold || hold.timer != timer {
			f.mu.Unlock()
			return
		}
		err := f.restoreLocked(id, hold)
		f.mu.Unlock()
		p.fail(errors.Join(errDeleteUnverified, err))
	})
	hold.timer = timer
	return nil
}

func (f *legacyDeleteFence) restoreLocked(id int64, hold *deleteHold) error {
	delete(f.files, id)
	hold.timer.Stop()
	var d windows.ByHandleFileInformation
	e := windows.GetFileInformationByHandle(hold.handle, &d)
	if e == nil && d.FileAttributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		e = updateReadOnly(hold.handle, d.FileAttributes, false)
	}
	return errors.Join(e, windows.CloseHandle(hold.handle))
}

var reopenForDeleteCheck = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")

// A close callback has no request key. A shell can close a metadata
// handle while a second handle from the same PID still has DELETE access.
// Reopen the original object without delete sharing. Only remove the
// read-only bit while the kernel enforces that exclusion. No data is read.
func (f *legacyDeleteFence) closed(info *callbackInfo) error {
	pid := mutationPID(info)
	if pid == uint32(os.Getpid()) {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	h := f.files[info.FileID]
	if h == nil {
		return nil
	}
	if h.owners[pid] > 0 {
		h.owners[pid]--
		if h.owners[pid] == 0 {
			delete(h.owners, pid)
		}
	}
	if len(h.owners) != 0 {
		return nil
	}
	raw, _, err := reopenForDeleteCheck.Call(uintptr(h.handle), windows.FILE_READ_DATA, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_FLAG_OPEN_REPARSE_POINT)
	gate := windows.Handle(raw)
	if gate == windows.InvalidHandle {
		if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil
		}
		return err
	}
	defer windows.CloseHandle(gate)
	return f.restoreLocked(info.FileID, h)
}

func (f *legacyDeleteFence) drain() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var result error
	for id, h := range f.files {
		result = errors.Join(result, f.restoreLocked(id, h))
	}
	return result
}
