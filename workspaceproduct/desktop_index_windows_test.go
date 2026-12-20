//go:build windows

package workspaceproduct

import (
	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopDocumentIndexModeNeverFallsBackAfterLoss(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Workspace")
	d, err := ProvisionDesktopState(dir, "account-known")
	if err != nil {
		t.Fatal(err)
	}
	if ix, err := d.OpenDocumentIndex(); err != nil || ix != nil {
		t.Fatal("must support true legacy absence", err)
	}
	if _, err = d.SealDocumentIndex(); err == nil {
		t.Fatal("unbound anchor accepted")
	}
	b := gdrive.Binding{Scope: workspace.Scope{Workspace: d.WorkspaceID(), Document: gdrive.WorkspaceIndexDocument}, PermissionID: d.PermissionID(), FolderID: "reserved-folder"}
	if _, err = d.SealWorkspaceAnchor(b); err != nil {
		t.Fatal(err)
	}
	if _, err = d.SealDocumentIndex(); err != nil {
		t.Fatal(err)
	}
	if ix, err := d.OpenDocumentIndex(); err != nil || ix == nil {
		t.Fatal("sealed index not reopened", err)
	}
	if _, err = d.SealDocumentIndex(); err != nil {
		t.Fatal("exact retry failed", err)
	}
	if err = os.Rename(filepath.Join(dir, desktopIndexDir), filepath.Join(dir, "MovedIndex")); err != nil {
		t.Fatal(err)
	}
	if ix, err := d.OpenDocumentIndex(); err == nil || ix != nil {
		t.Fatal("lost sealed state allowed fallback")
	}
}
