//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
	"hnd/clouddrive/monitor"
	"hnd/clouddrive/syncengine"
)

type NativeNamespaceReport struct {
	Namespace                                                                                                     drive.NamespaceReport
	LocalFixture                                                                                                  string
	NativeHydration, AutomaticStage, OfflineQueue, Reopen, NativeUpload, NoEcho, IncomingRetained, LocalPreserved bool
	StageMillis, UploadMillis                                                                                     int64
}

func namespaceHash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

var errNativeOffline = errors.New("isolated native remote offline")

type nativeGate struct {
	*drive.IsolatedRemote
	offline bool
}

func (r *nativeGate) Metadata(c context.Context, id string) (drive.File, error) {
	if r.offline {
		return drive.File{}, errNativeOffline
	}
	return r.IsolatedRemote.Metadata(c, id)
}
func (r *nativeGate) Changes(c context.Context, t string) (drive.ChangePage, error) {
	if r.offline {
		return drive.ChangePage{}, errNativeOffline
	}
	return r.IsolatedRemote.Changes(c, t)
}
func (r *nativeGate) Download(c context.Context, f drive.File) (io.ReadCloser, error) {
	if r.offline {
		return nil, errNativeOffline
	}
	return r.IsolatedRemote.Download(c, f)
}
func (r *nativeGate) Update(c context.Context, id, v, h string, n int64, b io.Reader) (drive.File, error) {
	if r.offline {
		return drive.File{}, errNativeOffline
	}
	return r.IsolatedRemote.Update(c, id, v, h, n, b)
}

// The native root is not the regular-file replacement adapter. Until its
// incoming replacement protocol is verified, preserve the local file and
// cache every changed remote version as a recoverable conflict.
type nativeRetain struct{}

func (nativeRetain) Apply(context.Context, string, string, string, io.Reader) error {
	return syncengine.ErrLocalChanged
}

