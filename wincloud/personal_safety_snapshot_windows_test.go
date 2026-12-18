//go:build windows && amd64

package wincloud

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestUnknownPersonalFileAutomaticallyBackedUpOnCWithoutCloudOrMove(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	p := newIsolatedRecoveryViewer(t)
	original := filepath.Join(p.fs.path, "notes-not-synced.docx")
	old := bytes.Repeat([]byte("local edit should never disappear "), 128)
	if e := os.WriteFile(original, old, 0600); e != nil {
		t.Fatal(e)
	}
	made, e := BackupUnknownPersonalFiles(p)
	if e != nil || made != 1 {
		t.Fatalf("original local content not backed up: count=%d err=%v", made, e)
	}
	data, e := os.ReadFile(original)
	if e != nil || !bytes.Equal(data, old) {
		t.Fatal("silent C: backup modified the user's original")
	}
	cache, e := os.UserCacheDir()
	if e != nil {
		t.Fatal(e)
	}
	snapshots := filepath.Join(cache, "HNDCloudDrive", "SafetySnapshots")
	copies, e := filepath.Glob(filepath.Join(snapshots, "*", "*.blob"))
	if e != nil || len(copies) != 1 {
		t.Fatalf("expected one private snapshot: %d %v", len(copies), e)
	}
	saved, e := os.ReadFile(copies[0])
	if e != nil || !bytes.Equal(saved, old) {
		t.Fatal("C: backup bytes do not match source")
	}
	made, e = BackupUnknownPersonalFiles(p)
	if e != nil || made != 0 {
		t.Fatalf("background rescan wrote duplicate snapshot: count=%d err=%v", made, e)
	}
	fresh := bytes.Repeat([]byte("updated, previously-not-cloud-synced "), 128)
	if e = os.WriteFile(original, fresh, 0600); e != nil {
		t.Fatal(e)
	}
	made, e = BackupUnknownPersonalFiles(p)
	if e != nil || made != 1 {
		t.Fatalf("second content version not preserved: %d %v", made, e)
	}
	copies, e = filepath.Glob(filepath.Join(snapshots, "*", "*.blob"))
	if e != nil || len(copies) != 2 {
		t.Fatal("new backup replaced previous private safety copy")
	}
	foundOld, foundNew := false, false
	for _, path := range copies {
		saved, e = os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		if bytes.Equal(saved, old) {
			foundOld = true
		}
		if bytes.Equal(saved, fresh) {
			foundNew = true
		}
	}
	if !foundOld || !foundNew {
		t.Fatal("C: backups did not preserve both independent content versions")
	}
	data, e = os.ReadFile(original)
	if e != nil || !bytes.Equal(data, fresh) {
		t.Fatal("background backup unexpectedly moved or changed source")
	}
}

func TestUnknownPersonalSafetyBackupNeverAdoptsWritableScope(t *testing.T) {
	p := &dynamicProjection{}
	if _, e := BackupUnknownPersonalFiles(p); e == nil {
		t.Fatal("unsafe personal viewer snapshot accepted nil projection")
	}
}
