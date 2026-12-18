//go:build windows && amd64

package wincloud

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// This lightweight Run entry restores the locally owned Z: alias after a
// Windows sign-in. It does NOT authenticate with Google, upload, start a sync
// worker, or change the user's separate background-sync startup preference.
const googleMountStartupName = "HNDCloudDriveRestoreZ"

func googleMountStartupCommand(executable string) (string, error) {
	a, err := installedPaths()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(executable) || !strings.EqualFold(filepath.Clean(executable), filepath.Clean(a.Executable)) ||
		strings.ContainsAny(executable, "\"\r\n\x00") {
		return "", errors.New("Google Z auto-mount requires exact installed HND executable")
	}
	return "\"" + executable + "\" --restore-google-drive", nil
}

func registerGoogleMountStartup(executable string) error {
	command, err := googleMountStartupCommand(executable)
	if err != nil {
		return err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, startupKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	value, _, err := k.GetStringValue(googleMountStartupName)
	if err == nil {
		if value != command {
			return errors.New("Google Z restore startup entry belongs to another installation")
		}
		return nil
	}
	if !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return k.SetStringValue(googleMountStartupName, command)
}

// EnablePrimaryBackgroundSyncAfterFirstLogin adds background synchronization
// only after the user's first successful Google consent. Do not enable it at
// install time: a Windows logon before consent must never launch OAuth.
// Later tray opt-out is preserved because this is not called for saved sessions.
func EnablePrimaryBackgroundSyncAfterFirstLogin() error {
	a, err := installedPaths()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(exe), filepath.Clean(a.Executable)) {
		return errors.New("first-login background sync requires the installed HND application")
	}
	if _, err := InstalledConfig(); err != nil {
		return err
	}
	command, err := startupCommandFor(a.Executable, a.Config, "--worker-my-drive-view")
	if err != nil {
		return err
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, startupKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	previous, _, err := k.GetStringValue(appStartupName)
	if err == nil {
		if previous != command {
			return errors.New("Google background sync startup entry belongs to another installation")
		}
		return nil
	}
	if !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return k.SetStringValue(appStartupName, command)
}

func unregisterGoogleMountStartup(executable string) error {
	command, err := googleMountStartupCommand(executable)
	if err != nil {
		return err
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, startupKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	value, _, err := k.GetStringValue(googleMountStartupName)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if value != command {
		return errors.New("foreign Google drive startup entry retained")
	}
	return k.DeleteValue(googleMountStartupName)
}

// savedPersonalRootPresent discriminates a genuinely new Windows account
// from a corrupt/interrupted prior Google enrollment. Never mask the latter
// with a fresh login-only Z: directory that could hide unsynced local files.
func savedPersonalRootPresent() (bool, error) {
	app, err := AppStateDir()
	if err != nil {
		return false, err
	}
	dir := filepath.Join(filepath.Dir(app), "MyDriveReadOnly")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, fmt.Errorf("cannot inspect saved Google Drive: %w", err)
	}
	return len(entries) > 0, nil
}

// ensurePrimaryGoogleZAvailable verifies a first-party registered root before
// changing any mapping. Never move real Google Drive to a fallback letter
// just because a physical/foreign Z: exists; that would surprise users.
func ensurePrimaryGoogleZAvailable(root string, id uint64) error {
	if id == 0 || root == "" {
		return errors.New("unverified Google Drive root")
	}
	actualID, err := rootIdentity(root)
	if err != nil || actualID != id {
		return errors.New("Google Drive Cloud Files registration changed")
	}
	target, exists, err := currentDosTarget('Z')
	if err != nil {
		return err
	}
	if !exists {
		return nil
	}
	if isOwnSubstMapping(target, root) {
		return nil
	}
	pending, e := pendingGoogleRoot()
	if e != nil {
		return e
	}
	if isOwnSubstMapping(target, pending) {
		return releasePendingGoogleAlias()
	}
	return errors.New("Z: belongs to a different Windows drive; leave it untouched")
}

// AssignPrimaryGoogleZ maps the enrolled account only to the user's required
// Z: alias and never allocates another Google letter on an unrelated drive.
// The existing per-user map lock and CFAPI-root verification are retained.
func AssignPrimaryGoogleZ(root string, registeredRoot uint64) (CloudDriveLetter, error) {
	if err := ensurePrimaryGoogleZAvailable(root, registeredRoot); err != nil {
		return CloudDriveLetter{}, err
	}
	mapped, err := AssignCloudDriveLetter(root, registeredRoot, true)
	if err != nil {
		return mapped, err
	}
	if mapped.Letter != "Z:" {
		return mapped, errors.New("Google Drive Z: cannot be reserved; another HND mapping may need migration")
	}
	return mapped, nil
}

// RestoreInstalledGoogleDriveLetter has no network or OAuth calls and is
// intended for the user's lightweight HKCU Run entry after Windows sign-in.
func RestoreInstalledGoogleDriveLetter() (string, error) {
	a, err := installedPaths()
	if err != nil {
		return "", err
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(filepath.Clean(exe), filepath.Clean(a.Executable)) {
		return "", errors.New("Google drive restore must run from installed HND application")
	}
	if _, err = InstalledConfig(); err != nil {
		return "", err
	}
	if root, id, rootErr := PreviouslyEnrolledMyDrive(); rootErr == nil {
		mapped, err := AssignPrimaryGoogleZ(root, id)
		if err != nil {
			return "", err
		}
		if mapped.Letter != "Z:" {
			return mapped.Letter, errors.New("Z: belongs to a different Windows drive; Google root preserved")
		}
		if err := RegisterDriveAddAccountVerb(a.Executable); err != nil {
			return mapped.Letter, err
		}
		return mapped.Letter, nil
	}
	if saved, err := savedPersonalRootPresent(); err != nil {
		return "", err
	} else if saved {
		return "", errors.New("saved Google Drive root needs repair; refusing to replace it with a login-only drive")
	}
	letter, err := EnsurePendingGoogleDrive(a.Executable)
	if err != nil {
		return "", err
	}
	if letter != "Z:" {
		return letter, errors.New("first-login Z: was not mounted")
	}
	if err := RegisterDriveAddAccountVerb(a.Executable); err != nil {
		return letter, err
	}
	return letter, nil
}
