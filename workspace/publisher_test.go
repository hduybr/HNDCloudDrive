package workspace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hnd/clouddrive/journal"
)

var lostAck = errors.New("create response lost")

type savedObject struct {
	rev  Revision
	data string
}
type fakeStore struct {
	reserve, posts int
	objects        map[string]savedObject
	drop           bool
	readErr        error
}

func (f *fakeStore) Reserve(_ context.Context, _ Scope) (string, error) {
	f.reserve++
	return fmt.Sprintf("object-%d", f.reserve), nil
}
func (f *fakeStore) Read(_ context.Context, s Scope, id string) (Revision, io.ReadCloser, error) {
	if f.readErr != nil {
		return Revision{}, nil, f.readErr
	}
	o, ok := f.objects[id]
	if !ok {
		return Revision{}, nil, ErrObjectMissing
	}
	if o.rev.Scope != s {
		return Revision{}, nil, ErrInvalidGraph
	}
	return o.rev, io.NopCloser(strings.NewReader(o.data)), nil
}
func (f *fakeStore) Create(_ context.Context, r Revision, src io.Reader) error {
	f.posts++
	if _, exists := f.objects[r.ObjectID]; exists {
		return errors.New("duplicate create")
	}
	b, e := io.ReadAll(src)
	if e != nil {
		return e
	}
	f.objects[r.ObjectID] = savedObject{r, string(b)}
	if f.drop {
		f.drop = false
		return lostAck
	}
	return nil
}

func TestPublisherResumeSameIDAfterLostCreateResponse(t *testing.T) {
	qdir, idir := t.TempDir(), t.TempDir()
	q, e := journal.Open(qdir)
	if e != nil {
		t.Fatal(e)
	}
	j, e := q.Stage("note.txt", "old", strings.NewReader("made offline"))
	if e != nil {
		t.Fatal(e)
	}
	remote := &fakeStore{objects: map[string]savedObject{}, drop: true}
	p := Publisher{Scope: scope, DocumentName: "note.txt", IntentDir: idir, Provider: remote}
	if ok, e := q.FlushOne(context.Background(), p); ok || !errors.Is(e, lostAck) {
		t.Fatal(ok, e)
	}
	q, e = journal.Open(qdir)
	if e != nil {
		t.Fatal(e)
	}
	pending, e := q.Pending()
	if e != nil || len(pending) != 1 || pending[0] != j {
		t.Fatal(pending, e)
	}
	p = Publisher{Scope: scope, DocumentName: "note.txt", IntentDir: idir, Provider: remote}
	if ok, e := q.FlushOne(context.Background(), p); !ok || e != nil {
		t.Fatal(ok, e)
	}
	o := remote.objects["object-1"]
	if remote.posts != 1 || remote.reserve != 1 || len(remote.objects) != 1 || o.data != "made offline" || o.rev.ID != j.ID || o.rev.Parent != "old" {
		t.Fatal(remote, o)
	}
	if pending, e = q.Pending(); e != nil || len(pending) != 0 {
		t.Fatal(pending, e)
	}
}
func TestPublisherMismatchAndPermissionFailureKeepQueuedBytes(t *testing.T) {
	for _, mode := range []string{"unexpected bytes", "scope drift", "permission denied", "corrupt intent"} {
		t.Run(mode, func(t *testing.T) {
			q, e := journal.Open(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			j, e := q.Stage("note.txt", "old", strings.NewReader("original"))
			if e != nil {
				t.Fatal(e)
			}
			idir := t.TempDir()
			remote := &fakeStore{objects: map[string]savedObject{}, drop: true}
			p := Publisher{Scope: scope, DocumentName: "note.txt", IntentDir: idir, Provider: remote}
			if ok, e := q.FlushOne(context.Background(), p); ok || !errors.Is(e, lostAck) {
				t.Fatal(ok, e)
			}
			o := remote.objects["object-1"]
			switch mode {
			case "unexpected bytes":
				o.data = "modified"
			case "scope drift":
				o.rev.Scope.Workspace = "other"
			case "permission denied":
				remote.readErr = errors.New("access denied")
			case "corrupt intent":
				if e = os.WriteFile(filepath.Join(idir, j.ID+".json"), []byte("malformed"), 0600); e != nil {
					t.Fatal(e)
				}
			}
			remote.objects["object-1"] = o
			if ok, e := q.FlushOne(context.Background(), p); ok || e == nil {
				t.Fatal("accepted unverified object")
			}
			if remote.posts != 1 || remote.reserve != 1 {
				t.Fatal("extra write or reservation")
			}
			dst := filepath.Join(t.TempDir(), "restored")
			if e = q.RestoreCopy(j, dst); e != nil {
				t.Fatal(e)
			}
			if b, e := os.ReadFile(dst); e != nil || string(b) != "original" {
				t.Fatal(string(b), e)
			}
		})
	}
}

type brokenSnapshot struct{}

func (brokenSnapshot) Read([]byte) (int, error) { return 0, errors.New("snapshot read failed") }

func TestPublisherValidatesSnapshotBeforeReserveOrCreate(t *testing.T) {
	q, e := journal.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	j, e := q.Stage("note.txt", "old", strings.NewReader("good"))
	if e != nil {
		t.Fatal(e)
	}
	s := &fakeStore{objects: map[string]savedObject{}}
	p := Publisher{Scope: scope, DocumentName: "note.txt", IntentDir: t.TempDir(), Provider: s}
	for _, src := range []io.Reader{nil, strings.NewReader("evil"), strings.NewReader("lo"), strings.NewReader("good!"), brokenSnapshot{}} {
		if p.Put(context.Background(), j, src) == nil {
			t.Fatal("bad immutable upload accepted")
		}
		if s.reserve != 0 || s.posts != 0 {
			t.Fatal("bad snapshot could allocate or poison an ID")
		}
	}
	if ok, e := q.FlushOne(context.Background(), p); !ok || e != nil {
		t.Fatal(ok, e)
	}
	if s.reserve != 1 || s.posts != 1 || s.objects["object-1"].data != "good" {
		t.Fatal("good snapshot not published once")
	}
}
