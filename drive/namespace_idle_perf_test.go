package drive

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Benchmark runs against an immutable 4,000-file synthetic My Drive catalog
// and a true no-event Google change feed. No network or real user files.
func BenchmarkIdleNamespacePoll4000(b *testing.B) {
	const count = 4000
	nodes := make(map[string]NamespaceNode, count)
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("file_%d", i)
		nodes[id] = NamespaceNode{File: File{
			ID: id, Name: id + ".txt", MimeType: "text/plain",
			Version: "1",
		}, Parent: "root", LocalName: id + ".txt"}
	}
	old := NamespaceIndex{RootID: "root", Cursor: "t0", Nodes: nodes, Departed: map[string]NamespaceNode{}}
	if err := old.Validate(DefaultNamespaceLimits()); err != nil {
		b.Fatal(err)
	}
	src := nsSource()
	src.pages["t0"] = NamespacePage{Start: "t0"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		next, changes, err := PollNamespace(context.Background(), src, old, DefaultNamespaceLimits())
		if err != nil || len(changes) != 0 || len(next.Nodes) != count || next.Cursor != "t0" {
			b.Fatalf("incorrect idle poll: changes=%d count=%d cursor=%s err=%v",
				len(changes), len(next.Nodes), next.Cursor, err)
		}
	}
}

func TestIdleNamespacePollPreservesCursorAndCatalogWithoutEvents(t *testing.T) {
	old := NamespaceIndex{RootID: "root", Cursor: "t0",
		Nodes: map[string]NamespaceNode{"file": {
			File:      File{ID: "file", Name: "test.txt", MimeType: "text/plain", Version: "1"},
			LocalName: "test.txt", Parent: "root",
		}},
		Departed: map[string]NamespaceNode{},
	}
	src := nsSource()
	src.pages["t0"] = NamespacePage{Next: "t1"}
	src.pages["t1"] = NamespacePage{Start: "t2"}
	next, deltas, err := PollNamespace(context.Background(), src, old, DefaultNamespaceLimits())
	if err != nil || len(deltas) != 0 || next.Cursor != "t2" || old.Cursor != "t0" || len(next.Nodes) != 1 {
		t.Fatalf("idle polling did not advance verified cursor: %v %#v %v", err, next, deltas)
	}
	// The returned catalog must not alias the prior mutable maps; callers
	// must be able to checkpoint a version without changing the old index.
	n := next.Nodes["file"]
	n.File.Name = "changed"
	next.Nodes["file"] = n
	if old.Nodes["file"].File.Name != "test.txt" {
		t.Fatal("zero-change optimization aliased old catalog")
	}
	// A previously departed object must also remain independent of the
	// new cursor checkpoint. No-event optimization must never share maps.
	old.Departed["old-removed"] = NamespaceNode{File: File{
		ID: "old-removed", Name: "removed.txt", MimeType: "text/plain", Version: "1",
	}, Parent: "root", LocalName: "removed.txt"}
	nextCopy, noChanges, err := PollNamespace(context.Background(), src, old, DefaultNamespaceLimits())
	if err != nil || len(noChanges) != 0 {
		t.Fatalf("idle poll failed with existing departures: %v %v", err, noChanges)
	}
	departed := nextCopy.Departed["old-removed"]
	departed.File.Name = "altered.txt"
	nextCopy.Departed["old-removed"] = departed
	if old.Departed["old-removed"].File.Name != "removed.txt" {
		t.Fatal("idle copy aliased departed record")
	}
	src.pages["t0"] = NamespacePage{Start: strings.Repeat("X", 8193)}
	if _, _, err := PollNamespace(context.Background(), src, old, DefaultNamespaceLimits()); err == nil {
		t.Fatal("overlong untrusted Google cursor was accepted")
	}
}
