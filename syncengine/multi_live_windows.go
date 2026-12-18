//go:build windows

package syncengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
	"hnd/clouddrive/monitor"
)

type MultiReport struct {
	CloudFolder, LocalFixture                                                     string
	Files, Directories, Uploaded, Downloaded, Conflicts                           int
	InitialBytes, SeedMillis, CaptureMillis, SyncMillis                           int64
	OfflineQueue, Reopened, ConflictIsolated, NoEcho, QuotaProtected, CacheReused bool
	InitialCache, FinalCache                                                      drive.CacheStats
}

var errMultiOffline = errors.New("multi fixture remote offline")

type multiGate struct {
	*drive.MultiFixture
	offline bool
}

func (g *multiGate) Metadata(ctx context.Context, id string) (drive.File, error) {
	if g.offline {
		return drive.File{}, errMultiOffline
	}
	return g.MultiFixture.Metadata(ctx, id)
}
func (g *multiGate) Changes(ctx context.Context, c string) (drive.ChangePage, error) {
	if g.offline {
		return drive.ChangePage{}, errMultiOffline
	}
	return g.MultiFixture.Changes(ctx, c)
}
func (g *multiGate) Download(ctx context.Context, f drive.File) (io.ReadCloser, error) {
	if g.offline {
		return nil, errMultiOffline
	}
	return g.MultiFixture.Download(ctx, f)
}
func (g *multiGate) Update(ctx context.Context, id, v, h string, n int64, r io.Reader) (drive.File, error) {
	if g.offline {
		return drive.File{}, errMultiOffline
	}
	return g.MultiFixture.Update(ctx, id, v, h, n, r)
}

// Explicit route table: nested path keys never become unvalidated Windows
// paths inside the existing regular-file replacement adapter.
type routedLocal struct{ routes map[string]*PreviewLocal }

func (l *routedLocal) Apply(ctx context.Context, name, expected, next string, src io.Reader) error {
	if !validTrackedPath(name) {
		return errors.New("unsafe routed path")
	}
	adapter, ok := l.routes[path.Dir(name)]
	if !ok {
		return errors.New("outside routed fixture")
	}
	return adapter.Apply(ctx, path.Base(name), expected, next, src)
}

type multiFile struct {
	key, local string
	file       drive.File
}

