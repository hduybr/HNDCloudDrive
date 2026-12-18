package journal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

type memoryRemote struct {
	unavailable bool
	files       map[string]string
	accepted    map[string]bool
}

func (r *memoryRemote) Put(ctx context.Context, j Job, src io.Reader) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.unavailable {
		return errors.New("offline")
	}
	if r.accepted[j.ID] {
		return nil
	}
	current := r.files[j.Path]
	if current != j.BaseVersion {
		return ErrConflict
	}
	b, err := io.ReadAll(src)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(b)
	if int64(len(b)) != j.Size || hex.EncodeToString(sum[:]) != j.SHA256 {
		return errors.New("bad data")
	}
	r.files[j.Path] = string(b)
	r.accepted[j.ID] = true
	return nil
}
func mock() *memoryRemote {
	return &memoryRemote{files: map[string]string{}, accepted: map[string]bool{}}
}
func open(t *testing.T, dir string) *Journal {
	t.Helper()
	q, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	return q
}
func stage(t *testing.T, q *Journal, p, b, v string) Job {
	t.Helper()
	j, e := q.Stage(p, b, strings.NewReader(v))
	if e != nil {
		t.Fatal(e)
	}
	return j
}
func count(t *testing.T, q *Journal, n int) {
	t.Helper()
	js, e := q.Pending()
	if e != nil || len(js) != n {
		t.Fatalf("pending %d, want %d, error %v", len(js), n, e)
	}
}
func TestOfflineRestartRetry(t *testing.T) {
	d := t.TempDir()
	q := open(t, d)
	r := mock()
	r.unavailable = true
	stage(t, q, "docs/a.txt", "", "offline edit")
	if ok, e := q.FlushOne(context.Background(), r); ok || e == nil {
		t.Fatal("expected offline failure")
	}
	count(t, q, 1)
	q = open(t, d)
	count(t, q, 1)
	r.unavailable = false
	if ok, e := q.FlushOne(context.Background(), r); !ok || e != nil {
		t.Fatalf("retry %v %v", ok, e)
	}
	count(t, q, 0)
	if r.files["docs/a.txt"] != "offline edit" {
		t.Fatal("lost data")
	}
}
func TestConflictRetainsSnapshot(t *testing.T) {
	q := open(t, t.TempDir())
	r := mock()
	r.files["a"] = "other user edit"
	j := stage(t, q, "a", "old", "local edit")
	if ok, e := q.FlushOne(context.Background(), r); ok || !errors.Is(e, ErrConflict) {
		t.Fatal("expected conflict")
	}
	count(t, q, 1)
	b, e := os.ReadFile(q.blob(j.ID))
	if e != nil || string(b) != "local edit" {
		t.Fatal("lost local edit")
	}
	if r.files["a"] != "other user edit" {
		t.Fatal("overwrote remote")
	}
}
func TestRejectTraversal(t *testing.T) {
	q := open(t, t.TempDir())
	for _, p := range []string{"", "../x", "/x", "C:/x", "a/../b", "a\\b"} {
		if _, e := q.Stage(p, "", strings.NewReader("x")); e == nil {
			t.Fatalf("accepted %q", p)
		}
	}
	count(t, q, 0)
}
func TestCorruptSnapshotNeverUploaded(t *testing.T) {
	q := open(t, t.TempDir())
	r := mock()
	j := stage(t, q, "a", "", "good")
	if e := os.WriteFile(q.blob(j.ID), []byte("evil"), 0600); e != nil {
		t.Fatal(e)
	}
	if ok, e := q.FlushOne(context.Background(), r); ok || e == nil {
		t.Fatal("expected integrity failure")
	}
	count(t, q, 1)
	if len(r.files) != 0 {
		t.Fatal("uploaded corrupted file")
	}
}
func TestReplayAfterRemoteAcknowledged(t *testing.T) {
	q := open(t, t.TempDir())
	r := mock()
	j := stage(t, q, "a", "", "edit")
	f, e := os.Open(q.blob(j.ID))
	if e != nil {
		t.Fatal(e)
	}
	e = r.Put(context.Background(), j, f)
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	if ok, e := q.FlushOne(context.Background(), r); !ok || e != nil {
		t.Fatalf("replay %v %v", ok, e)
	}
	count(t, q, 0)
}
