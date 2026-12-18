//go:build windows && amd64

package wincloud

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hnd/clouddrive/drive"
)

func TestPersonalViewerRejectsUnsyncedUnknownFilesWithoutRemovingThem(t *testing.T) {
	dir := t.TempDir()
	index := drive.NamespaceIndex{RootID: "personal-readonly-audit", Cursor: "test", Nodes: map[string]drive.NamespaceNode{}, Departed: map[string]drive.NamespaceNode{}}
	p, e := openProjectionNamed(dir, "account-readonly-audit", index, nil, true, "My Drive (Read Only)")
	if e != nil {
		t.Fatal(e)
	}
	if e = auditPersonalView(p); e != nil {
		t.Fatalf("empty personal viewer incorrectly rejected: %v", e)
	}
	path := filepath.Join(p.fs.path, "Do not lose my file.txt")
	const data = "unuploaded local data must stay intact"
	if e = os.WriteFile(path, []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
	if e = auditPersonalView(p); !errors.Is(e, ErrPersonalLocalUnsynced) {
		t.Fatalf("unsynced user-created file was silently ignored: %v", e)
	}
	report, n, e := CreatePersonalLocalReport(p)
	if e != nil || n != 1 {
		t.Fatalf("local differences report failed: count=%d err=%v", n, e)
	}
	t.Cleanup(func() { _ = os.Remove(report) })
	bReport, e := os.ReadFile(report)
	if e != nil || !strings.Contains(string(bReport), "Do not lose my file.txt") || !strings.Contains(string(bReport), "Số mục cần kiểm tra: 1") {
		t.Fatalf("local review report incomplete: %v", e)
	}
	if e = p.fs.Disconnect(); e != nil {
		t.Fatal(e)
	}
	reopened, e := openProjectionNamed(dir, "account-readonly-audit", index, nil, false, "My Drive (Read Only)")
	if e != nil {
		t.Fatalf("local files must remain accessible for recovery: %v", e)
	}
	if e = auditPersonalView(reopened); !errors.Is(e, ErrPersonalLocalUnsynced) {
		t.Fatalf("restarted viewer did not report unsynced data: %v", e)
	}
	if e = reopened.fs.Disconnect(); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(path)
	if e != nil || string(b) != data {
		t.Fatalf("unsynced user data was lost: %v", e)
	}
	if e = p.fs.Close(); e != nil {
		t.Fatal(e)
	}
}

func TestPersonalAuditNeverConfusesFixtureWithPersonalView(t *testing.T) {
	dir := t.TempDir()
	index := drive.NamespaceIndex{RootID: "generated-fixture-audit", Cursor: "test", Nodes: map[string]drive.NamespaceNode{}, Departed: map[string]drive.NamespaceNode{}}
	p, e := openProjectionNamed(dir, "generated-audit-account", index, nil, true, "Dynamic Preview")
	if e != nil {
		t.Fatal(e)
	}
	extra := filepath.Join(p.fs.path, "isolated-test.txt")
	if e = os.WriteFile(extra, []byte("file changes are expected here"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = p.fs.Disconnect(); e != nil {
		t.Fatal(e)
	}
	other, e := openProjectionNamed(dir, "generated-audit-account", index, nil, false, "Dynamic Preview")
	if e != nil {
		t.Fatalf("safe fixture was incorrectly made read-only: %v", e)
	}
	if e = other.fs.Disconnect(); e != nil {
		t.Fatal(e)
	}
	if e = p.fs.Close(); e != nil {
		t.Fatal(e)
	}
}
