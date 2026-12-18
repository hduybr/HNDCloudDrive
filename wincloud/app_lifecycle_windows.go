//go:build windows && amd64

package wincloud

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	previousExeName      = "HNDCloudDrive.previous.exe"
	previousManifestName = "install.previous.json"
	updateRecordName     = "install.pending.json"
)

type appUpdateRecord struct {
	Before       installManifest
	AfterHash    string
	ManifestHash string
}

func installSafeHash(path string, max int64) (string, error) {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	return installHash(path, max)
}

func validHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, e := hex.DecodeString(s)
	return e == nil && strings.ToLower(s) == s
}
func fileDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func installUpdatePaths(a AppInstallation) (string, string, string) {
	return filepath.Join(a.Directory, previousExeName),
		filepath.Join(a.Directory, previousManifestName),
		filepath.Join(a.Directory, updateRecordName)
}
func cleanAppUpdate(a AppInstallation) error {
	exeBackup, manifestBackup, record := installUpdatePaths(a)
	for _, p := range []string{exeBackup, manifestBackup, record} {
		if e := os.Remove(p); e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
	}
	return nil
}

// Update is explicitly staged before replacing the executable. If the process
// terminates between the two durable moves, the next Setup run can recover
// the exact previously verified binary and manifest, without touching data.
func beginAppUpdate(a AppInstallation, old installManifest, newExeHash string) (err error) {
	exeBackup, manifestBackup, record := installUpdatePaths(a)
	for _, p := range []string{exeBackup, manifestBackup, record} {
		if _, e := os.Lstat(p); !errors.Is(e, os.ErrNotExist) {
			return errors.New("pending installer recovery must complete before updating")
		}
	}
	priorHash, e := installHash(filepath.Join(a.Directory, "install.json"), 4096)
	if e != nil {
		return e
	}
	if e = copyInstallFile(a.Executable, exeBackup, 128<<20, old.ExecutableHash, false); e != nil {
		return e
	}
	defer func() {
		if err != nil {
			// This defer runs only for an in-process error before publishing
			// the journal. A hard crash leaves either staged file untouched.
			if _, e := os.Lstat(record); errors.Is(e, os.ErrNotExist) {
				_ = os.Remove(exeBackup)
				_ = os.Remove(manifestBackup)
			}
		}
	}()
	if e = copyInstallFile(filepath.Join(a.Directory, "install.json"), manifestBackup, 4096, priorHash, false); e != nil {
		return e
	}
	txn := appUpdateRecord{Before: old, AfterHash: newExeHash, ManifestHash: priorHash}
	raw, e := json.Marshal(txn)
	if e != nil {
		return e
	}
	if e = installWrite(record, strings.NewReader(string(raw)), 4096, fileDigest(raw), false); e != nil {
		return e
	}
	return nil
}

