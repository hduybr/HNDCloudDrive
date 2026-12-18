//go:build windows

package drive

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

type reclaimMetadata map[string]File

func (m reclaimMetadata) Metadata(_ context.Context, id string) (File, error) {
	f, ok := m[id]
	if !ok {
		return File{}, errors.New("missing remote fixture")
	}
	return f, nil
}
func TestReclaimProtectsActiveAndPinnedCopies(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	c, e := OpenManagedCache(dir, 12, 2)
	if e != nil {
		t.Fatal(e)
	}
	a, b, d, n := fixture("aaaa", "1"), fixture("bbbb", "1"), fixture("dddd", "1"), fixture("nnnn", "1")
	a.ID = "pinned"
	b.ID = "busy"
	d.ID = "clean"
	n.ID = "new"
	for _, f := range []File{a, b, d} {
		body := map[string]string{"pinned": "aaaa", "busy": "bbbb", "clean": "dddd"}[f.ID]
		check(t, c, f, &fixtureSource{body: body}, body)
	}
	busy, e := c.Open(ctx, b, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer busy.Close()
	policy := ReclaimPolicy{Clean: []File{a, b, d}, KeepIDs: map[string]bool{a.ID: true}}
	remote := reclaimMetadata{a.ID: a, b.ID: b, d.ID: d}
	f, report, e := c.OpenReclaiming(ctx, n, &fixtureSource{body: "nnnn"}, policy, remote)
	if e != nil {
		t.Fatal(e)
	}
	f.Close()
	if report.Files != 1 || report.Bytes != 4 || report.Protected != 1 || c.Stats().StoredBytes != 12 {
		t.Fatalf("unexpected reclaim: %+v %+v", report, c.Stats())
	}
	check(t, c, a, nil, "aaaa")
	data, e := io.ReadAll(busy)
	if e != nil || string(data) != "bbbb" {
		t.Fatal("active reader lost")
	}
	if f, e = c.Open(ctx, d, nil); e == nil {
		f.Close()
		t.Fatal("clean candidate not reclaimed")
	}
	check(t, c, n, nil, "nnnn")
	// Reopen accounting must match disk, and the evicted object may be
	// restored on demand without claiming it was available offline.
	busy.Close()
	c, e = OpenManagedCache(dir, 12, 2)
	if e != nil {
		t.Fatal(e)
	}
	if c.Stats().StoredBytes != 12 {
		t.Fatal("reclaim accounting not durable")
	}
	f, report, e = c.OpenReclaiming(ctx, d, &fixtureSource{body: "dddd"}, ReclaimPolicy{Clean: []File{n}, KeepIDs: map[string]bool{a.ID: true, b.ID: true}}, reclaimMetadata{n.ID: n})
	if e != nil {
		t.Fatal(e)
	}
	f.Close()
	if report.Files != 1 {
		t.Fatal("clean refill did not reclaim")
	}
	check(t, c, d, nil, "dddd")
}
func TestReclaimRefusesChangedRemoteAndUnknownPayloads(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	c, e := OpenManagedCache(dir, 8, 1)
	if e != nil {
		t.Fatal(e)
	}
	a := fixture("aaaa", "1")
	a.ID = "changed"
	b := fixture("bbbb", "1")
	b.ID = "conflict"
	check(t, c, a, &fixtureSource{body: "aaaa"}, "aaaa")
	check(t, c, b, &fixtureSource{body: "bbbb"}, "bbbb")
	changed := fixture("zzzz", "2")
	changed.ID = a.ID
	n := fixture("nnnn", "1")
	n.ID = "new"
	_, r, e := c.OpenReclaiming(ctx, n, &fixtureSource{body: "nnnn"}, ReclaimPolicy{Clean: []File{a}, KeepIDs: map[string]bool{b.ID: true}}, reclaimMetadata{a.ID: changed})
	if !errors.Is(e, ErrCacheBudget) || r.Files != 0 || r.Unavailable != 1 {
		t.Fatalf("changed remote not protected: %+v %v", r, e)
	}
	check(t, c, a, nil, "aaaa")
	check(t, c, b, nil, "bbbb")
	// An unexpected filesystem artifact is never a candidate.
	p := filepath.Join(dir, "unknown.blob")
	if e = os.WriteFile(p, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	c, e = OpenManagedCache(dir, 12, 1)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = c.Reclaim(ctx, 4, ReclaimPolicy{Clean: nil, KeepIDs: map[string]bool{}}, reclaimMetadata{}); !errors.Is(e, ErrCacheBudget) {
		t.Fatal(e)
	}
	if b, e := os.ReadFile(p); e != nil || string(b) != "keep" {
		t.Fatal("unlisted payload changed")
	}
}
