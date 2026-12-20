package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
)

var scope = Scope{"workspace", "document"}

func bytesOf(s string) Content {
	x := sha256.Sum256([]byte(s))
	return Content{hex.EncodeToString(x[:]), int64(len(s))}
}
func rev(id, parent, data string) Revision {
	return Revision{scope, id, "drive-" + id, parent, bytesOf(data)}
}
func makeGraph(t *testing.T, rs ...Revision) Catalog {
	t.Helper()
	g, e := NewCatalog(scope, true, rs)
	if e != nil {
		t.Fatal(e)
	}
	return g
}
func plan(t *testing.T, g Catalog, l Local) Decision {
	t.Helper()
	d, e := g.Plan(l)
	if e != nil {
		t.Fatal(e)
	}
	return d
}

func TestTwoPeersFollowLogicalFileWithoutEcho(t *testing.T) {
	a := Local{Present: true, Content: bytesOf("zero")}
	if d := plan(t, makeGraph(t), a); d.Action != Publish || d.Parent != "" {
		t.Fatal(d)
	}
	v0 := rev("z-first", "", "zero")
	g := makeGraph(t, v0)
	b := Local{}
	d := plan(t, g, b)
	if d.Action != Pull || !d.RequireAbsent || d.Head != v0 {
		t.Fatal(d)
	}
	a = Local{v0.ID, true, v0.Content, false}
	b = a
	a.Content = bytesOf("one!")
	d = plan(t, g, a)
	if d.Action != Publish || d.Parent != v0.ID {
		t.Fatal(d)
	}
	v1 := rev("a-second", d.Parent, "one!") // deliberately sorts before its parent
	g = makeGraph(t, v1, v0)
	d = plan(t, g, b)
	if d.Action != Pull || d.RequireAbsent || d.Expected != v0.Content || d.Head != v1 {
		t.Fatal(d)
	}
	b = Local{v1.ID, true, v1.Content, false}
	if d = plan(t, g, b); d.Action != NoChange {
		t.Fatal("download echoed", d)
	}
	b.Content = bytesOf("two!")
	d = plan(t, g, b)
	if d.Action != Publish || d.Parent != v1.ID {
		t.Fatal(d)
	}
	v2 := rev("b-third", d.Parent, "two!")
	a = Local{v1.ID, true, v1.Content, false}
	d = plan(t, makeGraph(t, v0, v2, v1), a)
	if d.Action != Pull || d.Head != v2 || d.Expected != v1.Content {
		t.Fatal(d)
	}
}
func TestConcurrentSameLengthAndLateSiblingNeverReplaceWorkingFile(t *testing.T) {
	root := rev("root", "", "init")
	a := rev("peer-a", root.ID, "aaaa")
	b := rev("peer-b", root.ID, "bbbb")
	g := makeGraph(t, root, a)
	d := plan(t, g, Local{root.ID, true, b.Content, false})
	if d.Action != Publish || d.Parent != root.ID {
		t.Fatal("reparented unsynced local bytes", d)
	}
	d = plan(t, g, Local{root.ID, true, b.Content, true})
	if d.Action != NoChange {
		t.Fatal("pull overtook journal", d)
	}
	for _, rs := range [][]Revision{{root, a, b}, {b, a, root}, {root, b, a, b}} {
		g = makeGraph(t, rs...)
		for _, peer := range []Revision{a, b} {
			d = plan(t, g, Local{peer.ID, true, peer.Content, false})
			if d.Action != Conflict || len(d.Heads) != 2 || d.Heads[0] != a || d.Heads[1] != b {
				t.Fatal(d)
			}
		}
	}
	d = plan(t, g, Local{a.ID, false, Content{}, false})
	if d.Action != HoldMissing {
		t.Fatal("local delete produced change", d)
	}
}
func TestIncompleteAndInvalidAncestryFailClosed(t *testing.T) {
	root := rev("root", "", "init")
	child := rev("child", root.ID, "next")
	foreign := rev("foreign", "", "xxxx")
	foreign.Scope.Workspace = "other"
	reused := rev("reused", "", "same")
	reused.ObjectID = root.ObjectID
	duplicate := root
	duplicate.Content = bytesOf("forg")
	for _, c := range []struct {
		name     string
		complete bool
		records  []Revision
		err      error
	}{
		{"pagination", false, []Revision{root}, ErrIncomplete},
		{"missing parent", true, []Revision{child}, ErrIncomplete},
		{"foreign", true, []Revision{root, foreign}, ErrInvalidGraph},
		{"same object two IDs", true, []Revision{root, reused}, ErrInvalidGraph},
		{"same ID different bytes", true, []Revision{root, duplicate}, ErrInvalidGraph},
		{"cycle", true, []Revision{rev("a", "b", "1111"), rev("b", "a", "2222")}, ErrInvalidGraph},
		{"self", true, []Revision{rev("a", "a", "2222")}, ErrInvalidGraph},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := NewCatalog(scope, c.complete, c.records); !errors.Is(err, c.err) {
				t.Fatalf("got %v want %v", err, c.err)
			}
		})
	}
	g := makeGraph(t, root)
	if _, err := g.Plan(Local{child.ID, true, child.Content, false}); !errors.Is(err, ErrIncomplete) {
		t.Fatal(err)
	}
	if d := plan(t, g, Local{Present: true, Content: root.Content}); d.Action != Conflict {
		t.Fatal("adopted an existing file automatically", d)
	}
}

func TestPlanStopsNewWritesAtVersionLimit(t *testing.T) {
	var rs []Revision
	parent := ""
	for i := 0; i < MaxRevisions; i++ {
		r := rev(fmt.Sprintf("version-%d", i), parent, "base")
		rs = append(rs, r)
		parent = r.ID
	}
	g := makeGraph(t, rs...)
	if _, e := g.Plan(Local{parent, true, bytesOf("next"), false}); !errors.Is(e, ErrCapacity) {
		t.Fatal(e)
	}
	if p := plan(t, g, Local{parent, true, bytesOf("base"), false}); p.Action != NoChange {
		t.Fatal(p)
	}
}
