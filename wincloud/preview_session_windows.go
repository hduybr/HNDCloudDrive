//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
)

const previewSchema = 1
const previewBudget int64 = 128 << 20

var getPlaceholderInfo = dll.NewProc("CfGetPlaceholderInfo")
var getRootInfo = dll.NewProc("CfGetSyncRootInfoByPath")

// A persistent *snapshot* preview. It does not accept an arbitrary remote
// root or perform any write-back. Never use this directory for live data.
type previewManifest struct {
	Schema                  int
	AccountKey, CloudFolder string
	RootID                  uint64
	Plan                    drive.TreePlan
	CachedPath, FirstRead   string
}
type PreviewReport struct {
	Workspace, CloudFolder                                                           string
	RootID                                                                           uint64
	Files, Directories, Verified                                                     int
	Reconnected, SingleOwner, SameRoot, CacheOnly, DeferredHydration, ExplorerOpened bool
	InitMillis, ConnectMillis, ReadMillis                                            int64
	Cache                                                                            drive.CacheStats
}

// A duplicate launch must not be presented as a Google authentication or
// network failure. Only a definite Win32 sharing conflict means that the
// existing single-owner worker already holds this exact workspace lease.
var ErrPreviewAlreadyRunning = errors.New("HND CloudDrive workspace is already open")

type previewLease struct{ h windows.Handle }

func (l *previewLease) Close() { windows.CloseHandle(l.h) }

func privateDir(path string) error {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	attrs, e := windows.GetFileAttributes(p)
	if e != nil {
		return e
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("unsafe preview state directory")
	}
	return nil
}
func acquirePreview(dir string) (*previewLease, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("absolute preview directory required")
	}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	if e := privateDir(dir); e != nil {
		return nil, e
	}
	p, e := windows.UTF16PtrFromString(filepath.Join(dir, "owner.lock"))
	if e != nil {
		return nil, e
	}
	h, e := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(e, windows.ERROR_SHARING_VIOLATION) || errors.Is(e, windows.ERROR_LOCK_VIOLATION) {
		return nil, ErrPreviewAlreadyRunning
	}
	if e != nil {
		return nil, fmt.Errorf("cannot access HND workspace lock: %w", e)
	}
	var info windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &info); e != nil || info.NumberOfLinks != 1 || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		windows.CloseHandle(h)
		return nil, errors.New("unsafe preview lock")
	}
	return &previewLease{h}, nil
}
func rootIdentity(path string) (uint64, error) {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return 0, e
	}
	var id uint64
	var returned uint32
	r, _, _ := getRootInfo.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&id)), 8, uintptr(unsafe.Pointer(&returned)))
	runtime.KeepAlive(p)
	if e = hresult("query registered root", r); e != nil {
		return 0, e
	}
	if returned < 8 || id == 0 {
		return 0, errors.New("invalid sync root identity")
	}
	return id, nil
}

