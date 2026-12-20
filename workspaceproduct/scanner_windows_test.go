//go:build windows

package workspaceproduct

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"hnd/clouddrive/workspace"
)

func TestNativeNTFSScannerOnlyInventoriesBoundRegularFlatNames(t *testing.T) {
	d := t.TempDir()
	_, key, close, e := workspace.LockGuardedNTFSDirectory(d)
	if e != nil {
		t.Fatal(e)
	}
	close()
	for _, f := range []string{"report.txt", "Vietnam-ế.txt", "~$book.xlsx", "office-save-123.TMP", "download.crdownload", "pending.part", "cache.temp", "linked.txt"} {
		if e = os.WriteFile(filepath.Join(d, f), []byte("generated"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e = os.Link(filepath.Join(d, "linked.txt"), filepath.Join(d, "another-link.txt")); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(filepath.Join(d, "Dir"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(d, "Dir", "nested.txt"), []byte("generated"), 0600); e != nil {
		t.Fatal(e)
	}
	s := NTFSScanner{Dir: d, RootKey: key}
	l, e := s.Scan(context.Background())
	if e != nil || !l.Complete || l.RootKey != key || len(l.Names) != 2 || l.Stamps["Vietnam-ế.txt"].FileID == 0 || l.Skipped != 8 || l.Stamps["report.txt"].FileID == 0 || l.Stamps["report.txt"].Size != 9 {
		t.Fatalf("unexpected inventory: %+v %v", l, e)
	}
	s.Dir = t.TempDir()
	if _, e = s.Scan(context.Background()); !errors.Is(e, ErrScope) {
		t.Fatal("wrong root scanned", e)
	}
}
