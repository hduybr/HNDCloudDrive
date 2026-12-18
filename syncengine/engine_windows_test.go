//go:build windows

package syncengine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
)

func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func file(id, v, body string) drive.File {
	n := int64(len(body))
	f := drive.File{ID: id, Name: id + ".txt", Version: v, MimeType: "application/octet-stream", Size: &n, SHA256: digest(body)}
	f.Capabilities.CanDownload = true
	return f
}

type fixture struct {
	files                      map[string]drive.File
	body                       map[string]string
	local                      map[string]string
	pages                      map[string]drive.ChangePage
	offline, loseAck, failPull bool
	uploads, downloads         int
}

func (f *fixture) Metadata(_ context.Context, id string) (drive.File, error) {
	if f.offline {
		return drive.File{}, errors.New("offline")
	}
	return f.files[id], nil
}
func (f *fixture) Changes(_ context.Context, token string) (drive.ChangePage, error) {
	if f.offline || f.failPull {
		return drive.ChangePage{}, errors.New("offline")
	}
	if p, ok := f.pages[token]; ok {
		return p, nil
	}
	return drive.ChangePage{Start: token}, nil
}
func (f *fixture) Download(_ context.Context, m drive.File) (io.ReadCloser, error) {
	if f.offline {
		return nil, errors.New("offline")
	}
	f.downloads++
	return io.NopCloser(strings.NewReader(f.body[m.ID])), nil
}
func (f *fixture) Update(_ context.Context, id, base, sha string, n int64, body io.Reader) (drive.File, error) {
	if f.offline {
		return drive.File{}, errors.New("offline")
	}
	current := f.files[id]
	if current.SHA256 == sha && *current.Size == n {
		return current, nil
	}
	if current.Version != base {
		return drive.File{}, journal.ErrConflict
	}
	b, e := io.ReadAll(body)
	if e != nil {
		return drive.File{}, e
	}
	if digest(string(b)) != sha || int64(len(b)) != n {
		return drive.File{}, errors.New("bad upload")
	}
	f.uploads++
	v := fmt.Sprint(100 + f.uploads)
	f.body[id] = string(b)
	m := file(id, v, string(b))
	f.files[id] = m
	if f.loseAck {
		f.loseAck = false
		return drive.File{}, errors.New("connection dropped after commit")
	}
	return m, nil
}
func (f *fixture) Apply(_ context.Context, name, expected, next string, src io.Reader) error {
	current := digest(f.local[name])
	if current == next {
		return nil
	}
	if current != expected {
		return ErrLocalChanged
	}
	b, e := io.ReadAll(src)
	if e != nil {
		return e
	}
	if digest(string(b)) != next {
		return errors.New("bad download")
	}
	f.local[name] = string(b)
	return nil
}
func setup(t *testing.T) (*Engine, *fixture, string, *journal.Journal, *drive.Cache) {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{files: map[string]drive.File{"A": file("A", "1", "base"), "B": file("B", "1", "base B")}, body: map[string]string{"A": "base", "B": "base B"}, local: map[string]string{"a.txt": "base", "b.txt": "base B"}, pages: map[string]drive.ChangePage{}}
	q, e := journal.Open(filepath.Join(dir, "queue"))
	if e != nil {
		t.Fatal(e)
	}
	c, e := drive.OpenCache(filepath.Join(dir, "cache"))
	if e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(dir, "state.json")
	s := State{Cursor: "start", Files: map[string]Entry{"a.txt": {ID: "A", Version: "1", SHA256: digest("base")}, "b.txt": {ID: "B", Version: "1", SHA256: digest("base B")}}}
	engine, e := Open(p, s, q, c, f, f)
	if e != nil {
		t.Fatal(e)
	}
	return engine, f, p, q, c
}
func stage(t *testing.T, e *Engine, f *fixture, name, body string) {
	t.Helper()
	f.local[name] = body
	_, changed, err := e.Stage(name, bytes.NewReader([]byte(body)))
	if err != nil || !changed {
		t.Fatal("stage failed", err)
	}
}
func remoteEdit(f *fixture, id, version, body string) {
	f.files[id] = file(id, version, body)
	f.body[id] = body
	m := f.files[id]
	f.pages["start"] = drive.ChangePage{Changes: []drive.Change{{FileID: id, File: &m}}, Start: "next"}
}
func TestOfflineSequentialSaveRestartAndLostAck(t *testing.T) {
	e, f, p, q, c := setup(t)
	ctx := context.Background()
	f.offline = true
	stage(t, e, f, "a.txt", "one")
	stage(t, e, f, "a.txt", "two")
	if err := e.Cycle(ctx); err == nil {
		t.Fatal("offline not reported")
	}
	e2, err := Open(p, State{}, q, c, f, f)
	if err != nil {
		t.Fatal(err)
	}
	f.offline = false
	f.loseAck = true
	if err = e2.Cycle(ctx); err == nil {
		t.Fatal("expected uncertain acknowledgement")
	}
	e2, err = Open(p, State{}, q, c, f, f)
	if err != nil {
		t.Fatal(err)
	}
	if err = e2.Cycle(ctx); err != nil {
		t.Fatal(err)
	}
	pending, err := q.Pending()
	if err != nil || len(pending) != 0 || f.body["A"] != "two" || f.uploads != 2 {
		t.Fatal("lost edit or duplicate upload", pending, f.uploads, err)
	}
	if e2.Snapshot().Files["a.txt"].SHA256 != digest("two") {
		t.Fatal("baseline not advanced")
	}
}
func TestRemoteChangeAndCursorRestart(t *testing.T) {
	e, f, p, q, c := setup(t)
	remoteEdit(f, "A", "2", "remote")
	if err := e.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	e, err := Open(p, State{}, q, c, f, f)
	if err != nil {
		t.Fatal(err)
	}
	if e.Snapshot().Cursor != "next" || f.local["a.txt"] != "remote" || f.downloads != 1 {
		t.Fatal("pull failed")
	}
	if err = e.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.downloads != 1 {
		t.Fatal("duplicate download")
	}
	if _, changed, err := e.Stage("a.txt", strings.NewReader("remote")); err != nil || changed {
		t.Fatal("remote echo staged", err)
	}
}
func TestConflictKeepsBothAndOtherFileSyncs(t *testing.T) {
	e, f, p, q, c := setup(t)
	stage(t, e, f, "a.txt", "local edit")
	stage(t, e, f, "b.txt", "other local")
	remoteEdit(f, "A", "2", "remote edit")
	if err := e.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.body["A"] != "remote edit" || f.local["a.txt"] != "local edit" || f.body["B"] != "other local" {
		t.Fatal("conflict overwrote data or blocked unrelated file")
	}
	pending, err := q.Pending()
	if err != nil || len(pending) != 1 || pending[0].Path != "a.txt" {
		t.Fatal("conflicted snapshot lost")
	}
	e, err = Open(p, State{}, q, c, f, f)
	if err != nil {
		t.Fatal(err)
	}
	s := e.Snapshot().Files["a.txt"]
	if s.Conflict == "" || s.IncomingVersion != "2" {
		t.Fatal("conflict record lost")
	}
	in, _, err := c.OpenCached(context.Background(), "A")
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	b, err := io.ReadAll(in)
	if err != nil || string(b) != "remote edit" {
		t.Fatal("incoming version lost")
	}
}
func TestRemoteApplyRefusesUnstagedEdit(t *testing.T) {
	e, f, _, _, _ := setup(t)
	f.local["a.txt"] = "unsaved to queue"
	remoteEdit(f, "A", "2", "remote")
	if err := e.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.local["a.txt"] != "unsaved to queue" || e.Snapshot().Files["a.txt"].Conflict == "" {
		t.Fatal("overwrote unstaged edit")
	}
}
func TestFailedPullPreservesCursor(t *testing.T) {
	e, f, _, _, _ := setup(t)
	f.failPull = true
	if err := e.Cycle(context.Background()); err == nil || e.Snapshot().Cursor != "start" {
		t.Fatal("cursor advanced on error")
	}
}
func TestRemoteRemovalNeverDeletesLocal(t *testing.T) {
	e, f, _, _, _ := setup(t)
	f.pages["start"] = drive.ChangePage{Changes: []drive.Change{{FileID: "A", Removed: true}}, Start: "next"}
	if err := e.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.local["a.txt"] != "base" || e.Snapshot().Files["a.txt"].Conflict == "" {
		t.Fatal("remote removal discarded local")
	}
}
func TestDurableAckBeforeQueueRemoval(t *testing.T) {
	e, f, p, q, c := setup(t)
	stage(t, e, f, "a.txt", "edit")
	pending, _ := q.Pending()
	j := pending[0]
	// Emulate the exact point after durable acknowledgment, before removal.
	m := file("A", "2", "edit")
	f.files["A"] = m
	f.body["A"] = "edit"
	s := e.Snapshot()
	v := s.Files["a.txt"]
	v.Version = "2"
	v.SHA256 = digest("edit")
	v.LastJob = j.ID
	v.Lineage = "1"
	s.Files["a.txt"] = v
	if err := save(p, s); err != nil {
		t.Fatal(err)
	}
	e, err := Open(p, State{}, q, c, f, f)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	pending, _ = q.Pending()
	if len(pending) != 0 || f.uploads != 0 {
		t.Fatal("ack replay uploaded again")
	}
}
func TestRunWakesBeforeScheduledPoll(t *testing.T) {
	e, f, _, _, _ := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	wake := make(chan struct{}, 1)
	done := make(chan error, 1)
	stage(t, e, f, "a.txt", "run edit")
	go func() { done <- e.Run(ctx, wake, time.Hour, nil) }()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if e.Snapshot().Files["a.txt"].SHA256 == digest("run edit") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("run did not stop")
	}
	if e.Snapshot().Files["a.txt"].SHA256 != digest("run edit") {
		t.Fatal("background run did not sync")
	}
	_ = os.ErrNotExist
}
