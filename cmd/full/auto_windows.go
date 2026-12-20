//go:build windows && amd64

package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

const autoInterval = 5 * time.Minute

var errEditing = errors.New("local file recently changed or still open")

// The switch lives outside the replicated tree. A copied marker from another
// account must not grant permission to upload from this one.
func autoEnabled(base, key string) bool {
	p := filepath.Join(base, "automatic")
	info, e := os.Lstat(p)
	if e != nil || !info.Mode().IsRegular() || info.Size() != int64(len(key)) || !safeLocal(p) {
		return false
	}
	data, e := os.ReadFile(p)
	return e == nil && string(data) == key
}

func readyPair(base string) bool {
	for _, part := range []string{"My Drive", "state"} {
		p := filepath.Join(base, part)
		fi, e := os.Lstat(p)
		if e != nil || !fi.IsDir() || !safeLocal(p) {
			return false
		}
	}
	p := filepath.Join(base, "ready")
	f, e := os.Lstat(p)
	if e != nil || !f.Mode().IsRegular() || f.Size() != 1 || !safeLocal(p) {
		return false
	}
	b, e := os.ReadFile(p)
	return e == nil && string(b) == "1"
}

func setAuto(base, key string, on bool) error {
	p := filepath.Join(base, "automatic")
	if !on {
		if !autoEnabled(base, key) {
			return nil
		}
		return os.Remove(p)
	}
	if !readyPair(base) {
		return errUnsafe
	}
	if autoEnabled(base, key) {
		return nil
	}
	f, e := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, e = f.WriteString(key)
	if e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		_ = os.Remove(p)
	}
	return e
}

type autoSchedule struct {
	enabled bool
	due     time.Time
}

func (s autoSchedule) canStart(now time.Time, idle, mounted bool) bool {
	return s.enabled && idle && mounted && !now.Before(s.due)
}

// Defer unattended runs while an editor is writing. Release each handle
// immediately. Never retain a lock on the user's files during a transfer.
func quietTree(dir string, now time.Time) error { return checkWriters(dir, now, true) }

func checkWriters(dir string, now time.Time, automatic bool) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
		if e != nil || !safeLocal(p) {
			return errUnsafe
		}
		if d.IsDir() {
			return nil
		}
		fi, e := d.Info()
		if e != nil || !fi.Mode().IsRegular() {
			return errUnsafe
		}
		if automatic && now.Sub(fi.ModTime()) < 30*time.Second && !fi.ModTime().After(now) {
			return errEditing
		}
		ptr, e := windows.UTF16PtrFromString(p)
		if e != nil {
			return errUnsafe
		}
		h, e := windows.CreateFile(ptr, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if e != nil {
			return errEditing
		}
		windows.CloseHandle(h)
		return nil
	})
}
