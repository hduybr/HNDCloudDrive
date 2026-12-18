package drive

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

type fakeNamespace struct {
	listing  map[string][]NamespaceNode
	pages    map[string]NamespacePage
	failures map[string]error
	listed   map[string]int
}

func (f *fakeNamespace) StartToken(context.Context) (string, error) { return "t0", nil }
func (f *fakeNamespace) NamespaceChildren(_ context.Context, id, page string) ([]NamespaceNode, string, error) {
	f.listed[id]++
	if e := f.failures[id]; e != nil {
		return nil, "", e
	}
	if page != "" {
		return nil, "", errors.New("unexpected list token")
	}
	return f.listing[id], "", nil
}
func (f *fakeNamespace) NamespaceChanges(_ context.Context, token string) (NamespacePage, error) {
	if e := f.failures[token]; e != nil {
		return NamespacePage{}, e
	}
	p, ok := f.pages[token]
	if !ok {
		return NamespacePage{}, errors.New("unexpected feed token")
	}
	return p, nil
}
func folderNode(id, parent, name, ver string) NamespaceNode {
	return NamespaceNode{File: File{ID: id, Name: name, Version: ver, MimeType: FolderMime}, Parent: parent}
}
func binaryNode(id, parent, name, ver, body string) NamespaceNode {
	f := fixture(body, ver)
	f.ID = id
	f.Name = name
	return NamespaceNode{File: f, Parent: parent}
}
func event(n NamespaceNode) NamespaceEvent { return NamespaceEvent{ID: n.File.ID, Node: &n} }
func nsSource() *fakeNamespace {
	return &fakeNamespace{listing: map[string][]NamespaceNode{}, pages: map[string]NamespacePage{}, failures: map[string]error{}, listed: map[string]int{}}
}
func findDelta(d []NamespaceDelta, id string) NamespaceDelta {
	for _, v := range d {
		if v.ID == id {
			return v
		}
	}
	return NamespaceDelta{}
}
func TestNamespaceRecursiveIncrementalAndDeparture(t *testing.T) {
	ctx := context.Background()
	l := DefaultNamespaceLimits()
	src := nsSource()
	folder := folderNode("A", "root", "Tài liệu", "1")
	original := binaryNode("B", "A", "file.txt", "2", "old")
	src.listing["root"] = []NamespaceNode{folder}
	src.listing["A"] = []NamespaceNode{original}
	old, e := BootstrapNamespace(ctx, src, "root", l)
	if e != nil {
		t.Fatal(e)
	}
	// Incoming subtree already contains an unchanged child which is absent
	// from the change feed. The move must discover that child too.
	incoming := folderNode("C", "root", "Mới", "3")
	child := binaryNode("D", "C", "child.txt", "1", "data")
	src.listing["C"] = []NamespaceNode{child}
	folder.File.Name = "Đổi tên"
	folder.File.Version = "4"
	moved := original
	moved.Parent = "C"
	moved.File.Version = "4"
	src.pages["t0"] = NamespacePage{Events: []NamespaceEvent{event(moved), event(folder)}, Next: "t1"}
	src.pages["t1"] = NamespacePage{Events: []NamespaceEvent{event(incoming), event(binaryNode("Outside", "other", "ignore.txt", "1", "ignored"))}, Start: "t2"}
	next, d, e := PollNamespace(ctx, src, old, l)
	if e != nil {
		t.Fatal(e)
	}
	if len(next.Nodes) != 4 || next.Cursor != "t2" || src.listed["root"] != 1 || src.listed["A"] != 1 || src.listed["C"] != 1 {
		t.Fatalf("unnecessary scan or lost file: %+v %+v", next, src.listed)
	}
	if !findDelta(d, "A").Relocated || !findDelta(d, "B").Relocated || !findDelta(d, "D").Added {
		t.Fatal("namespace delta incomplete")
	}
	if got, e := next.RelativePath("B"); e != nil || strings.Join(got, "/") != "Mới/file.txt" {
		t.Fatal(got, e)
	}
	if old.Nodes["A"].File.Name != "Tài liệu" || old.Cursor != "t0" {
		t.Fatal("old catalog mutated")
	}
	// Folder disappears (removed also means lost access), descendants
	// retain their last-known state without deleting any payload.
	src.pages["t2"] = NamespacePage{Events: []NamespaceEvent{{ID: "C", Removed: true}}, Start: "t3"}
	last, d, e := PollNamespace(ctx, src, next, l)
	if e != nil {
		t.Fatal(e)
	}
	if len(last.Nodes) != 1 || len(last.Departed) != 3 || !findDelta(d, "B").Departed || !findDelta(d, "D").Departed {
		t.Fatalf("subtree departure not retained: %+v", last)
	}
}
func TestNamespaceStableCollisionAndMetadataOnly(t *testing.T) {
	ctx := context.Background()
	l := DefaultNamespaceLimits()
	src := nsSource()
	a := binaryNode("A", "root", "Résumé.txt", "1", "same")
	b := binaryNode("B", "root", "RÉSUMÉ.txt", "1", "other")
	c := binaryNode("C", "root", "CON.txt", "1", "x")
	// Native Google Docs and large binary metadata are indexed even
	// though the current hydration adapter cannot open them.
	d := NamespaceNode{Parent: "root", File: File{ID: "D", Name: "doc", Version: "1", MimeType: "application/vnd.google-apps.document"}}
	large := int64(8) << 30
	big := binaryNode("E", "root", "big.bin", "1", "x")
	big.File.Size = &large
	src.listing["root"] = []NamespaceNode{a, b, c, d, big}
	old, e := BootstrapNamespace(ctx, src, "root", l)
	if e != nil {
		t.Fatal(e)
	}
	if len(old.Nodes) != 5 || old.Nodes["A"].LocalName != fallbackName("A") || old.Nodes["C"].LocalName != fallbackName("C") {
		t.Fatal("projection dropped or collided")
	}
	a.File.Version = "2"
	src.pages["t0"] = NamespacePage{Events: []NamespaceEvent{{ID: "B", Removed: true}, event(a)}, Start: "t1"}
	next, delta, e := PollNamespace(ctx, src, old, l)
	if e != nil {
		t.Fatal(e)
	}
	x := findDelta(delta, "A")
	if next.Nodes["A"].LocalName != old.Nodes["A"].LocalName || x.Relocated || x.ContentChanged || !x.MetadataChanged {
		t.Fatal("metadata-only event renamed or refreshed payload")
	}
}
func TestNamespaceFailureDoesNotAdvanceCursor(t *testing.T) {
	ctx := context.Background()
	l := DefaultNamespaceLimits()
	src := nsSource()
	src.listing["root"] = []NamespaceNode{binaryNode("A", "root", "a.txt", "3", "new")}
	old, e := BootstrapNamespace(ctx, src, "root", l)
	if e != nil {
		t.Fatal(e)
	}
	src.pages["t0"] = NamespacePage{Events: []NamespaceEvent{event(binaryNode("A", "root", "a.txt", "2", "old"))}, Next: "t1"}
	src.failures["t1"] = errors.New("simulated disconnect")
	if _, _, e = PollNamespace(ctx, src, old, l); e == nil {
		t.Fatal("incomplete feed committed")
	}
	if old.Cursor != "t0" || old.Nodes["A"].File.Version != "3" {
		t.Fatal("old state modified")
	}
	delete(src.failures, "t1")
	src.pages["t1"] = NamespacePage{Start: "t2"}
	next, d, e := PollNamespace(ctx, src, old, l)
	if e != nil || len(d) != 0 || next.Nodes["A"].File.Version != "3" {
		t.Fatal("stale event regressed catalog", e)
	}
	src.pages["t2"] = NamespacePage{Events: []NamespaceEvent{{ID: "root", Removed: true}}, Start: "t3"}
	if _, _, e = PollNamespace(ctx, src, next, l); e == nil {
		t.Fatal("root loss not fenced")
	}
}
func TestNamespaceBeyondLegacyPreviewLimits(t *testing.T) {
	ctx := context.Background()
	src := nsSource()
	parent := "root"
	for i := 0; i < 16; i++ {
		id := fmt.Sprintf("folder_%d", i)
		src.listing[parent] = []NamespaceNode{folderNode(id, parent, id, "1")}
		parent = id
	}
	for i := 0; i < 2000; i++ {
		id := fmt.Sprintf("file_%d", i)
		src.listing[parent] = append(src.listing[parent], binaryNode(id, parent, id+".txt", "1", "sample"))
	}
	l := DefaultNamespaceLimits()
	old, e := BootstrapNamespace(ctx, src, "root", l)
	if e != nil || len(old.Nodes) != 2016 {
		t.Fatalf("wide/deep catalog failed: %d %v", len(old.Nodes), e)
	}
	target := old.Nodes["file_1999"]
	target.File.Name = "renamed.txt"
	target.File.Version = "2"
	src.pages["t0"] = NamespacePage{Events: []NamespaceEvent{event(target)}, Start: "t1"}
	next, d, e := PollNamespace(ctx, src, old, l)
	if e != nil || len(next.Nodes) != 2016 || len(d) != 1 || !d[0].Relocated {
		t.Fatal("wide incremental rename failed", e)
	}
	for _, n := range src.listed {
		if n != 1 {
			t.Fatal("unexpected full rescan")
		}
	}
	if path, e := next.RelativePath(target.File.ID); e != nil || len(path) != 17 || path[16] != "renamed.txt" {
		t.Fatal("deep path resolution failed", e)
	}
}

func TestNamespaceInvalidTopologyAndLimits(t *testing.T) {
	ctx := context.Background()
	src := nsSource()
	l := DefaultNamespaceLimits()
	src.listing["root"] = []NamespaceNode{folderNode("A", "root", "dir", "1")}
	src.listing["A"] = []NamespaceNode{folderNode("B", "A", "dir2", "1")}
	l.Depth = 1
	if _, e := BootstrapNamespace(ctx, src, "root", l); e == nil {
		t.Fatal("depth limit ignored")
	}
	l = DefaultNamespaceLimits()
	src.listing["A"] = []NamespaceNode{folderNode("root", "A", "cycle", "1")}
	if _, e := BootstrapNamespace(ctx, src, "root", l); e == nil {
		t.Fatal("root cycle accepted")
	}
}
