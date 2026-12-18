//go:build windows

package syncengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// PreviewLocal is ONLY for isolated, private, regular-file test roots.
// ReplaceFileW retains the displaced file in recovery. Windows has no
// compare-by-content atomic replace API; the backup is verified after the
// replacement. A race is flagged and no version is discarded.
type PreviewLocal struct{ root, recovery string }

func NewPreviewLocal(root, recovery string) (*PreviewLocal, error) {
	if !filepath.IsAbs(root) || !filepath.IsAbs(recovery) || !strings.EqualFold(filepath.VolumeName(root), filepath.VolumeName(recovery)) {
		return nil, errors.New("absolute same-volume fixture paths required")
	}
	root = filepath.Clean(root)
	recovery = filepath.Clean(recovery)
	rel, err := filepath.Rel(root, recovery)
	if err != nil || rel == "." || filepath.IsLocal(rel) {
		return nil, errors.New("recovery must be outside the tracked root")
	}
	if err = os.MkdirAll(recovery, 0700); err != nil {
		return nil, err
	}
	for _, d := range []string{root, recovery} {
		p, e := windows.UTF16PtrFromString(d)
		if e != nil {
			return nil, e
		}
		attr, e := windows.GetFileAttributes(p)
		if e != nil {
			return nil, e
		}
		if attr&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return nil, errors.New("regular fixture directory required")
		}
	}
	return &PreviewLocal{root: root, recovery: recovery}, nil
}
func stableDigest(path string) (string, error) {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return "", e
	}
	h, e := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if e != nil {
		return "", e
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		windows.CloseHandle(h)
		return "", errors.New("invalid file handle")
	}
	defer f.Close()
	var info windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &info); e != nil {
		return "", e
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 || info.NumberOfLinks != 1 {
		return "", ErrLocalChanged
	}
	hash := sha256.New()
	if _, e = io.Copy(hash, f); e != nil {
		return "", e
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

var replaceFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")

func (l *PreviewLocal) Apply(ctx context.Context, name, expected, next string, src io.Reader) error {
	if !validName(name) || !validHash(expected) || !validHash(next) {
		return errors.New("invalid local replacement")
	}
	target := filepath.Join(l.root, name)
	// Deterministic intent directory lets a restart reconcile the same apply.
	key := sha256.Sum256([]byte(strings.ToLower(name) + "\x00" + expected + "\x00" + next))
	op := filepath.Join(l.recovery, hex.EncodeToString(key[:]))
	backup := filepath.Join(op, "previous")
	incoming := filepath.Join(op, "incoming")
	current, e := stableDigest(target)
	if errors.Is(e, os.ErrNotExist) {
		return ErrLocalChanged
	}
	if e != nil {
		return e
	}
	if prior, e := stableDigest(backup); e == nil {
		if current == next && prior == expected {
			return nil
		}
		return ErrLocalChanged // an interrupted or racing replacement: keep everything
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if current == next {
		return nil
	}
	if current != expected {
		return ErrLocalChanged
	}
	if e = os.MkdirAll(op, 0700); e != nil {
		return e
	}
	if prior, e := stableDigest(incoming); e == nil {
		if prior != next {
			return errors.New("invalid durable incoming snapshot")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	} else {
		tmp, e := os.CreateTemp(op, ".incoming-")
		if e != nil {
			return e
		}
		defer os.Remove(tmp.Name())
		h := sha256.New()
		_, e = io.Copy(io.MultiWriter(tmp, h), src)
		if e == nil && hex.EncodeToString(h.Sum(nil)) != next {
			e = errors.New("download checksum mismatch")
		}
		if e == nil {
			e = tmp.Sync()
		}
		if ce := tmp.Close(); e == nil {
			e = ce
		}
		if e != nil {
			return e
		}
		if e = os.Rename(tmp.Name(), incoming); e != nil {
			return e
		}
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	// Recheck after preparing bytes, then preserve the exact replaced file.
	current, e = stableDigest(target)
	if e != nil {
		return e
	}
	if current != expected {
		return ErrLocalChanged
	}
	a, e := syscall.UTF16PtrFromString(target)
	if e != nil {
		return e
	}
	b, e := syscall.UTF16PtrFromString(incoming)
	if e != nil {
		return e
	}
	c, e := syscall.UTF16PtrFromString(backup)
	if e != nil {
		return e
	}
	result, _, callErr := replaceFile.Call(uintptr(unsafe.Pointer(a)), uintptr(unsafe.Pointer(b)), uintptr(unsafe.Pointer(c)), 0, 0, 0)
	runtime.KeepAlive(a)
	runtime.KeepAlive(b)
	runtime.KeepAlive(c)
	if result == 0 {
		return callErr
	}
	prior, e := stableDigest(backup)
	if e != nil {
		return errors.Join(ErrLocalChanged, e)
	}
	current, e = stableDigest(target)
	if e != nil || prior != expected || current != next {
		return errors.Join(ErrLocalChanged, e)
	}
	return nil
}