func multiDigest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func CheckMulti(ctx context.Context, c *drive.Client) (out MultiReport, err error) {
	cursor, err := c.StartToken(ctx)
	if err != nil {
		return out, err
	}
	remote, folder, plan, err := drive.CreateMultiFixture(ctx, c)
	out.CloudFolder = folder.Name
	if err != nil {
		return out, err
	}
	dir, err := os.MkdirTemp("", "hnd-multi-sync-")
	if err != nil {
		return out, err
	}
	out.LocalFixture = dir
	root := filepath.Join(dir, "workspace")
	if err = os.Mkdir(root, 0700); err != nil {
		return out, err
	}
	cacheDir := filepath.Join(dir, "cache")
	const budget = 8 << 20
	cache, err := drive.OpenManagedCache(cacheDir, budget, 2)
	if err != nil {
		return out, err
	}
	files := make([]multiFile, 0, 4)
	dirs := map[string]string{".": root}
	tracks := map[string][]monitor.Track{}
	initial := State{Cursor: cursor, Files: map[string]Entry{}}
	for _, v := range plan.Entries {
		key := strings.Join(v.Path, "/")
		if !validTrackedPath(key) {
			return out, errors.New("invalid planned path")
		}
		local := filepath.Join(append([]string{root}, v.Path...)...)
		if v.Directory {
			if err = os.Mkdir(local, 0700); err != nil {
				return out, err
			}
			dirs[key] = local
			out.Directories++
			continue
		}
		if v.File.Size == nil {
			return out, errors.New("missing fixture size")
		}
		out.InitialBytes += *v.File.Size
		files = append(files, multiFile{key, local, v.File})
		initial.Files[key] = Entry{ID: v.File.ID, Version: v.File.Version, SHA256: v.File.SHA256}
		parent := path.Dir(key)
		tracks[parent] = append(tracks[parent], monitor.Track{Name: path.Base(key), BaseVersion: v.File.Version, BaselineSHA256: v.File.SHA256})
	}
	out.Files = len(files)
	if out.Files != 4 || out.Directories != 1 {
		return out, errors.New("unexpected fixture tree")
	}
	// Fetch multiple independent payloads while enforcing the shared cache gate.
	start := time.Now()
	var wg sync.WaitGroup
	results := make(chan error, len(files))
	for _, v := range files {
		v := v
		wg.Add(1)
		go func() {
			defer wg.Done()
			src, e := cache.Open(ctx, v.file, remote)
			if e != nil {
				results <- e
				return
			}
			defer src.Close()
			f, e := os.OpenFile(v.local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				results <- e
				return
			}
			hash := sha256.New()
			n, e := io.Copy(io.MultiWriter(f, hash), src)
			if e == nil && (n != *v.file.Size || hex.EncodeToString(hash.Sum(nil)) != v.file.SHA256) {
				e = errors.New("seed checksum mismatch")
			}
			if e == nil {
				e = f.Sync()
			}
			results <- errors.Join(e, f.Close())
		}()
	}
	wg.Wait()
	for range files {
		if e := <-results; e != nil {
			return out, e
		}
	}
	out.SeedMillis = time.Since(start).Milliseconds()
	out.InitialCache = cache.Stats()
	if out.InitialCache.StoredBytes != out.InitialBytes || out.InitialCache.Downloads != 4 || out.InitialCache.Peak > 2 || out.InitialCache.Active != 0 || out.InitialCache.ReservedBytes != 0 {
		return out, errors.New("cache admission/concurrency accounting mismatch")
	}
	// Reopen on disk, then read all snapshots without a network source.
	cache, err = drive.OpenManagedCache(cacheDir, budget, 2)
	if err != nil {
		return out, err
	}
	for _, v := range files {
		f, e := cache.Open(ctx, v.file, nil)
		if e != nil {
			return out, e
		}
		f.Close()
	}
	if cache.Stats().Downloads != 0 || cache.Stats().Reuses != 4 {
		return out, errors.New("offline reuse not verified")
	}
	out.CacheReused = true
	// A separate bounded cache at exactly its existing byte count must defer
	// an additional payload without mutating any existing snapshot.
	restricted, err := drive.OpenManagedCache(cacheDir, out.InitialBytes, 2)
	if err != nil {
		return out, err
	}
	// The budget test uses a synthetic, unavailable ID and a known nonzero
	// length. Admission rejects it before the scoped remote sees any request.
	sample := files[0].file
	sample.ID = "budget_test_only"
	sample.Version = "1"
	if f, e := restricted.Open(ctx, sample, remote); !errors.Is(e, drive.ErrCacheBudget) {
		if f != nil {
			f.Close()
		}
		return out, errors.New("cache limit did not protect existing bytes")
	}
	if restricted.Stats().StoredBytes != out.InitialBytes || restricted.Stats().Downloads != 0 {
		return out, errors.New("budget admission changed cache")
	}
	out.QuotaProtected = true
	restricted = nil
	q, err := journal.Open(filepath.Join(dir, "queue"))
	if err != nil {
		return out, err
	}
	local := &routedLocal{routes: map[string]*PreviewLocal{}}
	for parent, folder := range dirs {
		tag := sha256.Sum256([]byte(parent))
		a, e := NewPreviewLocal(folder, filepath.Join(dir, "recovery", hex.EncodeToString(tag[:])))
		if e != nil {
			return out, e
		}
		local.routes[parent] = a
	}
	gate := &multiGate{MultiFixture: remote, offline: true}
	statePath := filepath.Join(dir, "state.json")
	engine, err := Open(statePath, initial, q, cache, gate, local)
	if err != nil {
		return out, err
	}
	// Choose two files in distinct directories for independent uploads. One
	// root file conflicts and another receives a remote-only change.
	sort.Slice(files, func(i, j int) bool { return files[i].key < files[j].key })
	var direct []multiFile
	var nested multiFile
	for _, v := range files {
		if path.Dir(v.key) == "." {
			direct = append(direct, v)
		} else {
			nested = v
		}
	}
	if len(direct) != 3 || nested.key == "" {
		return out, errors.New("expected two fixture directories")
	}
	upload := map[string]string{direct[0].key: "HND root offline edit\n", nested.key: "HND nested offline edit\n"}
	conflict := direct[1]
	inbound := direct[2]
	dirty := "HND unsynced competing local content\n"
	incoming := "HND competing cloud content\n"
	cloudOnly := "HND remote-only change\n"
	edits := map[string]string{direct[0].key: upload[direct[0].key], nested.key: upload[nested.key], conflict.key: dirty}
	watchCtx, cancel := context.WithCancel(ctx)
	jobs := make(chan journal.Job, 16)
	watchErrors := make(chan error, 16)
	dones := []chan error{}
	stopped := false
	stop := func() error {
		if stopped {
			return nil
		}
		stopped = true
		cancel()
		var e error
		for _, done := range dones {
			select {
			case v := <-done:
				e = errors.Join(e, v)
			case <-time.After(5 * time.Second):
				e = errors.Join(e, errors.New("directory watcher shutdown timeout"))
			}
		}
		return e
	}
	defer func() { err = errors.Join(err, stop()) }()
	for parent, list := range tracks {
		parent := parent
		m, e := monitor.New(dirs[parent], q, list)
		if e != nil {
			return out, e
		}
		m.StageFile = func(name string, reader io.ReadSeeker) (journal.Job, bool, error) {
			key := path.Join(parent, name)
			return engine.Stage(key, reader)
		}
		m.OnStage = func(j journal.Job) {
			select {
			case jobs <- j:
			case <-watchCtx.Done():
			}
		}
		m.OnError = func(e error) {
			select {
			case watchErrors <- e:
			default:
			}
		}
		done := make(chan error, 1)
		dones = append(dones, done)
		go func() { done <- m.Run(watchCtx) }()
	}
	start = time.Now()
	for _, v := range files {
		content, ok := edits[v.key]
		if !ok {
			continue
		}
		for i := 0; i < 25; i++ {
			err = os.WriteFile(v.local, []byte(content), 0600)
			if err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return out, ctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
		}
		if err != nil {
			return out, err
		}
	}
	staged := map[string]bool{}
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	for len(staged) < len(edits) {
		select {
		case j := <-jobs:
			want, ok := edits[j.Path]
			if !ok || j.SHA256 != multiDigest(want) {
				return out, errors.New("unexpected multi-file journal stage")
			}
			staged[j.Path] = true
		case e := <-watchErrors:
			return out, e
		case <-timer.C:
			return out, errors.New("multi-file stage timeout")
		case <-ctx.Done():
			return out, ctx.Err()
		}
	}
	out.CaptureMillis = time.Since(start).Milliseconds()
	if err = engine.Cycle(ctx); !errors.Is(err, errMultiOffline) {
		return out, errors.New("offline gate not exercised")
	}
	pending, err := q.Pending()
	if err != nil || len(pending) != 3 {
		return out, errors.New("offline multi-file snapshots lost")
	}
	out.OfflineQueue = true
	if err = stop(); err != nil {
		return out, err
	}
	q, err = journal.Open(filepath.Join(dir, "queue"))
	if err != nil {
		return out, err
	}
	engine, err = Open(statePath, State{}, q, cache, gate, local)
	if err != nil {
		return out, err
	}
	if len(engine.Snapshot().Files) != 4 {
		return out, errors.New("nested state reopen failed")
	}
	out.Reopened = true
	if _, err = remote.WriteFixture(ctx, conflict.file.ID, conflict.file.SHA256, incoming); err != nil {
		return out, err
	}
	if _, err = remote.WriteFixture(ctx, inbound.file.ID, inbound.file.SHA256, cloudOnly); err != nil {
		return out, err
	}
	gate.offline = false
	start = time.Now()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err = engine.Cycle(ctx); err != nil {
			return out, err
		}
		s := engine.Snapshot()
		ready := s.Files[conflict.key].IncomingVersion != "" && s.Files[inbound.key].SHA256 == multiDigest(cloudOnly)
		for k, v := range upload {
			ready = ready && s.Files[k].SHA256 == multiDigest(v) && s.Files[k].Conflict == ""
		}
		if ready {
			break
		}
		if time.Now().After(deadline) {
			return out, fmt.Errorf("multi-file sync verification timeout")
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	out.SyncMillis = time.Since(start).Milliseconds()
	for _, v := range files {
		body, e := os.ReadFile(v.local)
		if e != nil {
			return out, e
		}
		want := ""
		if content, ok := upload[v.key]; ok {
			f, e := remote.Metadata(ctx, v.file.ID)
			if e != nil || f.SHA256 != multiDigest(content) {
				return out, errors.New("independent upload not verified")
			}
			want = content
			out.Uploaded++
		} else if v.key == conflict.key {
			want = dirty
			out.Conflicts++
		} else {
			want = cloudOnly
			out.Downloaded++
		}
		if string(body) != want {
			return out, errors.New("local content mismatch")
		}
		if v.key != conflict.key {
			if _, changed, e := engine.Stage(v.key, strings.NewReader(want)); e != nil || changed {
				return out, errors.New("unexpected repeated upload")
			}
		}
	}
	pending, err = q.Pending()
	if err != nil || len(pending) != 1 || pending[0].Path != conflict.key || pending[0].SHA256 != multiDigest(dirty) {
		return out, errors.New("conflict snapshot not preserved")
	}
	remoteCopy, _, err := cache.OpenCached(ctx, conflict.file.ID)
	if err != nil {
		return out, err
	}
	b, err := io.ReadAll(remoteCopy)
	remoteCopy.Close()
	if err != nil || string(b) != incoming {
		return out, errors.New("incoming conflict copy lost")
	}
	out.ConflictIsolated = true
	out.NoEcho = true
	out.FinalCache = cache.Stats()
	return out, nil
}
