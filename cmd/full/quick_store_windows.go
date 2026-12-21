//go:build windows && amd64

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
)

const gib = 1 << 30

var driveCount atomic.Int32

func spaceAt(dir string) uint64 {
	p, e := windows.UTF16PtrFromString(dir)
	var free uint64
	if e != nil || windows.GetDiskFreeSpaceEx(p, &free, nil, nil) != nil {
		return 0
	}
	return free
}

// Share a soft cap across the principal mounts. Active writes are never evicted.
func cacheBudget(free uint64) int64 {
	switch {
	case free < 5*gib:
		return 0
	case free < 20*gib:
		return gib
	case free < 50*gib:
		return 3 * gib
	case free < 100*gib:
		return 5 * gib
	default:
		return 10 * gib
	}
}
func shareBudget(dir string) int64 {
	return cacheBudget(spaceAt(dir)) / max(int64(1), int64(driveCount.Load()))
}
func cacheOptions(dir string, shared bool) []string {
	return cacheLimits(spaceAt(dir), int64(driveCount.Load()), shared)
}
func cacheLimits(free uint64, count int64, shared bool) []string {
	count = max(int64(1), count)
	budget := cacheBudget(free) / count
	mode := "full"
	if budget == 0 {
		// Still buffer writes. Do not accumulate new read data under disk pressure.
		mode = "writes"
		budget = gib / count
	}
	if shared {
		budget = max(1, budget/4)
	}
	minFree := "3Gi"
	if mode == "writes" {
		minFree = "1Gi"
	}
	return []string{"--vfs-cache-mode", mode, "--vfs-cache-max-size", strconv.FormatInt(budget, 10) + "B", "--vfs-cache-min-free-space", minFree}
}

type quickEntry struct {
	Owner, Path, Base, Sent string
	Pin                     bool
}
type quickPaths struct{ owner, home, files, records, cache string }

