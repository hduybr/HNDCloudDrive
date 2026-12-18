//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type unifiedHydration struct {
	client  *drive.Client
	scope   *drive.MutationScope
	account string
}

func (s unifiedHydration) Download(ctx context.Context, f drive.File) (io.ReadCloser, error) {
	a, e := s.client.AccountID(ctx)
	if e != nil {
		return nil, e
	}
	if a != s.account {
		return nil, errors.New("hydration account mismatch")
	}
	if e = s.scope.Verify(ctx); e != nil {
		return nil, e
	}
	m, e := s.client.Metadata(ctx, f.ID)
	if e != nil {
		return nil, e
	}
	if m.Trashed || m.SHA256 != f.SHA256 || m.Size == nil || f.Size == nil || *m.Size != *f.Size {
		return nil, drive.ErrRemoteChanged
	}
	return s.client.Download(ctx, m)
}

type UnifiedReport struct {
	Workspace                                                                                                            string
	RootID                                                                                                               uint64
	Cycles, Polls, Events, Captured, Applied, Created, Moved, Refreshed, Pending, Conflicts, Deferred, Failures          int
	CacheReclaimed                                                                                                       int64
	PinRequested, PinReady, PinWaiting, PinFetched, PinDeferred                                                          int
	LastPhase                                                                                                            string
	ConflictDetails                                                                                                      string
	OfflineOpen, WatchCaptured, LargeCreated, RemoteRefresh, NoPrefetch, ConflictRetained, OfflineRead, NoEcho, SameRoot bool
	LargeBytes, ElapsedMillis                                                                                            int64
}
type unifiedWorker struct {
	p              *dynamicProjection
	q              *projectionQueue
	c              *drive.Client
	scope          *drive.MutationScope
	store          *auth.WindowsStore
	dir, account   string
	desired        drive.NamespaceIndex
	report         UnifiedReport
	conflictCopies map[string]string
}

