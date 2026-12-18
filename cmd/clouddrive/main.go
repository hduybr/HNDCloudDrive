package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/syncengine"
	"hnd/clouddrive/wincloud"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--local-demo" || os.Args[1] == "--local-demo-test") {
		if e := wincloud.RunLocalDemo(os.Args[1] == "--local-demo"); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "--local-check" || os.Args[1] == "--local-check-ui") {
		if e := wincloud.RunLocalCheck(os.Args[1] == "--local-check-ui"); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		return
	}
	// Before installation, sign-in, startup registration or mounting any user data.
	if !diagnosticOrRemoval(os.Args) {
		if err := wincloud.CheckSupportedPlatform(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			if len(os.Args) == 1 || os.Args[1] == "--app" || os.Args[1] == "--setup" {
				wincloud.ShowUnsupportedPlatform()
			}
			os.Exit(1)
		}
	}
	if (len(os.Args) == 1 && wincloud.IsSetupExecutable()) || (len(os.Args) == 2 && (os.Args[1] == "--setup" || os.Args[1] == "--setup-test")) {
		interactive := len(os.Args) == 1 || os.Args[1] == "--setup"
		report, e := wincloud.SetupAppPreview(interactive)
		fmt.Printf("Setup: %+v\n", report)
		if errors.Is(e, wincloud.ErrSetupCanceled) {
			return
		}
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			if interactive {
				wincloud.ShowSetupError()
			}
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--restore-google-drive" {
		if letter, e := wincloud.RestoreInstalledGoogleDriveLetter(); e != nil {
			wincloud.RecordAppStartupFailure(fmt.Errorf("restore Google Drive after Windows login: %w", e))
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		} else {
			fmt.Println("Google Drive restored:", letter)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--uninstall-preview" {
		err := wincloud.UninstallAppPreview()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("HND CloudDrive application removed. Saved sessions, workspace and recovery files preserved.")
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--install-preview" {
		report, e := wincloud.InstallAppPreview(os.Args[2])
		fmt.Printf("Installation: %+v\n", report)
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 1 || (len(os.Args) == 2 && (os.Args[1] == "--app" || os.Args[1] == "--installed-test" || os.Args[1] == "--installed-offline-test" || os.Args[1] == "--installed-status-test" || os.Args[1] == "--view-my-drive" || os.Args[1] == "--view-my-drive-test" || os.Args[1] == "--view-my-drive-offline-test")) {
		action := "--worker-my-drive-view" // Start Menu opens the user's Google Z:, not the isolated X: test worker.
		if len(os.Args) == 2 && os.Args[1] == "--installed-test" {
			action = "--worker-app-test"
		}
		if len(os.Args) == 2 && os.Args[1] == "--installed-offline-test" {
			action = "--worker-app-offline-test"
		}
		if len(os.Args) == 2 && os.Args[1] == "--installed-status-test" {
			action = "--worker-app-online-check"
		}
		if len(os.Args) == 2 && os.Args[1] == "--view-my-drive" {
			action = "--worker-my-drive-view"
		}
		if len(os.Args) == 2 && os.Args[1] == "--view-my-drive-test" {
			action = "--worker-my-drive-view-test"
		}
		if len(os.Args) == 2 && os.Args[1] == "--view-my-drive-offline-test" {
			action = "--worker-my-drive-offline-acceptance"
		}

		config, e := wincloud.InstalledConfig()
		if e == nil && action == "--worker-app" {
			already, probeErr := wincloud.AppAlreadyRunning()
			if probeErr != nil {
				e = probeErr
			} else if already {
				if openErr := wincloud.OpenExistingAppWorkspace(); openErr != nil {
					fmt.Fprintln(os.Stderr, openErr)
					wincloud.ShowAlreadyRunningNotice()
				}
				return
			}
		}
		if e == nil && action == "--worker-my-drive-view" {
			already, probeErr := wincloud.MyDriveViewerAlreadyRunning()
			if probeErr != nil {
				e = probeErr
			} else if already {
				if openErr := wincloud.OpenExistingMyDriveWorkspace(); openErr != nil {
					fmt.Fprintln(os.Stderr, openErr)
					wincloud.ShowAlreadyRunningNotice()
				}
				return
			}
		}
		if e == nil {
			e = run(action, config, "")
		}
		if e != nil {
			if action == "--worker-app" && errors.Is(e, wincloud.ErrPreviewAlreadyRunning) {
				// The existing tray owns the workspace and keeps syncing. A
				// second Start Menu click must not start another worker or
				// falsely blame the user's Google account/network.
				if openErr := wincloud.OpenExistingAppWorkspace(); openErr != nil {
					fmt.Fprintln(os.Stderr, "Existing HND CloudDrive workspace:", openErr)
					wincloud.ShowAlreadyRunningNotice()
				}
				return
			}
			if action == "--worker-my-drive-view" && errors.Is(e, wincloud.ErrPreviewAlreadyRunning) {
				if openErr := wincloud.OpenExistingMyDriveWorkspace(); openErr != nil {
					fmt.Fprintln(os.Stderr, "Existing My Drive viewing workspace:", openErr)
					wincloud.ShowAlreadyRunningNotice()
				}
				return
			}
			fmt.Fprintln(os.Stderr, e)
			if action == "--worker-app" || action == "--worker-my-drive-view" {
				wincloud.ShowAppFailure(e)
			}
			os.Exit(1)
		}
		return
	}
	// Explicit user actions: accounts must be selected in Google's browser
	// and verified before a new DPAPI session or Cloud Files mount exists.
	if len(os.Args) == 3 && os.Args[1] == "--add-google-from-drive" {
		e := wincloud.VerifyAddAccountSourceDrive(os.Args[2])
		if e == nil {
			var cfg string
			cfg, e = wincloud.InstalledConfig()
			if e == nil {
				// The first account must be created as the primary Z:.
				// Never create an additional V:/T: session over a pending
				// unauthenticated Z: login placeholder.
				action := "--add-google-account"
				if wincloud.PendingGoogleSignInDrive() && os.Args[2][0] == 'Z' {
					action = "--login-primary"
				}
				e = run(action, cfg, "")
			}
		}
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			wincloud.ShowAppFailure(e)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--add-google-account" {
		cfg, e := wincloud.InstalledConfig()
		if e == nil {
			e = run("--add-google-account", cfg, "")
		}
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			wincloud.ShowAppFailure(e)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--view-google-account" {
		already, probeErr := wincloud.AdditionalGoogleViewerAlreadyRunning(os.Args[2])
		if probeErr != nil {
			fmt.Fprintln(os.Stderr, probeErr)
			wincloud.ShowAppFailure(probeErr)
			os.Exit(1)
		}
		if already {
			if e := wincloud.OpenExistingAdditionalGoogleWorkspace(os.Args[2]); e != nil {
				fmt.Fprintln(os.Stderr, e)
			}
			return
		}
		cfg, e := wincloud.InstalledConfig()
		if e == nil {
			e = run("--view-google-account", cfg, os.Args[2])
		}
		if errors.Is(e, wincloud.ErrPreviewAlreadyRunning) {
			if openErr := wincloud.OpenExistingAdditionalGoogleWorkspace(os.Args[2]); openErr != nil {
				fmt.Fprintln(os.Stderr, openErr)
			}
			return
		}
		if e != nil {
			fmt.Fprintln(os.Stderr, e)
			wincloud.ShowAppFailure(e)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--about-from-drive" {
		if e := wincloud.VerifyAddAccountSourceDrive(os.Args[2]); e != nil {
			wincloud.ShowAppFailure(e)
			os.Exit(1)
		}
		wincloud.ShowAppAbout()
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--about" {
		wincloud.ShowAppAbout()
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--login-from-drive" {
		if e := wincloud.VerifyAddAccountSourceDrive(os.Args[2]); e != nil {
			wincloud.ShowAppFailure(e)
			os.Exit(1)
		}
		if os.Args[2][0] != 'Z' {
			wincloud.ShowAppFailure(errors.New("main Google login must start on Z:"))
			os.Exit(1)
		}
		config, e := wincloud.InstalledConfig()
		if e == nil {
			e = run("--login-primary", config, "")
		}
		if e != nil {
			wincloud.ShowAppFailure(e)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--login-primary" {
		config, e := wincloud.InstalledConfig()
		if e == nil {
			e = run("--login-primary", config, "")
		}
		if e != nil {
			wincloud.ShowAppFailure(e)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("HND CloudDrive " + wincloud.AppVersion)
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "--native-check" {
		result, err := wincloud.Check()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Printf("Native CFAPI check passed: platform=%d.%d, fetches=%d, hydration=%s, local save+flush=%s, automatic stage=%s, staged bytes=%d, restored bytes=%d.\n", result.Platform.Build, result.Platform.Revision, result.Fetches, result.Hydration, result.LocalSave, result.StageDelay, result.StagedBytes, result.RestoredBytes)
		return
	}
	if len(os.Args) == 3 && (os.Args[1] == "--login" || os.Args[1] == "--probe" || os.Args[1] == "--quota-readonly-check" || os.Args[1] == "--login-test" || os.Args[1] == "--transfer-test" || os.Args[1] == "--sync-live-test" || os.Args[1] == "--tree-live-test" || os.Args[1] == "--namespace-live-test" || os.Args[1] == "--auto-namespace-test" || os.Args[1] == "--native-pull-test" || os.Args[1] == "--multi-sync-test" || strings.HasPrefix(os.Args[1], "--preview-") || strings.HasPrefix(os.Args[1], "--worker-")) {
		if err := run(os.Args[1], os.Args[2], ""); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && (os.Args[1] == "--cache-file" || os.Args[1] == "--offline-check") {
		if err := run(os.Args[1], os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	fmt.Println("HND CloudDrive " + wincloud.AppVersion + " - developer preview; general cloud writes disabled.")
	fmt.Println("Usage: HNDCloudDrive.exe --login | --probe <desktop-client-json>")
	fmt.Println("       HNDCloudDriveSetup.exe --uninstall-preview (preserves local data and login)")
	fmt.Println("       HNDCloudDrive.exe --install-preview <desktop-client-json> | --app | --installed-test | --installed-offline-test")
	fmt.Println("       HNDCloudDrive.exe --cache-file | --offline-check <desktop-client-json> <file-id>")
	fmt.Println("       HNDCloudDrive.exe --native-check | --local-check | --local-check-ui | --local-demo | --local-demo-test")
	fmt.Println("       HNDCloudDrive.exe --sync-live-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --tree-live-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --namespace-live-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --auto-namespace-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --native-pull-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --multi-sync-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --preview-init | --preview-offline | --preview-online | --preview-open | --preview-open-offline <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --worker-init | --worker-run | --worker-capture-test | --worker-resume-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --worker-tray | --worker-tray-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --worker-native-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --worker-namespace-index-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --worker-dynamic-projection-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --worker-projection-writer-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --worker-native-tray | --worker-native-tray-test <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --worker-native-persist-init | --worker-native-persist-crash | --worker-native-persist-resume | --worker-native-persist-offline <desktop-client-json>")
	fmt.Println("       HNDCloudDrive.exe --transfer-test <desktop-client-json> (creates one synthetic test file)")
	fmt.Println("       HNDCloudDrive.exe --login-test <desktop-client-json> (creates one isolated synthetic Drive test file)")
}

func run(action, path, id string) error {
	cfg, err := auth.ReadDesktopConfig(path)
	if err != nil {
		return err
	}
	store, err := auth.NewWindowsStore(cfg.ClientID)
	if err != nil {
		return err
	}
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Timeout: 30 * time.Second})
	if action == "--quota-readonly-check" {
		// Developer-only read-only diagnostic: never alter Drive, logins,
		// filesystem mounts, or the user-specific stored session.
		src, e := auth.Session(ctx, cfg, store)
		if e != nil {
			return e
		}
		client := oauth2.NewClient(ctx, src)
		client.Timeout = 12 * time.Second
		checkCtx, cancel := context.WithTimeout(ctx, 14*time.Second)
		defer cancel()
		q, e := drive.New(client).AboutAccount(checkCtx)
		if e != nil {
			return e
		}
		limit := "unreported"
		if q.Limit != nil {
			limit = fmt.Sprint(*q.Limit)
		}
		fmt.Printf("GOOGLE_LIMIT_BYTES=%s\nGOOGLE_USED_BYTES=%d\nGOOGLE_USED_IN_DRIVE_BYTES=%d\n",
			limit, q.Usage, q.DriveUsage)
		return nil
	}
	if action == "--add-google-account" {
		account, e := wincloud.EnrollAdditionalGoogle(ctx, cfg, store, func(link string) error {
			return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", link).Start()
		})
		if e != nil {
			return e
		}
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		if e = exec.Command(exe, "--view-google-account", account.ID).Start(); e != nil {
			return e
		}
		wincloud.ShowGoogleAccountAdded(account.Email)
		return nil
	}
	if action == "--view-google-account" {
		remote, scoped, e := wincloud.RegisteredAdditionalGoogleSession(ctx, cfg, id)
		if e != nil {
			return e
		}
		runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
		result, e := wincloud.RunAdditionalGoogleViewer(runCtx, remote, scoped, cfg.ClientID, id, false)
		fmt.Printf("Additional Google read-only drive: %+v\n", result)
		return e
	}
	// Opening the installed app directly for the first time is equivalent
	// to opening its login shortcut on Z:. Subsequent launches reuse DPAPI
	// credentials without browser interaction or repeated login checks.
	if action == "--worker-my-drive-view" {
		if _, existing := store.Load(); errors.Is(existing, auth.ErrNoSession) {
			if e := auth.Authorize(ctx, cfg, store, func(link string) error {
				return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", link).Start()
			}); e != nil {
				return e
			}
			if startupErr := wincloud.EnablePrimaryBackgroundSyncAfterFirstLogin(); startupErr != nil {
				wincloud.RecordAppStartupFailure(fmt.Errorf("Google first-login background sync: %w", startupErr))
			}
		} else if existing != nil {
			return existing
		}
	}
	if action == "--login" {
		err = auth.Authorize(ctx, cfg, store, func(link string) error {
			return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", link).Start()
		})
		if err == nil {
			fmt.Println("Google session securely saved. No routine login required.")
		}
		return err
	}
	if action == "--login-primary" {
		if _, e := store.Load(); errors.Is(e, auth.ErrNoSession) {
			e = auth.Authorize(ctx, cfg, store, func(link string) error {
				return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", link).Start()
			})
			if e != nil {
				return e
			}
			if startupErr := wincloud.EnablePrimaryBackgroundSyncAfterFirstLogin(); startupErr != nil {
				wincloud.RecordAppStartupFailure(fmt.Errorf("Google first-login background sync: %w", startupErr))
			}
		} else if e != nil {
			return e
		}
		already, e := wincloud.MyDriveViewerAlreadyRunning()
		if e != nil {
			return e
		}
		if already {
			return wincloud.OpenExistingMyDriveWorkspace()
		}
		return run("--worker-my-drive-view", path, "")
	}
	if action == "--login-test" {
		// Explicit developer action: authenticate only if no session exists,
		// then run a synthetic remote test without touching existing files.
		if _, e := store.Load(); errors.Is(e, auth.ErrNoSession) {
			if e = auth.Authorize(ctx, cfg, store, func(link string) error {
				return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", link).Start()
			}); e != nil {
				return e
			}
		} else if e != nil {
			return e
		}
		src, e := auth.Session(ctx, cfg, store)
		if e != nil {
			return e
		}
		client := oauth2.NewClient(ctx, src)
		client.Timeout = 30 * time.Second
		testCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		remote := drive.New(client)
		account, e := remote.AccountID(testCtx)
		if e != nil {
			return e
		}
		if _, e = store.BindCache(account); e != nil {
			return e
		}
		report, e := remote.LiveConditionalCheck(testCtx)
		if report.Name != "" {
			fmt.Printf("Synthetic test file: %s (retained for inspection).\\n", report.Name)
		}
		if e != nil {
			return e
		}
		fmt.Printf("Live Drive test passed: read=%t update=%t staleRejected=%t. General cloud writes remain disabled pending review.\\n", report.Read, report.Update, report.StaleRejected)
		return nil
	}
	if action == "--worker-app" || action == "--worker-app-test" || action == "--worker-app-offline-test" || action == "--worker-app-online-check" {
		mode := "run"
		if action == "--worker-app-test" {
			mode = "test"
		}
		if action == "--worker-app-offline-test" {
			mode = "offline-test"
		}
		if action == "--worker-app-online-check" {
			mode = "online-check"
		}
		if _, e := store.Load(); errors.Is(e, auth.ErrNoSession) && mode == "run" {
			if e = auth.Authorize(ctx, cfg, store, func(link string) error {
				return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", link).Start()
			}); e != nil {
				return e
			}
		} else if e != nil {
			return e
		}
		src, e := auth.Session(ctx, cfg, store)
		if e != nil {
			return e
		}
		client := oauth2.NewClient(ctx, src)
		client.Timeout = 30 * time.Second
		runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
		if mode != "run" {
			var cancel context.CancelFunc
			runCtx, cancel = context.WithTimeout(runCtx, 3*time.Minute)
			defer cancel()
		}
		result, e := wincloud.RunAppTray(runCtx, drive.New(client), store, path, mode)
		fmt.Printf("Installed app: %+v\n", result)
		return e
	}
	if strings.HasPrefix(action, "--worker-") {
		if _, e := store.OfflineCache(); e != nil {
			return e
		}
		userDir, e := os.UserCacheDir()
		if e != nil {
			return e
		}
		dir := filepath.Join(userDir, "HNDCloudDrive", "Preview14")
		// Token construction is local; the worker can start while offline.
		src, e := auth.Session(ctx, cfg, store)
		if e != nil {
			return e
		}
		client := oauth2.NewClient(ctx, src)
		client.Timeout = 30 * time.Second
		remote := drive.New(client)
		var report wincloud.WorkerReport
		switch action {
		case "--worker-personal-vault-full-test":
			testCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			report, e := wincloud.CheckPersonalVaultFullSynthetic(testCtx, remote, store)
			fmt.Printf("Personal Z: full Windows Delete/Recovery/Restore synthetic acceptance: %+v\n", report)
			return e
		case "--worker-personal-empty-folder-test":
			testCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			folderReport, e := wincloud.CheckPersonalEmptyFolderSynthetic(testCtx, remote, store)
			fmt.Printf("Personal Z: empty Google folder Explorer Delete/Recovery/Restore: %+v\n", folderReport)
			return e
		case "--worker-personal-multi-delete-test":
			testCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			multiReport, e := wincloud.CheckPersonalMultiDeleteSynthetic(testCtx, remote, store)
			fmt.Printf("Personal Z: A cancelled, B deleted, exact Google Recovery transaction: %+v\n", multiReport)
			return e
		case "--worker-personal-rename-test":
			testCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			report, e := wincloud.CheckPersonalRenameSynthetic(testCtx, remote, store)
			fmt.Printf("Metadata-only Windows rename to Google Drive: %+v\n", report)
			return e
		case "--worker-personal-2way-synthetic-test":
			testCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			report, e := wincloud.CheckPersonalTwoWaySynthetic(testCtx, remote, store)
			fmt.Printf("Two-way Windows CFAPI generated Google create/update: %+v\n", report)
			return e
		case "--worker-personal-writer-check":
			checkCtx, cancel := context.WithTimeout(ctx, 50*time.Second)
			defer cancel()
			report, e := wincloud.CheckPersonalWriterScope(checkCtx, remote, store)
			fmt.Printf("Personal two-way writer read-only preflight: %+v\n", report)
			return e
		case "--worker-my-drive-feed-test":
			testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
			defer cancel()
			result, e := wincloud.CheckPersonalFeed(testCtx, remote, store)
			fmt.Printf("Live read-only My Drive changes: %+v\n", result)
			return e
		case "--worker-delete-conflict-test":
			testCtx, cancel := context.WithTimeout(ctx, 6*time.Minute)
			defer cancel()
			result, e := wincloud.CheckReversibleDeleteConflict(testCtx, remote, store)
			fmt.Printf("Conditional reversible deletion conflict: %+v\n", result)
			return e
		case "--worker-vault-explorer-test":
			testCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			report, e := wincloud.CheckVaultExplorerDeletion(testCtx, remote, store)
			fmt.Printf("Isolated Explorer Delete, C: journal, silent Google recovery: %+v\n", report)
			return e
		case "--worker-vault-recovery-test":
			testCtx, cancel := context.WithTimeout(ctx, 7*time.Minute)
			defer cancel()
			report, e := wincloud.CheckVaultIntegration(testCtx, remote, store)
			fmt.Printf("Isolated Google vault-delete replay and restore: %+v\n", report)
			return e
		case "--worker-reversible-delete-test":
			testCtx, cancel := context.WithTimeout(ctx, 6*time.Minute)
			defer cancel()
			result, e := wincloud.CheckReversibleDelete(testCtx, remote, store)
			fmt.Printf("Isolated reversible Explorer deletion: %+v\n", result)
			return e
		case "--worker-my-drive-read-test":
			readCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			result, e := wincloud.CheckPersonalRead(readCtx, remote, store)
			fmt.Printf("Private My Drive read-only content integrity: %+v\n", result)
			return e
		case "--worker-my-drive-offline-acceptance":
			checkCtx, stop := context.WithTimeout(ctx, 45*time.Second)
			defer stop()
			result, e := wincloud.CheckOfflineMyDriveViewer(checkCtx, store)
			fmt.Printf("Offline existing My Drive root (all HTTP blocked): %+v\n", result)
			return e
		case "--worker-my-drive-view", "--worker-my-drive-view-test":
			viewTest := action == "--worker-my-drive-view-test"
			viewCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
			defer stop()
			if viewTest {
				var cancel context.CancelFunc
				viewCtx, cancel = context.WithTimeout(viewCtx, 5*time.Minute)
				defer cancel()
			}
			result, e := wincloud.RunMyDriveViewer(viewCtx, remote, store, viewTest)
			fmt.Printf("My Drive viewing-only tray: %+v\n", result)
			return e
		case "--worker-my-drive-mount-test":
			testCtx, cancel := context.WithTimeout(ctx, 6*time.Minute)
			defer cancel()
			result, e := wincloud.CheckMyDriveMount(testCtx, remote, store)
			fmt.Printf("Separate read-only My Drive mount: %+v\n", result)
			return e
		case "--worker-my-drive-inventory":
			checkCtx, cancel := context.WithTimeout(ctx, 6*time.Minute)
			defer cancel()
			result, e := wincloud.InspectMyDrive(checkCtx, remote, store)
			fmt.Printf("Read-only real My Drive inventory (no filenames): %+v\n", result)
			return e
		case "--worker-atomic-save-test":
			testCtx, cancel := context.WithTimeout(ctx, 6*time.Minute)
			defer cancel()
			result, e := wincloud.CheckAtomicSave(testCtx, remote, store)
			fmt.Printf("Isolated Office-style atomic save: %+v\n", result)
			return e
		case "--worker-zero-test":
			testCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			result, e := wincloud.CheckZeroByteIntegration(testCtx, remote, store)
			fmt.Printf("Isolated empty-file integration: %+v\n", result)
			return e
		case "--worker-pin-test":
			testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
			defer cancel()
			result, e := wincloud.CheckPinnedIntegration(testCtx, remote, store)
			fmt.Printf("Isolated pinned offline integration: %+v\n", result)
			return e
		case "--worker-stage-one-test":
			testCtx, cancel := context.WithTimeout(ctx, 6*time.Minute)
			defer cancel()
			result, e := wincloud.CheckStageOne(testCtx, remote, store)
			fmt.Printf("Stage one acceptance: %+v\n", result)
			return e
		case "--worker-unified-restart-test":
			testCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			result, e := wincloud.CheckUnifiedRestart(testCtx, remote, store, filepath.Join(userDir, "HNDCloudDrive", "Preview22"))
			fmt.Printf("Unified restart: %+v\n", result)
			return e
		case "--worker-unified-test", "--worker-unified":
			runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
			defer stop()
			if action == "--worker-unified-test" {
				var cancel context.CancelFunc
				runCtx, cancel = context.WithTimeout(runCtx, 5*time.Minute)
				defer cancel()
			}
			result, e := wincloud.RunUnified(runCtx, remote, store, filepath.Join(userDir, "HNDCloudDrive", "Preview22"), action == "--worker-unified-test")
			fmt.Printf("Unified worker: %+v\n", result)
			return e
		case "--worker-transfer-begin", "--worker-transfer-resume", "--worker-transfer-download":
			testCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			mode := strings.TrimPrefix(action, "--worker-transfer-")
			result, e := wincloud.CheckDurableTransfer(testCtx, remote, store, filepath.Join(userDir, "HNDCloudDrive", "Preview22"), mode)
			fmt.Printf("Durable transfer: %+v\n", result)
			return e
		case "--worker-queue-capture", "--worker-queue-resume":
			testCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			mode := strings.TrimPrefix(action, "--worker-queue-")
			result, e := wincloud.CheckPersistentQueue(testCtx, remote, store, filepath.Join(userDir, "HNDCloudDrive", "Preview22"), mode)
			fmt.Printf("Persistent queue: %+v\n", result)
			return e
		case "--worker-projection-writer-test":
			testCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
			result, e := wincloud.CheckProjectionWriter(testCtx, remote, store)
			fmt.Printf("Projection writer: %+v\n", result)
			return e
		case "--worker-dynamic-projection-test":
			testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
			defer cancel()
			result, e := wincloud.CheckDynamicProjection(testCtx, remote, store)
			fmt.Printf("Dynamic projection: %+v\n", result)
			return e
		case "--worker-namespace-index-test":
			testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
			defer cancel()
			binding, e := store.OfflineCache()
			if e != nil {
				return e
			}
			account, e := remote.AccountID(testCtx)
			if e != nil {
				return e
			}
			bound, e := store.BindCache(account)
			if e != nil || bound != binding {
				return errors.New("namespace account binding mismatch")
			}
			result, e := remote.CheckNamespaceIndexLive(testCtx)
			fmt.Printf("Live namespace index: %+v\n", result)
			return e
		case "--worker-init", "--worker-capture-test", "--worker-resume-test":
			testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
			defer cancel()
			if action == "--worker-init" {
				report, e = wincloud.InitWorkerPreview(testCtx, remote, store, dir)
			} else {
				mode := "capture"
				if action == "--worker-resume-test" {
					mode = "resume"
				}
				report, e = wincloud.RunWorkerPreview(testCtx, remote, store, dir, mode)
			}
		case "--worker-native-persist-init", "--worker-native-persist-crash", "--worker-native-persist-resume", "--worker-native-persist-offline", "--worker-native-persist-transition-crash", "--worker-native-persist-transition-recover":
			testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
			defer cancel()
			mode := strings.TrimPrefix(action, "--worker-native-persist-")
			result, err := wincloud.CheckPersistentNative(testCtx, remote, store, filepath.Join(userDir, "HNDCloudDrive", "Preview17"), mode)
			fmt.Printf("Persistent native: %+v\n", result)
			return err
		case "--worker-native-tray", "--worker-native-tray-test":
			trayCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
			defer stop()
			if action == "--worker-native-tray-test" {
				var cancel context.CancelFunc
				trayCtx, cancel = context.WithTimeout(trayCtx, 120*time.Second)
				defer cancel()
			}
			result, err := wincloud.RunNativeTray(trayCtx, remote, store, filepath.Join(userDir, "HNDCloudDrive", "Preview17"), path, action == "--worker-native-tray-test")
			fmt.Printf("Unified native tray: %+v\n", result)
			return err
		case "--worker-native-test":
			testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
			defer cancel()
			result, err := wincloud.CheckNativeWorker(testCtx, remote, store)
			fmt.Printf("Native worker: %+v\n", result)
			return err
		case "--worker-tray", "--worker-tray-test":
			trayCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
			defer stop()
			if action == "--worker-tray-test" {
				var cancel context.CancelFunc
				trayCtx, cancel = context.WithTimeout(trayCtx, 90*time.Second)
				defer cancel()
			}
			result, err := wincloud.RunWorkerTray(trayCtx, remote, store, dir, path, action == "--worker-tray-test")
			fmt.Printf("Native tray: %+v\n", result)
			return err
		case "--worker-run":
			runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
			defer stop()
			report, e = wincloud.RunWorkerPreview(runCtx, remote, store, dir, "run")
		default:
			return errors.New("unknown worker action")
		}
		fmt.Printf("Persistent worker: %+v\n", report)
		return e
	}
	if strings.HasPrefix(action, "--preview-") {
		// The persistent preview is a synthetic snapshot namespace only.
		// No general cloud writes, no account switch, and no new login.
		binding, e := store.OfflineCache()
		if e != nil {
			return e
		}
		key := filepath.Base(binding)
		userDir, e := os.UserCacheDir()
		if e != nil {
			return e
		}
		dir := filepath.Join(userDir, "HNDCloudDrive", "Preview13")
		var remote *drive.Client
		offline := action == "--preview-offline" || action == "--preview-open-offline"
		switch action {
		case "--preview-init", "--preview-offline", "--preview-online", "--preview-open", "--preview-open-offline":
		default:
			return errors.New("unknown preview action")
		}
		if !offline {
			src, e := auth.Session(ctx, cfg, store)
			if e != nil {
				return e
			}
			remote = drive.New(oauth2.NewClient(ctx, src))
			accountCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			account, e := remote.AccountID(accountCtx)
			cancel()
			if e != nil {
				return e
			}
			bound, e := store.BindCache(account)
			if e != nil || bound != binding {
				return errors.New("preview account binding not verified")
			}
		}
		var report wincloud.PreviewReport
		if action == "--preview-open" || action == "--preview-open-offline" {
			openCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
			defer stop()
			report, e = wincloud.VerifyPreview(openCtx, remote, dir, key, "open")
		} else {
			testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
			defer cancel()
			if action == "--preview-init" {
				report, e = wincloud.InitPreview(testCtx, remote, dir, key)
			} else {
				mode := "online"
				if offline {
					mode = "offline"
				}
				report, e = wincloud.VerifyPreview(testCtx, remote, dir, key, mode)
			}
		}
		fmt.Printf("Persistent preview: %+v\n", report)
		return e
	}
	if action == "--multi-sync-test" {
		src, e := auth.Session(ctx, cfg, store)
		if e != nil {
			return e
		}
		client := oauth2.NewClient(ctx, src)
		testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
		remote := drive.New(client)
		account, e := remote.AccountID(testCtx)
		if e != nil {
			return e
		}
		if _, e = store.BindCache(account); e != nil {
			return e
		}
		report, e := syncengine.CheckMulti(testCtx, remote)
		fmt.Printf("Live multi-file test: %+v\n", report)
		return e
	}
	if action == "--native-pull-test" {
		src, e := auth.Session(ctx, cfg, store)
		if e != nil {
			return e
		}
		client := oauth2.NewClient(ctx, src)
		testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
		remote := drive.New(client)
		account, e := remote.AccountID(testCtx)
		if e != nil {
			return e
		}
		if _, e = store.BindCache(account); e != nil {
			return e
		}
		report, e := wincloud.CheckNativePull(testCtx, remote)
		fmt.Printf("Native pull: %+v\n", report)
		return e
	}
	if action == "--auto-namespace-test" {
		src, e := auth.Session(ctx, cfg, store)
		if e != nil {
			return e
		}
		client := oauth2.NewClient(ctx, src)
		testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
		remote := drive.New(client)
		account, e := remote.AccountID(testCtx)
		if e != nil {
			return e
		}
		if _, e = store.BindCache(account); e != nil {
			return e
		}
		report, e := wincloud.CheckAutoNamespace(testCtx, remote)
		fmt.Printf("Auto namespace: %+v\n", report)
		return e
	}
	if action == "--namespace-live-test" {
		src, e := auth.Session(ctx, cfg, store)
		if e != nil {
			return e
		}
		client := oauth2.NewClient(ctx, src)
		testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
		remote := drive.New(client)
		account, e := remote.AccountID(testCtx)
		if e != nil {
			return e
		}
		if _, e = store.BindCache(account); e != nil {
			return e
		}
		report, e := wincloud.CheckLiveNamespace(testCtx, remote)
		fmt.Printf("Live namespace test: %+v\n", report)
		return e
	}
	if action == "--tree-live-test" {
		src, e := auth.Session(ctx, cfg, store)
		if e != nil {
			return e
		}
		client := oauth2.NewClient(ctx, src)
		testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
		remote := drive.New(client)
		account, e := remote.AccountID(testCtx)
		if e != nil {
			return e
		}
		if _, e = store.BindCache(account); e != nil {
			return e
		}
		report, e := wincloud.CheckLiveTree(testCtx, remote)
		fmt.Printf("Live native tree: %+v\n", report)
		return e
	}
	if action == "--sync-live-test" {
		src, e := auth.Session(ctx, cfg, store)
		if e != nil {
			return e
		}
		client := oauth2.NewClient(ctx, src)
		testCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
		remote := drive.New(client)
		account, e := remote.AccountID(testCtx)
		if e != nil {
			return e
		}
		if _, e = store.BindCache(account); e != nil {
			return e
		}
		report, e := syncengine.CheckLive(testCtx, remote)
		fmt.Printf("Live two-way test: %+v\n", report)
		return e
	}
	if action == "--transfer-test" {
		// No interactive fallback: prove that the existing protected session works.
		src, e := auth.Session(ctx, cfg, store)
		if e != nil {
			return e
		}
		client := oauth2.NewClient(ctx, src)
		testCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		remote := drive.New(client)
		account, e := remote.AccountID(testCtx)
		if e != nil {
			return e
		}
		dir, e := store.BindCache(account)
		if e != nil {
			return e
		}
		cache, e := drive.OpenCache(dir)
		if e != nil {
			return e
		}
		report, e := remote.LiveTransferCheck(testCtx, cache)
		fmt.Printf("Live transfer: %+v\n", report)
		return e
	}
	if action == "--offline-check" {
		dir, e := store.OfflineCache()
		if e != nil {
			return e
		}
		cache, e := drive.OpenCache(dir)
		if e != nil {
			return e
		}
		f, _, e := cache.OpenCached(ctx, id)
		if e != nil {
			return e
		}
		defer f.Close()
		n, e := io.Copy(io.Discard, f)
		if e != nil {
			return e
		}
		fmt.Printf("Offline read successful: %d bytes. No network request.\n", n)
		return nil
	}
	src, err := auth.Session(ctx, cfg, store)
	if errors.Is(err, auth.ErrNoSession) {
		return errors.New("no saved session; use initial login")
	}
	if err != nil {
		return err
	}
	client := oauth2.NewClient(ctx, src)
	if action == "--probe" {
		probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err = drive.Probe(probeCtx, client); err != nil {
			return err
		}
		fmt.Println("Read-only Google Drive connection successful. No files changed.")
		return nil
	}
	remote := drive.New(client)
	// Bound metadata requests; allow large files a longer, separate deadline.
	metaCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	account, e := remote.AccountID(metaCtx)
	if e != nil {
		cancel()
		return e
	}
	dir, e := store.BindCache(account)
	if e != nil {
		cancel()
		return e
	}
	meta, e := remote.Metadata(metaCtx, id)
	cancel()
	if e != nil {
		return e
	}
	cache, e := drive.OpenCache(dir)
	if e != nil {
		return e
	}
	downloadCtx, stop := context.WithTimeout(ctx, 30*time.Minute)
	defer stop()
	f, e := cache.Open(downloadCtx, meta, remote)
	if e != nil {
		return e
	}
	defer f.Close()
	fmt.Println("File snapshot verified and cached. No remote data changed.")
	return nil
}
