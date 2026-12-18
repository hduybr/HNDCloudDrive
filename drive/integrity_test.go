package drive

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOfflineCacheRejectsSameLengthCorruption(t *testing.T) {
	for _, managed := range []bool{false, true} {
		dir := t.TempDir()
		c, e := openCache(dir, 1024, 1, managed)
		if e != nil {
			t.Fatal(e)
		}
		f := fixture("safe", "1")
		check(t, c, f, &fixtureSource{body: "safe"}, "safe")
		paths, e := filepath.Glob(filepath.Join(dir, "*.blob"))
		if e != nil || len(paths) != 1 {
			t.Fatal(paths, e)
		}
		if e = os.WriteFile(paths[0], []byte("lost"), 0600); e != nil {
			t.Fatal(e)
		}
		r, _, e := c.OpenCached(context.Background(), f.ID)
		if r != nil {
			r.Close()
			t.Fatal("corrupt bytes available")
		}
		if !errors.Is(e, ErrRemoteChanged) {
			t.Fatal(e)
		}
	}
}
func TestValidateDepthAndParentIntegrity(t *testing.T) {
	n := func(id, parent string) NamespaceNode {
		return NamespaceNode{File: File{ID: id, Name: id, Version: "1", MimeType: FolderMime}, Parent: parent, LocalName: id}
	}
	idx := NamespaceIndex{RootID: "root", Cursor: "cursor", Nodes: map[string]NamespaceNode{"a": n("a", "root"), "b": n("b", "a"), "c": n("c", "b")}, Departed: map[string]NamespaceNode{}}
	l := DefaultNamespaceLimits()
	l.Depth = 3
	if e := idx.Validate(l); e != nil {
		t.Fatal(e)
	}
	l.Depth = 2
	if idx.Validate(l) == nil {
		t.Fatal("accepted deep tree")
	}
	l.Depth = 4
	bad := n("a", "root")
	bad.File.MimeType = "text/plain"
	for _, a := range []NamespaceNode{bad, n("a", "missing"), n("a", "c")} {
		idx.Nodes["a"] = a
		if idx.Validate(l) == nil {
			t.Fatal("accepted broken tree", a)
		}
	}
}
func TestUnicodeSiblingCollision(t *testing.T) {
	files := []File{{ID: "A", Name: "K.txt"}, {ID: "B", Name: "K.txt"}, {ID: "C", Name: "other"}}
	got, e := siblingNames(files)
	if e != nil || got[0] != fallbackName("A") || got[1] != fallbackName("B") || got[2] != "other" {
		t.Fatal(got, e)
	}
}