func openUnified(dir string, c *drive.Client, s *auth.WindowsStore) (*unifiedWorker, error) {
	scope, account, e := loadBoundQueueEnrollment(dir, s, c)
	if e != nil {
		return nil, e
	}
	desired, e := drive.LoadNamespaceIndex(filepath.Join(dir, "desired.json"), account, scope.Root.ID, drive.DefaultNamespaceLimits())
	if e != nil {
		return nil, e
	}
	p, e := openProjection(dir, account, desired, unifiedHydration{c, scope, account}, false)
	if e != nil {
		return nil, e
	}
	q, e := p.queue()
	if e != nil {
		p.fs.Disconnect()
		return nil, e
	}
	w := &unifiedWorker{p: p, q: q, c: c, scope: scope, store: s, dir: dir, account: account, desired: desired, report: UnifiedReport{Workspace: p.fs.path, RootID: p.state.LocalRoot, OfflineOpen: true}, conflictCopies: map[string]string{}}
	p.reserveCheckpoint = func(scope *drive.MutationScope) error { return saveQueueEnrollment(dir, s, account, scope) }
	p.largeStore = s
	p.cachePolicy = w.cachePolicy
	p.cacheRemote = c
	if e = w.protect(); e != nil {
		p.fs.Disconnect()
		return nil, e
	}
	return w, nil
}
func (w *unifiedWorker) protect() error {
	jobs, e := w.q.pending()
	if e != nil {
		return e
	}
	ids := map[string]bool{}
	add := func(id string) {
		for id != "" && id != w.p.state.Applied.RootID && !ids[id] {
			ids[id] = true
			n, ok := w.p.state.Applied.Nodes[id]
			if !ok {
				break
			}
			id = n.Parent
		}
	}
	conflicts := 0
	for _, j := range jobs {
		m := j.Intent.Mutation
		add(m.ID)
		add(m.Parent)
		add(m.Before.File.ID)
		add(m.Before.Parent)
		if j.Intent.HoldReason == "conflict" {
			conflicts++
		}
	}
	w.p.protected = ids
	w.report.Pending = len(jobs)
	w.report.ConflictDetails = conflictPathsForDisplay(jobs)
	w.report.Conflicts = conflicts
	return nil
}
func (w *unifiedWorker) cachePolicy() (drive.ReclaimPolicy, error) {
	// The default is to keep everything. Only explicitly unpinned,
	// currently acknowledged, fully hydrated clean files are eligible.
	if e := w.protect(); e != nil {
		return drive.ReclaimPolicy{}, e
	}
	policy := drive.ReclaimPolicy{KeepIDs: map[string]bool{}}
	jobs, e := w.q.pending()
	if e != nil {
		return policy, e
	}
	copyIDs := map[string]bool{}
	for _, j := range jobs {
		if j.Intent.ConflictCopy != nil {
			copyIDs[j.Intent.ConflictCopy.ID] = true
		}
	}
	for id, n := range w.p.state.Applied.Nodes {
		if n.File.MimeType == drive.FolderMime {
			continue
		}
		policy.KeepIDs[id] = true
		current, ok := w.desired.Nodes[id]
		if !ok || w.p.protected[id] || copyIDs[id] || current.File.SHA256 != n.File.SHA256 || current.Parent != n.Parent || current.LocalName != n.LocalName {
			continue
		}
		full, e := projectionPath(w.p.fs.path, w.p.state.Applied, id)
		if e != nil {
			continue
		}
		info, e := w.p.inspect(full, n, true)
		if e != nil || info.partial {
			continue
		}
		path, e := windows.UTF16PtrFromString(full)
		if e != nil {
			continue
		}
		attrs, e := windows.GetFileAttributes(path)
		if e != nil || attrs&0x80000 != 0 || attrs&0x100000 == 0 {
			continue
		}
		delete(policy.KeepIDs, id)
		policy.Clean = append(policy.Clean, n.File)
	}
	return policy, nil
}
func (w *unifiedWorker) connect(ctx context.Context) error {
	a, e := w.c.AccountID(ctx)
	if e != nil {
		return e
	}
	if a != w.account {
		return errors.New("unified worker account mismatch")
	}
	return w.scope.Verify(ctx)
}
func (w *unifiedWorker) retainConflicts(ctx context.Context) error {
	jobs, e := w.q.pending()
	if e != nil {
		return e
	}
	for _, j := range jobs {
		if j.Intent.HoldReason != "conflict" {
			continue
		}
		id := j.Intent.Mutation.ID
		n, ok := w.desired.Nodes[id]
		if !ok || !eligibleProjection(n) || n.File.MimeType == drive.FolderMime || w.conflictCopies[id] == n.File.SHA256 {
			continue
		}
		f, e := w.p.openManaged(ctx, n.File, w.p.source)
		if e != nil {
			return e
		}
		f.Close()
		w.conflictCopies[id] = n.File.SHA256
	}
	return nil
}

