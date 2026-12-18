//go:build windows && amd64

package wincloud

import (
	"hnd/clouddrive/drive"
	"strings"
	"testing"
)

func TestZeroByteProjectionAdmission(t *testing.T) {
	zero := int64(0)
	file := drive.File{
		ID: "zero-test-file", Name: "empty.txt", MimeType: "application/octet-stream", Version: "1",
		Size: &zero, SHA256: namespaceHash(""),
	}
	file.Capabilities.CanDownload = true
	n := drive.NamespaceNode{File: file, Parent: "root", LocalName: "empty.txt"}
	if !eligibleProjection(n) {
		t.Fatal("known empty binary must appear in Explorer")
	}
	if shouldHydratePin(fileAttributePinned, nativeInfo{size: 0, stamp: file.SHA256, partial: true}, 0, false) {
		t.Fatal("empty file must never issue a data hydration callback")
	}
	bad := n
	neg := int64(-1)
	bad.File.Size = &neg
	if eligibleProjection(bad) {
		t.Fatal("negative file size admitted")
	}
	bad = n
	bad.File.MimeType = "application/vnd.google-apps.document"
	if eligibleProjection(bad) {
		t.Fatal("Google Docs must use a separate type-specific adapter")
	}
	bad = n
	bad.File.SHA256 = strings.Repeat("a", 64)
	if !eligibleProjection(bad) {
		t.Fatal("valid checksum shape rejected")
	}
	bad.File.SHA256 = ""
	if eligibleProjection(bad) {
		t.Fatal("missing checksum admitted")
	}
}
