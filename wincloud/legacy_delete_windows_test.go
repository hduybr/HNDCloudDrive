//go:build windows && amd64

package wincloud

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestGuardedDeleteRoundTrip(t *testing.T) {
	if e := checkDeleteProtection(); e != nil {
		t.Fatal(e)
	}
}

func TestLegacyHoldRestoresExactFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "kiểm tra.txt")
	if e := os.WriteFile(path, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	var d windows.ByHandleFileInformation
	e = windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &d)
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	vol := filepath.VolumeName(path)
	v, _ := windows.UTF16PtrFromString(vol)
	n, _ := windows.UTF16PtrFromString(path[len(vol):])
	proc := mutationProcessInfo{StructSize: 8, ProcessID: 123456}
	info := callbackInfo{VolumeDOS: v, NormalizedPath: n, FileID: int64(uint64(d.FileIndexHigh)<<32 | uint64(d.FileIndexLow)), VolumeSerial: d.VolumeSerialNumber, Process: unsafe.Pointer(&proc)}
	p := new(treeProvider)
	defer p.legacyFence.drain()
	check := func(name string, ro bool) {
		t.Helper()
		ptr, _ := windows.UTF16PtrFromString(name)
		attrs, e := windows.GetFileAttributes(ptr)
		if e != nil || (attrs&windows.FILE_ATTRIBUTE_READONLY != 0) != ro {
			t.Fatalf("attributes %x %v", attrs, e)
		}
	}
	wrong := info
	wrong.FileID++
	if !errors.Is(p.holdDelete(&wrong), errDeleteUnverified) {
		t.Fatal("accepted different file")
	}
	wrong = info
	wrong.VolumeSerial++
	if !errors.Is(p.holdDelete(&wrong), errDeleteUnverified) {
		t.Fatal("accepted different volume")
	}
	check(path, false)
	// Simulate an out-of-order metadata close with a real DELETE handle
	// still open. Its owner and the file ID both match the active guard.
	ptr, _ := windows.UTF16PtrFromString(path)
	pending, e := windows.CreateFile(ptr, windows.DELETE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if e != nil {
		t.Fatal(e)
	}
	func() {
		defer windows.CloseHandle(pending)
		if e = p.holdDelete(&info); e != nil {
			t.Fatal(e)
		}
		if e = p.legacyFence.closed(&info); e != nil {
			t.Fatal(e)
		}
		check(path, true)
	}()
	if e = p.legacyFence.closed(&info); e != nil {
		t.Fatal(e)
	}
	check(path, false)
	if e = p.holdDelete(&info); e != nil {
		t.Fatal(e)
	}
	check(path, true)
	other := mutationProcessInfo{StructSize: 8, ProcessID: 987654}
	second := info
	second.Process = unsafe.Pointer(&other)
	if e = p.legacyFence.closed(&second); e != nil {
		t.Fatal(e)
	}
	check(path, true)
	if e = p.holdDelete(&second); e != nil {
		t.Fatal(e)
	}
	if e = p.legacyFence.closed(&info); e != nil {
		t.Fatal(e)
	}
	check(path, true)
	moved := filepath.Join(dir, "moved.txt")
	if e = os.Rename(path, moved); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, []byte("unrelated"), 0400); e != nil {
		t.Fatal(e)
	}
	defer os.Chmod(path, 0600)
	if e = p.legacyFence.closed(&second); e != nil {
		t.Fatal(e)
	}
	check(moved, false)
	check(path, true)
	if e = os.WriteFile(moved, []byte("edit"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Chmod(moved, 0400); e != nil {
		t.Fatal(e)
	}
	defer os.Chmod(moved, 0600)
	info.NormalizedPath, _ = windows.UTF16PtrFromString(moved[len(vol):])
	if e = p.holdDelete(&info); e != nil {
		t.Fatal(e)
	}
	if e = p.legacyFence.drain(); e != nil {
		t.Fatal(e)
	}
	check(moved, true)
}