// Each cycle serializes capture, writes, desired-index publication and
// local reconciliation. Never apply remote content before local capture
// and queue protection are established. Offline capture needs no network.
func (w *unifiedWorker) cycle(ctx context.Context, local, cloud, offline bool) (fatal, err error) {
	w.report.Cycles++
	w.p.fs.SetOffline(offline)
	if w.p.state.Incoming != nil {
		if e := w.p.recoverRefresh(ctx); e != nil {
			return e, nil
		}
		w.p.fs.provider.blockHydration.Store(false)
	}
	if w.p.state.Pending != nil {
		if e := w.p.finish(false); e != nil {
			return e, nil
		}
	}
	n := 0
	if local {
		var e error
		n, e = w.q.capture()
		w.report.Captured += n
		if e != nil {
			return e, nil
		}
	}
	if e := w.protect(); e != nil {
		return e, nil
	}
	if offline {
		pins, _ := w.syncPins(ctx, false)
		w.recordPins(pins)
		w.report.LastPhase = "offline"
		return nil, nil
	}
	if !cloud && n == 0 {
		pins, e := w.syncPins(ctx, true)
		w.recordPins(pins)
		if e != nil {
			return nil, e
		}
		w.report.LastPhase = "idle"
		return nil, nil
	}
	w.report.LastPhase = "working"
	if e := w.connect(ctx); e != nil {
		return nil, e
	}
	result, e := w.q.drain(ctx, w.scope)
	w.report.Applied += result.Applied
	if e != nil {
		return nil, e
	}
	if e = w.protect(); e != nil {
		return e, nil
	}
	next, _, e := drive.PollNamespace(ctx, w.c, w.desired, drive.DefaultNamespaceLimits())
	if e != nil {
		return nil, e
	}
	if e = drive.SaveNamespaceIndex(filepath.Join(w.dir, "desired.json"), w.account, next, drive.DefaultNamespaceLimits()); e != nil {
		return e, nil
	}
	w.desired = next
	w.report.Polls++
	w.p.source.allow(next)
	if e = w.retainConflicts(ctx); e != nil {
		return nil, e
	}
	projected, e := w.p.reconcile(next, false)
	if e != nil {
		return nil, e
	}
	w.report.Created += projected.Created
	w.report.Moved += projected.Moved
	refreshed, deferred, e := w.p.refreshIncoming(ctx, next)
	w.report.Refreshed += refreshed
	w.report.Deferred = projected.Deferred + projected.Unsupported + projected.Retained + deferred + result.Deferred
	w.report.CacheReclaimed = w.p.cacheReclaimed
	if e != nil {
		return nil, e
	}
	pins, pinErr := w.syncPins(ctx, true)
	w.recordPins(pins)
	if pinErr != nil {
		return nil, pinErr
	}
	w.report.LastPhase = "idle"
	return nil, nil
}
func (w *unifiedWorker) watchDirs(watch *fsnotify.Watcher, known map[string]bool) error {
	want := map[string]bool{w.p.fs.path: true}
	for id, n := range w.p.state.Applied.Nodes {
		if n.File.MimeType != drive.FolderMime {
			continue
		}
		full, e := projectionPath(w.p.fs.path, w.p.state.Applied, id)
		if e != nil {
			continue
		}
		if _, e = w.p.inspect(full, n, false); e == nil {
			want[full] = true
		}
	}
	for path := range known {
		if !want[path] {
			_ = watch.Remove(path)
			delete(known, path)
		}
	}
	for path := range want {
		if !known[path] {
			if e := watch.Add(path); e != nil {
				return e
			}
			known[path] = true
		}
	}
	return nil
}
func (w *unifiedWorker) run(ctx context.Context, pollPeriod time.Duration, offline func() bool, hook func() (bool, error)) error {
	watch, e := fsnotify.NewWatcher()
	if e != nil {
		return e
	}
	defer watch.Close()
	watched := map[string]bool{}
	if e = w.watchDirs(watch, watched); e != nil {
		return e
	}
	poll := time.NewTicker(pollPeriod)
	defer poll.Stop()
	recovery := time.NewTicker(5 * time.Minute)
	defer recovery.Stop()
	wake := time.NewTimer(0)
	defer wake.Stop()
	local, cloud := true, true
	reset := func(d time.Duration) {
		if !wake.Stop() {
			select {
			case <-wake.C:
			default:
			}
		}
		wake.Reset(d)
	}
	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-poll.C:
			cloud = true
			reset(0)
		case <-recovery.C:
			local = true
			cloud = true
			reset(0)
		case event, ok := <-watch.Events:
			if !ok {
				return errors.New("unified watcher closed")
			}
			if event.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename|fsnotify.Chmod) != 0 {
				local = true
				w.report.Events++
				reset(180 * time.Millisecond)
			}
		case _, ok := <-watch.Errors:
			if !ok {
				return errors.New("unified watcher error stream closed")
			}
			local = true
			reset(250 * time.Millisecond)
		case <-wake.C:
			wasOffline := offline()
			cycleCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			fatal, transient := w.cycle(cycleCtx, local, cloud, wasOffline)
			cancel()
			if fatal != nil {
				return fatal
			}
			local, cloud = false, false
			if transient != nil {
				w.report.Failures++
				w.report.LastPhase = "deferred"
				// Do not repeatedly hammer the API after an outage. A new local
				// event may still capture independently; the queued data is durable.
				cloud = true
				reset(backoff)
				backoff *= 2
				if backoff > time.Minute {
					backoff = time.Minute
				}
			} else {
				backoff = time.Second
			}
			if e = w.watchDirs(watch, watched); e != nil {
				return e
			}
			if hook != nil {
				done, e := hook()
				if e != nil {
					return e
				}
				if done {
					return nil
				}
			}
			if wasOffline != offline() {
				cloud = true
				reset(0)
			}
		}
	}
}
func createUnifiedFile(path string, body string) error {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = f.WriteString(body)
	if e == nil {
		e = f.Sync()
	}
	return errors.Join(e, f.Close())
}
func createUnifiedLarge(path string, size int64) (string, error) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return "", e
	}
	h := sha256.New()
	n, e := io.CopyN(io.MultiWriter(f, h), rand.Reader, size)
	if e == nil && n != size {
		e = io.ErrUnexpectedEOF
	}
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	return hex.EncodeToString(h.Sum(nil)), e
}
func (w *unifiedWorker) nodeByName(name string) (drive.NamespaceNode, bool) {
	for _, n := range w.p.state.Applied.Nodes {
		if n.Parent == w.p.state.Applied.RootID && n.LocalName == name {
			return n, true
		}
	}
	return drive.NamespaceNode{}, false
}
func RunUnified(ctx context.Context, c *drive.Client, s *auth.WindowsStore, dir string, test bool) (out UnifiedReport, err error) {
	lease, err := acquirePreview(dir)
	if err != nil {
		return
	}
	defer lease.Close()
	start := time.Now()
	w, err := openUnified(dir, c, s)
	if err != nil {
		return
	}
	defer func() {
		err = errors.Join(err, w.p.fs.Disconnect())
		w.report.ElapsedMillis = time.Since(start).Milliseconds()
		out = w.report
	}()
	if !test {
		err = w.run(ctx, 10*time.Second, func() bool { return false }, nil)
		if errors.Is(err, context.Canceled) {
			err = nil
		}
		return
	}
	// Reuse the existing Preview22 generated scope and its retained
	// conflict; never enroll a production root or reset its prior state.
	a, ok := w.nodeByName("a.txt")
	if !ok {
		return out, errors.New("queue fixture a missing")
	}
	b, ok := w.nodeByName("b.txt")
	if !ok {
		return out, errors.New("queue fixture b missing")
	}
	baseJobs, e := w.q.pending()
	if e != nil || len(baseJobs) != 1 || baseJobs[0].Intent.Mutation.ID != a.File.ID {
		return out, errors.New("existing fixture conflict required")
	}
	const smallName = "auto-small.txt"
	const largeName = "auto-large.bin"
	const smallBody = "unified watcher offline save"
	const remoteBody = "unified independent incoming content"
	const bigSize int64 = 6*1024*1024 + 123
	var largeHash string
	offline := true
	phase := 0
	initialFetches := w.p.fs.Fetches()
	hook := func() (bool, error) {
		switch phase {
		case 0:
			if w.report.Cycles != 1 || w.report.Pending != 1 || w.report.Polls != 0 {
				return false, errors.New("offline worker startup not verified")
			}
			if e := createUnifiedFile(filepath.Join(w.p.fs.path, smallName), smallBody); e != nil {
				return false, e
			}
			var e error
			largeHash, e = createUnifiedLarge(filepath.Join(w.p.fs.path, largeName), bigSize)
			if e != nil {
				return false, e
			}
			phase = 1
		case 1:
			if w.report.Pending < 3 {
				return false, nil
			}
			jobs, e := w.q.pending()
			if e != nil {
				return false, e
			}
			matched := 0
			for _, j := range jobs {
				switch j.Intent.Mutation.Name {
				case smallName:
					if string(j.Intent.Data) == smallBody && j.Intent.Mutation.ID == "" {
						matched++
					}
				case largeName:
					if j.Intent.Mutation.Size == bigSize && j.Intent.Mutation.SHA256 == largeHash && j.Intent.Mutation.ID == "" {
						matched++
					}
				}
			}
			if matched != 2 || w.report.Events == 0 || w.report.Polls != 0 {
				return false, errors.New("watcher did not persist both offline snapshots")
			}
			w.report.WatchCaptured = true
			// Independent writer, only an already-generated fixture ID.
			payload := []byte(remoteBody)
			if e = w.connect(ctx); e != nil {
				return false, e
			}
			_, e = w.scope.Apply(ctx, drive.NamespaceMutation{Kind: "update", ID: b.File.ID, Parent: b.Parent, Name: b.File.Name, Before: b, Size: int64(len(payload)), SHA256: namespaceHash(remoteBody)}, payload)
			if e != nil {
				return false, e
			}
			offline = false
			phase = 2
		case 2:
			small, ok := w.nodeByName(smallName)
			if !ok || small.File.SHA256 != namespaceHash(smallBody) {
				return false, nil
			}
			big, ok := w.nodeByName(largeName)
			if !ok || big.File.SHA256 != largeHash {
				return false, nil
			}
			incoming, ok := w.nodeByName("b.txt")
			if !ok || incoming.File.SHA256 != namespaceHash(remoteBody) {
				return false, nil
			}
			untouched, ok := w.nodeByName("resumable-fixture.bin")
			if !ok {
				return false, nil
			}
			if w.report.Pending != 1 || w.report.Conflicts != 1 || w.conflictCopies[a.File.ID] == "" {
				return false, nil
			}
			full, e := projectionPath(w.p.fs.path, w.p.state.Applied, untouched.File.ID)
			if e != nil {
				return false, e
			}
			info, e := w.p.inspect(full, untouched, true)
			if e != nil || !info.partial || info.onDisk != 0 || w.p.fs.Fetches() != initialFetches {
				return false, errors.New("unopened transfer was prefetched")
			}
			w.report.NoPrefetch = true
			w.report.LargeCreated = true
			w.report.LargeBytes = bigSize
			w.report.RemoteRefresh = true
			// Verify both sides of the unresolved conflict without network.
			w.p.fs.SetOffline(true)
			offline = true
			for name, want := range map[string]string{"a.txt": "conflicting local snapshot", "b.txt": remoteBody, smallName: smallBody} {
				data, e := os.ReadFile(filepath.Join(w.p.fs.path, name))
				if e != nil || string(data) != want {
					return false, errors.Join(e, errors.New("unified offline file mismatch"))
				}
			}
			data, e := os.ReadFile(filepath.Join(w.p.fs.path, largeName))
			if e != nil || int64(len(data)) != bigSize || namespaceHash(string(data)) != largeHash {
				return false, errors.New("large acknowledged content mismatch")
			}
			remoteFile, meta, e := w.p.fs.provider.cache.OpenCached(ctx, a.File.ID)
			if e != nil {
				return false, e
			}
			body, e := io.ReadAll(remoteFile)
			remoteFile.Close()
			if e != nil || string(body) != "different remote snapshot" || meta.SHA256 != w.conflictCopies[a.File.ID] {
				return false, errors.New("remote conflict copy missing")
			}
			w.report.ConflictRetained = true
			w.report.OfflineRead = true
			phase = 3
		case 3:
			if w.report.Pending != 1 || w.report.Conflicts != 1 {
				return false, errors.New("unified echo or conflict loss")
			}
			id, e := rootIdentity(w.p.fs.path)
			if e != nil || id != w.report.RootID {
				return false, errors.New("unified root changed")
			}
			w.report.NoEcho = true
			w.report.SameRoot = true
			return true, nil
		}
		return false, nil
	}
	err = w.run(ctx, 2*time.Second, func() bool { return offline }, hook)
	if err == nil && (!w.report.WatchCaptured || !w.report.LargeCreated || !w.report.RemoteRefresh || !w.report.NoEcho) {
		return out, fmt.Errorf("unified verification incomplete: %s", strings.TrimSpace(w.report.LastPhase))
	}
	return
}
