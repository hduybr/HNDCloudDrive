//go:build windows && amd64

package wincloud

import (
	"hnd/clouddrive/drive"
	"testing"
)

func TestAtomicSaveOnlyMatchesExactEnrolledBaseline(t *testing.T) {
	old := drive.NamespaceNode{File: drive.File{ID: "known-id", Name: "Office.docx"}, Parent: "root", LocalName: "Office.docx"}
	data := []byte("replacement")
	m := drive.NamespaceMutation{Kind: "update", ID: "known-id", Parent: "root", Name: "Office.docx", Before: old, Size: int64(len(data)), SHA256: namespaceHash(string(data))}
	intent := localProjectionIntent{Key: "new-ntfs-key", Mutation: m, Data: data}
	replacement := projectionLocalInfo{Key: intent.Key, ID: "", Data: data}
	p := &dynamicProjection{}
	if !p.matchLocal(intent, replacement) {
		t.Fatal("safe atomic replace must match existing cloud ID")
	}
	bad := intent
	bad.Mutation.Before.File.ID = "different"
	if p.matchLocal(bad, replacement) {
		t.Fatal("unbound cloud identity admitted")
	}
	bad = intent
	bad.Mutation.Kind = "move"
	if p.matchLocal(bad, replacement) {
		t.Fatal("ordinary file cannot impersonate cloud move")
	}
	bad = intent
	bad.Mutation.Before.LocalName = "aliased-name"
	if p.matchLocal(bad, replacement) {
		t.Fatal("fallback alias adopted")
	}
	bad = intent
	bad.Key = "different-ntfs-key"
	if p.matchLocal(bad, replacement) {
		t.Fatal("changed NTFS object adopted")
	}
	bad = intent
	changed := replacement
	changed.Data = []byte("new bytes")
	if p.matchLocal(bad, changed) {
		t.Fatal("changed bytes adopted")
	}
}
