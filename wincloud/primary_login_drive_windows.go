//go:build windows && amd64

package wincloud

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

const pendingGoogleShortcutName = "Đăng nhập Google.lnk"

func pendingGoogleRoot() (string, error) {
	app, err := AppStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(app), "PrimaryGoogleSignIn"), nil
}

func verifiedPendingGoogleRoot(root string) bool {
	expected, err := pendingGoogleRoot()
	if err != nil || !strings.EqualFold(filepath.Clean(root), filepath.Clean(expected)) {
		return false
	}
	if err := privateDir(root); err != nil {
		return false
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) > 1 {
		return false
	}
	for _, entry := range entries {
		if entry.Name() != pendingGoogleShortcutName {
			return false
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > 16384 {
			return false
		}
	}
	return true
}

func PendingGoogleSignInDrive() bool {
	target, exists, err := currentDosTarget('Z')
	if err != nil || !exists {
		return false
	}
	root, err := pendingGoogleRoot()
	return err == nil && isOwnSubstMapping(target, root) && verifiedPendingGoogleRoot(root)
}

func installPendingGoogleShortcut(executable string) error {
	root, err := pendingGoogleRoot()
	if err != nil || !verifiedPendingGoogleRoot(root) {
		return errors.New("Google login directory is not HND-owned")
	}
	if !filepath.IsAbs(executable) || filepath.Base(executable) != "HNDCloudDrive.exe" {
		return errors.New("invalid HND sign-in executable")
	}
	if info, err := os.Lstat(executable); err != nil || !info.Mode().IsRegular() {
		return errors.New("installed HND executable missing")
	}
	link := filepath.Join(root, pendingGoogleShortcutName)
	script := `$ErrorActionPreference='Stop'; $w=New-Object -ComObject WScript.Shell; $p=$env:HND_LINK; $s=$w.CreateShortcut($p); if((Test-Path -LiteralPath $p) -and ($s.TargetPath -ne $env:HND_EXE -or $s.Arguments -ne '--login-primary')){throw 'Shortcut belongs to another installation'}; $s.TargetPath=$env:HND_EXE; $s.Arguments='--login-primary'; $s.IconLocation=$env:HND_EXE+',0'; $s.Description='Đăng nhập Google Drive'; $s.Save(); $v=$w.CreateShortcut($p); if($v.TargetPath -ne $env:HND_EXE -or $v.Arguments -ne '--login-primary'){throw 'HND sign-in shortcut check failed'}`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "HND_LINK="+link, "HND_EXE="+executable)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	if err = cmd.Run(); err != nil {
		return errors.New("could not create HND sign-in shortcut")
	}
	return nil
}

// An empty, private sign-in folder can appear at Z: directly after installation.
// No Google credentials, cloud content, or CFAPI enrollment is invented.
// Windows double-click opens this folder with the sign-in shortcut; its
// shortcut opens the existing Google OAuth browser flow.
func EnsurePendingGoogleDrive(executable string) (string, error) {
	if _, _, err := PreviouslyEnrolledMyDrive(); err == nil {
		return "", nil
	}
	if saved, err := savedPersonalRootPresent(); err != nil {
		return "", err
	} else if saved {
		return "", errors.New("existing Google Drive state needs recovery; refusing replacement with login-only Z:")
	}
	root, err := pendingGoogleRoot()
	if err != nil {
		return "", err
	}
	app, err := AppStateDir()
	if err != nil {
		return "", err
	}
	base := filepath.Dir(app)
	if err = os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	if err = privateDir(base); err != nil {
		return "", err
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	if !verifiedPendingGoogleRoot(root) {
		return "", errors.New("unknown local data in login directory")
	}
	if err = installPendingGoogleShortcut(executable); err != nil {
		return "", err
	}
	lease, err := acquirePreview(filepath.Join(base, "DriveLetterMap"))
	if err != nil {
		return "", err
	}
	defer lease.Close()
	target, exists, err := currentDosTarget('Z')
	if err != nil {
		return "", err
	}
	if exists {
		if isOwnSubstMapping(target, root) {
			return "Z:", nil
		}
		return "", errors.New("Z: already belongs to a different Windows drive")
	}
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return "", err
	}
	if cloudLetterOccupied('Z', mask) {
		return "", errors.New("Z: occupied by Windows")
	}
	if output, e := exec.Command("subst.exe", "Z:", root).CombinedOutput(); e != nil {
		return "", fmt.Errorf("cannot map initial Google sign-in Z: %w (%s)", e, strings.TrimSpace(string(output)))
	}
	actual, mapped, err := currentDosTarget('Z')
	if err != nil || !mapped || !isOwnSubstMapping(actual, root) {
		return "", errors.New("initial Google sign-in mapping failed identity verification")
	}
	// Use Windows' default icon for the sign-in placeholder. The real
	// account-bound Google icon is registered only after CFAPI enrollment;
	// no stale pending-root icon ownership can block that transition.
	return "Z:", nil
}

// Only release the login-only alias after the real account-bound CFAPI root
// has been created and checked. Never release any other app's Windows drive.
func releasePendingGoogleAlias() error {
	root, err := pendingGoogleRoot()
	if err != nil {
		return err
	}
	app, err := AppStateDir()
	if err != nil {
		return err
	}
	lease, err := acquirePreview(filepath.Join(filepath.Dir(app), "DriveLetterMap"))
	if err != nil {
		return err
	}
	defer lease.Close()
	target, exists, err := currentDosTarget('Z')
	if err != nil || !exists || !isOwnSubstMapping(target, root) {
		return err
	}
	if !verifiedPendingGoogleRoot(root) {
		return errors.New("pending Z: contains unexpected user data")
	}
	if out, e := exec.Command("subst.exe", "Z:", "/d").CombinedOutput(); e != nil {
		return fmt.Errorf("cannot release sign-in alias: %w (%s)", e, strings.TrimSpace(string(out)))
	}
	_, still, err := currentDosTarget('Z')
	if err != nil || still {
		return errors.New("sign-in alias removal not verified")
	}
	return nil
}
