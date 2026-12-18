package drive

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func nativeIndexFixture() NamespaceIndex {
	length := int64(12)
	return NamespaceIndex{RootID: "drive-root-testing", Cursor: "real-change-cursor",
		Nodes: map[string]NamespaceNode{
			"google-sheet-1":  {File: File{ID: "google-sheet-1", Name: "Plan", MimeType: "application/vnd.google-apps.spreadsheet", Version: "31"}, Parent: "drive-root-testing", LocalName: "Plan"},
			"google-doc-2":    {File: File{ID: "google-doc-2", Name: "Report", MimeType: "application/vnd.google-apps.document", Version: "32"}, Parent: "drive-root-testing", LocalName: "Report"},
			"binary-file-3":   {File: File{ID: "binary-file-3", Name: "Plan.url", MimeType: "application/octet-stream", Version: "2", Size: &length}, Parent: "drive-root-testing", LocalName: "Plan.url"},
			"native-folder-4": {File: File{ID: "native-folder-4", Name: "Directory", MimeType: FolderMime, Version: "4"}, Parent: "drive-root-testing", LocalName: "Directory"},
			"native-slide-5":  {File: File{ID: "native-slide-5", Name: "Deck", MimeType: "application/vnd.google-apps.presentation", Version: "12"}, Parent: "native-folder-4", LocalName: "Deck"},
		}, Departed: map[string]NamespaceNode{}}
}

func TestProjectWorkspaceLinksHasNoCloudWritesAndPreservesBinaryFile(t *testing.T) {
	raw := nativeIndexFixture()
	if e := raw.Validate(DefaultNamespaceLimits()); e != nil {
		t.Fatal(e)
	}
	projected, e := ProjectWorkspaceLinks(raw)
	if e != nil {
		t.Fatal(e)
	}
	if projected.Cursor != raw.Cursor || projected.RootID != raw.RootID {
		t.Fatal("cloud change cursor or root mutated")
	}
	if raw.Nodes["google-sheet-1"].File.MimeType != "application/vnd.google-apps.spreadsheet" {
		t.Fatal("raw Google native metadata was mutated")
	}
	if raw.Nodes["google-sheet-1"].File.Size != nil {
		t.Fatal("raw native size unexpectedly added")
	}
	if projected.Nodes["binary-file-3"].LocalName != "Plan.url" {
		t.Fatalf("existing binary collision was moved: %#v", projected.Nodes["binary-file-3"])
	}
	if projected.Nodes["native-folder-4"].File.MimeType != FolderMime {
		t.Fatal("folder converted into shortcut")
	}
	for _, id := range []string{"google-doc-2", "google-sheet-1", "native-slide-5"} {
		node := projected.Nodes[id]
		if node.File.MimeType != WorkspaceLinkMime || !strings.HasSuffix(node.LocalName, ".url") ||
			node.LocalName != node.File.Name || node.File.Size == nil || !node.File.Capabilities.CanDownload {
			t.Fatalf("incorrect Google-native projection for %s: %+v", id, node)
		}
		content, e := WorkspaceLinkBytes(id)
		if e != nil {
			t.Fatal(e)
		}
		if int64(len(content)) != *node.File.Size {
			t.Fatal("shortcut length mismatch")
		}
		sha := sha256.Sum256(content)
		md := md5.Sum(content)
		if node.File.SHA256 != hex.EncodeToString(sha[:]) || node.File.MD5 != hex.EncodeToString(md[:]) {
			t.Fatal("shortcut checksum mismatch")
		}
		if !strings.Contains(string(content), "https://drive.google.com/open?id="+id) ||
			strings.Contains(string(content), "Bearer ") || strings.Contains(string(content), "access_token") {
			t.Fatal("shortcut does not point at fixed Google host or leaks credentials")
		}
	}
	if projected.Nodes["google-sheet-1"].LocalName == "Plan.url" {
		t.Fatal("link replaced original binary name")
	}
	if projected.Nodes["native-slide-5"].Parent != "native-folder-4" {
		t.Fatal("nested native link lost folder")
	}
	again, e := ProjectWorkspaceLinks(raw)
	if e != nil {
		t.Fatal(e)
	}
	for id, n := range projected.Nodes {
		if n.LocalName != again.Nodes[id].LocalName {
			t.Fatal("native links not deterministic")
		}
	}
}

func TestWorkspaceLinksRejectUntrustedDriveIDsAndInvalidCatalog(t *testing.T) {
	for _, id := range []string{"", "foo?next=https://evil.test/", "../../exfil", "line\r\nURL=https://evil.test"} {
		if _, e := WorkspaceLinkBytes(id); e == nil {
			t.Fatalf("unsafe Workspace ID accepted: %q", id)
		}
	}
	bad := nativeIndexFixture()
	bad.Nodes["google-doc-2"] = NamespaceNode{File: File{ID: "bad/unsafe", Name: "Report", MimeType: "application/vnd.google-apps.document", Version: "32"}, Parent: "drive-root-testing", LocalName: "Report"}
	if _, e := ProjectWorkspaceLinks(bad); e == nil {
		t.Fatal("invalid native catalog accepted")
	}
}

func TestWorkspaceLinkProjectionPreservesCloudChangesVersion(t *testing.T) {
	raw := nativeIndexFixture()
	before, e := ProjectWorkspaceLinks(raw)
	if e != nil {
		t.Fatal(e)
	}
	doc := raw.Nodes["google-doc-2"]
	doc.File.Version = "33"
	raw.Nodes["google-doc-2"] = doc
	after, e := ProjectWorkspaceLinks(raw)
	if e != nil {
		t.Fatal(e)
	}
	if before.Nodes["google-doc-2"].File.SHA256 != after.Nodes["google-doc-2"].File.SHA256 {
		t.Fatal("metadata-only Google version regenerated unrelated shortcut bytes")
	}
	if before.Nodes["google-doc-2"].File.Version == after.Nodes["google-doc-2"].File.Version {
		t.Fatal("Google file version lost from projection")
	}
}
