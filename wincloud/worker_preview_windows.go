//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
	"hnd/clouddrive/syncengine"
)

const workerBudget int64 = 128 << 20

type workerEnrollment struct {
	Schema int
	Scope  drive.PersistedFixture
	Cursor string
}
type WorkerReport struct {
	Workspace, CloudFolder                                                                                string
	Files, Pending, Conflicts, Staged, Cycles, Deferred                                                   int
	Pinned, PinnedReady, PinnedWaiting                                                                    int
	CloudQuota                                                                                            string
	ConflictDetails                                                                                       string
	OfflineCaptured, QueueRestored, LocalUploaded, RemoteDownloaded, NoEcho, AccountVerified, SingleOwner bool
	CaptureMillis, SyncMillis                                                                             int64
}
type workerLocal struct {
	root     string
	dirs     map[string]string
	adapters map[string]*syncengine.PreviewLocal
	allowed  map[string]drive.File
}

func (l *workerLocal) check() error {
	for _, p := range l.dirs {
		if e := privateDir(p); e != nil {
			return e
		}
	}
	return nil
}
func (l *workerLocal) Apply(ctx context.Context, name, expected, next string, src io.Reader) error {
	if _, ok := l.allowed[name]; !ok {
		return errors.New("outside enrolled workspace")
	}
	if e := l.check(); e != nil {
		return e
	}
	return l.adapters[path.Dir(name)].Apply(ctx, path.Base(name), expected, next, src)
}

type workerRemote struct {
	*drive.FixtureRemote
	ready bool
}

var errWorkerOffline = errors.New("worker offline; snapshots retained")

func (r *workerRemote) Metadata(ctx context.Context, id string) (drive.File, error) {
	if !r.ready {
		return drive.File{}, errWorkerOffline
	}
	return r.FixtureRemote.Metadata(ctx, id)
}
func (r *workerRemote) Changes(ctx context.Context, t string) (drive.ChangePage, error) {
	if !r.ready {
		return drive.ChangePage{}, errWorkerOffline
	}
	return r.FixtureRemote.Changes(ctx, t)
}
func (r *workerRemote) Download(ctx context.Context, f drive.File) (io.ReadCloser, error) {
	if !r.ready {
		return nil, errWorkerOffline
	}
	return r.FixtureRemote.Download(ctx, f)
}
func (r *workerRemote) Update(ctx context.Context, id, v, h string, n int64, b io.Reader) (drive.File, error) {
	if !r.ready {
		return drive.File{}, errWorkerOffline
	}
	return r.FixtureRemote.Update(ctx, id, v, h, n, b)
}

type previewWorker struct {
	dir           string
	enrollment    workerEnrollment
	local         *workerLocal
	q             *journal.Journal
	engine        *syncengine.Engine
	remote        *workerRemote
	client        *drive.Client
	store         *auth.WindowsStore
	keys          []string
	report        WorkerReport
	onStatus      func(WorkerReport, string)
	checkNative   func() error
	captureNative func(string) error
	afterNative   func(context.Context) error
}