// Inspect placeholder identity without opening or downloading its payload.
// STANDARD_INFO: data sizes 0..31, pin/in-sync 32..39, IDs 40..55,
// identity length at 56, identity bytes at 60 (Windows SDK x64 layout).
func checkPreviewEntry(path string, v drive.TreeEntry, rootID uint64) error {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	h, e := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &info); e != nil {
		return e
	}
	if (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != v.Directory || (!v.Directory && info.NumberOfLinks != 1) {
		return errors.New("preview entry type or link count changed")
	}
	var b [1024]byte
	var n uint32
	r, _, _ := getPlaceholderInfo.Call(uintptr(h), 1, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&n)))
	if e = hresult("validate persisted placeholder", r); e != nil {
		return e
	}
	if n < 60 || n > uint32(len(b)) {
		return errors.New("invalid placeholder information size")
	}
	length := binary.LittleEndian.Uint32(b[56:60])
	if length == 0 || length > 512 || 60+length > n || binary.LittleEndian.Uint64(b[48:56]) != rootID || string(b[60:60+length]) != v.File.ID {
		return errors.New("persisted placeholder identity mismatch")
	}
	if !v.Directory {
		size := uint64(info.FileSizeHigh)<<32 | uint64(info.FileSizeLow)
		if v.File.Size == nil || *v.File.Size < 0 || size != uint64(*v.File.Size) || binary.LittleEndian.Uint64(b[16:24]) != 0 || binary.LittleEndian.Uint32(b[36:40]) != 1 {
			return errors.New("preview file modified locally; retained without reconnection")
		}
	}
	return nil
}
func previewPath(parts []string) (string, error) {
	if len(parts) == 0 || len(parts) > 9 {
		return "", errors.New("invalid preview path")
	}
	for _, p := range parts {
		if p == "." || !filepath.IsLocal(p) || filepath.Base(p) != p || strings.ContainsAny(p, "/\\:\x00<>|\"?*") || strings.HasSuffix(p, ".") || strings.HasSuffix(p, " ") {
			return "", errors.New("unsafe preview path")
		}
	}
	return filepath.Join(parts...), nil
}
func validateManifest(m previewManifest, key string) (map[string]drive.TreeEntry, error) {
	if m.Schema != previewSchema || m.AccountKey != key || len(key) != 64 || !strings.HasPrefix(m.CloudFolder, "HNDCloudDrive-tree-") || m.RootID == 0 || len(m.Plan.Entries) != 5 || m.Plan.Unsupported != 0 {
		return nil, errors.New("preview manifest not recognized")
	}
	if _, e := hex.DecodeString(key); e != nil {
		return nil, e
	}
	entries := map[string]drive.TreeEntry{}
	ids := map[string]bool{}
	dirs := map[string]bool{".": true}
	files := 0
	for _, v := range m.Plan.Entries {
		p, e := previewPath(v.Path)
		if e != nil {
			return nil, e
		}
		fold := strings.ToLower(p)
		if _, ok := entries[fold]; ok || ids[v.File.ID] || v.File.ID == "" || len(v.File.ID) > 512 || !dirs[strings.ToLower(filepath.Dir(p))] {
			return nil, errors.New("duplicate or invalid preview entry")
		}
		entries[fold] = v
		ids[v.File.ID] = true
		if v.Directory {
			dirs[fold] = true
		} else {
			if v.File.Size == nil || *v.File.Size <= 0 || *v.File.Size > drive.PreviewMaxBytes || len(v.File.SHA256) != 64 {
				return nil, errors.New("invalid preview binary")
			}
			files++
		}
	}
	if files != 4 || len(dirs) != 2 || m.FirstRead == m.CachedPath {
		return nil, errors.New("incomplete preview fixture")
	}
	for _, p := range []string{m.FirstRead, m.CachedPath} {
		if v, ok := entries[strings.ToLower(p)]; !ok || v.Directory {
			return nil, errors.New("preview verification file missing")
		}
	}
	return entries, nil
}
func savePreview(dir string, m previewManifest) error {
	f, e := os.OpenFile(filepath.Join(dir, "preview.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	e = json.NewEncoder(f).Encode(m)
	if e == nil {
		e = f.Sync()
	}
	return errors.Join(e, f.Close())
}
func loadPreview(dir, key string) (m previewManifest, entries map[string]drive.TreeEntry, err error) {
	p := filepath.Join(dir, "preview.json")
	st, e := os.Lstat(p)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
		return m, nil, errors.New("preview manifest unavailable")
	}
	f, e := os.Open(p)
	if e != nil {
		return m, nil, e
	}
	defer f.Close()
	if err = json.NewDecoder(io.LimitReader(f, 2<<20)).Decode(&m); err != nil {
		return
	}
	entries, err = validateManifest(m, key)
	return
}
func previewRead(path string, v drive.TreeEntry) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(f, *v.File.Size+1))
	if e != nil || n != *v.File.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), v.File.SHA256) {
		return errors.New("preview read digest mismatch")
	}
	return nil
}

