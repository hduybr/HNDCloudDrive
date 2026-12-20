//go:build windows

package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGuardedLocalRejectsStalePullWhenBytesRevert(t *testing.T) {
	g := newGuardedFixture(t)
	g.apply(t, "a", "", "", "base")
	a := g.revision("a", "", "base")
	stale := g.revision("stale", "a", "old!")
	graph, e := NewCatalog(a.Scope, true, []Revision{a, stale})
	if e != nil {
		t.Fatal(e)
	}
	local, _, e := g.a.Read(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	cached, e := graph.Plan(local)
	if e != nil || cached.Action != Pull || cached.ExpectedApplied != "a" {
		t.Fatalf("planner did not bind the prior receipt: %+v %v", cached, e)
	}
	g.apply(t, "b", "a", "base", "away")
	g.apply(t, "c", "b", "away", "base")
	if e := g.a.Apply(context.Background(), cached, strings.NewReader("old!")); !errors.Is(e, ErrGuardedLocal) {
		t.Fatalf("stale pull accepted after ABA: %v", e)
	}
	guardedVerify(t, g.a, "c", "base")
	if _, e := os.Stat(filepath.Join(g.recovery, "previous-stale.bak")); !os.IsNotExist(e) {
		t.Fatalf("stale pull moved working file: %v", e)
	}
}
