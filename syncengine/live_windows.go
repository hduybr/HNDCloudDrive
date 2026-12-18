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
	"path/filepath"
	"strings"
	"time"

	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
	"hnd/clouddrive/monitor"
)

type LiveReport struct {
	CloudFixture, LocalFixture                                                   string
	AutoStage, OfflineQueue, Restart, Upload, Download, NoEcho, ConflictRetained bool
	Large                                                                        drive.LargeCheck
}

var errFixtureOffline = errors.New("synthetic remote offline")

type gatedRemote struct {
	*drive.IsolatedRemote
	offline bool // only accessed by the single test cycle owner
}

func (r *gatedRemote) Metadata(ctx context.Context, id string) (drive.File, error) {
	if r.offline {
		return drive.File{}, errFixtureOffline
	}
	return r.IsolatedRemote.Metadata(ctx, id)
}
func (r *gatedRemote) Changes(ctx context.Context, t string) (drive.ChangePage, error) {
	if r.offline {
		return drive.ChangePage{}, errFixtureOffline
	}
	return r.IsolatedRemote.Changes(ctx, t)
}
func (r *gatedRemote) Download(ctx context.Context, f drive.File) (io.ReadCloser, error) {
	if r.offline {
		return nil, errFixtureOffline
	}
	return r.IsolatedRemote.Download(ctx, f)
}
func (r *gatedRemote) Update(ctx context.Context, id, v, h string, n int64, b io.Reader) (drive.File, error) {
	if r.offline {
		return drive.File{}, errFixtureOffline
	}
	return r.IsolatedRemote.Update(ctx, id, v, h, n, b)
}

