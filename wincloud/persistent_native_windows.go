//go:build windows && amd64

package wincloud

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
	"hnd/clouddrive/syncengine"
)

const nativePersistName = "Native Sync Preview"
const nativePersistCrashCode = 73
const persistLocalEdit = "HND persistent native offline edit\n"
const persistDirtyEdit = "HND persistent native competing local edit\n"
const persistCloudEdit = "HND persistent native inbound refresh\n"
const persistCompeting = "HND persistent native competing remote edit\n"

type nativeRecord struct {
	Schema     int
	Enrollment workerEnrollment
	RootID     uint64
	Current    map[string]drive.File
	Pending    *drive.File
}
type nativeRecordStore struct {
	file   string
	store  *auth.WindowsStore
	record nativeRecord
}

func (s *nativeRecordStore) save(r nativeRecord) error {
	raw, e := json.Marshal(r)
	if e != nil {
		return e
	}
	sealed, e := s.store.SealFixtureScope(raw)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(s.file), ".native-state-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(sealed)
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	a, e := windows.UTF16PtrFromString(f.Name())
	if e != nil {
		return e
	}
	b, e := windows.UTF16PtrFromString(s.file)
	if e != nil {
		return e
	}
	if e = windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); e != nil {
		return e
	}
	s.record = r
	return nil
}
func validNativeMeta(meta, initial drive.File) bool {
	h, e := hex.DecodeString(meta.SHA256)
	v, ve := strconv.ParseUint(meta.Version, 10, 64)
	return meta.ID == initial.ID && meta.Name == initial.Name && meta.MimeType == initial.MimeType && !meta.Trashed && meta.Capabilities.CanDownload && meta.Size != nil && *meta.Size > 0 && *meta.Size <= nativeCaptureLimit && e == nil && len(h) == 32 && ve == nil && v > 0
}
func (s *nativeRecordStore) before(meta drive.File) error {
	r := s.record
	old, ok := r.Current[meta.ID]
	if r.Pending != nil || !ok || !validNativeMeta(meta, old) {
		return errors.New("native metadata transition unavailable")
	}
	// Do not replace the installed map until the native mutation is complete.
	r.Pending = &meta
	return s.save(r)
}
func (s *nativeRecordStore) after(meta drive.File) error {
	r := s.record
	if r.Pending == nil || r.Pending.ID != meta.ID || r.Pending.Version != meta.Version || r.Pending.SHA256 != meta.SHA256 {
		return errors.New("unmatched native metadata transition")
	}
	next := make(map[string]drive.File, len(r.Current))
	for k, v := range r.Current {
		next[k] = v
	}
	next[meta.ID] = meta
	r.Current = next
	r.Pending = nil
	return s.save(r)
}
func loadNativeRecord(dir string, store *auth.WindowsStore) (*nativeRecordStore, error) {
	p := filepath.Join(dir, "native-enrollment.dpapi")
	st, e := os.Lstat(p)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return nil, errors.New("native enrollment unavailable")
	}
	raw, e := os.ReadFile(p)
	if e != nil {
		return nil, e
	}
	raw, e = store.UnsealFixtureScope(raw)
	if e != nil {
		return nil, e
	}
	var r nativeRecord
	if json.Unmarshal(raw, &r) != nil || r.Schema != 17 || r.Enrollment.Schema != 1 || r.Enrollment.Cursor == "" || r.RootID == 0 || len(r.Current) != 4 {
		return nil, errors.New("invalid native enrollment")
	}

	return &nativeRecordStore{file: p, store: store, record: r}, nil
}

type PersistentNativeReport struct {
	Workspace, CloudFolder                                                                                                                string
	RootID                                                                                                                                uint64
	Files, Directories, Pending, Conflicts, Uploaded, Downloaded, Untouched, Verified                                                     int
	SingleOwner, Initialized, Reconnected, QueueRecovered, OfflineCaptured, InSyncVerified, ConflictRetained, NoEcho, CacheOnly, SameRoot bool
	RecoveredTransitions                                                                                                                  int
	CaptureMillis, SyncMillis, ReconnectMillis                                                                                            int64
}
type persistentNative struct {
	n                                    *nativeWorkspace
	w                                    *previewWorker
	store                                *nativeRecordStore
	remote                               *drive.FixtureRemote
	root                                 string
	upload, conflict, inbound, untouched string
	out                                  PersistentNativeReport
}

