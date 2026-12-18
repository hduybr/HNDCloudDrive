//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
	"hnd/clouddrive/syncengine"
)

var setNativeInSync = dll.NewProc("CfSetInSyncState")
var nativeStateFromTag = dll.NewProc("CfGetPlaceholderStateFromAttributeTag")

const nativeCaptureLimit int64 = 5_000_000

type nativeInfo struct {
	size                      int64
	onDisk                    int64
	stamp                     string
	partial, dirty, directory bool
}

func inspectNativeHandle(h windows.Handle, id string, root uint64) (out nativeInfo, err error) {
	var basic windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &basic); err != nil {
		return
	}
	out.directory = basic.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0
	if !out.directory && basic.NumberOfLinks != 1 {
		return out, errors.New("native hardlink refused")
	}
	var tag struct{ Attributes, Tag uint32 }
	ok, _, callErr := getPullTag.Call(uintptr(h), 9, uintptr(unsafe.Pointer(&tag)), unsafe.Sizeof(tag))
	if ok == 0 {
		return out, callErr
	}
	if tag.Attributes&0x400 == 0 || tag.Tag&0xffff0fff != 0x9000001a {
		return out, fmt.Errorf("not an enrolled cloud placeholder: attrs=%08x tag=%08x basic=%08x directory=%t", tag.Attributes, tag.Tag, basic.FileAttributes, out.directory)
	}
	var b [1024]byte
	var n uint32
	r, _, _ := getPlaceholderInfo.Call(uintptr(h), 1, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&n)))
	if err = hresult("inspect native worker identity", r); err != nil {
		return
	}
	if n < 60 || n > uint32(len(b)) {
		return out, errors.New("invalid native worker identity size")
	}
	length := binary.LittleEndian.Uint32(b[56:60])
	if length == 0 || length > 512 || 60+length > n || binary.LittleEndian.Uint64(b[48:56]) != root {
		return out, errors.New("native worker identity changed")
	}
	actual, stamp, valid := decodeNativeIdentity(string(b[60 : 60+length]))
	if !valid || actual != id {
		return out, errors.New("native worker identity changed")
	}
	out.stamp = stamp
	out.onDisk = int64(binary.LittleEndian.Uint64(b[:8]))
	out.size = int64(uint64(basic.FileSizeHigh)<<32 | uint64(basic.FileSizeLow))
	state, _, _ := nativeStateFromTag.Call(uintptr(tag.Attributes), uintptr(tag.Tag))
	if uint32(state) == 0xffffffff || state&1 == 0 {
		return out, errors.New("invalid cloud placeholder state")
	}
	out.partial = state&0x30 != 0 || (!out.directory && int64(binary.LittleEndian.Uint64(b[:8])) < out.size) || tag.Attributes&(0x1000|0x40000|0x400000) != 0
	out.dirty = binary.LittleEndian.Uint64(b[16:24]) != 0 || binary.LittleEndian.Uint32(b[36:40]) != 1
	return
}

type nativeWorkspace struct {
	fs                    *TreeRoot
	rootID                uint64
	dirs                  map[string]string
	entries               map[string]drive.File
	adapters              map[string]*nativePull
	cache                 *drive.Cache
	w                     *previewWorker
	report                NativeWorkerReport
	beforeMeta, afterMeta func(drive.File) error
}
type NativeWorkerReport struct {
	CloudFolder, LocalFixture                                                                                              string
	Files, Directories, OfflineJobs, Uploaded, Downloaded, Conflicts, Untouched                                            int
	NoInitialDownload, OfflineCaptured, QueueReopened, InSyncVerified, OfflineRead, ConflictRetained, NoEcho, SameProvider bool
	CaptureMillis, SyncMillis                                                                                              int64
}

func (n *nativeWorkspace) check() error {
	id, e := rootIdentity(n.fs.path)
	if e != nil {
		return e
	}
	if id != n.rootID {
		return errors.New("native worker root replaced")
	}
	for name, id := range n.dirs {
		if name == "." {
			continue
		}
		p, e := windows.UTF16PtrFromString(filepath.Join(n.fs.path, filepath.FromSlash(name)))
		if e != nil {
			return e
		}
		h, e := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if e != nil {
			return e
		}
		info, e := inspectNativeHandle(h, id, n.rootID)
		windows.CloseHandle(h)
		if e != nil {
			return e
		}
		if !info.directory {
			return errors.New("native directory replaced")
		}
	}
	return nil
}