func quickRoot(a *auth.FullAccount) (quickPaths, error) {
	var q quickPaths
	base, e := os.UserCacheDir()
	if e != nil || !filepath.IsAbs(base) || a == nil || a.ID == "" {
		return q, errUnsafe
	}
	q.owner = a.Key()
	q.cache = filepath.Join(base, "HNDCloudDrive-Full", "cache", q.owner)
	for _, s := range []string{"HNDCloudDrive-Full", "quick", q.owner} {
		base = filepath.Join(base, s)
		if e = os.Mkdir(base, 0700); e != nil && !os.IsExist(e) || !safeLocal(base) {
			return q, errUnsafe
		}
	}
	q.home = base
	q.files = filepath.Join(base, "files")
	q.records = filepath.Join(base, "index")
	for _, p := range []string{q.files, q.records} {
		if e = os.Mkdir(p, 0700); e != nil && !os.IsExist(e) || !safeLocal(p) {
			return q, errUnsafe
		}
	}
	return q, nil
}
func validQuick(rel string) bool {
	if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel || len(rel) > 2048 {
		return false
	}
	for _, s := range strings.Split(rel, `\`) {
		if invalidComponent(s) || strings.HasPrefix(s, "~$") || strings.EqualFold(s, "desktop.ini") || strings.EqualFold(s, "thumbs.db") {
			return false
		}
	}
	// Cloud shortcuts are not offline documents.
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".url", ".lnk", ".gdoc", ".gsheet", ".gslides", ".rclonelink":
		return false
	}
	return true
}

func quickPath(root, rel string, create bool) (string, error) {
	if !validQuick(rel) || !safeLocal(root) {
		return "", errUnsafe
	}
	parts := strings.Split(rel, `\`)
	for _, s := range parts[:len(parts)-1] {
		root = filepath.Join(root, s)
		if create {
			if e := os.Mkdir(root, 0700); e != nil && !os.IsExist(e) {
				return "", errUnsafe
			}
		}
		if !safeLocal(root) {
			return "", errUnsafe
		}
	}
	p := filepath.Join(root, parts[len(parts)-1])
	if info, e := os.Lstat(p); e == nil {
		if !info.Mode().IsRegular() || !safeLocal(p) {
			return "", errUnsafe
		}
	} else if !os.IsNotExist(e) {
		return "", errUnsafe
	}
	return p, nil
}
func lockedRead(p string) (*os.File, error) {
	return lockedFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ)
}
func lockedFile(p string, access, share uint32) (*os.File, error) {
	name, e := windows.UTF16PtrFromString(p)
	if e != nil {
		return nil, errUnsafe
	}
	h, e := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if e != nil {
		return nil, errEditing
	}
	var i windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &i) != nil || i.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || i.NumberOfLinks != 1 {
		windows.CloseHandle(h)
		return nil, errUnsafe
	}
	return os.NewFile(uintptr(h), p), nil
}
func quickSum(p string) (string, error) {
	f, e := lockedRead(p)
	if e != nil {
		return "", e
	}
	defer f.Close()
	sum := sha256.New()
	if _, e = io.Copy(sum, f); e != nil {
		return "", e
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
func (q quickPaths) index(rel string) string {
	return filepath.Join(q.records, fmt.Sprintf("%x.json", sha256.Sum256([]byte(strings.ToUpper(rel)))))
}
func quickJSON(p string, x any) error {
	f, e := lockedRead(p)
	if e != nil {
		return e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 65537))
	if e != nil || len(b) > 65536 {
		return errUnsafe
	}
	return json.Unmarshal(b, x)
}
func (q quickPaths) readEntry(rel string) (quickEntry, error) {
	var x quickEntry
	if !validQuick(rel) || quickJSON(q.index(rel), &x) != nil || x.Owner != q.owner || x.Path != rel || len(x.Base) != 64 {
		return quickEntry{}, errUnsafe
	}
	return x, nil
}
func (q quickPaths) save(x quickEntry) error {
	if x.Owner != q.owner || !validQuick(x.Path) || len(x.Base) != 64 {
		return errUnsafe
	}
	f, e := os.CreateTemp(q.records, "tmp-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	e = json.NewEncoder(f).Encode(x)
	if e == nil {
		e = f.Sync()
	}
	if ee := f.Close(); e == nil {
		e = ee
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), q.index(x.Path))
}
func (q quickPaths) entries() ([]quickEntry, error) {
	ds, e := os.ReadDir(q.records)
	if e != nil {
		return nil, e
	}
	var out []quickEntry
	for _, d := range ds {
		if !strings.HasSuffix(d.Name(), ".json") {
			continue
		}
		p := filepath.Join(q.records, d.Name())
		var x quickEntry
		if quickJSON(p, &x) != nil || x.Owner != q.owner || !validQuick(x.Path) || len(x.Base) != 64 || q.index(x.Path) != p {
			return nil, errUnsafe
		}
		out = append(out, x)
	}
	return out, nil
}

// Only atomically publish a complete copy. Never replace a pending edit.
func (q quickPaths) keep(rel, src string, pin bool) error {
	return q.copyChecked(rel, src, pin, func() bool { return true })
}
func (q quickPaths) copyChecked(rel, src string, pin bool, valid func() bool) error {
	if !valid() {
		return errUnsafe
	}
	p, e := quickPath(q.files, rel, true)
	if e != nil {
		return e
	}
	if _, e := os.Lstat(p); e == nil {
		old, e := q.readEntry(rel)
		if e != nil {
			return e
		}
		if !pin {
			return os.ErrExist
		}
		current, e := quickSum(p)
		if e != nil || current != old.Base {
			return errEditing
		}
		sum, e := quickSum(src)
		if e != nil || sum != current || !valid() {
			return errEditing
		}
		old.Pin = true
		return q.save(old)
	}
	if _, e := os.Lstat(q.index(rel)); !os.IsNotExist(e) {
		return errEditing
	}
	f, e := lockedRead(src)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	reserve := uint64(5 * gib)
	if pin {
		reserve = gib
	}
	if e != nil || info.Size() < 0 || uint64(info.Size()) > ^uint64(0)-reserve || spaceAt(q.home) < uint64(info.Size())+reserve {
		return errDisk
	}
	tmp, e := os.CreateTemp(q.home, "copy-")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	sum := sha256.New()
	n, e := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(f, info.Size()+1))
	if e == nil {
		e = tmp.Sync()
	}
	if ce := tmp.Close(); ce != nil || e != nil || n != info.Size() {
		return errUnsafe
	}
	if e = os.Chtimes(tmp.Name(), time.Now(), info.ModTime()); e != nil {
		return e
	}
	if !valid() || !safeLocal(q.records) || spaceAt(q.home) < reserve {
		return errUnsafe
	}
	// MoveFile refuses an existing destination on Windows.
	from, _ := windows.UTF16PtrFromString(tmp.Name())
	to, _ := windows.UTF16PtrFromString(p)
	if e = windows.MoveFile(from, to); e != nil {
		return e
	}
	return q.save(quickEntry{Owner: q.owner, Path: rel, Base: hex.EncodeToString(sum.Sum(nil)), Pin: pin})
}

func (q quickPaths) release(rel string) error { return q.releaseChecked(rel, false) }
func (q quickPaths) releaseChecked(rel string, auto bool) error {
	x, e := q.readEntry(rel)
	if e != nil {
		return e
	}
	p, e := quickPath(q.files, rel, false)
	if e != nil {
		return e
	}
	if auto && (x.Pin || x.Sent != "") {
		return errEditing
	}
	// Delete only the file we hashed under an exclusive lock. An editor
	// cannot replace the path between the comparison and disposition.
	f, e := lockedFile(p, windows.GENERIC_READ|windows.DELETE, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return e
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if sum != x.Base && sum != x.Sent {
		return errEditing
	}
	latest, e := q.readEntry(rel)
	if e != nil || latest != x {
		return errEditing
	}
	flag := uint32(1)
	if e = windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, (*byte)(unsafe.Pointer(&flag)), 4); e != nil {
		return e
	}
	return os.Remove(q.index(rel))
}

type cachedMeta struct {
	Size        *int64
	Dirty       *bool
	Fingerprint string
	Rs          []struct{ Pos, Size *int64 }
}

func completeCache(x cachedMeta, n int64) bool {
	if x.Dirty == nil || *x.Dirty || x.Fingerprint == "" || x.Size == nil || *x.Size != n || n < 0 {
		return false
	}
	pos := int64(0)
	for _, r := range x.Rs {
		if r.Pos == nil || r.Size == nil || *r.Pos != pos || *r.Size <= 0 || *r.Size > n-pos {
			return false
		}
		pos += *r.Size
	}
	return pos == n
}

var hndCacheName = regexp.MustCompile(`^hnd(\{[a-zA-Z0-9_-]{5}\})?$`)

// rclone appends a configuration suffix to hnd. Token refreshes can leave
// multiple snapshots under one account. Never combine byte ranges, and
// never substitute older content for a newer incomplete entry.
func (q quickPaths) cached(visit func(string, string, int64) error) error {
	if !safeLocal(filepath.Dir(q.cache)) || !safeLocal(q.cache) {
		return nil
	}
	meta, data := filepath.Join(q.cache, "vfsMeta"), filepath.Join(q.cache, "vfs")
	if !safeLocal(meta) || !safeLocal(data) {
		return nil
	}
	roots, e := os.ReadDir(meta)
	if e != nil {
		return e
	}
	type candidate struct {
		at             time.Time
		rel, src, meta string
		ambiguous      bool
	}
	entries := map[string]candidate{}
	for _, d := range roots {
		if !d.IsDir() || !hndCacheName.MatchString(d.Name()) {
			continue
		}
		base := filepath.Join(meta, d.Name())
		if !safeLocal(base) {
			continue
		}
		e = filepath.WalkDir(base, func(path string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if !safeLocal(path) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			rel, e := filepath.Rel(base, path)
			if e != nil || !validQuick(rel) {
				return nil
			}
			info, e := d.Info()
			if e != nil {
				return e
			}
			k := strings.ToUpper(rel)
			prev, ok := entries[k]
			if ok && prev.at.After(info.ModTime()) {
				return nil
			}
			entries[k] = candidate{info.ModTime(), rel, filepath.Join(data, filepath.Base(base)), path, ok && prev.at.Equal(info.ModTime())}
			return nil
		})
		if e != nil {
			return e
		}
	}
	list := make([]candidate, 0, len(entries))
	for _, c := range entries {
		if !c.ambiguous {
			list = append(list, c)
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].at.After(list[j].at) })
	for _, c := range list {
		p, e := quickPath(c.src, c.rel, false)
		if e != nil {
			continue
		}
		info, e := os.Lstat(p)
		if e != nil {
			continue
		}
		var x cachedMeta
		if quickJSON(c.meta, &x) != nil || !completeCache(x, info.Size()) {
			continue
		}
		if e = visit(c.rel, p, info.Size()); e != nil {
			return e
		}
	}
	return nil
}
