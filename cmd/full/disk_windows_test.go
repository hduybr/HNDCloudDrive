//go:build windows && amd64

package main

import (
	"strings"
	"testing"
	"unicode/utf16"
)

func TestFullDiskLabels(t *testing.T) {
	for _, s := range []string{"a@example.org", "b@example.org", "中文@example.org"} {
		if diskLabel(s, false) != s || diskLabel(s, true) != "RO · "+s {
			t.Fatal("account mismatch")
		}
	}
	if diskLabel("a@b\x00", false) != "Google Drive" {
		t.Fatal("unsafe label")
	}
	s := diskLabel(strings.Repeat("🌿", 18)+"@example.org", false)
	if len(utf16.Encode([]rune(s))) > 32 || !strings.HasSuffix(s, "…") {
		t.Fatal("label too long")
	}
}