// Attribute-only preflight must never trigger data hydration.
func (n *nativeWorkspace) inspect(name string) (nativeInfo, error) {
	entry, ok := n.entries[name]
	if !ok {
		return nativeInfo{}, errors.New("unknown placeholder")
	}
	p, e := windows.UTF16PtrFromString(filepath.Join(n.fs.path, filepath.FromSlash(name)))
	if e != nil {
		return nativeInfo{}, e
	}
	h, e := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return nativeInfo{}, e
	}
	defer windows.CloseHandle(h)
	return inspectNativeHandle(h, entry.ID, n.rootID)
}
func (n *nativeWorkspace) open(name string, write bool) (*os.File, nativeInfo, error) {
	entry, ok := n.entries[name]
	if !ok {
		return nil, nativeInfo{}, errors.New("outside native workspace")
	}
	p, e := windows.UTF16PtrFromString(filepath.Join(n.fs.path, filepath.FromSlash(name)))
	if e != nil {
		return nil, nativeInfo{}, e
	}
	access, share := uint32(windows.GENERIC_READ), uint32(windows.FILE_SHARE_READ)
	if write {
		access |= windows.GENERIC_WRITE
		share = 0
	}
	h, e := windows.CreateFile(p, access, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if e != nil {
		return nil, nativeInfo{}, e
	}
	info, e := inspectNativeHandle(h, entry.ID, n.rootID)
	if e != nil || info.directory || info.size < 0 || info.size > nativeCaptureLimit {
		windows.CloseHandle(h)
		return nil, info, errors.Join(e, errors.New("invalid native worker file"))
	}
	f := os.NewFile(uintptr(h), name)
	if f == nil {
		windows.CloseHandle(h)
		return nil, info, errors.New("native worker handle unavailable")
	}
	return f, info, nil
}
func (n *nativeWorkspace) fence(id string, on bool) {
	p := n.fs.provider
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.blocked == nil {
		p.blocked = map[string]bool{}
	}
	if on {
		p.blocked[id] = true
	} else {
		delete(p.blocked, id)
	}
}
func (n *nativeWorkspace) fenced(id string) bool {
	p := n.fs.provider
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.blocked[id]
}
func (n *nativeWorkspace) capture(name string) error {
	initial, e := n.inspect(name)
	if e != nil {
		return e
	}
	if initial.partial {
		if initial.dirty || n.fenced(n.entries[name].ID) {
			return errors.New("dirty partial placeholder retained")
		}
		return nil
	}
	f, info, e := n.open(name, false)
	if e != nil {
		return e
	}
	id := n.entries[name].ID
	if info.partial {
		f.Close()
		if info.dirty || n.fenced(id) {
			return errors.New("dirty partial placeholder retained")
		}
		return nil // no implicit hydration during scan
	}
	b, e := io.ReadAll(io.LimitReader(f, nativeCaptureLimit+1))
	if e == nil && int64(len(b)) != info.size {
		e = errors.New("native snapshot length changed")
	}
	if e == nil && (info.dirty || namespaceHash(string(b)) != n.w.engine.Snapshot().Files[name].SHA256) {
		n.fence(id, true)
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	_, staged, e := n.w.engine.Stage(name, bytes.NewReader(b))
	if staged {
		n.w.report.Staged++
	}
	return e
}
func (n *nativeWorkspace) Apply(ctx context.Context, name, expected, next string, src io.Reader) error {
	adapter, ok := n.adapters[name]
	if !ok {
		return errors.New("outside native apply routes")
	}
	if e := n.check(); e != nil {
		return e
	}
	// Never dehydrate a dirty or locally fenced file. The incoming snapshot
	// is already in the immutable cache and becomes an explicit conflict.
	if n.fenced(adapter.id) {
		return syncengine.ErrLocalChanged
	}
	return adapter.Apply(ctx, path.Base(name), expected, next, src)
}

type verifiedBytes struct {
	meta drive.File
	data []byte
}

func (s verifiedBytes) Download(_ context.Context, f drive.File) (io.ReadCloser, error) {
	if f.ID != s.meta.ID || f.SHA256 != s.meta.SHA256 || f.Size == nil || *f.Size != int64(len(s.data)) {
		return nil, errors.New("local acknowledged snapshot mismatch")
	}
	return io.NopCloser(bytes.NewReader(s.data)), nil
}
func (n *nativeWorkspace) ack(ctx context.Context) error {
	jobs, e := n.w.q.Pending()
	if e != nil {
		return e
	}
	pending := map[string]bool{}
	for _, j := range jobs {
		pending[j.Path] = true
	}
	state := n.w.engine.Snapshot()
	for name, entry := range state.Files {
		if pending[name] || entry.Conflict != "" || !n.fenced(entry.ID) {
			continue
		}
		meta, e := n.w.remote.Metadata(ctx, entry.ID)
		if e != nil {
			return e
		}
		if meta.SHA256 != entry.SHA256 || meta.Size == nil || *meta.Size <= 0 || *meta.Size > nativeCaptureLimit {
			continue
		}
		f, info, e := n.open(name, false)
		if e != nil {
			return e
		}
		if info.partial {
			f.Close()
			continue
		}
		data, e := io.ReadAll(io.LimitReader(f, nativeCaptureLimit+1))
		e = errors.Join(e, f.Close())
		if e != nil {
			return e
		}
		if int64(len(data)) != *meta.Size || namespaceHash(string(data)) != meta.SHA256 {
			continue
		}
		// Reuse the exact acknowledged local bytes rather than downloading again.
		cached, e := n.cache.Open(ctx, meta, verifiedBytes{meta, data})
		if e != nil {
			return e
		}
		cached.Close()
		// Take an exclusive handle only after cache IO. Recheck the entire
		// digest and enrolled identity before publishing the new hydration map.
		f, info, e = n.open(name, true)
		if errors.Is(e, windows.ERROR_SHARING_VIOLATION) {
			continue
		}
		if e != nil {
			return e
		}
		if info.partial {
			f.Close()
			continue
		}
		now, e := io.ReadAll(io.LimitReader(f, nativeCaptureLimit+1))
		if e != nil {
			f.Close()
			return e
		}
		if int64(len(now)) != *meta.Size || namespaceHash(string(now)) != meta.SHA256 {
			f.Close()
			continue
		}
		if n.beforeMeta != nil {
			if e = n.beforeMeta(meta); e != nil {
				f.Close()
				return e
			}
		}
		p := n.fs.provider
		p.mu.Lock()
		p.byID[entry.ID] = meta
		p.mu.Unlock()
		var result uintptr
		if n.beforeMeta != nil {
			identity := []byte(encodeNativeIdentity(meta))
			result, _, _ = updatePlaceholder.Call(f.Fd(), 0, uintptr(unsafe.Pointer(&identity[0])), uintptr(len(identity)), 0, 0, 2, 0, 0)
			runtime.KeepAlive(identity)
		} else {
			result, _, _ = setNativeInSync.Call(f.Fd(), 1, 0, 0)
		}
		e = hresult("mark verified upload in sync", result)
		if e == nil {
			checked, ce := inspectNativeHandle(windows.Handle(f.Fd()), entry.ID, n.rootID)
			if ce != nil || checked.dirty || (n.beforeMeta != nil && checked.stamp != meta.SHA256) {
				e = errors.Join(ce, errors.New("Windows in-sync state not confirmed"))
			}
		}
		if e == nil && n.afterMeta != nil {
			e = n.afterMeta(meta)
		}
		if e == nil {
			n.fence(entry.ID, false)
			n.report.InSyncVerified = true
		} else if n.beforeMeta != nil {
			p.blockHydration.Store(true)
		}
		e = errors.Join(e, f.Close())
		if e != nil {
			return e
		}
	}
	return nil
}
func CheckNativeWorker(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out NativeWorkerReport, err error) {
	if err = workerAccount(ctx, c, s); err != nil {
		return
	}
	cursor, err := c.StartToken(ctx)
	if err != nil {
		return
	}
	_, folder, plan, err := drive.CreateMultiFixture(ctx, c)
	out.CloudFolder = folder.Name
	if err != nil {
		return
	}
	scope := drive.PersistedFixture{Folder: folder, Plan: plan}
	remote, err := drive.RestoreFixture(c, scope)
	if err != nil {
		return
	}
	if err = remote.VerifyRoot(ctx); err != nil {
		return
	}
	dir, err := os.MkdirTemp("", "hnd-native-worker-")
	if err != nil {
		return
	}
	out.LocalFixture = dir
	root := filepath.Join(dir, "workspace")
	if err = os.Mkdir(root, 0700); err != nil {
		return
	}
	cache, err := drive.OpenManagedCache(filepath.Join(dir, "snapshots"), 128<<20, 2)
	if err != nil {
		return
	}
	fs, err := registerPreviewTree(root, plan, cache, remote, true)
	if err != nil {
		return
	}
	// Keep test workspace and all snapshots. Disconnect rather than unregister
	// so failure never converts or removes a potentially dirty placeholder.
	defer func() { err = errors.Join(err, fs.Disconnect()) }()
	n := &nativeWorkspace{fs: fs, dirs: map[string]string{".": ""}, entries: map[string]drive.File{}, adapters: map[string]*nativePull{}, cache: cache, report: out}
	defer func() { out = n.report }()
	n.rootID, err = rootIdentity(root)
	if err != nil {
		return
	}
	local := &workerLocal{root: root, dirs: map[string]string{".": root}, allowed: n.entries}
	var keys []string
	for _, v := range plan.Entries {
		rel, e := previewPath(v.Path)
		if e != nil {
			return out, e
		}
		key := filepath.ToSlash(rel)
		if v.Directory {
			local.dirs[key] = filepath.Join(root, rel)
			n.dirs[key] = v.File.ID
			n.report.Directories++
			continue
		}
		n.entries[key] = v.File
		keys = append(keys, key)
		n.report.Files++
		recovery, e := os.MkdirTemp(dir, "recovery-")
		if e != nil {
			return out, e
		}
		n.adapters[key] = &nativePull{root: &TreeRoot{path: filepath.Dir(filepath.Join(root, rel)), provider: fs.provider}, name: path.Base(key), id: v.File.ID, recovery: recovery, cache: cache, identityRoot: n.rootID}
	}
	sort.Strings(keys)
	if len(keys) != 4 || n.report.Directories != 1 {
		return out, errors.New("native fixture tree unexpected")
	}
	q, err := journal.Open(filepath.Join(dir, "queue"))
	if err != nil {
		return
	}
	enrollment := workerEnrollment{Schema: 1, Scope: scope, Cursor: cursor}
	gate := &workerRemote{FixtureRemote: remote}
	statePath := filepath.Join(dir, "state.json")
	engine, err := syncengine.Open(statePath, workerInitial(enrollment, local), q, cache, gate, n)
	if err != nil {
		return
	}
	w := &previewWorker{dir: dir, enrollment: enrollment, local: local, q: q, engine: engine, remote: gate, client: c, store: s, keys: keys, report: WorkerReport{Files: 4}, checkNative: n.check, captureNative: n.capture, afterNative: n.ack}
	n.w = w
	if err = n.check(); err != nil {
		return
	}
	for _, key := range keys {
		if err = n.capture(key); err != nil {
			return
		}
	}
	if fs.Fetches() != 0 || cache.Stats().Downloads != 0 || w.report.Staged != 0 {
		return out, fmt.Errorf("initial scan fetched=%d downloads=%d staged=%d", fs.Fetches(), cache.Stats().Downloads, w.report.Staged)
	}
	n.report.NoInitialDownload = true
	// Three files opened, one remains on demand. A nested local save and
	// root conflicting save are captured by the same actual worker.
	var nested string
	var direct []string
	for _, key := range keys {
		if strings.Contains(key, "/") {
			nested = key
		} else {
			direct = append(direct, key)
		}
	}
	if nested == "" || len(direct) != 3 {
		return out, errors.New("native test route mismatch")
	}
	upload, conflict, inbound, untouched := nested, direct[0], direct[1], direct[2]
	for _, key := range []string{upload, conflict, inbound} {
		b, e := os.ReadFile(filepath.Join(root, filepath.FromSlash(key)))
		if e != nil || namespaceHash(string(b)) != n.entries[key].SHA256 {
			return out, errors.Join(e, fs.FetchError(), errors.New("native initial read failed"))
		}
	}
	fs.SetOffline(true)
	const localEdit = "HND native nested offline save\n"
	const dirtyEdit = "HND native unsynced competing save\n"
	const cloudEdit = "HND native clean cloud refresh\n"
	const competing = "HND native competing cloud content\n"
	var start time.Time
	err = w.run(ctx, true, func() (bool, error) {
		if start.IsZero() {
			if w.report.Pending != 0 {
				return false, errors.New("unexpected initial native queue")
			}
			start = time.Now()
			for key, value := range map[string]string{upload: localEdit, conflict: dirtyEdit} {
				// Fixture edit is performed after startup scan and watcher registration.
				n.fence(n.entries[key].ID, true)
				if e := workerWrite(filepath.Join(root, filepath.FromSlash(key)), value); e != nil {
					return false, e
				}
			}
			return false, nil
		}
		jobs, e := q.Pending()
		if e != nil {
			return false, e
		}
		if len(jobs) < 2 {
			return false, nil
		}
		if len(jobs) != 2 {
			return false, errors.New("unexpected native queue length")
		}
		for _, j := range jobs {
			want := map[string]string{upload: localEdit, conflict: dirtyEdit}[j.Path]
			if want == "" || j.SHA256 != namespaceHash(want) {
				return false, errors.New("native offline snapshot mismatch")
			}
		}
		n.report.OfflineJobs = 2
		n.report.OfflineCaptured = true
		n.report.CaptureMillis = time.Since(start).Milliseconds()
		return true, nil
	})
	if err != nil {
		return
	}
	q, err = journal.Open(filepath.Join(dir, "queue"))
	if err != nil {
		return
	}
	w.q = q
	w.engine, err = syncengine.Open(statePath, syncengine.State{}, q, cache, gate, n)
	if err != nil {
		return
	}
	if jobs, e := q.Pending(); e != nil || len(jobs) != 2 {
		return out, errors.New("native queue recovery failed")
	}
	n.report.QueueReopened = true
	// Independent API writers affect two enrolled fixture IDs only.
	if _, err = remote.WriteFixture(ctx, n.entries[inbound].ID, n.entries[inbound].SHA256, cloudEdit); err != nil {
		return
	}
	if _, err = remote.WriteFixture(ctx, n.entries[conflict].ID, n.entries[conflict].SHA256, competing); err != nil {
		return
	}
	start = time.Now()
	err = w.run(ctx, false, func() (bool, error) {
		state := w.engine.Snapshot()
		if state.Files[upload].SHA256 != namespaceHash(localEdit) || state.Files[inbound].SHA256 != namespaceHash(cloudEdit) || state.Files[conflict].IncomingVersion == "" || w.report.Pending != 1 || !n.report.InSyncVerified {
			return false, nil
		}
		if state.Files[upload].Conflict != "" || state.Files[inbound].Conflict != "" {
			return false, errors.New("independent native sync blocked")
		}
		n.report.SyncMillis = time.Since(start).Milliseconds()
		return true, nil
	})
	if err != nil {
		return
	}
	// Still offline for hydration: incoming bytes must be served from cache.
	for key, want := range map[string]string{upload: localEdit, inbound: cloudEdit, conflict: dirtyEdit} {
		b, e := os.ReadFile(filepath.Join(root, filepath.FromSlash(key)))
		if e != nil || string(b) != want {
			return out, errors.Join(e, fs.FetchError(), errors.New("native final local content mismatch"))
		}
	}
	n.report.OfflineRead = true
	f, err := remote.Metadata(ctx, n.entries[upload].ID)
	if err != nil || f.SHA256 != namespaceHash(localEdit) {
		return out, errors.New("native cloud upload mismatch")
	}
	n.report.Uploaded = 1
	if !n.adapters[inbound].refreshed || !n.adapters[inbound].backedUp {
		return out, errors.New("native incoming refresh/backup missing")
	}
	n.report.Downloaded = 1
	cached, _, err := cache.OpenCached(ctx, n.entries[conflict].ID)
	if err != nil {
		return
	}
	b, err := io.ReadAll(cached)
	cached.Close()
	if err != nil || string(b) != competing {
		return out, errors.New("native conflict snapshot missing")
	}
	jobs, err := q.Pending()
	if err != nil || len(jobs) != 1 || jobs[0].Path != conflict || jobs[0].SHA256 != namespaceHash(dirtyEdit) {
		return out, errors.New("native conflict journal missing")
	}
	n.report.Conflicts = 1
	n.report.ConflictRetained = true
	for _, key := range []string{upload, inbound} {
		if err = n.capture(key); err != nil {
			return
		}
	}
	if jobs, e := q.Pending(); e != nil || len(jobs) != 1 {
		return out, errors.New("native download echo")
	}
	n.report.NoEcho = true
	info, err := n.inspect(untouched)
	if err != nil {
		return
	}
	if !info.partial || info.dirty {
		return out, errors.New("unused placeholder was hydrated or changed")
	}
	n.report.Untouched = 1
	id, err := rootIdentity(root)
	if err != nil || id != n.rootID {
		return out, errors.New("native root identity changed")
	}
	n.report.SameProvider = true
	return out, nil
}
