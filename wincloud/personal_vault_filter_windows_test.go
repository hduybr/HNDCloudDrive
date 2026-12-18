//go:build windows && amd64

package wincloud

import (
	"testing"

	"hnd/clouddrive/drive"
)

func TestRecoveryVaultItemsAndPendingDeletesStayInvisibleOnZ(t *testing.T) {
	raw := drive.NamespaceIndex{RootID: "root-g", Cursor: "good", Nodes: map[string]drive.NamespaceNode{},
		Departed: map[string]drive.NamespaceNode{}}
	folder := drive.File{ID: "vaultID", Name: "HND CloudDrive Recovery", Version: "1", MimeType: drive.FolderMime}
	regular := drive.File{ID: "unrelated", Name: "Important.txt", Version: "1", MimeType: "text/plain"}
	previous := drive.File{ID: "pending-delete", Name: "Delete.txt", Version: "1", MimeType: "text/plain"}
	nested := drive.File{ID: "inside-vault", Name: "From-old-location.txt", Version: "1", MimeType: "text/plain"}
	insideDir := drive.File{ID: "deep-folder", Name: "Nested", Version: "1", MimeType: drive.FolderMime}
	raw.Nodes[folder.ID] = drive.NamespaceNode{File: folder, Parent: raw.RootID, LocalName: folder.Name}
	raw.Nodes[regular.ID] = drive.NamespaceNode{File: regular, Parent: raw.RootID, LocalName: regular.Name}
	raw.Nodes[previous.ID] = drive.NamespaceNode{File: previous, Parent: raw.RootID, LocalName: previous.Name}
	raw.Nodes[insideDir.ID] = drive.NamespaceNode{File: insideDir, Parent: folder.ID, LocalName: insideDir.Name}
	raw.Nodes[nested.ID] = drive.NamespaceNode{File: nested, Parent: insideDir.ID, LocalName: nested.Name}
	intent := VaultRecord{Schema: 1, Account: "test-account", RootID: raw.RootID,
		VaultID: folder.ID, Before: raw.Nodes[previous.ID], State: "pending"}
	seen, e := visiblePersonalGoogleIndex(raw, folder.ID, []VaultRecord{intent})
	if e != nil {
		t.Fatal(e)
	}
	if len(seen.Nodes) != 1 || seen.Nodes[regular.ID].File.ID != regular.ID {
		t.Fatalf("vault or pending items shown to user: %+v", seen.Nodes)
	}
	if len(raw.Nodes) != 5 {
		t.Fatal("Google raw catalog was modified by local privacy filter")
	}
	restored := intent
	restored.State = "restored"
	visible, e := visiblePersonalGoogleIndex(raw, folder.ID, []VaultRecord{restored})
	if e != nil {
		t.Fatal(e)
	}
	if len(visible.Nodes) != 2 || visible.Nodes[previous.ID].File.ID != previous.ID {
		t.Fatal("restored Google item remained hidden")
	}
	forbidden := intent
	forbidden.RootID = "wrong-google-account"
	if _, e = visiblePersonalGoogleIndex(raw, folder.ID, []VaultRecord{forbidden}); e == nil {
		t.Fatal("cross-account recovery record allowed to hide unrelated user data")
	}
}
