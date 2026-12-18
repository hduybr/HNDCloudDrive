//go:build windows

package syncengine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
	"hnd/clouddrive/monitor"
)

type safeRemote struct {
	mu sync.Mutex
	f  *fixture
}

func (r *safeRemote) Metadata(c context.Context, id string) (drive.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Metadata(c, id)
}
func (r *safeRemote) Changes(c context.Context, token string) (drive.ChangePage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Changes(c, token)
}
func (r *safeRemote) Download(c context.Context, f drive.File) (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Download(c, f)
}
func (r *safeRemote) Update(c context.Context, id, base, sha string, n int64, body io.Reader) (drive.File, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Update(c, id, base, sha, n, body)
}
func (r *safeRemote) setOffline(v bool) { r.mu.Lock(); defer r.mu.Unlock(); r.f.offline = v }
func (r *safeRemote) edit(id, v, body, token, next string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.f.files[id] = file(id, v, body)
	r.f.body[id] = body
	m := r.f.files[id]
	r.f.pages[token] = drive.ChangePage{Changes: []drive.Change{{FileID: id, File: &m}}, Start: next}
}
func (r *safeRemote) content(id string) string { r.mu.Lock(); defer r.mu.Unlock(); return r.f.body[id] }
func wait(t *testing.T, desc string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out: " + desc)
}

func TestWindowsWatcherTwoWayOfflineReconnect(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "report.txt")
	if err := os.WriteFile(path, []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	q, err := journal.Open(filepath.Join(dir, "queue"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := drive.OpenCache(filepath.Join(dir, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	local, err := NewPreviewLocal(root, filepath.Join(dir, "recovery"))
	if err != nil {
		t.Fatal(err)
	}
	r := &safeRemote{f: &fixture{files: map[string]drive.File{"A": file("A", "1", "base")}, body: map[string]string{"A": "base"}, pages: map[string]drive.ChangePage{}, offline: true}}
	statePath := filepath.Join(dir, "state.json")
	e, err := Open(statePath, State{Cursor: "start", Files: map[string]Entry{"report.txt": {ID: "A", Version: "1", SHA256: digest("base")}}}, q, c, r, local)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	wake := make(chan struct{}, 1)
	signal := func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
	m, err := monitor.New(root, q, []monitor.Track{{Name: "report.txt", BaseVersion: "1", BaselineSHA256: digest("base")}})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	m.StageFile = e.Stage
	m.OnStage = func(journal.Job) { signal() }
	errs := make(chan error, 8)
	m.OnError = func(err error) {
		select {
		case errs <- err:
		default:
		}
	}
	mdone, edone := make(chan error, 1), make(chan error, 1)
	go func() { mdone <- m.Run(ctx) }()
	go func() { edone <- e.Run(ctx, wake, time.Hour, nil) }()
	defer func() {
		cancel()
		for _, done := range []chan error{mdone, edone} {
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(5 * time.Second):
				t.Error("worker did not stop")
			}
		}
	}()
	// Allow startup reconciliation to settle before saving from an external
	// application. This wait is a test barrier, not the production sync path.
	time.Sleep(250 * time.Millisecond)
	if err = os.WriteFile(path, []byte("local offline"), 0600); err != nil {
		t.Fatal(err)
	}
	wait(t, "offline durable snapshot", func() bool { p, err := q.Pending(); return err == nil && len(p) == 1 })
	if r.content("A") != "base" {
		t.Fatal("unexpected cloud mutation while offline")
	}
	r.setOffline(false)
	signal()
	wait(t, "reconnected upload", func() bool {
		return r.content("A") == "local offline" && e.Snapshot().Files["report.txt"].SHA256 == digest("local offline")
	})
	wait(t, "queue acknowledgement", func() bool { p, err := q.Pending(); return err == nil && len(p) == 0 })
	r.edit("A", "200", "cloud edit", "start", "next")
	signal()
	wait(t, "remote edit downloaded to NTFS", func() bool {
		b, err := os.ReadFile(path)
		return err == nil && string(b) == "cloud edit" && e.Snapshot().Cursor == "next"
	})
	time.Sleep(600 * time.Millisecond)
	p, err := q.Pending()
	if err != nil || len(p) != 0 {
		t.Fatal("download caused redundant upload", p, err)
	}
	if r.content("A") != "cloud edit" {
		t.Fatal("remote file overwritten")
	}
	// A local save after a remote download uses its new durable baseline.
	if err = os.WriteFile(path, []byte("after download"), 0600); err != nil {
		t.Fatal(err)
	}
	wait(t, "new baseline upload", func() bool { return r.content("A") == "after download" })
	select {
	case err := <-errs:
		t.Fatal("watch error", err)
	default:
	}
}

func TestLostAckWithChangeFeedDoesNotCreateConflict(t *testing.T) {
	e, f, _, q, _ := setup(t)
	stage(t, e, f, "a.txt", "queued")
	// A lost acknowledgement and an immediate feed event may be observed in
	// the same cycle. Metadata must reconcile the identical queued content.
	f.loseAck = true
	m := file("A", "101", "queued")
	f.pages["start"] = drive.ChangePage{Changes: []drive.Change{{FileID: "A", File: &m}}, Start: "next"}
	if err := e.Cycle(context.Background()); err == nil {
		t.Fatal("expected lost ack")
	}
	if e.Snapshot().Files["a.txt"].Conflict != "" {
		t.Fatal("false conflict after lost ack")
	}
	if err := e.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	p, err := q.Pending()
	if err != nil || len(p) != 0 || f.uploads != 1 {
		t.Fatal("lost ack not reconciled", p, err)
	}
}

func TestRemoteWriteGateKeepsPending(t *testing.T) {
	e, _, _, q, _ := setup(t)
	_, changed, err := e.Stage("a.txt", strings.NewReader("pending"))
	if err != nil || !changed {
		t.Fatal(err)
	}
	jobs, err := q.Pending()
	if err != nil || len(jobs) != 1 {
		t.Fatal("missing job")
	}
}
