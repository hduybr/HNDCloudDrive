//go:build windows

package gdrive

import (
	"context"
	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSealedProductDocumentDurableAndClosed(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	src := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "fixture"})
	anchor := Binding{Scope: workspace.Scope{Workspace: "product", Document: WorkspaceIndexDocument}, FolderID: "anchor", PermissionID: "verified"}
	f := &productDriveFixture{t: t, anchor: anchor, files: map[string]map[string]any{}}
	key := strings.Repeat("a", 64)
	if _, e := openSealedDocument(ctx, src, dir, anchor, key, false, f); e == nil || f.reserved != 0 {
		t.Fatal("no-consent/open made a binding", e)
	}
	a, e := openSealedDocument(ctx, src, dir, anchor, key, true, f)
	if e != nil || f.reserved != 1 || f.posts != 1 {
		t.Fatal("fresh sealed enrollment", e)
	}
	b, e := openSealedDocument(ctx, src, dir, anchor, key, true, f)
	if e != nil || a.Binding() != b.Binding() || f.reserved != 1 || f.posts != 1 {
		t.Fatal("same enrollment not reopened", e)
	}
	delete(f.files, b.Binding().FolderID)
	if _, e = openSealedDocument(ctx, src, dir, anchor, key, true, f); e == nil || f.reserved != 1 || f.posts != 1 {
		t.Fatal("missing former cloud folder recreated", e)
	}
	if e = os.Remove(filepath.Join(dir, key, trialBindName)); e != nil {
		t.Fatal(e)
	}
	if _, e = openSealedDocument(ctx, src, dir, anchor, key, true, f); e == nil || f.reserved != 1 || f.posts != 1 {
		t.Fatal("missing authenticated state allowed remote contact", e)
	}
}
