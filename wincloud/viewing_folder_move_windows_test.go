//go:build windows && amd64

package wincloud

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"hnd/clouddrive/drive"
)

func TestGuardedCloudViewerMovesVerifiedRemoteDirectoryAndChildren(t *testing.T) {
	data := []byte("isolated-nested-file")
	h := sha256.Sum256(data)
	size := int64(len(data))
	f := drive.File{ID: "isolated-nested-file-id", Name: "nested.txt", MimeType: "text/plain",
		Version: "1", Size: &size, SHA256: hex.EncodeToString(h[:])}
	f.Capabilities.CanDownload = true
	index := drive.NamespaceIndex{RootID: "isolated-folder-root", Cursor: "test",
		Nodes: map[string]drive.NamespaceNode{
			"folder-ID": {File: drive.File{ID: "folder-ID", Name: "Old Folder", MimeType: drive.FolderMime, Version: "1"},
				Parent: "isolated-folder-root", LocalName: "Old Folder"},
			f.ID: {File: f, Parent: "folder-ID", LocalName: "nested.txt"},
		}, Departed: map[string]drive.NamespaceNode{}}
	p, e := openProjectionNamed(t.TempDir(), "isolated-folder-account", index, nil, true, "My Drive (Read Only)")
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if e := p.fs.Close(); e != nil {
			t.Errorf("closing isolated folder root: %v", e)
		}
	}()
	result, e := p.reconcile(index, false)
	if e != nil || result.Created != 2 {
		t.Fatalf("cannot create isolated folder: %+v %v", result, e)
	}
	old := filepath.Join(p.fs.path, "Old Folder", "nested.txt")
	if _, e = os.Lstat(old); e != nil {
		t.Fatal(e)
	}
	next := copyProjection(p.state.Applied)
	dir := next.Nodes["folder-ID"]
	dir.File.Name = "New Folder"
	dir.LocalName = "New Folder"
	dir.File.Version = "2"
	next.Nodes["folder-ID"] = dir
	result, e = p.reconcile(next, false)
	if e != nil || result.Moved != 1 {
		t.Fatalf("verified remote folder move refused: %+v %v", result, e)
	}
	if _, e = os.Lstat(old); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("original folder child not relocated")
	}
	newFile := filepath.Join(p.fs.path, "New Folder", "nested.txt")
	if _, e = os.Lstat(newFile); e != nil {
		t.Fatalf("nested child lost: %v", e)
	}
	if e = p.fs.FetchError(); e != nil {
		t.Fatalf("provider reported folder callback failure: %v", e)
	}
}
