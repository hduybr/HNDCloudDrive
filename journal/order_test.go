package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveOrderAfterClockRollbackAndRestart(t *testing.T) {
	dir := t.TempDir()
	q := open(t, dir)
	first := stage(t, q, "a", "v1", "old")
	// Simulate a previously fast clock, without changing the system time.
	oldID := first.ID
	first.ID = "09000000000000000000" + oldID[20:]
	data, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(q.blob(oldID), q.blob(first.ID)); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(q.manifest(first.ID), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(q.manifest(oldID)); err != nil {
		t.Fatal(err)
	}
	q = open(t, dir)
	second, changed, err := q.StageChanged("a", "v1", first.SHA256, strings.NewReader("new"))
	if err != nil || !changed {
		t.Fatal("new edit lost", err)
	}
	third := stage(t, open(t, dir), "a", "v1", "last")
	jobs, err := q.Pending()
	if err != nil || len(jobs) != 3 || jobs[0] != first || jobs[1] != second || jobs[2] != third {
		t.Fatalf("save order reversed after restart: %v %v", jobs, err)
	}
	if _, changed, err = q.StageChanged("a", "v1", first.SHA256, strings.NewReader("last")); err != nil || changed {
		t.Fatal("duplicate after rollback", err)
	}
}

func TestRecoverIntactVersionBesideDamagedManifest(t *testing.T) {
	dir := t.TempDir()
	q := open(t, dir)
	good := stage(t, q, "a", "v1", "my document")
	bad := stage(t, q, "b", "v1", "other")
	if err := os.WriteFile(q.manifest(bad.ID), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Pending(); err == nil {
		t.Fatal("unsafe queue accepted")
	}
	dst := filepath.Join(t.TempDir(), "copy")
	if err := q.RestoreCopy(good, dst); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "my document" {
		t.Fatal("wrong recovery", err)
	}
	if err := q.RestoreCopy(bad, dst+".invalid"); err == nil {
		t.Fatal("damaged manifest accepted")
	}
}

func TestRecoveryConfinesManifestLookup(t *testing.T) {
	root := t.TempDir()
	q := open(t, filepath.Join(root, "queue"))
	hash := sha256.Sum256([]byte("x"))
	job := Job{ID: "../outside", Path: "a", SHA256: hex.EncodeToString(hash[:]), Size: 1}
	b, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "outside.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "outside.blob"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = q.RestoreCopy(job, filepath.Join(root, "copy")); err == nil {
		t.Fatal("outside job accepted")
	}
}

func BenchmarkRestoreCopy64(b *testing.B) {
	q, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	var job Job
	for i := 0; i < 64; i++ {
		job, err = q.Stage("a", "v1", strings.NewReader(fmt.Sprintf("edit %d", i)))
		if err != nil {
			b.Fatal(err)
		}
	}
	dst := filepath.Join(b.TempDir(), "copy")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := q.RestoreCopy(job, dst); err != nil {
			b.Fatal(err)
		}
		if err := os.Remove(dst); err != nil {
			b.Fatal(err)
		}
	}
}

func TestFullQueueStillAcceptsUnchangedCheckpoint(t *testing.T) {
	q := open(t, t.TempDir())
	a := stage(t, q, "a", "v1", "first")
	save := func(s string) (bool, error) {
		_, changed, err := q.StageChangedLimited("a", "v1", a.SHA256, strings.NewReader(s), 2)
		return changed, err
	}
	if ok, err := save("second"); !ok || err != nil {
		t.Fatal("last slot", err)
	}
	if ok, err := save("second"); ok || err != nil {
		t.Fatal("unchanged checkpoint", err)
	}
	if ok, err := save("third"); ok || err != ErrFull {
		t.Fatal("cap not enforced", err)
	}
	count(t, q, 2)
}