func workerLocalPlan(dir string, scope drive.PersistedFixture, create bool) (*workerLocal, error) {
	root := filepath.Join(dir, "Sync Preview")
	if create {
		if e := os.Mkdir(root, 0700); e != nil {
			return nil, e
		}
	}
	if e := privateDir(root); e != nil {
		return nil, e
	}
	l := &workerLocal{root: root, dirs: map[string]string{".": root}, allowed: map[string]drive.File{}, adapters: map[string]*syncengine.PreviewLocal{}}
	names := map[string]bool{}
	for _, entry := range scope.Plan.Entries {
		rel, e := previewPath(entry.Path)
		if e != nil {
			return nil, e
		}
		key := filepath.ToSlash(rel)
		fold := strings.ToLower(key)
		if names[fold] || l.dirs[path.Dir(key)] == "" {
			return nil, errors.New("ambiguous worker tree")
		}
		names[fold] = true
		if entry.Directory {
			local := filepath.Join(root, rel)
			if create {
				if e = os.Mkdir(local, 0700); e != nil {
					return nil, e
				}
			}
			if e = privateDir(local); e != nil {
				return nil, e
			}
			l.dirs[key] = local
		} else {
			l.allowed[key] = entry.File
		}
	}
	if len(l.allowed) != 4 || len(l.dirs) != 2 {
		return nil, errors.New("incomplete worker scope")
	}
	for key, folder := range l.dirs {
		sum := sha256.Sum256([]byte(key))
		a, e := syncengine.NewPreviewLocal(folder, filepath.Join(dir, "recovery", hex.EncodeToString(sum[:])))
		if e != nil {
			return nil, e
		}
		l.adapters[key] = a
	}
	return l, nil
}
func workerInitial(m workerEnrollment, l *workerLocal) syncengine.State {
	initial := syncengine.State{Cursor: m.Cursor, Files: map[string]syncengine.Entry{}}
	for key, f := range l.allowed {
		initial.Files[key] = syncengine.Entry{ID: f.ID, Version: f.Version, SHA256: f.SHA256}
	}
	return initial
}
func workerAccount(ctx context.Context, c *drive.Client, s *auth.WindowsStore) error {
	account, e := c.AccountID(ctx)
	if e != nil {
		return e
	}
	bound, e := s.BindCache(account)
	if e != nil {
		return e
	}
	local, e := s.OfflineCache()
	if e != nil || local != bound {
		return errors.New("worker account binding mismatch")
	}
	return nil
}
func writeWorkerManifest(dir string, s *auth.WindowsStore, m workerEnrollment) error {
	raw, e := json.Marshal(m)
	if e != nil {
		return e
	}
	sealed, e := s.SealFixtureScope(raw)
	if e != nil {
		return e
	}
	f, e := os.OpenFile(filepath.Join(dir, "enrollment.dpapi"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(sealed)
	if e == nil {
		e = f.Sync()
	}
	return errors.Join(e, f.Close())
}
func loadWorkerManifest(dir string, s *auth.WindowsStore) (m workerEnrollment, e error) {
	f, e := os.Open(filepath.Join(dir, "enrollment.dpapi"))
	if e != nil {
		return m, e
	}
	raw, e := io.ReadAll(io.LimitReader(f, 1<<20))
	f.Close()
	if e != nil {
		return m, e
	}
	raw, e = s.UnsealFixtureScope(raw)
	if e != nil {
		return m, e
	}
	if json.Unmarshal(raw, &m) != nil || m.Schema != 1 || m.Cursor == "" {
		return m, errors.New("invalid worker enrollment")
	}
	return m, nil
}
func InitWorkerPreview(ctx context.Context, c *drive.Client, s *auth.WindowsStore, dir string) (out WorkerReport, err error) {
	lease, err := acquirePreview(dir)
	if err != nil {
		return out, err
	}
	defer lease.Close()
	if _, e := os.Lstat(filepath.Join(dir, "enrollment.dpapi")); !errors.Is(e, os.ErrNotExist) {
		return out, errors.New("worker preview already initialized")
	}
	if _, e := os.Lstat(filepath.Join(dir, "Sync Preview")); !errors.Is(e, os.ErrNotExist) {
		return out, errors.New("existing worker workspace retained")
	}
	if err = workerAccount(ctx, c, s); err != nil {
		return out, err
	}
	cursor, err := c.StartToken(ctx)
	if err != nil {
		return out, err
	}
	_, folder, plan, err := drive.CreateMultiFixture(ctx, c)
	if err != nil {
		return out, err
	}
	m := workerEnrollment{Schema: 1, Scope: drive.PersistedFixture{Folder: folder, Plan: plan}, Cursor: cursor}
	scoped, err := drive.RestoreFixture(c, m.Scope)
	if err != nil {
		return out, err
	}
	if err = scoped.VerifyRoot(ctx); err != nil {
		return out, err
	}
	l, err := workerLocalPlan(dir, m.Scope, true)
	if err != nil {
		return out, err
	}
	cache, err := drive.OpenManagedCache(filepath.Join(dir, "snapshots"), workerBudget, 2)
	if err != nil {
		return out, err
	}
	for key, file := range l.allowed {
		src, e := cache.Open(ctx, file, scoped)
		if e != nil {
			return out, e
		}
		target, e := os.OpenFile(filepath.Join(l.root, filepath.FromSlash(key)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			src.Close()
			return out, e
		}
		h := sha256.New()
		n, e := io.Copy(io.MultiWriter(target, h), src)
		src.Close()
		if e == nil && (file.Size == nil || n != *file.Size || hex.EncodeToString(h.Sum(nil)) != file.SHA256) {
			e = errors.New("initial content not verified")
		}
		if e == nil {
			e = target.Sync()
		}
		if e = errors.Join(e, target.Close()); e != nil {
			return out, e
		}
	}
	q, err := journal.Open(filepath.Join(dir, "queue"))
	if err != nil {
		return out, err
	}
	if _, err = syncengine.Open(filepath.Join(dir, "state.json"), workerInitial(m, l), q, cache, scoped, l); err != nil {
		return out, err
	}
	if err = writeWorkerManifest(dir, s, m); err != nil {
		return out, err
	}
	out.Workspace = l.root
	out.CloudFolder = folder.Name
	out.Files = len(l.allowed)
	out.AccountVerified = true
	return out, nil
}
func openWorker(dir string, c *drive.Client, s *auth.WindowsStore) (*previewWorker, error) {
	m, e := loadWorkerManifest(dir, s)
	if e != nil {
		return nil, e
	}
	scoped, e := drive.RestoreFixture(c, m.Scope)
	if e != nil {
		return nil, e
	}
	l, e := workerLocalPlan(dir, m.Scope, false)
	if e != nil {
		return nil, e
	}
	cache, e := drive.OpenManagedCache(filepath.Join(dir, "snapshots"), workerBudget, 2)
	if e != nil {
		return nil, e
	}
	q, e := journal.Open(filepath.Join(dir, "queue"))
	if e != nil {
		return nil, e
	}
	gate := &workerRemote{FixtureRemote: scoped}
	// Existing state must be present; never reconstruct a lost baseline from
	// the initial snapshot, because local files may contain unsynced edits.
	statePath := filepath.Join(dir, "state.json")
	if st, e := os.Lstat(statePath); e != nil || !st.Mode().IsRegular() {
		return nil, errors.New("worker state missing; local files retained")
	}
	engine, e := syncengine.Open(statePath, syncengine.State{}, q, cache, gate, l)
	if e != nil {
		return nil, e
	}
	snap := engine.Snapshot()
	if len(snap.Files) != len(l.allowed) {
		return nil, errors.New("worker baseline mismatch")
	}
	w := &previewWorker{dir: dir, enrollment: m, local: l, q: q, engine: engine, remote: gate, client: c, store: s, report: WorkerReport{Workspace: l.root, CloudFolder: m.Scope.Folder.Name, Files: len(l.allowed)}}
	for key, f := range l.allowed {
		if snap.Files[key].ID != f.ID {
			return nil, errors.New("enrolled ID changed")
		}
		w.keys = append(w.keys, key)
	}
	sort.Strings(w.keys)
	pending, e := q.Pending()
	if e != nil {
		return nil, e
	}
	for _, j := range pending {
		if _, ok := l.allowed[j.Path]; !ok {
			return nil, errors.New("unknown durable job retained")
		}
	}
	w.report.Pending = len(pending)
	w.report.SingleOwner = true
	return w, nil
}
func (w *previewWorker) capture(key string) error {
	if w.captureNative != nil {
		return w.captureNative(key)
	}
	if _, ok := w.local.allowed[key]; !ok {
		return errors.New("outside worker file scope")
	}
	// Copy from a stable read handle, then release it BEFORE journal writes
	// and fsync. Bounded small-file preview only; never lock across network.
	observed, e := readAutoFile(filepath.Join(w.local.root, filepath.FromSlash(key)), false)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	_, staged, e := w.engine.Stage(key, bytes.NewReader(observed.Data))
	if staged {
		w.report.Staged++
	}
	return e
}
func (w *previewWorker) summary() error {
	pending, e := w.q.Pending()
	if e != nil {
		return e
	}
	w.report.Pending = len(pending)
	w.report.Conflicts = 0
	for _, f := range w.engine.Snapshot().Files {
		if f.Conflict != "" {
			w.report.Conflicts++
		}
	}
	return nil
}
func (w *previewWorker) publish(phase string) {
	if w.onStatus != nil {
		w.onStatus(w.report, phase)
	}
}
func (w *previewWorker) connect(ctx context.Context) error {
	w.remote.ready = false
	if e := workerAccount(ctx, w.client, w.store); e != nil {
		return e
	}
	if e := w.remote.VerifyRoot(ctx); e != nil {
		return e
	}
	w.remote.ready = true
	w.report.AccountVerified = true
	return nil
}

// Single-owner event loop. Startup reconciliation precedes all cloud writes.
// Ordinary changes wake immediately after a short debounce; a rare full
// recovery scan repairs lost notifications. The test supplies a stop
// predicate; normal use stops only on context cancellation.
func (w *previewWorker) run(ctx context.Context, offline bool, stop func() (bool, error)) error {
	watch, e := fsnotify.NewWatcher()
	if e != nil {
		return e
	}
	defer watch.Close()
	for _, dir := range w.local.dirs {
		if e = watch.Add(dir); e != nil {
			return e
		}
	}
	dirty := map[string]bool{}
	all := func() {
		for _, key := range w.keys {
			dirty[key] = true
		}
	}
	all()
	timer := time.NewTimer(0)
	defer timer.Stop()
	recovery := time.NewTicker(5 * time.Minute)
	defer recovery.Stop()
	reset := func(d time.Duration) {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
	}
	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-recovery.C:
			all()
			reset(0)
		case ev, ok := <-watch.Events:
			if !ok {
				return errors.New("worker watcher closed")
			}
			if ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename) == 0 {
				continue
			}
			rel, e := filepath.Rel(w.local.root, ev.Name)
			if e != nil {
				continue
			}
			for _, key := range w.keys {
				if strings.EqualFold(filepath.FromSlash(key), rel) {
					dirty[key] = true
					reset(180 * time.Millisecond)
					break
				}
			}
		case _, ok := <-watch.Errors:
			if !ok {
				return errors.New("worker watcher error stream closed")
			}
			all()
			reset(250 * time.Millisecond)
		case <-timer.C:
			check := w.local.check
			if w.checkNative != nil {
				check = w.checkNative
			}
			if e = check(); e != nil {
				return e
			}
			// Fail closed on inaccessible snapshots, rather than pulling over a
			// file whose local contents have not yet been safely examined.
			e = nil
			for _, key := range w.keys {
				if !dirty[key] {
					continue
				}
				e = w.capture(key)
				if e != nil {
					break
				}
				delete(dirty, key)
			}
			if e != nil {
				w.report.Deferred++
				w.publish("deferred")
				if errors.Is(e, windows.ERROR_SHARING_VIOLATION) {
					reset(250 * time.Millisecond)
					continue
				}
				return e
			}
			if e = w.summary(); e != nil {
				return e
			}
			phase := "deferred"
			if !offline {
				w.publish("working")
				cycleCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
				e = w.connect(cycleCtx)
				if e == nil {
					e = w.engine.Cycle(cycleCtx)
					if e == nil && w.afterNative != nil {
						e = w.afterNative(cycleCtx)
					}
				}
				cancel()
				w.remote.ready = false
				if e != nil {
					w.report.Deferred++
					reset(backoff)
					backoff *= 2
					if backoff > time.Minute {
						backoff = time.Minute
					}
				} else {
					w.report.Cycles++
					phase = "idle"
					backoff = time.Second
					reset(10 * time.Second)
				}
			} else {
				reset(10 * time.Second)
			}
			if e = w.summary(); e != nil {
				return e
			}
			w.publish(phase)
			if stop != nil {
				done, e := stop()
				if e != nil {
					return e
				}
				if done {
					return nil
				}
			}
		}
	}
}
func workerTestKeys(w *previewWorker) (string, string, error) {
	a, b := "", ""
	for _, key := range w.keys {
		if strings.Contains(key, "/") {
			a = key
		} else if b == "" {
			b = key
		}
	}
	if a == "" || b == "" {
		return "", "", errors.New("worker test files missing")
	}
	return a, b, nil
}

