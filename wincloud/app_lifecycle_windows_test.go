//go:build windows && amd64

package wincloud

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeLifecycleFixture(t *testing.T) (AppInstallation, installManifest) {
	t.Helper()
	dir := t.TempDir()
	a := AppInstallation{Directory: dir, Executable: filepath.Join(dir, "HNDCloudDrive.exe"), Config: filepath.Join(dir, "oauth-client.json")}
	cfg := `{"installed":{"client_id":"test-123.apps.googleusercontent.com","client_secret":"fixture-secret"}}`
	if e := os.WriteFile(a.Config, []byte(cfg), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(a.Executable, []byte("old-fixture-executable"), 0600); e != nil {
		t.Fatal(e)
	}
	configHash, e := installHash(a.Config, 1<<20)
	if e != nil {
		t.Fatal(e)
	}
	exeHash, e := installHash(a.Executable, 128<<20)
	if e != nil {
		t.Fatal(e)
	}
	clientHash := fileDigest([]byte("test-123.apps.googleusercontent.com"))
	m := installManifest{Product: installProduct, Version: "0.1.0-dev.25", ClientHash: clientHash, ExecutableHash: exeHash, ConfigHash: configHash}
	b, e := json.Marshal(m)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "install.json"), b, 0600); e != nil {
		t.Fatal(e)
	}
	if e = verifyInstalled(a, m); e != nil {
		t.Fatal(e)
	}
	return a, m
}
func TestAppUpdateRollbackAfterCrash(t *testing.T) {
	a, old := makeLifecycleFixture(t)
	next := []byte("new-fixture-executable")
	want := fileDigest(next)
	if e := beginAppUpdate(a, old, want); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(a.Executable, next, 0600); e != nil {
		t.Fatal(e)
	}
	if e := recoverAppUpdate(a); e != nil {
		t.Fatal(e)
	}
	if e := verifyInstalled(a, old); e != nil {
		t.Fatal(e)
	}
	_, _, pending := installUpdatePaths(a)
	if _, e := os.Stat(pending); !os.IsNotExist(e) {
		t.Fatal("pending transaction retained")
	}
}
func TestAppUpdateCommittedRecovery(t *testing.T) {
	a, old := makeLifecycleFixture(t)
	next := []byte("new-fixture-executable")
	want := fileDigest(next)
	if e := beginAppUpdate(a, old, want); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(a.Executable, next, 0600); e != nil {
		t.Fatal(e)
	}
	m := installManifest{installProduct, AppVersion, old.ClientHash, want, old.ConfigHash}
	b, _ := json.Marshal(m)
	if e := os.WriteFile(filepath.Join(a.Directory, "install.json"), b, 0600); e != nil {
		t.Fatal(e)
	}
	if e := recoverAppUpdate(a); e != nil {
		t.Fatal(e)
	}
	if e := verifyInstalled(a, m); e != nil {
		t.Fatal(e)
	}
	_, _, pending := installUpdatePaths(a)
	if _, e := os.Stat(pending); !os.IsNotExist(e) {
		t.Fatal("completed update not finalized")
	}
}
func TestAppUpdateRefusesUnknownBinary(t *testing.T) {
	a, old := makeLifecycleFixture(t)
	if e := beginAppUpdate(a, old, fileDigest([]byte("future"))); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(a.Executable, []byte("tampered executable"), 0600); e != nil {
		t.Fatal(e)
	}
	e := recoverAppUpdate(a)
	if e == nil || !strings.Contains(e.Error(), "unknown installed executable") {
		t.Fatalf("expected safe stop, got %v", e)
	}
	_, _, pending := installUpdatePaths(a)
	if _, e := os.Stat(pending); e != nil {
		t.Fatal("transaction evidence deleted")
	}
}