func newPersistentNative(dir string, r *nativeRecordStore, c *drive.Client, remote *drive.FixtureRemote, s *auth.WindowsStore, cache *drive.Cache, fs *TreeRoot, init bool) (*persistentNative, error) {
	root := filepath.Join(dir, nativePersistName)
	m := r.record.Enrollment
	n := &nativeWorkspace{fs: fs, rootID: r.record.RootID, dirs: map[string]string{".": ""}, entries: map[string]drive.File{}, adapters: map[string]*nativePull{}, cache: cache, beforeMeta: r.before, afterMeta: r.after}
	local := &workerLocal{root: root, dirs: map[string]string{".": root}, allowed: n.entries}
	pn := &persistentNative{n: n, store: r, remote: remote, root: root, out: PersistentNativeReport{Workspace: root, CloudFolder: m.Scope.Folder.Name, RootID: r.record.RootID, SingleOwner: true}}
	var keys []string
	for _, v := range m.Scope.Plan.Entries {
		rel, e := previewPath(v.Path)
		if e != nil {
			return nil, e
		}
		key := filepath.ToSlash(rel)
		if v.Directory {
			local.dirs[key] = filepath.Join(root, rel)
			n.dirs[key] = v.File.ID
			pn.out.Directories++
			continue
		}
		meta, ok := r.record.Current[v.File.ID]
		if !ok || !validNativeMeta(meta, v.File) {
			return nil, errors.New("invalid installed native metadata")
		}
		n.entries[key] = v.File
		keys = append(keys, key)
		pn.out.Files++
		// Separate per-file recovery storage, never removed by the worker.
		recovery := filepath.Join(dir, "recovery", v.File.ID)
		// Fixture IDs come from the validated remote enrollment; require a
		// single safe filename component before using one for a local directory.
		if !filepath.IsLocal(v.File.ID) || filepath.Base(v.File.ID) != v.File.ID {
			return nil, errors.New("invalid fixture recovery identity")
		}
		if e = os.MkdirAll(recovery, 0700); e != nil {
			return nil, e
		}
		if e = privateDir(recovery); e != nil {
			return nil, e
		}
		n.adapters[key] = &nativePull{root: &TreeRoot{path: filepath.Dir(filepath.Join(root, rel)), provider: fs.provider}, name: path.Base(key), id: v.File.ID, recovery: recovery, cache: cache, identityRoot: n.rootID, beforeMeta: r.before, afterMeta: r.after}
	}
	sort.Strings(keys)
	var direct []string
	for _, key := range keys {
		if strings.Contains(key, "/") {
			pn.upload = key
		} else {
			direct = append(direct, key)
		}
	}
	if len(keys) != 4 || len(direct) != 3 || pn.upload == "" || pn.out.Directories != 1 {
		return nil, errors.New("invalid persistent native plan")
	}
	pn.conflict, pn.inbound, pn.untouched = direct[0], direct[1], direct[2]
	q, e := journal.Open(filepath.Join(dir, "queue"))
	if e != nil {
		return nil, e
	}
	gate := &workerRemote{FixtureRemote: remote}
	statePath := filepath.Join(dir, "state.json")
	initial := syncengine.State{}
	if init {
		initial = workerInitial(m, local)
	} else {
		st, e := os.Lstat(statePath)
		if e != nil || !st.Mode().IsRegular() {
			return nil, errors.New("durable native engine state missing")
		}
	}
	engine, e := syncengine.Open(statePath, initial, q, cache, gate, n)
	if e != nil {
		return nil, e
	}
	w := &previewWorker{dir: dir, enrollment: m, local: local, q: q, engine: engine, remote: gate, client: c, store: s, keys: keys, report: WorkerReport{Files: 4}, checkNative: n.check, captureNative: n.capture, afterNative: n.ack}
	n.w = w
	pn.w = w
	state := engine.Snapshot()
	if len(state.Files) != len(keys) {
		return nil, errors.New("persistent native baseline incomplete")
	}
	jobs, e := q.Pending()
	if e != nil {
		return nil, e
	}
	pending := map[string]bool{}
	for _, j := range jobs {
		if _, ok := n.entries[j.Path]; !ok {
			return nil, errors.New("unknown native job retained")
		}
		pending[j.Path] = true
	}
	for _, key := range keys {
		meta := r.record.Current[n.entries[key].ID]
		entry, ok := state.Files[key]
		// The remote version number may advance for metadata-only events.
		// The installed content hash must still agree with the durable baseline.
		if !ok || entry.ID != meta.ID || (init && entry.SHA256 != meta.SHA256) {
			return nil, errors.New("native engine identity mismatch")
		}
		if pending[key] || entry.Conflict != "" {
			n.fence(meta.ID, true)
		}
	}
	pn.out.Pending = len(jobs)
	return pn, nil
}
func (p *persistentNative) localPath(key string) string {
	return filepath.Join(p.root, filepath.FromSlash(key))
}
func (p *persistentNative) read(key, want string) error {
	b, e := os.ReadFile(p.localPath(key))
	if e != nil || namespaceHash(string(b)) != want {
		return errors.Join(e, p.n.fs.FetchError(), errors.New("persistent native content mismatch"))
	}
	return nil
}
func (p *persistentNative) verifyStructure() error {
	if e := p.n.check(); e != nil {
		return e
	}
	known := map[string]bool{}
	for k := range p.n.entries {
		known[strings.ToLower(k)] = true
	}
	for k := range p.n.dirs {
		if k != "." {
			known[strings.ToLower(k)] = true
		}
	}
	seen := map[string]bool{}
	e := filepath.WalkDir(p.root, func(full string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if full == p.root {
			return nil
		}
		rel, e := filepath.Rel(p.root, full)
		if e != nil {
			return e
		}
		key := strings.ToLower(filepath.ToSlash(rel))
		if !known[key] || seen[key] {
			return errors.New("unexpected persistent native namespace item retained")
		}
		seen[key] = true
		return nil
	})
	if e != nil {
		return e
	}
	if len(seen) != len(known) {
		return errors.New("native namespace item missing")
	}
	// Inspect every placeholder before allowing any callbacks. Dirty files
	// retain their local bytes; partial dirty/size-mismatched files fail closed.
	for _, key := range p.w.keys {
		info, e := p.n.inspect(key)
		if e != nil {
			return e
		}
		meta := p.store.record.Current[p.n.entries[key].ID]
		if info.directory || info.size < 0 || info.size > nativeCaptureLimit || (info.stamp != "" && info.stamp != meta.SHA256) {
			return errors.New("invalid native file during reconnect")
		}
		if info.dirty {
			p.n.fence(meta.ID, true)
		}
		if info.partial && (info.dirty || p.n.fenced(meta.ID) || info.size != *meta.Size) {
			return errors.New("ambiguous partial placeholder; retained")
		}
		if !info.dirty && !p.n.fenced(meta.ID) && info.size != *meta.Size {
			return errors.New("clean placeholder size mismatch")
		}
	}
	return nil
}
func reconnectPersistentNative(p *persistentNative) error {
	fs := p.n.fs
	root, e := windows.UTF16PtrFromString(p.root)
	if e != nil {
		return e
	}
	fs.contextID = uintptr(treeSequence.Add(1))
	if fs.provider.denyChanges.Load() {
		version, err := PlatformInfo()
		if err != nil {
			return err
		}
		fs.provider.legacyDelete = version.Build < 22000
	}
	treeProviders.Store(fs.contextID, fs.provider)
	fs.callbacks = guardedTreeCallbacks(fs.provider.denyChanges.Load())
	r, _, _ := connect.Call(uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&fs.callbacks[0])), fs.contextID, func() uintptr {
		if fs.provider.denyChanges.Load() {
			return 2
		}
		return 0
	}(), uintptr(unsafe.Pointer(&fs.key)))
	runtime.KeepAlive(root)
	if e = hresult("reconnect writable native root", r); e != nil {
		treeProviders.Delete(fs.contextID)
		return e
	}
	fs.connected = true
	return nil
}
func (p *persistentNative) offlineEdits(ctx context.Context) error {
	if p.out.Pending != 0 {
		return errors.New("existing native queue retained")
	}
	var start time.Time
	p.n.fs.SetOffline(true)
	return p.w.run(ctx, true, func() (bool, error) {
		if start.IsZero() {
			if p.w.report.Pending != 0 {
				return false, errors.New("pre-existing native changes retained")
			}
			for _, key := range []string{p.upload, p.conflict} {
				if e := p.read(key, p.n.entries[key].SHA256); e != nil {
					return false, e
				}
			}
			start = time.Now()
			for key, body := range map[string]string{p.upload: persistLocalEdit, p.conflict: persistDirtyEdit} {
				// Fixtures are fenced explicitly. This test does not yet prove a race
				// with an arbitrary external writer or a partial local write.
				p.n.fence(p.n.entries[key].ID, true)
				if e := workerWrite(p.localPath(key), body); e != nil {
					return false, e
				}
			}
			return false, nil
		}
		jobs, e := p.w.q.Pending()
		if e != nil {
			return false, e
		}
		if len(jobs) < 2 {
			return false, nil
		}
		if len(jobs) != 2 {
			return false, errors.New("unexpected offline native jobs")
		}
		for _, j := range jobs {
			want := map[string]string{p.upload: persistLocalEdit, p.conflict: persistDirtyEdit}[j.Path]
			if want == "" || j.SHA256 != namespaceHash(want) {
				return false, errors.New("durable offline native snapshot mismatch")
			}
		}
		p.out.Pending = 2
		p.out.OfflineCaptured = true
		p.out.CaptureMillis = time.Since(start).Milliseconds()
		return true, nil
	})
}
func (p *persistentNative) resume(ctx context.Context) error {
	jobs, e := p.w.q.Pending()
	if e != nil {
		return e
	}
	if len(jobs) != 2 {
		return errors.New("native offline queue did not survive process termination")
	}
	for _, j := range jobs {
		want := map[string]string{p.upload: persistLocalEdit, p.conflict: persistDirtyEdit}[j.Path]
		if want == "" || j.SHA256 != namespaceHash(want) {
			return errors.New("unexpected recovered native job")
		}
	}
	p.out.QueueRecovered = true
	if e = p.w.connect(ctx); e != nil {
		return e
	}
	// Independent writer changes only the two generated fixture files.
	for key, body := range map[string]string{p.inbound: persistCloudEdit, p.conflict: persistCompeting} {
		if _, e = p.remote.WriteFixture(ctx, p.n.entries[key].ID, p.n.entries[key].SHA256, body); e != nil {
			return e
		}
	}
	p.w.remote.ready = false
	start := time.Now()
	if e = p.w.run(ctx, false, func() (bool, error) {
		st := p.w.engine.Snapshot()
		if st.Files[p.upload].Conflict != "" || st.Files[p.inbound].Conflict != "" {
			return false, errors.New("unexpected conflict after native restart")
		}
		return st.Files[p.upload].SHA256 == namespaceHash(persistLocalEdit) && st.Files[p.inbound].SHA256 == namespaceHash(persistCloudEdit) && st.Files[p.conflict].IncomingVersion != "" && p.w.report.Pending == 1 && p.n.report.InSyncVerified, nil
	}); e != nil {
		return e
	}
	p.out.SyncMillis = time.Since(start).Milliseconds()
	p.out.InSyncVerified = p.n.report.InSyncVerified
	f, e := p.remote.Metadata(ctx, p.n.entries[p.upload].ID)
	if e != nil || f.SHA256 != namespaceHash(persistLocalEdit) {
		return errors.Join(e, errors.New("recovered upload not verified"))
	}
	p.out.Uploaded = 1
	if !p.n.adapters[p.inbound].refreshed || !p.n.adapters[p.inbound].backedUp {
		return errors.New("recovered inbound update not verified")
	}
	p.out.Downloaded = 1
	// Deliberately leave refreshed placeholder unhydrated until the next
	// process. This is the crucial durable metadata / cache recovery test.
	return p.verifyFinal(ctx, false)
}
func (p *persistentNative) verifyFinal(ctx context.Context, readInbound bool) error {
	expected := map[string]string{p.upload: persistLocalEdit, p.conflict: persistDirtyEdit}
	if readInbound {
		expected[p.inbound] = persistCloudEdit
	}
	for key, body := range expected {
		if e := p.read(key, namespaceHash(body)); e != nil {
			return e
		}
		p.out.Verified++
	}
	cached, _, e := p.n.cache.OpenCached(ctx, p.n.entries[p.conflict].ID)
	if e != nil {
		return e
	}
	b, e := io.ReadAll(cached)
	cached.Close()
	if e != nil || string(b) != persistCompeting {
		return errors.New("persistent remote conflict snapshot missing")
	}
	jobs, e := p.w.q.Pending()
	if e != nil || len(jobs) != 1 || jobs[0].Path != p.conflict || jobs[0].SHA256 != namespaceHash(persistDirtyEdit) {
		return errors.New("persistent local conflict snapshot missing")
	}
	p.out.ConflictRetained = true
	p.out.Pending = 1
	p.out.Conflicts = 1
	for _, key := range []string{p.upload, p.inbound} {
		if e = p.n.capture(key); e != nil {
			return e
		}
	}
	if jobs, e = p.w.q.Pending(); e != nil || len(jobs) != 1 {
		return errors.New("persistent native echo upload")
	}
	p.out.NoEcho = true
	untouched, e := p.n.inspect(p.untouched)
	if e != nil || untouched.dirty || !untouched.partial {
		return errors.New("unopened native placeholder changed")
	}
	p.out.Untouched = 1
	id, e := rootIdentity(p.root)
	if e != nil || id != p.store.record.RootID {
		return errors.New("native root changed")
	}
	p.out.SameRoot = true
	return nil
}

