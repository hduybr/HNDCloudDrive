//go:build windows && amd64

package wincloud

import (
	"path/filepath"
	"strings"
	"testing"

	"hnd/clouddrive/drive"
)

// A previously clean allowlist entry is not enough authority for ACK_DELETE.
// The exact enrolled Cloud Files identity and current dirty state must still
// be checked immediately before staging the C: recovery receipt.
func TestPersonalDeleteRechecksExactLocalPlaceholder(t *testing.T) {
	p, full := isolatedCFAPIMutationDocument(t, "My Drive (Read Only)")
	defer p.fs.Close()
	n := p.state.Applied.Nodes["safe-isolated-file"]
	if _, err := p.inspect(full, n, true); err != nil {
		t.Fatalf("isolated clean baseline unavailable: %v", err)
	}
	c := personalDeleteCandidate{node: n, path: full, root: p.state.LocalRoot}
	if err := confirmPersonalDeleteClean(c); err != nil {
		t.Fatalf("valid clean Cloud Files placeholder was refused: %v", err)
	}
	c.path = filepath.Join(p.fs.path, "different.txt")
	if err := confirmPersonalDeleteClean(c); err == nil {
		t.Fatal("missing or relocated placeholder passed stale allowlist check")
	}
	c.path = full
	c.root++
	if err := confirmPersonalDeleteClean(c); err == nil {
		t.Fatal("Cloud Files sync root replacement passed stale allowlist check")
	}
	c.root = p.state.LocalRoot
	c.node.File.SHA256 = strings.Repeat("0", 64)
	if err := confirmPersonalDeleteClean(c); err == nil {
		t.Fatal("stale content stamp passed current local deletion proof")
	}
}

func TestPersonalDeleteRechecksCurrentEmptyDirectory(t *testing.T) {
	p, full := isolatedPersonalEmptyFolder(t)
	n := p.state.Applied.Nodes["isolated-empty-folder"]
	c := personalDeleteCandidate{node: n, path: full, root: p.state.LocalRoot}
	if err := confirmPersonalDeleteClean(c); err != nil {
		t.Fatalf("clean empty enrolled folder was refused: %v", err)
	}
	c.node.File.MimeType = "application/octet-stream"
	size := int64(0)
	c.node.File.Size = &size
	if err := confirmPersonalDeleteClean(c); err == nil {
		t.Fatal("mismatched folder/file metadata passed delete guard")
	}
	c.node = n
	c.node.File.MimeType = drive.FolderMime
	c.root++
	if err := confirmPersonalDeleteClean(c); err == nil {
		t.Fatal("wrong Windows sync root passed directory delete guard")
	}
}
