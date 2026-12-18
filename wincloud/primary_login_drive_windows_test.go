//go:build windows && amd64

package wincloud

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPendingPrimaryLoginDriveIsSeparateFromCFAPIRoot(t *testing.T) {
	p, err := pendingGoogleRoot()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(p) || !strings.HasSuffix(p, "PrimaryGoogleSignIn") {
		t.Fatalf("invalid pending mount: %s", p)
	}
	enrolled, _, err := PreviouslyEnrolledMyDrive()
	if err == nil && strings.EqualFold(enrolled, p) {
		t.Fatal("signin directory overlaps enrolled Google Cloud Files root")
	}
}
