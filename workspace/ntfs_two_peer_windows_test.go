//go:build windows

package workspace

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hnd/clouddrive/journal"
	"hnd/clouddrive/syncengine"
)

// Test-only wiring with actual NTFS files and a simulated append-only Drive.
// PreviewLocal is deliberately confined to test directories below.
type testPeer struct {
	work, state, queue, intents string
	applied                     Revision
}

func newTestPeer(t *testing.T) testPeer {
	t.Helper()
	d := t.TempDir()
	p := testPeer{work: filepath.Join(d, "work"), state: filepath.Join(d, "recovery"), queue: filepath.Join(d, "queue"), intents: filepath.Join(d, "intents")}
	for _, v := range []string{p.work, p.intents} {
		if e := os.Mkdir(v, 0700); e != nil {
			t.Fatal(e)
		}
	}
	return p
}
func (p testPeer) path() string { return filepath.Join(p.work, "note.txt") }
func (p testPeer) local(t *testing.T) Local {
	t.Helper()
	b, e := os.ReadFile(p.path())
	if os.IsNotExist(e) {
		return Local{Applied: p.applied.ID}
	}
	if e != nil {
		t.Fatal(e)
	}
	return Local{Applied: p.applied.ID, Present: true, Content: bytesOf(string(b))}
}
func scan(t *testing.T, s *fakeStore) Catalog {
	t.Helper()
	rs := make([]Revision, 0, len(s.objects))
	for _, v := range s.objects {
		rs = append(rs, v.rev)
	}
	return makeGraph(t, rs...)
}
func (p *testPeer) push(t *testing.T, s *fakeStore) {
	t.Helper()
	d := plan(t, scan(t, s), p.local(t))
	if d.Action != Publish {
		t.Fatalf("not a publish decision: %v", d)
	}
	q, e := journal.Open(p.queue)
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(p.path())
	if e != nil {
		t.Fatal(e)
	}
	j, e := q.Stage("note.txt", d.Parent, strings.NewReader(string(b)))
	if e != nil {
		t.Fatal(e)
	}
	if bytesOf(string(b)) != d.Expected {
		t.Fatal("dirty snapshot changed")
	}
	if ok, e := q.FlushOne(context.Background(), Publisher{Scope: scope, DocumentName: "note.txt", IntentDir: p.intents, Provider: s}); !ok || e != nil {
		t.Fatal(ok, e)
	}
	p.applied = scan(t, s).nodes[j.ID]
}
func (p *testPeer) pull(t *testing.T, s *fakeStore) {
	t.Helper()
	d := plan(t, scan(t, s), p.local(t))
	if d.Action != Pull {
		t.Fatalf("not a pull decision: %v", d)
	}
	remote, body, e := s.Read(context.Background(), scope, d.Head.ObjectID)
	if e != nil || remote != d.Head {
		t.Fatal(e)
	}
	defer body.Close()
	if d.RequireAbsent {
		b, e := io.ReadAll(body)
		if e != nil || bytesOf(string(b)) != d.Head.Content {
			t.Fatal("seed integrity failure", e)
		}
		f, e := os.OpenFile(p.path(), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = f.Write(b); e != nil {
			_ = f.Close()
			t.Fatal(e)
		}
		if e = f.Close(); e != nil {
			t.Fatal(e)
		}
	} else {
		local, e := syncengine.NewPreviewLocal(p.work, p.state)
		if e != nil {
			t.Fatal(e)
		}
		if e = local.Apply(context.Background(), "note.txt", d.Expected.SHA256, d.Head.Content.SHA256, body); e != nil {
			t.Fatal(e)
		}
	}
	p.applied = d.Head
	if d = plan(t, scan(t, s), p.local(t)); d.Action != NoChange {
		t.Fatal("pull caused echo", d)
	}
}
func TestWorkspaceTwoPeerNTFSWithSimulatedDrive(t *testing.T) {
	a, b := newTestPeer(t), newTestPeer(t)
	s := &fakeStore{objects: map[string]savedObject{}}
	write := func(p testPeer, v string) {
		t.Helper()
		if e := os.WriteFile(p.path(), []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	assert := func(p testPeer, v string) {
		t.Helper()
		b, e := os.ReadFile(p.path())
		if e != nil || string(b) != v {
			t.Fatalf("expected %q, got %q: %v", v, b, e)
		}
	}
	write(a, "base")
	a.push(t, s)
	b.pull(t, s)
	assert(b, "base")
	write(a, "aaa1")
	a.push(t, s)
	b.pull(t, s)
	assert(b, "aaa1")
	write(b, "bbb1")
	b.push(t, s)
	a.pull(t, s)
	assert(a, "bbb1")
	write(a, "aaa2")
	write(b, "bbb2")
	a.push(t, s)
	b.push(t, s)
	g := scan(t, s)
	for _, p := range []testPeer{a, b} {
		if d := plan(t, g, p.local(t)); d.Action != Conflict || len(d.Heads) != 2 {
			t.Fatal(d)
		}
	}
	assert(a, "aaa2")
	assert(b, "bbb2")
	if s.posts != 5 || len(s.objects) != 5 {
		t.Fatalf("duplicated or missing objects: %d, %d", s.posts, len(s.objects))
	}
	if e := os.Remove(b.path()); e != nil {
		t.Fatal(e)
	}
	if d := plan(t, g, b.local(t)); d.Action != HoldMissing || len(s.objects) != 5 {
		t.Fatal("delete incorrectly propagated", d)
	}
}
