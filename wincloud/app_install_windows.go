//go:build windows && amd64

package wincloud

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"hnd/clouddrive/auth"
)

const AppVersion = "0.1.0-dev.64"
const installProduct = "HND CloudDrive Preview"

type AppInstallation struct {
	Directory, Executable, Config, Shortcut, Version                  string
	TestLetter, GoogleLetter                                          string
	ReusedConfig, ExecutableVerified, ShortcutCreated, StartupEnabled bool
	AutoMountEnabled                                                  bool // lightweight Z: restore on each Windows sign-in
}
type installManifest struct {
	Product, Version, ClientHash, ExecutableHash, ConfigHash string
}

func installedPaths() (AppInstallation, error) {
	var a AppInstallation
	local, e := os.UserCacheDir()
	if e != nil {
		return a, e
	}
	roaming, e := os.UserConfigDir()
	if e != nil {
		return a, e
	}
	a.Directory = filepath.Join(local, "Programs", "HNDCloudDrivePreview")
	a.Executable = filepath.Join(a.Directory, "HNDCloudDrive.exe")
	a.Config = filepath.Join(a.Directory, "oauth-client.json")
	a.Shortcut = filepath.Join(roaming, "Microsoft", "Windows", "Start Menu", "Programs", "HND CloudDrive Preview.lnk")
	a.Version = AppVersion
	return a, nil
}
func InstalledConfig() (string, error) {
	a, e := installedPaths()
	if e != nil {
		return "", e
	}
	m, e := readInstall(a.Directory)
	if e != nil {
		return "", e
	}
	if e = verifyInstalled(a, m); e != nil {
		return "", e
	}
	return a.Config, nil
}
func installHash(path string, max int64) (string, error) {
	st, e := os.Lstat(path)
	if e != nil {
		return "", e
	}
	if !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > max {
		return "", errors.New("invalid installation file")
	}
	u, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return "", e
	}
	h, e := windows.CreateFile(u, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if e != nil {
		return "", e
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		windows.CloseHandle(h)
		return "", errors.New("cannot inspect installation file")
	}
	defer f.Close()
	var b windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &b); e != nil || b.NumberOfLinks != 1 || b.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return "", errors.New("unsafe installation file")
	}
	sha := sha256.New()
	n, e := io.Copy(sha, io.LimitReader(f, max+1))
	if e != nil || n != st.Size() {
		return "", errors.New("installation file changed")
	}
	return hex.EncodeToString(sha.Sum(nil)), nil
}
func readInstall(dir string) (m installManifest, e error) {
	if e = privateDir(dir); e != nil {
		return
	}
	p := filepath.Join(dir, "install.json")
	st, e := os.Lstat(p)
	if e != nil {
		return m, e
	}
	if !st.Mode().IsRegular() || st.Size() > 4096 {
		return m, errors.New("unknown installation manifest")
	}
	b, e := os.ReadFile(p)
	if e != nil {
		return m, e
	}
	if json.Unmarshal(b, &m) != nil || m.Product != installProduct || m.Version == "" || len(m.ClientHash) != 64 || len(m.ExecutableHash) != 64 || len(m.ConfigHash) != 64 {
		return m, errors.New("installation manifest mismatch")
	}
	return
}
func verifyInstalled(a AppInstallation, m installManifest) error {
	h, e := installHash(a.Executable, 128<<20)
	if e != nil || h != m.ExecutableHash {
		return errors.New("installed executable identity mismatch")
	}
	h, e = installHash(a.Config, 1<<20)
	if e != nil || h != m.ConfigHash {
		return errors.New("installed OAuth configuration changed")
	}
	cfg, e := auth.ReadDesktopConfig(a.Config)
	if e != nil {
		return e
	}
	sum := sha256.Sum256([]byte(cfg.ClientID))
	if hex.EncodeToString(sum[:]) != m.ClientHash {
		return errors.New("installed Google client mismatch")
	}
	return nil
}
func installWrite(path string, src io.Reader, limit int64, want string, replace bool) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".install-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, limit+1))
	if e == nil && (n <= 0 || n > limit || (want != "" && hex.EncodeToString(h.Sum(nil)) != want)) {
		e = errors.New("installation copy verification failed")
	}
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	a, e := windows.UTF16PtrFromString(f.Name())
	if e != nil {
		return e
	}
	b, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if replace {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	return windows.MoveFileEx(a, b, flags)
}
func copyInstallFile(src, dst string, max int64, digest string, replace bool) error {
	if strings.EqualFold(src, dst) {
		return nil
	}
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	defer f.Close()
	return installWrite(dst, f, max, digest, replace)
}