func CheckPersistentNative(ctx context.Context, c *drive.Client, s *auth.WindowsStore, dir, mode string) (out PersistentNativeReport, err error) {
	lease, err := acquirePreview(dir)
	if err != nil {
		return
	}
	defer lease.Close()
	if second, e := acquirePreview(dir); e == nil {
		second.Close()
		return out, errors.New("persistent native owner lock failed")
	}
	root := filepath.Join(dir, nativePersistName)
	cache, err := drive.OpenManagedCache(filepath.Join(dir, "snapshots"), 128<<20, 2)
	if err != nil {
		return
	}
	var record *nativeRecordStore
	var scoped *drive.FixtureRemote
	var fs *TreeRoot
	if mode == "init" {
		for _, p := range []string{root, filepath.Join(dir, "native-enrollment.dpapi"), filepath.Join(dir, "state.json")} {
			if _, e := os.Lstat(p); !errors.Is(e, os.ErrNotExist) {
				return out, errors.New("existing native fixture retained; do not reinitialize")
			}
		}
		if err = workerAccount(ctx, c, s); err != nil {
			return
		}
		cursor, e := c.StartToken(ctx)
		if e != nil {
			return out, e
		}
		_, folder, plan, e := drive.CreateMultiFixture(ctx, c)
		if e != nil {
			return out, e
		}
		scope := drive.PersistedFixture{Folder: folder, Plan: plan}
		scoped, e = drive.RestoreFixture(c, scope)
		if e != nil {
			return out, e
		}
		if e = scoped.VerifyRoot(ctx); e != nil {
			return out, e
		}
		if e = os.Mkdir(root, 0700); e != nil {
			return out, e
		}
		fs, e = registerPreviewTree(root, plan, cache, scoped, true)
		if e != nil {
			return out, e
		}
		defer func() { err = errors.Join(err, fs.Disconnect()) }()
		rootID, e := rootIdentity(root)
		if e != nil {
			return out, e
		}
		r := nativeRecord{Schema: 17, RootID: rootID, Enrollment: workerEnrollment{Schema: 1, Scope: scope, Cursor: cursor}, Current: map[string]drive.File{}}
		for _, v := range plan.Entries {
			if !v.Directory {
				r.Current[v.File.ID] = v.File
			}
		}
		record = &nativeRecordStore{file: filepath.Join(dir, "native-enrollment.dpapi"), store: s, record: r}
		p, e := newPersistentNative(dir, record, c, scoped, s, cache, fs, true)
		if e != nil {
			return out, e
		}
		defer func() { out = p.out }()
		if e = p.verifyStructure(); e != nil {
			return out, e
		}
		for _, key := range []string{p.upload, p.conflict, p.inbound} {
			if e = p.read(key, p.n.entries[key].SHA256); e != nil {
				return out, e
			}
			p.out.Verified++
		}
		if fs.Fetches() < 3 || cache.Stats().Downloads != 3 {
			return out, errors.New("initial native hydration not verified")
		}
		if info, e := p.n.inspect(p.untouched); e != nil || !info.partial || info.dirty {
			return out, errors.New("initial unopened file changed")
		}
		if e = record.save(r); e != nil {
			return out, e
		}
		p.out.Initialized = true
		p.out.Untouched = 1
		p.out.SameRoot = true
		return out, nil
	}
	if mode != "crash" && mode != "resume" && mode != "offline" && mode != "transition-crash" && mode != "transition-recover" {
		return out, errors.New("invalid persistent native mode")
	}
	record, err = loadNativeRecord(dir, s)
	if err != nil {
		return
	}
	scoped, err = drive.RestoreFixture(c, record.record.Enrollment.Scope)
	if err != nil {
		return
	}
	// All resumed hydration is cache-only. Online sync still uses the
	// account-verified scoped remote, and downloads incoming immutable blobs.
	provider := &treeProvider{byID: map[string]drive.File{}, cache: cache, source: nil, blocked: map[string]bool{}}
	provider.offline.Store(true)
	for id, meta := range record.record.Current {
		provider.byID[id] = meta
	}
	fs = &TreeRoot{path: root, provider: provider, registered: true}
	p, err := newPersistentNative(dir, record, c, scoped, s, cache, fs, false)
	if err != nil {
		return
	}
	defer func() { out = p.out }()
	start := time.Now()
	// Connect with hydration globally blocked until Windows exposes and we validate enrolled identities.
	fs.provider.blockHydration.Store(true)
	if err = reconnectPersistentNative(p); err != nil {
		return
	}
	defer func() { err = errors.Join(err, fs.Disconnect()) }()
	if err = p.recoverInstalled(ctx); err != nil {
		return
	}
	if err = p.verifyStructure(); err != nil {
		return
	}
	fs.provider.blockHydration.Store(false)
	p.out.Reconnected = true
	p.out.ReconnectMillis = time.Since(start).Milliseconds()
	if mode == "transition-crash" {
		err = p.transitionCrash(ctx)
		return
	}
	if mode == "transition-recover" {
		err = p.transitionVerify(ctx)
		return
	}
	if mode == "crash" {
		if err = p.offlineEdits(ctx); err != nil {
			return
		}
		// Queue is durable and the test file handles are closed. Exit without
		// deferred CfDisconnectSyncRoot, lease close, or normal worker shutdown
		// at the process level. No system reboot or other process termination.
		fmt.Printf("Persistent native crash checkpoint: %+v\n", p.out)
		os.Exit(nativePersistCrashCode)
	}
	if mode == "resume" {
		err = p.resume(ctx)
		return
	}
	// A separate offline process reads the installed inbound version using
	// only persisted provider metadata and verified cache bytes.
	if err = p.verifyFinal(ctx, true); err != nil {
		return
	}
	if cache.Stats().Downloads != 0 || fs.FetchError() != nil || fs.Fetches() == 0 {
		return out, errors.New("offline native rehydration not verified")
	}
	p.out.CacheOnly = true
	return out, nil
}