func liveHash(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func CheckLive(ctx context.Context, client *drive.Client) (out LiveReport, err error) {
	cursor, err := client.StartToken(ctx)
	if err != nil {
		return out, err
	}
	remote, initial, err := drive.CreateIsolatedRemote(ctx, client)
	if err != nil {
		return out, err
	}
	out.CloudFixture = initial.Name
	dir, err := os.MkdirTemp("", "hnd-live-sync-")
	if err != nil {
		return out, err
	}
	out.LocalFixture = dir
	root := filepath.Join(dir, "workspace")
	if err = os.Mkdir(root, 0700); err != nil {
		return out, err
	}
	name := "test.txt"
	path := filepath.Join(root, name)
	cache, err := drive.OpenCache(filepath.Join(dir, "cache"))
	if err != nil {
		return out, err
	}
	f, err := cache.Open(ctx, initial, remote)
	if err != nil {
		return out, err
	}
	seed, err := io.ReadAll(f)
	f.Close()
	if err != nil || string(seed) != drive.IsolatedBaseline {
		return out, errors.New("fixture seed mismatch")
	}
	if err = os.WriteFile(path, seed, 0600); err != nil {
		return out, err
	}
	q, err := journal.Open(filepath.Join(dir, "queue"))
	if err != nil {
		return out, err
	}
	local, err := NewPreviewLocal(root, filepath.Join(dir, "recovery"))
	if err != nil {
		return out, err
	}
	gate := &gatedRemote{IsolatedRemote: remote, offline: true}
	statePath := filepath.Join(dir, "state.json")
	eng, err := Open(statePath, State{Cursor: cursor, Files: map[string]Entry{name: {ID: initial.ID, Version: initial.Version, SHA256: initial.SHA256}}}, q, cache, gate, local)
	if err != nil {
		return out, err
	}
	// Stage using the actual filesystem watcher, then stop it before reopening
	// the engine to simulate process recovery. No real network interface changes.
	watch, err := monitor.New(root, q, []monitor.Track{{Name: name, BaseVersion: initial.Version, BaselineSHA256: initial.SHA256}})
	if err != nil {
		return out, err
	}
	watchCtx, cancel := context.WithCancel(ctx)
	jobs := make(chan journal.Job, 4)
	watch.StageFile = eng.Stage
	watch.OnStage = func(j journal.Job) {
		select {
		case jobs <- j:
		default:
		}
	}
	done := make(chan error, 1)
	go func() { done <- watch.Run(watchCtx) }()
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
			return errors.New("watch shutdown timeout")
		}
	}
	defer func() { err = errors.Join(err, stop()) }()
	localEdit := "HND saved offline via NTFS\n"
	// Startup scan can briefly deny writes. Retry only the fixture write.
	for i := 0; i < 25; i++ {
		err = os.WriteFile(path, []byte(localEdit), 0600)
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
		if j.SHA256 != liveHash(localEdit) {
			return out, errors.New("automatic stage mismatch")
		}
	case <-ctx.Done():
		return out, ctx.Err()
	case <-time.After(10 * time.Second):
		return out, errors.New("watcher did not stage")
	}
	out.AutoStage = true
	if err = eng.Cycle(ctx); !errors.Is(err, errFixtureOffline) {
		return out, errors.New("offline gate did not block network")
	}
	pending, err := q.Pending()
	if err != nil || len(pending) != 1 {
		return out, errors.New("offline snapshot not durable")
	}
	out.OfflineQueue = true
	if err = stop(); err != nil {
		return out, err
	}
	q, err = journal.Open(filepath.Join(dir, "queue"))
	if err != nil {
		return out, err
	}
	eng, err = Open(statePath, State{}, q, cache, gate, local)
	if err != nil {
		return out, err
	}
	out.Restart = true
	gate.offline = false
	if err = eng.Cycle(ctx); err != nil {
		return out, err
	}
	current, err := remote.Metadata(ctx, initial.ID)
	if err != nil || current.SHA256 != liveHash(localEdit) {
		return out, errors.New("reconnected upload content mismatch")
	}
	pending, err = q.Pending()
	if err != nil || len(pending) != 0 {
		return out, errors.New("verified upload not acknowledged")
	}
	out.Upload = true
	other := "HND independent cloud edit\n"
	_, err = remote.WriteFixture(ctx, liveHash(localEdit), other)
	if err != nil {
		return out, err
	}
	// Feed visibility can lag briefly. Retry bounded only in this test harness.
	poll := func(check func() bool) error {
		end := time.Now().Add(20 * time.Second)
		for {
			if e := eng.Cycle(ctx); e != nil {
				return e
			}
			if check() {
				return nil
			}
			if time.Now().After(end) {
				return errors.New("change feed visibility timeout")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	if err = poll(func() bool { return strings.EqualFold(eng.Snapshot().Files[name].SHA256, liveHash(other)) }); err != nil {
		return out, err
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != other {
		return out, errors.New("remote update not applied to NTFS")
	}
	out.Download = true
	if _, staged, e := eng.Stage(name, strings.NewReader(other)); e != nil || staged {
		return out, errors.New("download echoed to upload queue")
	}
	out.NoEcho = true
	// Two independent saves from the same version: first queue a local edit,
	// then update the isolated remote. The local and cached versions must survive.
	localConflict := "HND local conflict\n"
	remoteConflict := "HND remote conflict\n"
	if err = os.WriteFile(path, []byte(localConflict), 0600); err != nil {
		return out, err
	}
	if _, staged, e := eng.Stage(name, strings.NewReader(localConflict)); e != nil || !staged {
		return out, errors.New("conflict snapshot not staged")
	}
	_, err = remote.WriteFixture(ctx, liveHash(other), remoteConflict)
	if err != nil {
		return out, err
	}
	if err = poll(func() bool { return eng.Snapshot().Files[name].IncomingVersion != "" }); err != nil {
		return out, err
	}
	b, err = os.ReadFile(path)
	if err != nil || string(b) != localConflict {
		return out, errors.New("local conflict lost")
	}
	pending, err = q.Pending()
	if err != nil || len(pending) != 1 || pending[0].SHA256 != liveHash(localConflict) {
		return out, errors.New("conflict journal lost")
	}
	f, _, err = cache.OpenCached(ctx, initial.ID)
	if err != nil {
		return out, err
	}
	b, err = io.ReadAll(f)
	f.Close()
	if err != nil || string(b) != remoteConflict {
		return out, errors.New("remote conflict cache lost")
	}
	out.ConflictRetained = true
	// Preserve the cloud conflict fixture unchanged: large-file experiment uses
	// a separate newly generated file, never the file whose conflict was retained.
	largeRemote, largeFile, err := drive.CreateIsolatedRemote(ctx, client)
	if err != nil {
		return out, err
	}
	fmt.Printf("Large isolated fixture: %s\n", largeFile.Name)
	out.Large, err = largeRemote.CheckLarge(ctx)
	return out, err
}