func CheckLiveNamespace(ctx context.Context, client *drive.Client) (out NativeNamespaceReport, err error) {
	dir, err := os.MkdirTemp("", "hnd-namespace-live-")
	if err != nil {
		return out, err
	}
	out.LocalFixture = dir
	cursor, err := client.StartToken(ctx)
	if err != nil {
		return out, err
	}
	namespace, folder, remote, initial, err := client.CheckNamespace(ctx, dir)
	out.Namespace = namespace
	if err != nil {
		return out, err
	}
	plan, err := drive.PlanPreviewTree(ctx, client, folder.ID)
	if err != nil {
		return out, err
	}
	if len(plan.Entries) != 2 || plan.Unsupported != 0 {
		return out, errors.New("unexpected isolated namespace plan")
	}
	var file drive.TreeEntry
	for _, e := range plan.Entries {
		if !e.Directory {
			file = e
		}
	}
	if len(file.Path) != 2 || file.File.ID != initial.ID || file.File.SHA256 != initial.SHA256 {
		return out, errors.New("moved fixture projection mismatch")
	}
	root := filepath.Join(dir, "workspace")
	if err = os.Mkdir(root, 0700); err != nil {
		return out, err
	}
	cache, err := drive.OpenCache(filepath.Join(dir, "cache"))
	if err != nil {
		return out, err
	}
	fs, err := RegisterPreviewTree(root, plan, cache, remote)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, fs.Close()) }()
	name := file.Path[len(file.Path)-1]
	parent := filepath.Join(root, file.Path[0])
	path := filepath.Join(parent, name)
	b, err := os.ReadFile(path)
	if err != nil || namespaceHash(string(b)) != initial.SHA256 || fs.Fetches() < 1 || fs.FetchError() != nil {
		return out, errors.Join(errors.New("native fixture hydration failed"), err, fs.FetchError())
	}
	out.NativeHydration = true
	// Keep the provider connected, but do not allow the old snapshot to be
	// fetched after editing. The hydrated fixture is never auto-dehydrated.
	fs.FenceHydration()
	gate := &nativeGate{IsolatedRemote: remote, offline: true}
	q, err := journal.Open(filepath.Join(dir, "queue"))
	if err != nil {
		return out, err
	}
	statePath := filepath.Join(dir, "state.json")
	engine, err := syncengine.Open(statePath, syncengine.State{Cursor: cursor, Files: map[string]syncengine.Entry{name: {ID: initial.ID, Version: file.File.Version, SHA256: initial.SHA256}}}, q, cache, gate, nativeRetain{})
	if err != nil {
		return out, err
	}
	watch, err := monitor.New(parent, q, []monitor.Track{{Name: name, BaseVersion: file.File.Version, BaselineSHA256: initial.SHA256}})
	if err != nil {
		return out, err
	}
	wctx, cancel := context.WithCancel(ctx)
	jobs := make(chan journal.Job, 4)
	watch.StageFile = engine.Stage
	watch.OnStage = func(j journal.Job) {
		select {
		case jobs <- j:
		default:
		}
	}
	done := make(chan error, 1)
	go func() { done <- watch.Run(wctx) }()
	stopped := false
	stop := func() error {
		if stopped {
			return nil
		}
		stopped = true
		cancel()
		select {
		case e := <-done:
			return e
		case <-time.After(5 * time.Second):
			return errors.New("native watcher shutdown timeout")
		}
	}
	defer func() { err = errors.Join(err, stop()) }()
	edit := "HND nested native local edit\n"
	start := time.Now()
	for i := 0; i < 25; i++ {
		err = os.WriteFile(path, []byte(edit), 0600)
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
	select {
	case j := <-jobs:
		if j.SHA256 != namespaceHash(edit) || j.Size != int64(len(edit)) {
			return out, errors.New("native journal digest mismatch")
		}
	case <-ctx.Done():
		return out, ctx.Err()
	case <-time.After(12 * time.Second):
		return out, errors.New("native watcher did not stage local edit")
	}
	out.StageMillis = time.Since(start).Milliseconds()
	out.AutomaticStage = true
	if err = engine.Cycle(ctx); !errors.Is(err, errNativeOffline) {
		return out, errors.New("native offline gate did not preserve job")
	}
	pending, err := q.Pending()
	if err != nil || len(pending) != 1 {
		return out, errors.New("native offline journal lost")
	}
	out.OfflineQueue = true
	if err = stop(); err != nil {
		return out, err
	}
	q, err = journal.Open(filepath.Join(dir, "queue"))
	if err != nil {
		return out, err
	}
	engine, err = syncengine.Open(statePath, syncengine.State{}, q, cache, gate, nativeRetain{})
	if err != nil {
		return out, err
	}
	out.Reopen = true
	gate.offline = false
	start = time.Now()
	if err = engine.Cycle(ctx); err != nil {
		return out, err
	}
	out.UploadMillis = time.Since(start).Milliseconds()
	current, err := remote.Metadata(ctx, initial.ID)
	if err != nil || current.SHA256 != namespaceHash(edit) {
		return out, errors.New("native upload not confirmed")
	}
	pending, err = q.Pending()
	if err != nil || len(pending) != 0 {
		return out, errors.New("native upload not durably acknowledged")
	}
	b, err = os.ReadFile(path)
	if err != nil || string(b) != edit {
		return out, errors.New("native local content changed")
	}
	out.NativeUpload = true
	if _, staged, e := engine.Stage(name, strings.NewReader(edit)); e != nil || staged {
		return out, errors.New("native repeated stage")
	}
	out.NoEcho = true
	// Safe inbound preview: another writer changes the cloud file while
	// our native replacement implementation is not enabled.
	incoming := "HND independent remote version\n"
	if _, err = remote.WriteFixture(ctx, namespaceHash(edit), incoming); err != nil {
		return out, err
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if err = engine.Cycle(ctx); err != nil {
			return out, err
		}
		s := engine.Snapshot().Files[name]
		if s.Conflict != "" && s.IncomingVersion != "" {
			break
		}
		if time.Now().After(deadline) {
			return out, errors.New("native incoming conflict not observed")
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	cached, _, err := cache.OpenCached(ctx, initial.ID)
	if err != nil {
		return out, err
	}
	b, err = io.ReadAll(cached)
	cached.Close()
	if err != nil || string(b) != incoming {
		return out, errors.New("incoming native version lost")
	}
	out.IncomingRetained = true
	b, err = os.ReadFile(path)
	if err != nil || string(b) != edit {
		return out, errors.New("native local version lost")
	}
	out.LocalPreserved = true
	return out, nil
}
