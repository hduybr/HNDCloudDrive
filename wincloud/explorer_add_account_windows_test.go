//go:build windows && amd64

package wincloud

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestHNDExplorerContextFilterNeverAdvertisesPhysicalDrive(t *testing.T) {
	expr, e := driveVerbAQS([]string{"X", "Z", "V"})
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(expr, "C:") || strings.Contains(expr, "D:") ||
		!strings.Contains(expr, `System.ItemPathDisplay:="X:\"`) ||
		!strings.Contains(expr, `System.ItemPathDisplay:="Z:\"`) ||
		!strings.Contains(expr, `System.ItemPathDisplay:="V:\"`) {
		t.Fatalf("unsafe HND drive filter: %q", expr)
	}
	for _, letters := range [][]string{{"C"}, {"Z", "Z"}, {"not-a-letter"}, {}} {
		if _, e := driveVerbAQS(letters); e == nil {
			t.Fatalf("untrusted Explorer filter accepted: %+v", letters)
		}
	}
}
func TestAdditionalGoogleRootsAreIdentityScopedAndNeverReusePrimaryRoot(t *testing.T) {
	first, e := additionalGoogleDir("account-123")
	if e != nil {
		t.Fatal(e)
	}
	second, e := additionalGoogleDir("account-456")
	if e != nil {
		t.Fatal(e)
	}
	if first == second || !strings.Contains(first, "GoogleAccounts") || !strings.Contains(second, "GoogleAccounts") {
		t.Fatalf("Google account disk roots collided: %q / %q", first, second)
	}
	primary, e := AppStateDir()
	if e != nil {
		t.Fatal(e)
	}
	if first == filepath.Join(filepath.Dir(primary), "MyDriveReadOnly") || first == filepath.Join(filepath.Dir(primary), "AppPreview") {
		t.Fatal("additional account path overlaps primary or test root")
	}
	if _, e := additionalGoogleDir("../invalid"); e == nil {
		t.Fatal("account id path injection admitted")
	}
	if _, e := additionalGoogleDir(""); e == nil {
		t.Fatal("blank account id accepted")
	}
	if e := validateAdditionalRoot(filepath.Join(t.TempDir(), "Other"), "account-123", 1); e == nil {
		t.Fatal("foreign Google directory was adopted without verified ledger")
	}
}
func TestExplorerActionNeverStartsOAuthFromPhysicalDrive(t *testing.T) {
	for _, source := range []string{"C:\\", "D:\\", "C:\\Windows", "Z:\\work.txt", "../danger", ""} {
		if e := VerifyAddAccountSourceDrive(source); e == nil {
			t.Fatalf("invalid or non-HND drive accepted for account login: %q", source)
		}
	}
}
