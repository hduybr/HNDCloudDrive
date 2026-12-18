//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

const appStartupName = "HNDCloudDriveAppPreview"

func AppStateDir() (string, error) {
	dir, e := os.UserCacheDir()
	if e != nil {
		return "", e
	}
	return filepath.Join(dir, "HNDCloudDrive", "AppPreview"), nil
}
func WithAppInstallLease(fn func() error) error {
	dir, e := AppStateDir()
	if e != nil {
		return e
	}
	lease, e := acquirePreview(dir)
	if e != nil {
		return errors.New("close HND CloudDrive before installation or update")
	}
	defer lease.Close()
	return fn()
}
func prepareApp(ctx context.Context, c *drive.Client, s *auth.WindowsStore, dir string) error {
	_, e := os.Lstat(filepath.Join(dir, "queue-scope.dpapi"))
	if e == nil {
		// Never silently re-enroll or replace an existing workspace.
		return nil
	}
	if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	for _, v := range entries {
		if v.Name() != "owner.lock" {
			return errors.New("unfinished setup retained; recovery required")
		}
	}
	account, e := c.AccountID(ctx)
	if e != nil {
		return e
	}
	if _, e = s.BindCache(account); e != nil {
		return e
	}
	scope, e := drive.NewMutationScope(ctx, c)
	if e != nil {
		return e
	}
	if e = saveQueueEnrollment(dir, s, account, scope); e != nil {
		return e
	}
	desired, e := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if e != nil {
		return e
	}
	if e = drive.SaveNamespaceIndex(filepath.Join(dir, "desired.json"), account, desired, drive.DefaultNamespaceLimits()); e != nil {
		return e
	}
	p, e := openProjection(dir, account, desired, unifiedHydration{c, scope, account}, true)
	if e != nil {
		return e
	}
	return p.fs.Disconnect()
}
func appStatus(r UnifiedReport) trayStatus {
	wr := WorkerReport{Workspace: r.Workspace, Pending: r.Pending, Conflicts: r.Conflicts, Staged: r.Captured, Cycles: r.Cycles, Deferred: r.Deferred, Pinned: r.PinRequested, PinnedReady: r.PinReady, PinnedWaiting: r.PinWaiting, ConflictDetails: r.ConflictDetails}
	text := "HND CloudDrive (thử nghiệm) — "
	switch r.LastPhase {
	case "starting":
		text += "Đang mở"
	case "working":
		text += "Đang đồng bộ"
	case "offline":
		text += "Ngoại tuyến"
	case "deferred":
		text += "Tạm hoãn; dữ liệu được giữ"
	default:
		if r.Conflicts > 0 {
			text += fmt.Sprintf("%d xung đột", r.Conflicts)
		} else if r.Pending > 0 || r.Deferred > 0 {
			text += "Có mục đang chờ"
		} else {
			text += "Đã đồng bộ vùng thử nghiệm"
		}
	}
	if r.PinWaiting > 0 && r.LastPhase == "idle" {
		text += fmt.Sprintf("; %d tệp chờ tải offline", r.PinWaiting)
	}
	return trayStatus{text, wr}
}

type AppTrayReport struct {
	Tray                                              TrayReport
	Worker                                            UnifiedReport
	DriveLetter                                       string
	SavedSession, OfflineReopen, FileSynced, SameRoot bool
}

