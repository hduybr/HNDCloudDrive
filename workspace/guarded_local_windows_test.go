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

type guardedFixture struct {
	work, recovery string
	ledger         *ReceiptLedger
	a              *GuardedLocal
}

func newGuardedFixture(t *testing.T) guardedFixture {
	t.Helper()
	dir := t.TempDir()
	w, r := filepath.Join(dir, "work"), filepath.Join(dir, "apply")
	if e := os.Mkdir(w, 0700); e != nil {
		t.Fatal(e)
	}
	key, e := GuardedLocalRootKey(w)
	if e != nil {
		t.Fatal(e)
	}
	l, e := OpenReceiptLedger(filepath.Join(dir, "receipts"), LedgerBinding{
		Scope: Scope{"trial", "note"}, AccountKey: strings.Repeat("a", 64), FolderID: "folder", LocalRootKey: key,
	}, true)
	if e != nil {
		t.Fatal(e)
	}
	a, e := OpenGuardedLocal(w, r, l, true)
	if e != nil {
		t.Fatal(e)
	}
	return guardedFixture{w, r, l, a}
}
func (g guardedFixture) target() string { return filepath.Join(g.work, guardedNote) }
func (g guardedFixture) revision(id, prev, body string) Revision {
	return Revision{Scope: g.ledger.binding.Scope, ID: id, ObjectID: id + "_object", Parent: prev, Content: bytesOf(body)}
}
func (g guardedFixture) apply(t *testing.T, id, prev, before, after string) {
	t.Helper()
	if e := g.a.Apply(context.Background(), g.decision(id, prev, before, after), strings.NewReader(after)); e != nil {
		t.Fatal(e)
	}
}
func (g guardedFixture) decision(id, prev, before, after string) Decision {
	d := Decision{Action: Pull, Head: g.revision(id, prev, after), ExpectedApplied: prev, RequireAbsent: prev == ""}
	if prev != "" {
		d.Expected = bytesOf(before)
	}
	return d
}
func (g guardedFixture) restart(t *testing.T) *GuardedLocal {
	t.Helper()
	ledger, e := OpenReceiptLedger(g.ledger.dir, g.ledger.binding, false)
	if e != nil {
		t.Fatal(e)
	}
	a, e := OpenGuardedLocal(g.work, g.recovery, ledger, false)
	if e != nil {
		t.Fatal(e)
	}
	return a
}
func guardedVerify(t *testing.T, a *GuardedLocal, id, want string) {
	t.Helper()
	l, b, e := a.Read(context.Background())
	if e != nil || !l.Present || l.Pending || l.Applied != id || string(b) != want {
		t.Fatalf("working and receipt mismatch: %+v, %q, %v", l, b, e)
	}
}
func guardedBytes(t *testing.T, path, want string) {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil || string(b) != want {
		t.Fatalf("unexpected file bytes %q: %v", b, e)
	}
}
func TestGuardedLocalRoundTrip(t *testing.T) {
	g := newGuardedFixture(t)
	g.apply(t, "a", "", "", "base")
	guardedVerify(t, g.a, "a", "base")
	g.apply(t, "b", "a", "base", "next")
	guardedVerify(t, g.restart(t), "b", "next")
	guardedBytes(t, filepath.Join(g.recovery, "previous-b.bak"), "base")
}
func TestGuardedLocalRestartAtEveryBoundary(t *testing.T) {
	for _, point := range []string{"intent", "displaced", "promoted", "receipt"} {
		t.Run(point, func(t *testing.T) {
			g := newGuardedFixture(t)
			g.apply(t, "a", "", "", "base")
			crash := errors.New("interrupted")
			g.a.stopAfter = func(p string) error {
				if p == point {
					return crash
				}
				return nil
			}
			e := g.a.Apply(context.Background(), g.decision("b", "a", "base", "next"), strings.NewReader("next"))
			if !errors.Is(e, crash) {
				t.Fatalf("no interruption: %v", e)
			}
			a := g.restart(t)
			if l, _, e := a.Read(context.Background()); e != nil || !l.Pending {
				t.Fatalf("no durable apply marker: %+v %v", l, e)
			}
			if e = a.Resume(context.Background()); e != nil {
				t.Fatal(e)
			}
			if e = a.Resume(context.Background()); e != nil {
				t.Fatal(e)
			}
			guardedVerify(t, a, "b", "next")
			guardedBytes(t, filepath.Join(g.recovery, "previous-b.bak"), "base")
		})
	}
}
func TestGuardedLocalRejectsDirtyAndWrongBody(t *testing.T) {
	g := newGuardedFixture(t)
	g.apply(t, "a", "", "", "base")
	d := g.decision("b", "a", "base", "next")
	if e := g.a.Apply(context.Background(), d, strings.NewReader("fake")); e == nil {
		t.Fatal("wrong bytes accepted")
	}
	if e := os.WriteFile(g.target(), []byte("edit"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := g.a.Apply(context.Background(), d, strings.NewReader("next")); e == nil {
		t.Fatal("same-size user edit overwritten")
	}
	guardedVerify(t, g.a, "a", "edit")
}
func TestGuardedLocalRefusesFileLinksAndBusyEditor(t *testing.T) {
	g := newGuardedFixture(t)
	g.apply(t, "a", "", "", "base")
	d := g.decision("b", "a", "base", "next")
	linked := filepath.Join(filepath.Dir(g.work), "other-note")
	if e := os.Link(g.target(), linked); e != nil {
		t.Fatal(e)
	}
	if e := g.a.Apply(context.Background(), d, strings.NewReader("next")); e == nil {
		t.Fatal("hardlink accepted")
	}
	guardedBytes(t, linked, "base")
	if e := os.Remove(linked); e != nil {
		t.Fatal(e)
	}
	f, e := os.OpenFile(g.target(), os.O_RDWR, 0600)
	if e != nil {
		t.Fatal(e)
	}
	if e = g.a.Apply(context.Background(), d, strings.NewReader("next")); e == nil {
		t.Fatal("file with active writer overwritten")
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	guardedVerify(t, g.a, "a", "base")
}
func TestGuardedLocalNeverReplacesRecreatedDestination(t *testing.T) {
	g := newGuardedFixture(t)
	g.apply(t, "a", "", "", "base")
	g.a.stopAfter = func(p string) error {
		if p == "displaced" {
			return os.WriteFile(g.target(), []byte("next"), 0600)
		}
		return nil
	}
	if e := g.a.Apply(context.Background(), g.decision("b", "a", "base", "next"), strings.NewReader("next")); e == nil {
		t.Fatal("accepted replaced destination")
	}
	a := g.restart(t)
	if e := a.Resume(context.Background()); e == nil {
		t.Fatal("accepted foreign inode on restart")
	}
	guardedBytes(t, g.target(), "next")
	guardedBytes(t, filepath.Join(g.recovery, "previous-b.bak"), "base")
	if l, _, e := a.Read(context.Background()); e != nil || !l.Pending || l.Applied != "a" {
		t.Fatalf("foreign bytes were incorrectly committed: %+v %v", l, e)
	}
}
func TestGuardedLocalRootReplacementAndUnmanagedSeed(t *testing.T) {
	g := newGuardedFixture(t)
	if e := os.WriteFile(g.target(), []byte("base"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := g.a.Apply(context.Background(), g.decision("a", "", "", "base"), strings.NewReader("base")); e == nil {
		t.Fatal("adopted unmanaged bytes")
	}
	if e := os.Rename(g.work, g.work+"-original"); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(g.work, 0700); e != nil {
		t.Fatal(e)
	}
	if _, _, e := g.a.Read(context.Background()); e == nil {
		t.Fatal("root identity changed but was accepted")
	}
	guardedBytes(t, filepath.Join(g.work+"-original", guardedNote), "base")
}
