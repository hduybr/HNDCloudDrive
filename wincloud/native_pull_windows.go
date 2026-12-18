//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
	"hnd/clouddrive/syncengine"
)

var updatePlaceholder = dll.NewProc("CfUpdatePlaceholder")
var getPullTag = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetFileInformationByHandleEx")

// nativePull is restricted to a private, fully hydrated, single-file test
// root. Retain a durable local backup before invalidating clean file data.
// Never mark a dirty file in sync just to permit dehydration.
type nativePull struct {
	root                  *TreeRoot
	cache                 *drive.Cache
	name, id, recovery    string
	refreshed, backedUp   bool
	identityRoot          uint64 // optional root binding for multi-file native preview
	beforeMeta, afterMeta func(drive.File) error
}

func (p *nativePull) Apply(ctx context.Context, name, expected, next string, src io.Reader) error {
	if name != p.name || filepath.Base(name) != name || p.root == nil || p.root.provider == nil {
		return errors.New("outside native pull fixture")
	}
	incoming, e := io.ReadAll(io.LimitReader(src, drive.PreviewMaxBytes+1))
	if e != nil || len(incoming) == 0 || int64(len(incoming)) > drive.PreviewMaxBytes || namespaceHash(string(incoming)) != next {
		return errors.New("invalid incoming snapshot")
	}
	cached, meta, e := p.cache.OpenCached(ctx, p.id)
	if e != nil {
		return e
	}
	data, e := io.ReadAll(io.LimitReader(cached, drive.PreviewMaxBytes+1))
	cached.Close()
	if e != nil || meta.Size == nil || *meta.Size != int64(len(incoming)) || meta.SHA256 != next || namespaceHash(string(data)) != next {
		return errors.New("incoming metadata/cache mismatch")
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	path := filepath.Join(p.root.path, p.name)
	path16, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	// A share-none handle prevents all competing reads, writes and renames
	// during this bounded fixture update. Never wait for or force-close editors.
	h, e := windows.CreateFile(path16, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if errors.Is(e, windows.ERROR_SHARING_VIOLATION) || errors.Is(e, os.ErrNotExist) {
		return syncengine.ErrLocalChanged
	}
	if e != nil {
		return e
	}
	file := os.NewFile(uintptr(h), path)
	if file == nil {
		windows.CloseHandle(h)
		return errors.New("native pull handle unavailable")
	}
	defer file.Close()
	if p.identityRoot != 0 {
		if info, e := inspectNativeHandle(h, p.id, p.identityRoot); e != nil {
			return e
		} else if info.partial || info.dirty {
			return syncengine.ErrLocalChanged
		}
	}
	var tag struct{ Attributes, Tag uint32 }
	ok, _, callErr := getPullTag.Call(uintptr(h), 9, uintptr(unsafe.Pointer(&tag)), unsafe.Sizeof(tag))
	if ok == 0 {
		return callErr
	}
	const recallMask = 0x00001000 | 0x00040000 | 0x00400000
	if tag.Attributes&recallMask != 0 || tag.Attributes&0x10 != 0 || tag.Attributes&0x400 == 0 || tag.Tag&0xffff0fff != 0x9000001a {
		return syncengine.ErrLocalChanged
	}
	var info windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &info); e != nil {
		return e
	}
	if info.NumberOfLinks != 1 {
		return syncengine.ErrLocalChanged
	}
	previous, e := io.ReadAll(io.LimitReader(file, drive.PreviewMaxBytes+1))
	if e != nil {
		return e
	}
	if int64(len(previous)) > drive.PreviewMaxBytes {
		return syncengine.ErrLocalChanged
	}
	hash := namespaceHash(string(previous))
	if hash == next {
		return nil
	}
	if hash != expected {
		return syncengine.ErrLocalChanged
	}
	backup, e := os.CreateTemp(p.recovery, "previous-")
	if e != nil {
		return e
	}
	_, e = backup.Write(previous)
	if e == nil {
		e = backup.Sync()
	}
	e = errors.Join(e, backup.Close())
	if e != nil {
		return e
	}
	p.backedUp = true
	// The callback will serve the incoming, already verified cache snapshot.
	// Publish it while the exclusive file handle prevents new user opens.
	provider := p.root.provider
	if p.beforeMeta != nil {
		if e = p.beforeMeta(meta); e != nil {
			return e
		}
	}
	provider.mu.Lock()
	old, found := provider.byID[p.id]
	if found {
		provider.byID[p.id] = meta
	}
	provider.mu.Unlock()
	if !found {
		return errors.New("native fixture identity missing")
	}
	identity := []byte(p.id)
	if p.beforeMeta != nil {
		identity = []byte(encodeNativeIdentity(meta))
	}
	metadata := fsMetadata{Size: *meta.Size}
	// Microsoft documents VERIFY_IN_SYNC=1, MARK_IN_SYNC=2, DEHYDRATE=4.
	// No data-loss fallback and no dirty-file mark-in-sync.
	result, _, _ := updatePlaceholder.Call(uintptr(h), uintptr(unsafe.Pointer(&metadata)), uintptr(unsafe.Pointer(&identity[0])), uintptr(len(identity)), 0, 0, 7, 0, 0)
	runtime.KeepAlive(identity)
	runtime.KeepAlive(metadata)
	if e = hresult("CfUpdatePlaceholder clean refresh", result); e != nil {
		provider.mu.Lock()
		provider.byID[p.id] = old
		provider.mu.Unlock()
		provider.blockHydration.Store(true)
		return e
	}
	if p.afterMeta != nil {
		checked, e := inspectNativeHandle(h, p.id, p.identityRoot)
		if e != nil || checked.dirty || checked.stamp != meta.SHA256 || checked.size != *meta.Size {
			provider.blockHydration.Store(true)
			return errors.Join(e, errors.New("native version stamp not confirmed"))
		}
		if e = p.afterMeta(meta); e != nil {
			provider.blockHydration.Store(true)
			return e
		}
	}
	p.refreshed = true
	return nil
}

type NativePullReport struct {
	CloudFile, LocalFixture                                                                                  string
	InitialHydrated, RefreshApplied, BackupRetained, OfflineHydrated, NoEcho, DirtyRefused, IncomingRetained bool
	RefreshMillis, OfflineMillis                                                                             int64
}

func CheckNativePull(ctx context.Context, c *drive.Client) (out NativePullReport, err error) {
	cursor, err := c.StartToken(ctx)
	if err != nil {
		return out, err
	}
	remote, initial, err := drive.CreateIsolatedRemote(ctx, c)
	if err != nil {
		return out, err
	}
	out.CloudFile = initial.Name
	dir, err := os.MkdirTemp("", "hnd-native-pull-")
	if err != nil {
		return out, err
	}
	out.LocalFixture = dir
	root := filepath.Join(dir, "workspace")
	recovery := filepath.Join(dir, "recovery")
	if err = os.Mkdir(root, 0700); err != nil {
		return out, err
	}
	if err = os.Mkdir(recovery, 0700); err != nil {
		return out, err
	}
	cache, err := drive.OpenCache(filepath.Join(dir, "cache"))
	if err != nil {
		return out, err
	}
	name := "test.txt"
	path := filepath.Join(root, name)
	fs, err := registerPreviewTree(root, drive.TreePlan{Entries: []drive.TreeEntry{{Path: []string{name}, File: initial}}}, cache, remote, true)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, fs.Close()) }()
	b, err := os.ReadFile(path)
	if err != nil || namespaceHash(string(b)) != initial.SHA256 || fs.Fetches() == 0 || fs.FetchError() != nil {
		return out, errors.Join(errors.New("initial native hydration not confirmed"), err, fs.FetchError())
	}
	out.InitialHydrated = true
	adapter := &nativePull{root: fs, cache: cache, name: name, id: initial.ID, recovery: recovery}
	q, err := journal.Open(filepath.Join(dir, "queue"))
	if err != nil {
		return out, err
	}
	engine, err := syncengine.Open(filepath.Join(dir, "state.json"), syncengine.State{Cursor: cursor, Files: map[string]syncengine.Entry{name: {ID: initial.ID, Version: initial.Version, SHA256: initial.SHA256}}}, q, cache, remote, adapter)
	if err != nil {
		return out, err
	}
	pull := func(predicate func(syncengine.Entry) bool) error {
		limit := time.Now().Add(25 * time.Second)
		for {
			if e := engine.Cycle(ctx); e != nil {
				return e
			}
			if predicate(engine.Snapshot().Files[name]) {
				return nil
			}
			if time.Now().After(limit) {
				return errors.New("native incoming change not observed")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(400 * time.Millisecond):
			}
		}
	}
	incoming := "HND updated remotely; native refresh verified.\n"
	if _, err = remote.WriteFixture(ctx, initial.SHA256, incoming); err != nil {
		return out, err
	}
	start := time.Now()
	if err = pull(func(e syncengine.Entry) bool { return e.SHA256 == namespaceHash(incoming) || e.Conflict != "" }); err != nil {
		return out, err
	}
	out.RefreshMillis = time.Since(start).Milliseconds()
	out.RefreshApplied = adapter.refreshed && engine.Snapshot().Files[name].SHA256 == namespaceHash(incoming) && engine.Snapshot().Files[name].Conflict == ""
	out.BackupRetained = adapter.backedUp
	if !out.RefreshApplied || !out.BackupRetained {
		return out, errors.New("clean placeholder refresh was refused")
	}
	// Cache-only rehydration must work after the successful update.
	fs.SetOffline(true)
	start = time.Now()
	b, err = os.ReadFile(path)
	out.OfflineMillis = time.Since(start).Milliseconds()
	if err != nil || string(b) != incoming || fs.Fetches() < 2 || fs.FetchError() != nil {
		return out, errors.Join(errors.New("offline refreshed hydration not confirmed"), err, fs.FetchError())
	}
	out.OfflineHydrated = true
	if _, staged, e := engine.Stage(name, strings.NewReader(incoming)); e != nil || staged {
		return out, errors.New("incoming update echoed")
	}
	out.NoEcho = true
	dirty := "HND local edit not yet staged\n"
	if err = os.WriteFile(path, []byte(dirty), 0600); err != nil {
		return out, err
	}
	next := "HND competing remote edit\n"
	if _, err = remote.WriteFixture(ctx, namespaceHash(incoming), next); err != nil {
		return out, err
	}
	if err = pull(func(e syncengine.Entry) bool { return e.Conflict != "" && e.IncomingVersion != "" }); err != nil {
		return out, err
	}
	b, err = os.ReadFile(path)
	if err != nil || string(b) != dirty {
		return out, errors.New("dirty native content changed")
	}
	out.DirtyRefused = true
	f, _, err := cache.OpenCached(ctx, initial.ID)
	if err != nil {
		return out, err
	}
	b, err = io.ReadAll(f)
	f.Close()
	if err != nil || string(b) != next {
		return out, errors.New("competing remote snapshot not retained")
	}
	out.IncomingRetained = true
	return out, nil
}
