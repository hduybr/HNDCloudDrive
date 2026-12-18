//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

// Account/parent/identity checks are only on cache misses. The network
// source never receives a request for any ID outside the sealed fixture.
// Cache.Open verifies the exact expected bytes, not merely the filename.
type nativeHydrationSource struct {
	client *drive.Client
	store  *auth.WindowsStore
	scope  *drive.FixtureRemote
}

func (s nativeHydrationSource) Download(ctx context.Context, f drive.File) (io.ReadCloser, error) {
	if e := workerAccount(ctx, s.client, s.store); e != nil {
		return nil, e
	}
	if e := s.scope.VerifyRoot(ctx); e != nil {
		return nil, e
	}
	latest, e := s.scope.Metadata(ctx, f.ID)
	if e != nil {
		return nil, e
	}
	if latest.ID != f.ID || latest.Name != f.Name || latest.SHA256 != f.SHA256 || latest.Size == nil || f.Size == nil || *latest.Size != *f.Size {
		return nil, errors.New("native hydration version changed; wait for sync")
	}
	return s.scope.Download(ctx, latest)
}

type NativeTrayReport struct {
	Tray                                                                          TrayReport
	Workspace                                                                     string
	RootID                                                                        uint64
	ReconnectMillis, FirstReadMillis                                              int64
	Reconnected, OnlineHydration, CacheReuse, ConflictPreserved, SameRoot, NoEcho bool
}

func RunNativeTray(ctx context.Context, c *drive.Client, s *auth.WindowsStore, dir, config string, test bool) (out NativeTrayReport, err error) {
	lease, err := acquirePreview(dir)
	if err != nil {
		return
	}
	defer lease.Close()
	record, err := loadNativeRecord(dir, s)
	if err != nil {
		return
	}
	scoped, err := drive.RestoreFixture(c, record.record.Enrollment.Scope)
	if err != nil {
		return
	}
	cache, err := drive.OpenManagedCache(filepath.Join(dir, "snapshots"), 128<<20, 2)
	if err != nil {
		return
	}
	root := filepath.Join(dir, nativePersistName)
	provider := &treeProvider{byID: map[string]drive.File{}, cache: cache, source: nativeHydrationSource{c, s, scoped}, blocked: map[string]bool{}}
	for id, meta := range record.record.Current {
		provider.byID[id] = meta
	}
	fs := &TreeRoot{path: root, provider: provider, registered: true}
	p, err := newPersistentNative(dir, record, c, scoped, s, cache, fs, false)
	if err != nil {
		return
	}
	start := time.Now()
	provider.blockHydration.Store(true)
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
	provider.blockHydration.Store(false)
	out.Workspace = root
	out.RootID = record.record.RootID
	out.Reconnected = true
	out.ReconnectMillis = time.Since(start).Milliseconds()
	// Native roots are reparse points; validate their registered identity
	// instead of applying the regular-file preview's privateDir predicate.
	validate := func() error {
		id, e := rootIdentity(root)
		if e != nil {
			return e
		}
		if id != record.record.RootID {
			return errors.New("native root replaced")
		}
		return nil
	}
	check := func(ctx context.Context) (bool, error) {
		// Existing Build17 fixture is already known to contain a deliberate
		// conflict. Do not fabricate new user saves or resolve it automatically.
		if e := p.w.summary(); e != nil {
			return false, e
		}
		if p.w.report.Pending != 1 || p.w.report.Conflicts != 1 {
			return false, errors.New("expected retained fixture conflict")
		}
		if e := p.read(p.upload, namespaceHash(persistLocalEdit)); e != nil {
			return false, e
		}
		if e := p.read(p.inbound, namespaceHash(persistCloudEdit)); e != nil {
			return false, e
		}
		if e := p.read(p.conflict, namespaceHash(persistDirtyEdit)); e != nil {
			return false, e
		}
		f, _, e := cache.OpenCached(ctx, p.n.entries[p.conflict].ID)
		if e != nil {
			return false, e
		}
		b, e := io.ReadAll(f)
		f.Close()
		if e != nil || string(b) != persistCompeting {
			return false, errors.New("conflicting remote snapshot not retained")
		}
		out.ConflictPreserved = true
		info, e := p.n.inspect(p.untouched)
		if e != nil {
			return false, e
		}
		if info.dirty {
			return false, errors.New("unopened fixture changed")
		}
		meta := record.record.Current[p.n.entries[p.untouched].ID]
		before := cache.Stats()
		start := time.Now()
		if e = p.read(p.untouched, meta.SHA256); e != nil {
			return false, e
		}
		out.FirstReadMillis = time.Since(start).Milliseconds()
		after := cache.Stats()
		out.OnlineHydration = info.partial && after.Downloads == before.Downloads+1
		if info.partial && !out.OnlineHydration && after.Reuses == before.Reuses {
			return false, errors.New("on-demand read did not use cache or network")
		}
		// Repeat via the immutable cache directly with no source.
		cached, e := cache.Open(ctx, meta, nil)
		if e != nil {
			return false, e
		}
		cached.Close()
		out.CacheReuse = cache.Stats().Downloads == after.Downloads
		for _, key := range p.w.keys {
			if e = p.n.capture(key); e != nil {
				return false, e
			}
		}
		if e = p.w.summary(); e != nil {
			return false, e
		}
		out.NoEcho = p.w.report.Pending == 1 && p.w.report.Conflicts == 1
		out.SameRoot = validate() == nil
		if !out.CacheReuse || !out.NoEcho || !out.SameRoot {
			return false, errors.New("native tray verification failed")
		}
		return true, nil
	}
	out.Tray, err = runTray(ctx, p.w, config, test, "--worker-native-tray", "HNDCloudDriveNativePreview", validate, check)
	return out, err
}