// Use a fixed script and environment variables instead of interpolating
// paths into a shell command. Never replace a shortcut owned by another app.
func createAppShortcut(a AppInstallation) error {
	if e := os.MkdirAll(filepath.Dir(a.Shortcut), 0700); e != nil {
		return e
	}
	if e := privateDir(filepath.Dir(a.Shortcut)); e != nil {
		return e
	}
	script := `$ErrorActionPreference='Stop'; $w=New-Object -ComObject WScript.Shell; $p=$env:HND_LINK; $s=$w.CreateShortcut($p); if ((Test-Path -LiteralPath $p) -and ($s.TargetPath -ne $env:HND_EXE -or $s.Arguments -ne '--app')) { throw 'Shortcut belongs to another installation' }; $s.TargetPath=$env:HND_EXE; $s.Arguments='--app'; $s.WorkingDirectory=$env:HND_DIR; $s.IconLocation=$env:HND_EXE+',0'; $s.Description='HND CloudDrive Preview'; $s.Save(); $v=$w.CreateShortcut($p); if ($v.TargetPath -ne $env:HND_EXE -or $v.Arguments -ne '--app') { throw 'Shortcut validation failed' }`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "HND_LINK="+a.Shortcut, "HND_EXE="+a.Executable, "HND_DIR="+a.Directory)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	if e := cmd.Run(); e != nil {
		return errors.New("cannot create Start menu shortcut")
	}
	return nil
}

// The Start menu link is removed only after COM confirms the exact target
// and argument. A different user's shortcut is never adopted or removed.
func removeAppShortcut(a AppInstallation) error {
	st, e := os.Lstat(a.Shortcut)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() {
		return errors.New("unrecognized Start menu shortcut")
	}
	script := `$ErrorActionPreference='Stop'; $w=New-Object -ComObject WScript.Shell; $p=$env:HND_LINK; $s=$w.CreateShortcut($p); if ($s.TargetPath -ne $env:HND_EXE -or $s.Arguments -ne '--app') { throw 'Shortcut not owned by HND CloudDrive' }; Remove-Item -LiteralPath $p -Force`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = append(os.Environ(), "HND_LINK="+a.Shortcut, "HND_EXE="+a.Executable)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	if e = cmd.Run(); e != nil {
		return errors.New("Start menu shortcut removal refused")
	}
	return nil
}

