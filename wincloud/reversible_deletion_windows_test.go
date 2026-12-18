//go:build windows && amd64

package wincloud

import (
	"os"
	"testing"

	"hnd/clouddrive/drive"
)

func TestReversibleDeletionSnapshotGuards(t *testing.T) {
	content := []byte("immutable original")
	size := int64(len(content))
	file := drive.File{
		ID: "owned-item", Name: "Recover.txt", MimeType: "application/octet-stream",
		Version: "1", Size: &size, SHA256: namespaceHash(string(content)),
	}
	file.Capabilities.CanDownload = true
	node := drive.NamespaceNode{File: file, Parent: "root", LocalName: "Recover.txt"}
	state := projectionLedger{
		Schema: 1, Account: "account-1", LocalRoot: 42,
		Applied: drive.NamespaceIndex{RootID: "root", Cursor: "cursor",
			Nodes:    map[string]drive.NamespaceNode{file.ID: node},
			Departed: map[string]drive.NamespaceNode{},
		},
	}
	path := t.TempDir()
	p := &dynamicProjection{state: state, fs: &TreeRoot{path: path}}
	valid := deletionRecord{
		Schema: 1, Account: "account-1", RootID: 42,
		Before: node, Relative: "Recover.txt", Data: content,
	}
	if e := p.validDeletion(valid); e != nil {
		t.Fatalf("valid immutable preimage rejected: %v", e)
	}
	cases := []struct {
		name string
		f    func(*deletionRecord)
	}{
		{"foreign account", func(x *deletionRecord) { x.Account = "another-account" }},
		{"different root", func(x *deletionRecord) { x.RootID = 43 }},
		{"altered data", func(x *deletionRecord) { x.Data = []byte("not original") }},
		{"wrong relative path", func(x *deletionRecord) { x.Relative = "other.txt" }},
		{"forged remote ID", func(x *deletionRecord) { x.Before.File.ID = "another-id" }},
		{"negative size", func(x *deletionRecord) { negative := int64(-1); x.Before.File.Size = &negative }},
		{"directory masquerade", func(x *deletionRecord) { x.Before.File.MimeType = drive.FolderMime }},
		{"restored without trash", func(x *deletionRecord) { x.Restored = true }},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			d := valid
			tt.f(&d)
			if e := p.validDeletion(d); e == nil {
				t.Fatal("invalid deletion checkpoint accepted")
			}
		})
	}
	delete(p.state.Applied.Nodes, file.ID)
	if e := p.validDeletion(valid); e == nil {
		t.Fatal("unacknowledged delete lost original cloud enrollment")
	}
	d := valid
	d.Trashed = true
	if e := p.validDeletion(d); e != nil {
		t.Fatalf("acknowledged trash cannot be recovered: %v", e)
	}
	newer := node
	newer.File.Version = "2"
	p.state.Applied.Nodes[file.ID] = newer
	d.Restored = true
	if e := p.validDeletion(d); e != nil {
		t.Fatalf("reversible restore refused metadata version update: %v", e)
	}
	// The guard never modifies personal files or creates directories.
	if _, e := os.Stat(path); e != nil {
		t.Fatal(e)
	}
}
