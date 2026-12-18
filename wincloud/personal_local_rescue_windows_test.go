//go:build windows && amd64

package wincloud

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"hnd/clouddrive/drive"
)

func newIsolatedRecoveryViewer(t *testing.T) *dynamicProjection {
	t.Helper()
	raw := drive.NamespaceIndex{RootID: "isolated-recovery-root", Cursor: "test",
		Nodes: map[string]drive.NamespaceNode{}, Departed: map[string]drive.NamespaceNode{}}
	p, e := openProjectionNamed(t.TempDir(), "isolated-recovery-account", raw, nil, true, "My Drive (Read Only)")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := p.fs.Close(); e != nil {
			t.Errorf("isolated root cleanup failed: %v", e)
		}
	})
	return p
}

func TestVerifiedLocalRecoveryKeepsTwoCopiesAndReopensGoogleFeed(t *testing.T) {
	// The recovery move is intentionally atomic and same-volume.
	t.Setenv("LOCALAPPDATA", t.TempDir())
	p := newIsolatedRecoveryViewer(t)
	const name = "Important-not-uploaded.docx"
	original := filepath.Join(p.fs.path, name)
	bytesOriginal := bytes.Repeat([]byte("PRIVATE-LOCAL-CONTENT-"), 1200)
	if e := os.WriteFile(original, bytesOriginal, 0600); e != nil {
		t.Fatal(e)
	}
	if e := auditPersonalView(p); !errors.Is(e, ErrPersonalLocalUnsynced) {
		t.Fatalf("unuploaded local data was ignored: %v", e)
	}
	recovery, count, e := RescueUnknownPersonalFiles(p)
	if e != nil || count != 1 {
		t.Fatalf("failed to rescue locally-generated original: %d %v", count, e)
	}
	if _, e = os.Lstat(original); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("local duplicate still blocking Google feed after explicit rescue")
	}
	if e := auditPersonalView(p); e != nil {
		t.Fatalf("verified local recovery still blocks My Drive feed: %v", e)
	}
	itemDir := filepath.Join(recovery, "item-001")
	manifest, e := os.ReadFile(filepath.Join(itemDir, "RECEIPT.json"))
	if e != nil {
		t.Fatal(e)
	}
	var receipt personalRecoveryReceipt
	if e = json.Unmarshal(manifest, &receipt); e != nil || receipt.Schema != 1 ||
		receipt.OriginalRelative != name || receipt.Size != int64(len(bytesOriginal)) {
		t.Fatalf("recovery receipt unreadable: %v %+v", e, receipt)
	}
	for _, path := range []string{receipt.OriginalFile, receipt.VerifiedBackup} {
		body, e := os.ReadFile(path)
		if e != nil || !bytes.Equal(body, bytesOriginal) {
			t.Fatalf("personal content not preserved at recovery path: %v", e)
		}
	}
	if p.fs.Fetches() != 0 {
		t.Fatal("local recovery unexpectedly hydrated a Google file")
	}
}

func TestLocalRecoveryRefusesUntrustedScopesAndUnknownDirectories(t *testing.T) {
	p := newIsolatedRecoveryViewer(t)
	folder := filepath.Join(p.fs.path, "unknown-folder")
	if e := os.Mkdir(folder, 0700); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(folder, "save-me.docx")
	if e := os.WriteFile(file, []byte("no deletion"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, _, e := RescueUnknownPersonalFiles(p); e == nil {
		t.Fatal("unknown directory tree was moved without manual review")
	}
	if b, e := os.ReadFile(file); e != nil || string(b) != "no deletion" {
		t.Fatal("untrusted local folder or its file was lost")
	}
	fixture := drive.NamespaceIndex{RootID: "other-root", Cursor: "test", Nodes: map[string]drive.NamespaceNode{}, Departed: map[string]drive.NamespaceNode{}}
	wp, e := openProjectionNamed(t.TempDir(), "fixture", fixture, nil, true, "Dynamic Preview")
	if e != nil {
		t.Fatal(e)
	}
	defer wp.fs.Close()
	if _, _, e := RescueUnknownPersonalFiles(wp); e == nil {
		t.Fatal("local recovery incorrectly allowed a writable cloud scope")
	}
}
