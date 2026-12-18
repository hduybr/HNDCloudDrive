package journal

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreAfterRestartPreservesBothVersions(t *testing.T) {
	dir := t.TempDir()
	q := open(t, dir)
	a := stage(t, q, "doc", "1", "old")
	stage(t, q, "doc", "1", "new")
	q = open(t, dir)
	dst := filepath.Join(t.TempDir(), "restored.txt")
	if err := q.RestoreCopy(a, dst); err != nil {
		t.Fatal(err)
	}
	if b, e := os.ReadFile(dst); e != nil || string(b) != "old" {
		t.Fatalf("wrong snapshot: %v", e)
	}
	count(t, q, 2)
}
func TestRestoreCannotOverwrite(t *testing.T) {
	q := open(t, t.TempDir())
	j := stage(t, q, "doc", "1", "edit")
	dst := filepath.Join(t.TempDir(), "target")
	if e := os.WriteFile(dst, []byte("mine"), 0600); e != nil {
		t.Fatal(e)
	}
	if q.RestoreCopy(j, dst) == nil {
		t.Fatal("replaced target")
	}
	if b, e := os.ReadFile(dst); e != nil || string(b) != "mine" {
		t.Fatalf("existing file changed: %v", e)
	}
	count(t, q, 1)
}
func TestRestoreRefusesCorruptionAndUnboundJob(t *testing.T) {
	q := open(t, t.TempDir())
	j := stage(t, q, "doc", "1", "safe")
	dst := filepath.Join(t.TempDir(), "target")
	fake := j
	fake.BaseVersion = "2"
	if q.RestoreCopy(fake, dst) == nil {
		t.Fatal("accepted unbound job")
	}
	if q.RestoreCopy(j, filepath.Join(q.dir, "foreign.json")) == nil {
		t.Fatal("wrote inside journal")
	}
	if e := os.WriteFile(q.blob(j.ID), []byte("oops"), 0600); e != nil {
		t.Fatal(e)
	}
	if q.RestoreCopy(j, dst) == nil {
		t.Fatal("restored damaged bytes")
	}
	if files, e := os.ReadDir(filepath.Dir(dst)); e != nil || len(files) != 0 {
		t.Fatal("leaked incomplete restore")
	}
	count(t, q, 1)
}
