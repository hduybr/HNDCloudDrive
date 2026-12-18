//go:build windows

package drive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Clean must contain only independently acknowledged, re-downloadable
// copies selected by a single-owner coordinator. KeepIDs protects all
// versions of pinned, dirty, conflicted, pending or recovery identities.
// Omission from Clean is always protection. This opt-in API is deliberately
// separate from ordinary Cache.Open until a complete protection ledger exists.
type ReclaimPolicy struct {
	Clean   []File
	KeepIDs map[string]bool
}
type ReclaimVerifier interface {
	Metadata(context.Context, string) (File, error)
}
type ReclaimReport struct {
	Files                        int
	Bytes                        int64
	Protected, Unavailable, Busy int
}

var setCacheDisposition = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetFileInformationByHandle")

// This method deletes an exact verified cache blob, never workspace,
// journal, recovery files, unlisted data or catalog records. The exclusive
// NTFS handle excludes active readers and external modification while
// hashing and marking for deletion. No path-only delete fallback.
func (c *Cache) removeClean(ctx context.Context, f File) (bool, error) {
	legacy, e := key(f)
	if e != nil || f.SHA256 == "" {
		return false, ErrUnsupported
	}
	content := c.contentKey(f, legacy)
	unlock, e := c.lock(ctx, content)
	if e != nil {
		return false, e
	}
	defer unlock()
	path := filepath.Join(c.dir, content+".blob")
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return false, e
	}
	const deleteAccess = 0x00010000
	h, e := windows.CreateFile(p, windows.GENERIC_READ|deleteAccess, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if errors.Is(e, windows.ERROR_SHARING_VIOLATION) || errors.Is(e, windows.ERROR_LOCK_VIOLATION) || errors.Is(e, windows.ERROR_ACCESS_DENIED) || errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	handle := os.NewFile(uintptr(h), path)
	if handle == nil {
		windows.CloseHandle(h)
		return false, errors.New("cache reclamation handle unavailable")
	}
	defer handle.Close()
	var b windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &b); e != nil {
		return false, e
	}
	if b.NumberOfLinks != 1 || b.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 || int64(uint64(b.FileSizeHigh)<<32|uint64(b.FileSizeLow)) != *f.Size {
		return false, errors.New("unsafe cache reclamation target")
	}
	hash := sha256.New()
	n, e := io.Copy(hash, io.LimitReader(handle, *f.Size+1))
	if e != nil || n != *f.Size || hex.EncodeToString(hash.Sum(nil)) != f.SHA256 {
		return false, ErrRemoteChanged
	}
	if e = ctx.Err(); e != nil {
		return false, e
	}
	yes := byte(1)
	ok, _, callErr := setCacheDisposition.Call(uintptr(h), 4, uintptr(unsafe.Pointer(&yes)), 1)
	runtime.KeepAlive(yes)
	if ok == 0 {
		return false, callErr
	}
	if e = handle.Close(); e != nil {
		return false, e
	}
	if _, e = os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		return false, errors.New("cache deletion not confirmed")
	}
	c.mu.Lock()
	if c.stored >= *f.Size {
		c.stored -= *f.Size
	} else {
		c.mu.Unlock()
		return false, errors.New("cache accounting inconsistent")
	}
	c.mu.Unlock()
	return true, nil
}
func (c *Cache) Reclaim(ctx context.Context, need int64, policy ReclaimPolicy, remote ReclaimVerifier) (out ReclaimReport, err error) {
	if !c.managed || c.limit <= 0 || need <= 0 || need > c.limit || remote == nil || policy.KeepIDs == nil {
		return out, ErrCacheBudget
	}
	dir, e := windows.UTF16PtrFromString(c.dir)
	if e != nil {
		return out, e
	}
	attrs, e := windows.GetFileAttributes(dir)
	if e != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return out, errors.New("unsafe cache root")
	}
	// Single owner supplies the policy. Serialize quota pressure passes,
	// rechecking available capacity before each candidate.
	c.trimMu.Lock()
	defer c.trimMu.Unlock()
	type candidate struct {
		f    File
		when time.Time
	}
	var candidates []candidate
	seen := map[string]bool{}
	for _, f := range policy.Clean {
		if policy.KeepIDs[f.ID] {
			out.Protected++
			continue
		}
		k, e := key(f)
		if e != nil || f.SHA256 == "" || *f.Size <= 0 {
			out.Unavailable++
			continue
		}
		content := c.contentKey(f, k)
		if seen[content] {
			continue
		}
		seen[content] = true
		st, e := os.Lstat(filepath.Join(c.dir, content+".blob"))
		if e != nil || !st.Mode().IsRegular() || st.Size() != *f.Size {
			out.Unavailable++
			continue
		}
		candidates = append(candidates, candidate{f, st.ModTime()})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].when.Before(candidates[j].when) })
	enough := func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.stored <= c.limit && c.reserved <= c.limit-c.stored && need <= c.limit-c.stored-c.reserved
	}
	for _, v := range candidates {
		if enough() {
			return out, nil
		}
		if e = ctx.Err(); e != nil {
			return out, e
		}
		fresh, e := remote.Metadata(ctx, v.f.ID)
		if e != nil {
			return out, e
		}
		if fresh.ID != v.f.ID || fresh.Trashed || !fresh.Capabilities.CanDownload || !sameContent(fresh, v.f) {
			out.Unavailable++
			continue
		}
		removed, e := c.removeClean(ctx, v.f)
		if e != nil {
			return out, e
		}
		if removed {
			out.Files++
			out.Bytes += *v.f.Size
		} else {
			out.Busy++
		}
	}
	if !enough() {
		return out, ErrCacheBudget
	}
	return out, nil
}
func (c *Cache) OpenReclaiming(ctx context.Context, f File, source Source, policy ReclaimPolicy, remote ReclaimVerifier) (*os.File, ReclaimReport, error) {
	var report ReclaimReport
	file, e := c.Open(ctx, f, source)
	if !errors.Is(e, ErrCacheBudget) || source == nil || f.Size == nil {
		return file, report, e
	}
	// The requested file itself is protected even if a stale candidate
	// list accidentally includes it. No mutation of caller's policy.
	keep := make(map[string]bool, len(policy.KeepIDs)+1)
	if policy.KeepIDs == nil {
		return nil, report, ErrCacheBudget
	}
	for id, v := range policy.KeepIDs {
		keep[id] = v
	}
	keep[f.ID] = true
	policy.KeepIDs = keep
	report, e = c.Reclaim(ctx, *f.Size, policy, remote)
	if e != nil {
		return nil, report, e
	}
	file, e = c.Open(ctx, f, source)
	return file, report, e
}
