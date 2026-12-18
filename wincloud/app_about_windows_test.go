//go:build windows && amd64

package wincloud

import (
	"strings"
	"testing"
)

func TestAboutShowsBuildAndAuthor(t *testing.T) {
	text := AboutMessage()
	for _, want := range []string{"HND CloudDrive", AppVersion, "Hoàng Ngọc Duy", "Ngày giờ build:"} {
		if !strings.Contains(text, want) {
			t.Fatalf("About missing %q", want)
		}
	}
}
func TestBuildStampISODateTime(t *testing.T) {
	display, err := NormalizeBuildStamp("2026-12-02T12:00:10+07:00")
	if err != nil || display != "02/12/2026 12:00:10 +07:00" {
		t.Fatalf("invalid stamp format: %q %v", display, err)
	}
	if _, err := NormalizeBuildStamp("not-a-real-build"); err == nil {
		t.Fatal("invalid stamp accepted")
	}
}
