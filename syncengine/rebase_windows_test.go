//go:build windows

package syncengine

import (
	"context"
	"testing"
)

func TestMetadataOnlyVersionAdvanceRebasesPendingSaves(t *testing.T) {
	e, f, p, q, c := setup(t)
	stage(t, e, f, "a.txt", "first local save")
	stage(t, e, f, "a.txt", "second local save")
	remoteEdit(f, "A", "3", "base")
	if err := e.Cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	e, err := Open(p, State{}, q, c, f, f)
	if err != nil {
		t.Fatal(err)
	}
	s := e.Snapshot().Files["a.txt"]
	pending, err := q.Pending()
	if err != nil || len(pending) != 0 || s.Conflict != "" || f.body["A"] != "second local save" || f.uploads != 2 {
		t.Fatalf("metadata-only change mishandled: %+v pending=%d uploads=%d err=%v", s, len(pending), f.uploads, err)
	}
}
