//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hnd/clouddrive/drive"
)

func singleNativeDoc(t *testing.T) (drive.NamespaceIndex, drive.NamespaceIndex) {
	t.Helper()
	raw := drive.NamespaceIndex{
		RootID: "google-doc-root-test", Cursor: "token",
		Nodes: map[string]drive.NamespaceNode{"workspace-document-1": {
			File:   drive.File{ID: "workspace-document-1", Name: "Budget", MimeType: "application/vnd.google-apps.document", Version: "7"},
			Parent: "google-doc-root-test", LocalName: "Budget",
		}}, Departed: map[string]drive.NamespaceNode{},
	}
	projected, e := drive.ProjectWorkspaceLinks(raw)
	if e != nil {
		t.Fatal(e)
	}
	return raw, projected
}
func TestPersonalWorkspaceLinkHydrationRequiresNoGoogleNetwork(t *testing.T) {
	_, view := singleNativeDoc(t)
	f := view.Nodes["workspace-document-1"].File
	src := personalHydration{client: nil, account: "test-account"}
	reader, e := src.Download(context.Background(), f)
	if e != nil {
		t.Fatalf("local Workspace link unexpectedly needs OAuth or Google HTTP: %v", e)
	}
	body, e := io.ReadAll(reader)
	reader.Close()
	if e != nil || !strings.Contains(string(body), "https://drive.google.com/open?id=workspace-document-1") {
		t.Fatalf("bad offline Workspace shortcut: %v", e)
	}
	bad := f
	bad.SHA256 = strings.Repeat("0", 64)
	if _, e = src.Download(context.Background(), bad); !errors.Is(e, drive.ErrRemoteChanged) {
		t.Fatalf("changed shortcut digest accepted: %v", e)
	}
}
func TestGoogleWorkspaceLinkInRealWindowsCFAPI(t *testing.T) {
	_, view := singleNativeDoc(t)
	dir := t.TempDir()
	p, e := openProjectionNamed(dir, "isolated-account-for-links", view, personalHydration{}, true, "My Drive (Read Only)")
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if e := p.fs.Close(); e != nil {
			t.Errorf("cannot unregister isolated Cloud Files link root: %v", e)
		}
	}()
	report, e := p.reconcile(view, false)
	if e != nil || report.Created != 1 {
		t.Fatalf("native link not projected in CFAPI: %+v %v", report, e)
	}
	n := p.state.Applied.Nodes["workspace-document-1"]
	full, e := projectionPath(p.fs.path, p.state.Applied, n.File.ID)
	if e != nil {
		t.Fatal(e)
	}
	if filepath.Ext(full) != ".url" {
		t.Fatalf("not an Explorer URL shortcut: %q", full)
	}
	bytes, e := os.ReadFile(full)
	if e != nil {
		t.Fatalf("Windows CFAPI did not hydrate shortcut: %v", e)
	}
	original, e := drive.WorkspaceLinkBytes(n.File.ID)
	if e != nil || string(bytes) != string(original) {
		t.Fatal("CFAPI shortcut bytes mismatch")
	}
	p.fs.SetOffline(true)
	offline, e := os.ReadFile(full)
	if e != nil || string(offline) != string(original) {
		t.Fatalf("offline Workspace shortcut not readable: %v", e)
	}
	if got := p.fs.provider.cache.Stats().Downloads; got != 1 {
		t.Fatalf("offline open made an unexpected network/cache download: %d", got)
	}
}