const workerLocalEdit = "HND worker offline edit preserved across processes\n"
const workerCloudEdit = "HND independent remote edit received by worker\n"

func workerWrite(path, body string) error {
	end := time.Now().Add(2 * time.Second)
	for {
		e := os.WriteFile(path, []byte(body), 0600)
		if e == nil {
			return nil
		}
		if !errors.Is(e, windows.ERROR_SHARING_VIOLATION) || time.Now().After(end) {
			return e
		}
		time.Sleep(10 * time.Millisecond)
	}
}
func RunWorkerPreview(ctx context.Context, c *drive.Client, s *auth.WindowsStore, dir, mode string) (out WorkerReport, err error) {
	lease, err := acquirePreview(dir)
	if err != nil {
		return out, err
	}
	defer lease.Close()
	if second, e := acquirePreview(dir); e == nil {
		second.Close()
		return out, errors.New("worker owner lock failed")
	}
	w, err := openWorker(dir, c, s)
	if err != nil {
		return out, err
	}
	defer func() { out = w.report }()
	a, b, err := workerTestKeys(w)
	if err != nil {
		return out, err
	}
	if mode == "capture" {
		if w.report.Pending != 0 {
			return out, errors.New("existing worker jobs retained; capture test not repeated")
		}
		if w.engine.Snapshot().Files[a].SHA256 != w.local.allowed[a].SHA256 {
			return out, errors.New("worker test already changed")
		}
		var start time.Time
		err = w.run(ctx, true, func() (bool, error) {
			pending, e := w.q.Pending()
			if e != nil {
				return false, e
			}
			if start.IsZero() {
				if len(pending) != 0 {
					return false, errors.New("preexisting local edits retained")
				}
				observed, e := readAutoFile(filepath.Join(w.local.root, filepath.FromSlash(a)), false)
				if e != nil {
					return false, e
				}
				if observed.SHA256 != w.local.allowed[a].SHA256 {
					return false, errors.New("existing local edit retained")
				}
				// The watcher is active and startup reconciliation has completed.
				start = time.Now()
				if e = workerWrite(filepath.Join(w.local.root, filepath.FromSlash(a)), workerLocalEdit); e != nil {
					return false, e
				}
				return false, nil
			}
			if len(pending) == 0 {
				return false, nil
			}
			if len(pending) != 1 || pending[0].Path != a || pending[0].SHA256 != namespaceHash(workerLocalEdit) {
				return false, errors.New("offline worker snapshot mismatch")
			}
			w.report.OfflineCaptured = true
			w.report.CaptureMillis = time.Since(start).Milliseconds()
			return true, nil
		})
		return out, err
	}
	if mode == "resume" {
		pending, e := w.q.Pending()
		if e != nil {
			return out, e
		}
		if len(pending) != 1 || pending[0].Path != a || pending[0].SHA256 != namespaceHash(workerLocalEdit) {
			return out, errors.New("offline job did not survive process exit")
		}
		w.report.QueueRestored = true
		if e = w.connect(ctx); e != nil {
			return out, e
		}
		remoteFile, e := w.remote.Metadata(ctx, w.local.allowed[b].ID)
		if e != nil {
			return out, e
		}
		baseline := w.engine.Snapshot().Files[b].SHA256
		if remoteFile.SHA256 != baseline {
			return out, errors.New("remote fixture changed unexpectedly")
		}
		remoteEdited := false
		for attempt := 0; attempt < 4; attempt++ {
			_, e = w.remote.Update(ctx, remoteFile.ID, remoteFile.Version, namespaceHash(workerCloudEdit), int64(len(workerCloudEdit)), strings.NewReader(workerCloudEdit))
			if e == nil {
				remoteEdited = true
				break
			}
			if !errors.Is(e, journal.ErrConflict) {
				return out, e
			}
			remoteFile, e = w.remote.Metadata(ctx, remoteFile.ID)
			if e != nil {
				return out, e
			}
			if remoteFile.SHA256 != baseline {
				return out, errors.New("remote concurrent fixture edit")
			}
		}
		if !remoteEdited {
			return out, errors.New("remote fixture update deferred after repeated metadata drift")
		}
		w.remote.ready = false
		start := time.Now()
		err = w.run(ctx, false, func() (bool, error) {
			state := w.engine.Snapshot()
			if state.Files[a].SHA256 != namespaceHash(workerLocalEdit) || state.Files[b].SHA256 != namespaceHash(workerCloudEdit) || w.report.Pending != 0 || w.report.Conflicts != 0 {
				return false, nil
			}
			for key, want := range map[string]string{a: workerLocalEdit, b: workerCloudEdit} {
				data, e := os.ReadFile(filepath.Join(w.local.root, filepath.FromSlash(key)))
				if e != nil || string(data) != want {
					return false, errors.New("worker local verification failed")
				}
			}
			f, e := w.remote.FixtureRemote.Metadata(ctx, w.local.allowed[a].ID)
			if e != nil || f.SHA256 != namespaceHash(workerLocalEdit) {
				return false, errors.New("worker upload not verified")
			}
			// Verify a subsequent reconciliation does not upload the incoming edit.
			if e = w.capture(b); e != nil {
				return false, e
			}
			if e = w.summary(); e != nil || w.report.Pending != 0 {
				return false, errors.New("worker echo detected")
			}
			w.report.LocalUploaded = true
			w.report.RemoteDownloaded = true
			w.report.NoEcho = true
			w.report.SyncMillis = time.Since(start).Milliseconds()
			return true, nil
		})
		return out, err
	}
	if mode != "run" {
		return out, errors.New("unknown worker mode")
	}
	fmt.Println("HND CloudDrive isolated sync preview is running. Only the four enrolled test files are synchronized.")
	err = w.run(ctx, false, nil)
	if errors.Is(err, context.Canceled) {
		err = nil
	}
	return out, err
}