// Per-user, no elevation. Existing config and DPAPI credentials are not
// replaced on update. Only the current executable can be installed. If an
// unexpected interrupted installation is found, stop and retain all files.
func InstallAppPreview(config string) (out AppInstallation, err error) {
	out, err = installedPaths()
	if err != nil {
		return
	}
	err = WithAppInstallLease(func() error {
		source, e := os.Executable()
		if e != nil {
			return e
		}
		config, e = filepath.Abs(config)
		if e != nil {
			return e
		}
		cfg, e := auth.ReadDesktopConfig(config)
		if e != nil {
			return e
		}
		h := sha256.Sum256([]byte(cfg.ClientID))
		clientHash := hex.EncodeToString(h[:])
		exeHash, e := installHash(source, 128<<20)
		if e != nil {
			return e
		}
		configHash, e := installHash(config, 1<<20)
		if e != nil {
			return e
		}
		if e = os.MkdirAll(out.Directory, 0700); e != nil {
			return e
		}
		if e = privateDir(out.Directory); e != nil {
			return e
		}
		if e = recoverAppUpdate(out); e != nil {
			return e
		}
		old, e := readInstall(out.Directory)
		update := e == nil
		if update {
			if e = verifyInstalled(out, old); e != nil {
				return e
			}
			if old.ClientHash != clientHash || old.ConfigHash != configHash {
				return errors.New("Google client configuration change refused")
			}
			out.ReusedConfig = true
		} else {
			if !errors.Is(e, os.ErrNotExist) {
				return e
			}
			items, e := os.ReadDir(out.Directory)
			if e != nil {
				return e
			}
			if len(items) != 0 {
				return errors.New("unfinished installation retained")
			}
		}
		if update && old.ExecutableHash != exeHash {
			if e = beginAppUpdate(out, old, exeHash); e != nil {
				return e
			}
		}
		if !update {
			if e = copyInstallFile(config, out.Config, 1<<20, configHash, false); e != nil {
				return e
			}
		}
		if !update || old.ExecutableHash != exeHash {
			if e = copyInstallFile(source, out.Executable, 128<<20, exeHash, update); e != nil {
				return e
			}
		}
		manifest := installManifest{installProduct, AppVersion, clientHash, exeHash, configHash}
		if e = verifyInstalled(out, manifest); e != nil {
			return e
		}
		raw, e := json.Marshal(manifest)
		if e != nil {
			return e
		}
		if e = installWrite(filepath.Join(out.Directory, "install.json"), strings.NewReader(string(raw)), 4096, "", update); e != nil {
			return e
		}
		out.ExecutableVerified = true
		if e = createAppShortcut(out); e != nil {
			return e
		}
		out.ShortcutCreated = true
		if e = recoverAppUpdate(out); e != nil {
			return e
		}
		// Existing registered Cloud Files roots appear in This PC as soon as
		// setup completes. Fresh installs receive letters when the app first
		// creates the roots. Only ownership-verified HND mappings are adopted.
		if localRoot, stateErr := ExistingAppWorkspace(); stateErr == nil {
			if id, idErr := rootIdentity(localRoot); idErr == nil {
				if mapped, mapErr := AssignCloudDriveLetter(localRoot, id, false); mapErr == nil {
					out.TestLetter = mapped.Letter
					if mapped.Letter != "" {
						if iconErr := applyDriveIcon(mapped.Letter, "test", "HND CloudDrive — Thử nghiệm", localRoot); iconErr != nil {
							RecordAppStartupFailure(fmt.Errorf("installer test-drive icon: %w", iconErr))
						}
					}
				} else {
					RecordAppStartupFailure(fmt.Errorf("installer test-drive letter: %w", mapErr))
				}
			}
		}
		if letter, pendingErr := EnsurePendingGoogleDrive(out.Executable); pendingErr == nil && letter != "" {
			out.GoogleLetter = letter
		} else if pendingErr != nil {
			RecordAppStartupFailure(fmt.Errorf("installer first-login Z: %w", pendingErr))
		}
		if personalRoot, id, stateErr := PreviouslyEnrolledMyDrive(); stateErr == nil {
			if mapped, mapErr := AssignPrimaryGoogleZ(personalRoot, id); mapErr == nil {
				out.GoogleLetter = mapped.Letter
				if mapped.Letter != "" {
					if iconErr := applyDriveIcon(mapped.Letter, "google", "Google Drive", personalRoot); iconErr != nil {
						RecordAppStartupFailure(fmt.Errorf("installer Google-drive icon: %w", iconErr))
					}
				}
			} else {
				RecordAppStartupFailure(fmt.Errorf("installer Google-drive letter: %w", mapErr))
			}
		}
		if contextErr := RegisterDriveAddAccountVerb(out.Executable); contextErr != nil {
			RecordAppStartupFailure(fmt.Errorf("installer Explorer add-account verb: %w", contextErr))
		}
		// A successful install must leave the requested Z: visible in This
		// PC, not silently claim success if a third-party device owns Z:.
		if out.GoogleLetter != "Z:" {
			return errors.New("Google Drive could not be mapped to Z:; an existing drive or damaged enrollment was preserved")
		}
		// SUBST aliases disappear at Windows sign-out. Install a separate,
		// lightweight per-user auto-mount entry that never opens OAuth,
		// downloads files or overrides the sync worker startup preference.
		if e := registerGoogleMountStartup(out.Executable); e != nil {
			return fmt.Errorf("cannot register Google Z auto-mount after Windows login: %w", e)
		}
		out.AutoMountEnabled = true
		// Preserve a user's existing startup preference, but migrate the old
		// isolated X: worker entry to the personal Z: worker. Never adopt or
		// replace a foreign Run value with the same registry name.
		command, e := startupCommandFor(out.Executable, out.Config, "--worker-my-drive-view")
		if e != nil {
			return e
		}
		k, e := registry.OpenKey(registry.CURRENT_USER, startupKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
		if errors.Is(e, registry.ErrNotExist) {
			return nil
		}
		if e != nil {
			return e
		}
		defer k.Close()
		savedStartup, _, e := k.GetStringValue(appStartupName)
		if errors.Is(e, registry.ErrNotExist) {
			return nil
		}
		if e != nil {
			return e
		}
		if savedStartup == command {
			out.StartupEnabled = true
			return nil
		}
		legacy, e := startupCommandFor(out.Executable, out.Config, "--worker-app")
		if e != nil {
			return e
		}
		if savedStartup != legacy {
			return errors.New("existing startup entry belongs to another installation")
		}
		if e = k.SetStringValue(appStartupName, command); e != nil {
			return e
		}
		out.StartupEnabled = true
		return nil
	})
	return
}