func reconnectPreview(path string, m previewManifest, entries map[string]drive.TreeEntry, cache *drive.Cache, source drive.Source) (*TreeRoot, error) {
	id, e := rootIdentity(path)
	if e != nil {
		return nil, e
	}
	if id != m.RootID {
		return nil, errors.New("preview sync root replaced")
	}
	// Every existing name must be an enrolled placeholder. A new, renamed,
	// dirty or missing item stops reconnection without changing any local file.
	seen := 0
	e = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == path {
			return nil
		}
		rel, err := filepath.Rel(path, p)
		if err != nil {
			return err
		}
		entry, ok := entries[strings.ToLower(rel)]
		if !ok {
			return errors.New("unexpected local preview item; retained")
		}
		if err = checkPreviewEntry(p, entry, m.RootID); err != nil {
			return err
		}
		seen++
		return nil
	})
	if e != nil {
		return nil, e
	}
	if seen != len(entries) {
		return nil, errors.New("preview entries missing; retained without reconstruction")
	}
	provider := &treeProvider{byID: map[string]drive.File{}, cache: cache, source: source}
	if source == nil {
		provider.offline.Store(true)
	}
	for _, v := range m.Plan.Entries {
		if !v.Directory {
			provider.byID[v.File.ID] = v.File
		}
	}
	root, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	fs := &TreeRoot{path: path, provider: provider, registered: true, contextID: uintptr(treeSequence.Add(1))}
	treeProviders.Store(fs.contextID, provider)
	fs.callbacks = guardedTreeCallbacks(false)
	r, _, _ := connect.Call(uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&fs.callbacks[0])), fs.contextID, 0, uintptr(unsafe.Pointer(&fs.key)))
	runtime.KeepAlive(root)
	if e = hresult("reconnect persisted preview", r); e != nil {
		treeProviders.Delete(fs.contextID)
		return nil, e
	}
	fs.connected = true
	return fs, nil
}

func InitPreview(ctx context.Context, c *drive.Client, dir, key string) (out PreviewReport, err error) {
	if len(key) != 64 {
		return out, errors.New("account binding required")
	}
	lease, err := acquirePreview(dir)
	if err != nil {
		return out, err
	}
	defer lease.Close()
	if _, e := os.Lstat(filepath.Join(dir, "preview.json")); !errors.Is(e, os.ErrNotExist) {
		return out, errors.New("preview already initialized or requires inspection")
	}
	root := filepath.Join(dir, "Explorer Preview")
	out.Workspace = root
	// New root only: never remove or repurpose an existing directory.
	if err = os.Mkdir(root, 0700); err != nil {
		return out, err
	}
	start := time.Now()
	folder, want, err := c.CreatePreviewTreeFixture(ctx)
	if err != nil {
		return out, err
	}
	out.CloudFolder = folder.Name
	plan, err := drive.PlanPreviewTree(ctx, c, folder.ID)
	if err != nil {
		return out, err
	}
	m := previewManifest{Schema: previewSchema, AccountKey: key, CloudFolder: folder.Name, Plan: plan}
	var sample []drive.TreeEntry
	for _, v := range plan.Entries {
		if v.Directory {
			out.Directories++
			continue
		}
		if want[v.File.ID] != v.File.SHA256 {
			return out, errors.New("fixture content identity mismatch")
		}
		sample = append(sample, v)
		out.Files++
	}
	if len(sample) != 4 || out.Directories != 1 || plan.Unsupported != 0 {
		return out, errors.New("unexpected preview tree")
	}
	m.FirstRead, _ = previewPath(sample[0].Path)
	m.CachedPath, _ = previewPath(sample[1].Path)
	cache, err := drive.OpenManagedCache(filepath.Join(dir, "snapshots"), previewBudget, 2)
	if err != nil {
		return out, err
	}
	fs, err := RegisterPreviewTree(root, plan, cache, c)
	if err != nil {
		return out, err
	}
	// Keep registration across process exits; do not unregister or rebuild.
	defer func() { err = errors.Join(err, fs.Disconnect()) }()
	m.RootID, err = rootIdentity(root)
	if err != nil {
		return out, err
	}
	out.RootID = m.RootID
	if _, err = validateManifest(m, key); err != nil {
		return out, err
	}
	if err = previewRead(filepath.Join(root, m.FirstRead), sample[0]); err != nil {
		return out, err
	}
	out.Verified = 1
	// Cache second file without opening its placeholder. Next process will
	// exercise a real callback from cache after provider restart.
	f, err := cache.Open(ctx, sample[1].File, c)
	if err != nil {
		return out, err
	}
	f.Close()
	if fs.Fetches() != 1 || cache.Stats().Downloads != 2 {
		return out, errors.New("unexpected init hydration count")
	}
	if err = savePreview(dir, m); err != nil {
		return out, err
	}
	out.InitMillis = time.Since(start).Milliseconds()
	out.DeferredHydration = true
	out.Cache = cache.Stats()
	return out, nil
}