func RunAppTray(ctx context.Context, c *drive.Client, s *auth.WindowsStore, config string, mode string) (out AppTrayReport, err error) {
	dir, err := AppStateDir()
	if err != nil {
		return
	}
	lease, err := acquirePreview(dir)
	if err != nil {
		return
	}
	defer lease.Close()
	if mode != "offline-test" {
		setupCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err = prepareApp(setupCtx, c, s, dir)
		cancel()
		if err != nil {
			return
		}
	}
	w, err := openUnified(dir, c, s)
	if err != nil {
		return
	}
	defer func() { err = errors.Join(err, w.p.fs.Disconnect()) }()
	out.SavedSession = true
	rootID := w.p.state.LocalRoot
	// Make the already enrolled CFAPI root appear as a drive in This PC.
	// No queue, cloud file or credential is touched by the drive alias.
	mapped, letterErr := AssignCloudDriveLetter(w.p.fs.path, rootID, false)
	if letterErr != nil {
		RecordAppStartupFailure(fmt.Errorf("map isolated workspace into This PC: %w", letterErr))
		if mode != "run" {
			return out, letterErr
		}
	}
	workspace := w.p.fs.path
	if mapped.Letter != "" {
		workspace = mapped.Letter + `\`
		out.DriveLetter = mapped.Letter
		if e := applyDriveIcon(mapped.Letter, "test", "HND CloudDrive — Thử nghiệm", w.p.fs.path); e != nil {
			RecordAppStartupFailure(fmt.Errorf("set generated workspace icon: %w", e))
		}
	}
	// Re-establish a formerly enrolled personal drive letter after a Windows
	// restart without requiring a network request on the main app UI thread.
	if personalRoot, personalID, e := PreviouslyEnrolledMyDrive(); e == nil {
		if driveMap, mapErr := AssignCloudDriveLetter(personalRoot, personalID, true); mapErr != nil {
			RecordAppStartupFailure(fmt.Errorf("map previously enrolled personal viewing root: %w", mapErr))
		} else if driveMap.Letter != "" {
			if iconErr := applyDriveIcon(driveMap.Letter, "google", "Google Drive", personalRoot); iconErr != nil {
				RecordAppStartupFailure(fmt.Errorf("set personal Google Drive icon: %w", iconErr))
			}
		}
	}

	exe, err := os.Executable()
	if err != nil {
		return
	}
	config, err = filepath.Abs(config)
	if err != nil {
		return
	}
	if regErr := RegisterDriveAddAccountVerb(exe); regErr != nil {
		RecordAppStartupFailure(fmt.Errorf("register Explorer add-account verb: %w", regErr))
	}
	command, err := startupCommandFor(exe, config, "--worker-my-drive-view")
	if err != nil {
		return
	}
	initial := w.report
	initial.LastPhase = "starting"
	test := mode != "run"
	a := &trayApp{workspace: workspace, command: command, startupName: appStartupName, test: test, unified: true, validateFolder: func() error {
		id, e := rootIdentity(w.p.fs.path)
		if e != nil || id != rootID {
			return errors.New("workspace identity changed")
		}
		return nil
	}}
	decorate := func(r UnifiedReport) trayStatus {
		status := appStatus(r)
		if mapped.Letter != "" {
			status.Text = status.Text + " (" + mapped.Letter + ")"
		}
		return status
	}
	out.Tray, err = runTrayUI(ctx, a, decorate(initial), func(workCtx context.Context, publish func(trayStatus)) error {
		// The viewing-only My Drive process has its own registered provider,
		// single-owner lease and no personal cloud upload queue. Start it once
		// alongside the main app so Z: is available without a second click.
		if !test {
			viewer := exec.Command(exe, "--view-my-drive")
			if e := viewer.Start(); e != nil {
				RecordAppStartupFailure(fmt.Errorf("start personal Drive viewer: %w", e))
			} else {
				go func() { _ = viewer.Wait() }()
			}
		}
		if !test {
			// Restore every independently authorized Google account after
			// Windows login. Unknown or corrupt registries never trigger
			// implicit relogin or reuse Z:'s DPAPI credentials.
			if oauthCfg, e := auth.ReadDesktopConfig(config); e == nil {
				if registry, regErr := auth.NewWindowsAccountRegistry(oauthCfg.ClientID); regErr == nil {
					if accounts, listErr := registry.List(); listErr == nil {
						for _, account := range accounts {
							cmd := exec.Command(exe, "--view-google-account", account.ID)
							if startErr := cmd.Start(); startErr != nil {
								RecordAppStartupFailure(fmt.Errorf("start registered Google viewing root: %w", startErr))
							} else {
								go func(child *exec.Cmd) { _ = child.Wait() }(cmd)
							}
						}
					}
				} else {
					RecordAppStartupFailure(fmt.Errorf("open registered Google accounts: %w", regErr))
				}
			}
		}
		period := 10 * time.Second
		if test {
			period = time.Second
		}
		// A registered CFAPI root is a reparse point, not a private regular
		// directory. Exercise the exact menu-folder identity check in every
		// bounded app test without opening an Explorer window.
		if test {
			if e := a.validateFolder(); e != nil {
				return e
			}
		}
		const name = "Kiem-thu-HND.txt"
		const body = "HND CloudDrive installed application test\n"
		stage := 0
		return w.run(workCtx, period, func() bool { return mode == "offline-test" }, func() (bool, error) {
			publish(decorate(w.report))
			if !test {
				return false, nil
			}
			if mode == "offline-test" {
				n, ok := w.nodeByName(name)
				if !ok || n.File.SHA256 != namespaceHash(body) {
					return false, errors.New("installed workspace not restored")
				}
				if e := verifyAcceptanceFile(filepath.Join(w.p.fs.path, name), int64(len(body)), n.File.SHA256); e != nil {
					return false, e
				}
				out.OfflineReopen = w.report.Polls == 0 && w.report.Applied == 0
				out.FileSynced = out.OfflineReopen
				return true, nil
			}
			if w.report.Failures > 0 {
				return false, errors.New("installed app worker connectivity failure")
			}
			if mode == "online-check" {
				if w.report.Polls < 1 || w.report.Pending != 0 || w.report.Applied != 0 || w.report.Conflicts != 0 {
					return false, errors.New("installed online check found pending or unexpected sync work")
				}
				n, ok := w.nodeByName(name)
				if !ok || n.File.SHA256 != namespaceHash(body) {
					return false, errors.New("installed online check lost fixture file")
				}
				if e := verifyAcceptanceFile(filepath.Join(w.p.fs.path, name), int64(len(body)), n.File.SHA256); e != nil {
					return false, e
				}
				out.FileSynced = true
				return true, nil
			}
			if stage == 0 {
				if _, ok := w.nodeByName(name); ok {
					return false, errors.New("existing test file retained; use offline verification")
				}
				if e := createUnifiedFile(filepath.Join(w.p.fs.path, name), body); e != nil {
					return false, e
				}
				stage = 1
				return false, nil
			}
			n, ok := w.nodeByName(name)
			if !ok {
				return false, nil
			}
			if n.File.SHA256 != namespaceHash(body) || w.report.Applied != 1 || w.report.Pending != 0 {
				return false, errors.New("installed worker acknowledgement mismatch")
			}
			out.FileSynced = true
			return true, nil
		})
	})
	out.Worker = w.report
	out.SameRoot = w.p.state.LocalRoot == rootID
	return
}
func ShowAppError() {
	msg, title := trayUTF("Không thể mở HND CloudDrive. Các file và tác vụ chờ được giữ nguyên. Kiểm tra cấu hình Google hoặc kết nối mạng rồi mở lại."), trayUTF("HND CloudDrive")
	trayUser.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x30)
	runtime.KeepAlive(msg)
	runtime.KeepAlive(title)
}
