//go:build windows && amd64

package previewupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Package holds the reverified installer open without write or delete sharing
// from the final on-disk hash check until the shell accepts the interactive setup.
type Package struct{ file *os.File }

func (p *Package) Discard() {
	if p == nil || p.file == nil {
		return
	}
	path := p.file.Name()
	p.file.Close()
	p.file = nil
	os.Remove(path)
	os.Remove(filepath.Dir(path)) // never recursively remove a directory
}

func (o Offer) Stage(ctx context.Context, current string) (*Package, error) {
	if build(current) == 0 || build(o.Version) <= build(current) {
		return nil, errUpdate
	}
	// The offer may have been withdrawn or replaced since the daily check.
	latest, e := Check(ctx, current)
	if e != nil || latest != o {
		return nil, errUpdate
	}
	return o.stage(ctx, client(), os.TempDir())
}
func (o Offer) stage(ctx context.Context, c *http.Client, base string) (*Package, error) {
	if !o.valid() || !filepath.IsAbs(base) || strings.HasPrefix(base, `\\`) {
		return nil, errUpdate
	}
	dir, e := os.MkdirTemp(base, "HNDCloudDrive-Update-")
	if e != nil {
		return nil, errUpdate
	}
	path := filepath.Join(dir, o.setup.Name)
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		os.Remove(dir)
		return nil, errUpdate
	}
	ok := false
	defer func() {
		if !ok {
			os.Remove(path)
			os.Remove(dir)
		}
	}()
	e = o.download(ctx, c, f)
	if f.Close() != nil || e != nil || ctx.Err() != nil {
		return nil, errUpdate
	}
	// Preserve the Internet zone for the standard Windows shell security checks.
	if os.WriteFile(path+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0600) != nil {
		return nil, errUpdate
	}
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, errUpdate
	}
	h, e := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return nil, errUpdate
	}
	locked := os.NewFile(uintptr(h), path)
	hash := sha256.New()
	n, e := io.Copy(hash, io.LimitReader(locked, o.setup.Size+1))
	if e != nil || n != o.setup.Size || "sha256:"+hex.EncodeToString(hash.Sum(nil)) != o.setup.Digest || ctx.Err() != nil {
		locked.Close()
		return nil, errUpdate
	}
	ok = true
	return &Package{file: locked}, nil
}

// Launch only after the panel has released the single-instance mutex.
// Setup stays interactive. No elevation, silent install or restart is requested.
func (p *Package) Launch() error {
	if p == nil || p.file == nil {
		return errUpdate
	}
	path := p.file.Name()
	exe, _ := windows.UTF16PtrFromString(path)
	dir, _ := windows.UTF16PtrFromString(filepath.Dir(path))
	args, _ := windows.UTF16PtrFromString("/NORESTART")
	if windows.ShellExecute(0, nil, exe, args, dir, windows.SW_SHOWNORMAL) != nil {
		p.Discard()
		return errUpdate
	}
	p.file.Close()
	p.file = nil
	return nil
}