// VerifyPreview can be invoked in separate OS processes. Offline mode has
// no network source at all. Online mode verifies all four original blobs.
// Open mode keeps the provider active until cancellation (no cloud writes).
func VerifyPreview(ctx context.Context, c *drive.Client, dir, key, mode string) (out PreviewReport, err error) {
	lease, err := acquirePreview(dir)
	if err != nil {
		return out, err
	}
	defer lease.Close()
	if other, e := acquirePreview(dir); e == nil {
		other.Close()
		return out, errors.New("single-owner lock failed")
	}
	out.SingleOwner = true
	m, entries, err := loadPreview(dir, key)
	if err != nil {
		return out, err
	}
	root := filepath.Join(dir, "Explorer Preview")
	out.Workspace = root
	out.CloudFolder = m.CloudFolder
	out.RootID = m.RootID
	cache, err := drive.OpenManagedCache(filepath.Join(dir, "snapshots"), previewBudget, 2)
	if err != nil {
		return out, err
	}
	var source drive.Source
	if c != nil {
		source = c
	}
	start := time.Now()
	fs, err := reconnectPreview(root, m, entries, cache, source)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, fs.Disconnect()) }()
	out.ConnectMillis = time.Since(start).Milliseconds()
	out.SameRoot = true
	out.Reconnected = true
	for _, v := range entries {
		if v.Directory {
			out.Directories++
		} else {
			out.Files++
		}
	}
	if mode == "open" {
		fmt.Println("HND CloudDrive snapshot preview; local changes are not synchronized.")
		if err = exec.Command("explorer.exe", root).Start(); err != nil {
			return out, err
		}
		out.ExplorerOpened = true
		<-ctx.Done()
		out.Cache = cache.Stats()
		return out, nil
	}
	start = time.Now()
	if mode == "offline" {
		for _, p := range []string{m.FirstRead, m.CachedPath} {
			if err = previewRead(filepath.Join(root, p), entries[strings.ToLower(p)]); err != nil {
				return out, errors.Join(err, fs.FetchError())
			}
			out.Verified++
		}
		if cache.Stats().Downloads != 0 || fs.FetchError() != nil {
			return out, errors.New("offline preview used remote source")
		}
		out.CacheOnly = true
		out.DeferredHydration = fs.Fetches() > 0
	} else {
		for _, v := range m.Plan.Entries {
			if v.Directory {
				continue
			}
			p, _ := previewPath(v.Path)
			if err = previewRead(filepath.Join(root, p), v); err != nil {
				return out, errors.Join(err, fs.FetchError())
			}
			out.Verified++
		}
	}
	out.ReadMillis = time.Since(start).Milliseconds()
	out.Cache = cache.Stats()
	return out, nil
}
