//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCloudDriveLetterOrderAndOccupiedSystemDrives(t *testing.T) {
	if cloudLetterPreference(true) != "ZXVTRPNLJHF" ||
		cloudLetterPreference(false) != "XVTRPNLJHF" {
		t.Fatal("drive assignment must start with Z for My Drive and X for generated test")
	}
	mask := uint32(1<<('C'-'A') | 1<<('D'-'A') | 1<<('Z'-'A'))
	if !cloudLetterOccupied('Z', mask) || cloudLetterOccupied('X', mask) ||
		!cloudLetterOccupied('C', mask) || !cloudLetterOccupied('D', mask) {
		t.Fatal("occupied physical letters not protected")
	}
	for _, invalid := range []byte{'A' - 1, 'Z' + 1, '0'} {
		if !cloudLetterOccupied(invalid, 0) {
			t.Fatalf("invalid drive %q accepted", invalid)
		}
	}
}
func TestCloudDriveOnlyAdoptsExactSubstTarget(t *testing.T) {
	root := filepath.Join("C:\\Users\\example\\AppData\\Local", "HNDCloudDrive", "MyDriveReadOnly", "My Drive (Read Only)")
	target := `\??\` + root
	if !isOwnSubstMapping(target, root) {
		t.Fatalf("known own SUBST root rejected: %q", target)
	}
	if !isOwnSubstMapping(strings.ToUpper(target), root) {
		t.Fatal("DOS case-folding failed")
	}
	for _, other := range []string{
		`\Device\HarddiskVolume3`,
		`\??\C:\Users\other\CloudRoot`,
		`\??\C:\Users\example\AppData\Local\HNDCloudDrive\MyDriveReadOnly\Other`,
		root,
	} {
		if isOwnSubstMapping(other, root) {
			t.Fatalf("unowned mapping accepted: %s", other)
		}
	}
}
func TestHNDPreviewDuplicateLaunchKeepsSingleOwner(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "existing")
	lease, err := acquirePreview(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, err := acquirePreview(dir)
	if again != nil {
		again.Close()
		t.Fatal("duplicate queue owner admitted")
	}
	if !errors.Is(err, ErrPreviewAlreadyRunning) {
		t.Fatalf("duplicate queue owner not classified: %v", err)
	}
	lease.Close()
	next, err := acquirePreview(dir)
	if err != nil {
		t.Fatalf("queue owner never released: %v", err)
	}
	next.Close()
}
func TestHNDStartupFailureClassificationAndRedaction(t *testing.T) {
	if startupFailureCode(ErrPreviewAlreadyRunning) != "ALREADY_RUNNING" {
		t.Fatal("wrong duplicate startup error")
	}
	if startupFailureCode(context.DeadlineExceeded) != "CONNECTION_TIMEOUT" {
		t.Fatal("wrong network timeout code")
	}
	if startupFailureCode(windows.ERROR_ACCESS_DENIED) == "ALREADY_RUNNING" {
		t.Fatal("permission denied misclassified")
	}
	if startupFailureCode(errors.New("projection ledger corrupted")) != "LOCAL_RECOVERY" {
		t.Fatal("recovery case missing")
	}
	sample := "https://bad.invalid/oauth?access_token=secret refresh_token=also-secret Bearer dont-log-this\n"
	got := safeDiagnosticReason(errors.New(sample))
	if strings.Contains(got, "access_token=") || strings.Contains(got, "refresh_token=") || strings.Contains(got, "also-secret") || strings.Contains(got, "dont-log-this") || strings.Contains(got, "https://") {
		t.Fatalf("startup error leaked credential material: %q", got)
	}
	if strings.Contains(got, "\n") {
		t.Fatalf("startup error was multiline: %q", got)
	}
	if _, err := os.Stat(filepath.Join(t.TempDir(), "no-credentials")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("fixture unexpected")
	}
}
