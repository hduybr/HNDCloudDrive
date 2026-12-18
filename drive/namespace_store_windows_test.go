//go:build windows

package drive

import (
	"path/filepath"
	"testing"
)

func TestNamespaceStoreAtomicCursorAndAccountBinding(t *testing.T) {
	p := filepath.Join(t.TempDir(), "index.json")
	l := DefaultNamespaceLimits()
	n := binaryNode("A", "root", "file.txt", "1", "body")
	n.LocalName = n.File.Name
	idx := NamespaceIndex{RootID: "root", Cursor: "start", Nodes: map[string]NamespaceNode{"A": n}, Departed: map[string]NamespaceNode{}}
	if e := SaveNamespaceIndex(p, "accountA", idx, l); e != nil {
		t.Fatal(e)
	}
	if _, e := LoadNamespaceIndex(p, "accountB", "root", l); e == nil {
		t.Fatal("other account accepted")
	}
	if _, e := LoadNamespaceIndex(p, "accountA", "other", l); e == nil {
		t.Fatal("other root accepted")
	}
	bad := NamespaceIndex{RootID: "root", Cursor: "bad", Nodes: map[string]NamespaceNode{"A": n}, Departed: map[string]NamespaceNode{"A": n}}
	if e := SaveNamespaceIndex(p, "accountA", bad, l); e == nil {
		t.Fatal("invalid candidate published")
	}
	got, e := LoadNamespaceIndex(p, "accountA", "root", l)
	if e != nil || got.Cursor != "start" || len(got.Nodes) != 1 {
		t.Fatal("failed save changed previous state", e)
	}
	idx.Cursor = "next"
	idx.Departed["A"] = n
	delete(idx.Nodes, "A")
	if e = SaveNamespaceIndex(p, "accountA", idx, l); e != nil {
		t.Fatal(e)
	}
	got, e = LoadNamespaceIndex(p, "accountA", "root", l)
	if e != nil || got.Cursor != "next" || len(got.Nodes) != 0 || len(got.Departed) != 1 {
		t.Fatal("departure/cursor not restored atomically", e)
	}
}
