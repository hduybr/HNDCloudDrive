//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"hnd/clouddrive/journal"
)

func TestWorkspaceSelfTestAndCleanup(t *testing.T) {
	root := t.TempDir()
	t.Setenv("TEMP", root)
	if err := RunWorkspaceSelfTest(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary files retained: %v", err)
	}
}
func TestWorkspaceConflictAndRetryAreNoReplace(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "archive")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a := sampleArchive{dir}
	q, err := journal.Open(filepath.Join(root, "queue"))
	if err != nil {
		t.Fatal(err)
	}
	j, err := q.Stage(sampleDocument, workspaceBase, strings.NewReader("new"))
	if err != nil {
		t.Fatal(err)
	}
	path, err := a.destination(j)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if ok, e := q.FlushOne(context.Background(), a); ok || !errors.Is(e, journal.ErrConflict) {
		t.Fatalf("conflict accepted: %v", e)
	}
	if b, e := os.ReadFile(path); e != nil || string(b) != "old" {
		t.Fatalf("prior copy changed: %v", e)
	}
	if pending, e := q.Pending(); e != nil || len(pending) != 1 || pending[0] != j {
		t.Fatal("pending bytes were not retained")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	} // remove only the fixture collision
	if ok, e := q.FlushOne(context.Background(), a); !ok || e != nil {
		t.Fatalf("retry failed: %v", e)
	}
	if b, e := os.ReadFile(path); e != nil || string(b) != "new" {
		t.Fatalf("wrong published bytes: %v", e)
	}
}
func TestWorkspaceRejectsUnsafeInputsAndConcurrentRetryIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	a := sampleArchive{dir}
	q, err := journal.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	j, err := q.Stage(sampleDocument, workspaceBase, strings.NewReader("safe"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []journal.Job{
		{ID: "..", Path: j.Path, BaseVersion: j.BaseVersion, SHA256: j.SHA256, Size: j.Size},
		{ID: j.ID, Path: "../personal", BaseVersion: j.BaseVersion, SHA256: j.SHA256, Size: j.Size},
		{ID: j.ID, Path: j.Path, BaseVersion: "foreign", SHA256: j.SHA256, Size: j.Size},
	} {
		if e := a.Put(context.Background(), m, strings.NewReader("safe")); e == nil {
			t.Fatal("accepted out-of-scope job")
		}
	}
	if err = a.Put(context.Background(), j, strings.NewReader("evil")); err == nil {
		t.Fatal("accepted wrong bytes")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err = a.Put(ctx, j, strings.NewReader("safe")); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled publication ran", err)
	}
	if files, e := os.ReadDir(dir); e != nil || len(files) != 0 {
		t.Fatal("unexpected publication after rejection", e)
	}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if e := a.Put(context.Background(), j, strings.NewReader("safe")); e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	if files, e := os.ReadDir(dir); e != nil || len(files) != 1 {
		t.Fatal("duplicate artifact", e)
	}
}
