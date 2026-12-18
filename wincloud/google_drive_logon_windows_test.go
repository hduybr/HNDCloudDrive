//go:build windows && amd64

package wincloud

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoogleAutoMountStartupCommandBoundToInstalledExe(t *testing.T) {
	a, err := installedPaths()
	if err != nil {
		t.Fatal(err)
	}
	s, err := googleMountStartupCommand(a.Executable)
	if err != nil || !strings.Contains(s, "--restore-google-drive") || !strings.Contains(s, a.Executable) {
		t.Fatalf("invalid lightweight Z: restore: %q %v", s, err)
	}
	for _, path := range []string{filepath.Join(t.TempDir(), "HNDCloudDrive.exe"), "HNDCloudDrive.exe", a.Executable + "\r", a.Executable + "\n"} {
		if _, err := googleMountStartupCommand(path); err == nil {
			t.Fatalf("foreign/relative auto-start accepted: %q", path)
		}
	}
}

func TestGoogleDriveFirstLoginWillNeverMaskExistingSavedFiles(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	app, err := AppStateDir()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(filepath.Dir(app), "MyDriveReadOnly")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pending.txt"), []byte("example"), 0600); err != nil {
		t.Fatal(err)
	}
	present, err := savedPersonalRootPresent()
	if err != nil {
		t.Fatal(err)
	}
	if !present {
		t.Fatal("saved profile not detected")
	}
	if _, err := EnsurePendingGoogleDrive(filepath.Join(t.TempDir(), "invalid.exe")); err == nil {
		t.Fatal("login-only alias would hide previously saved personal Google data")
	}
}

func TestPrimaryGoogleDriveAliasNeverAcceptsForeignRoot(t *testing.T) {
	if err := ensurePrimaryGoogleZAvailable(filepath.Join(t.TempDir(), "foreign"), 0); err == nil {
		t.Fatal("unverified Windows file tree accepted as primary Z:")
	}
}