// Recovery is fail closed: only the old/new binary digests and known manifest
// shapes are acceptable. Never infer a recovery action from an unknown file.
func recoverAppUpdate(a AppInstallation) error {
	exeBackup, manifestBackup, record := installUpdatePaths(a)
	raw, e := os.ReadFile(record)
	if errors.Is(e, os.ErrNotExist) {
		// A crash before publication of the record left old installation
		// untouched. Remove only authenticated stale staging copies.
		b1, e1 := installSafeHash(exeBackup, 128<<20)
		b2, e2 := installSafeHash(manifestBackup, 4096)
		if e1 != nil || e2 != nil {
			return errors.New("unverified installer staging retained")
		}
		if b1 == "" && b2 == "" {
			return nil
		}
		old, e := readInstall(a.Directory)
		if e != nil || verifyInstalled(a, old) != nil {
			return errors.New("incomplete installer staging retained for manual repair")
		}
		currentManifest, e := installHash(filepath.Join(a.Directory, "install.json"), 4096)
		if e != nil || (b1 != "" && b1 != old.ExecutableHash) || (b2 != "" && b2 != currentManifest) {
			return errors.New("installer staging identity mismatch")
		}
		for _, p := range []string{exeBackup, manifestBackup} {
			if e := os.Remove(p); e != nil && !errors.Is(e, os.ErrNotExist) {
				return e
			}
		}
		return nil
	}
	if e != nil || len(raw) == 0 || len(raw) > 4096 {
		return errors.New("unsafe pending installer record")
	}
	var txn appUpdateRecord
	if json.Unmarshal(raw, &txn) != nil || txn.Before.Product != installProduct ||
		!validHash(txn.Before.ExecutableHash) || !validHash(txn.Before.ConfigHash) ||
		!validHash(txn.Before.ClientHash) || !validHash(txn.AfterHash) || !validHash(txn.ManifestHash) {
		return errors.New("invalid pending installer record")
	}
	installed, e := readInstall(a.Directory)
	if e == nil && installed.ExecutableHash == txn.AfterHash && installed.ClientHash == txn.Before.ClientHash &&
		installed.ConfigHash == txn.Before.ConfigHash && verifyInstalled(a, installed) == nil {
		return cleanAppUpdate(a)
	}
	b1, e := installHash(exeBackup, 128<<20)
	if e != nil || b1 != txn.Before.ExecutableHash {
		return errors.New("installer rollback binary mismatch")
	}
	b2, e := installHash(manifestBackup, 4096)
	if e != nil || b2 != txn.ManifestHash {
		return errors.New("installer rollback manifest mismatch")
	}
	beforeRaw, e := os.ReadFile(manifestBackup)
	if e != nil {
		return e
	}
	var before installManifest
	if json.Unmarshal(beforeRaw, &before) != nil || before != txn.Before {
		return errors.New("installer rollback source changed")
	}
	currentExe, e := installSafeHash(a.Executable, 128<<20)
	if e != nil || (currentExe != txn.Before.ExecutableHash && currentExe != txn.AfterHash) {
		return errors.New("unknown installed executable; rollback stopped")
	}
	currentManifest, e := installSafeHash(filepath.Join(a.Directory, "install.json"), 4096)
	if e != nil {
		return e
	}
	nextRaw, e := json.Marshal(installManifest{installProduct, AppVersion, txn.Before.ClientHash, txn.AfterHash, txn.Before.ConfigHash})
	if e != nil {
		return e
	}
	if currentManifest != txn.ManifestHash && currentManifest != fileDigest(nextRaw) {
		return errors.New("unknown installed manifest; rollback stopped")
	}
	if e = copyInstallFile(exeBackup, a.Executable, 128<<20, txn.Before.ExecutableHash, true); e != nil {
		return e
	}
	if e = copyInstallFile(manifestBackup, filepath.Join(a.Directory, "install.json"), 4096, txn.ManifestHash, true); e != nil {
		return e
	}
	if e = verifyInstalled(a, txn.Before); e != nil {
		return e
	}
	return cleanAppUpdate(a)
}

// The uninstaller only removes verified per-user application artifacts. All
// DPAPI sessions, local workspace, pending operations and conflict snapshots
// live outside this directory and are intentionally retained for reinstall.
func UninstallAppPreview() error {
	a, e := installedPaths()
	if e != nil {
		return e
	}
	source, e := os.Executable()
	if e != nil {
		return e
	}
	if strings.EqualFold(source, a.Executable) {
		return errors.New("run uninstall from the separate Setup executable, not the running app")
	}
	return WithAppInstallLease(func() error {
		if e := recoverAppUpdate(a); e != nil {
			return e
		}
		m, e := readInstall(a.Directory)
		if e != nil {
			return e
		}
		if e = verifyInstalled(a, m); e != nil {
			return e
		}
		command, e := startupCommandFor(a.Executable, a.Config, "--worker-my-drive-view")
		if e != nil {
			return e
		}
		k, e := registry.OpenKey(registry.CURRENT_USER, startupKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
		if e != nil && !errors.Is(e, registry.ErrNotExist) {
			return e
		}
		if e == nil {
			defer k.Close()
			value, _, readErr := k.GetStringValue(appStartupName)
			if readErr != nil && !errors.Is(readErr, registry.ErrNotExist) {
				return readErr
			}
			if readErr == nil {
				legacy, legacyErr := startupCommandFor(a.Executable, a.Config, "--worker-app")
				if legacyErr != nil {
					return legacyErr
				}
				if value != command && value != legacy {
					return errors.New("existing startup entry belongs to another installation")
				}
				if e = k.DeleteValue(appStartupName); e != nil {
					return e
				}
			}
		}
		// Remove only our verified, separate lightweight Z: restore entry.
		// Cloud Files roots and C: recovery journals remain untouched.
		if e = unregisterGoogleMountStartup(a.Executable); e != nil {
			return e
		}
		// Inspect the complete directory before removing any installed artifacts.
		allowed := map[string]bool{filepath.Base(a.Executable): true, filepath.Base(a.Config): true, "install.json": true}
		entries, e := os.ReadDir(a.Directory)
		if e != nil {
			return e
		}
		for _, f := range entries {
			if !allowed[f.Name()] || f.IsDir() || f.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("unrecognized installation entry retained: %s", f.Name())
			}
		}
		if e = removeAppShortcut(a); e != nil {
			return e
		}
		for _, p := range []string{a.Executable, a.Config, filepath.Join(a.Directory, "install.json")} {
			if e = os.Remove(p); e != nil {
				return e
			}
		}
		return os.Remove(a.Directory)
	})
}
