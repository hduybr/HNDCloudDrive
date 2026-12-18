//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

// RunMyDriveViewer keeps the personal Cloud Files provider connected for
// on-demand Explorer reads. Unlike the writable isolated fixture it has NO
// mutation scope or upload/queue worker. This is a viewing-only preview,
// never the default general Drive sync mode. Closing disconnects gracefully.
func RunMyDriveViewer(ctx context.Context, c *drive.Client, s *auth.WindowsStore, test bool) (TrayReport, error) {
	return runGoogleViewer(ctx, c, s, test, "", "")
}

// RunAdditionalGoogleViewer uses a separate account-scoped DPAPI session and
// a distinct identity-bound CFAPI root. Like the primary Z: root it is only
// a viewing client: Google writes, trash and delete remain disabled.
func RunAdditionalGoogleViewer(ctx context.Context, c *drive.Client, s *auth.WindowsStore, clientID, accountID string, test bool) (TrayReport, error) {
	return runGoogleViewer(ctx, c, s, test, clientID, accountID)
}
func runGoogleViewer(ctx context.Context, c *drive.Client, s *auth.WindowsStore, test bool, clientID, accountID string) (out TrayReport, err error) {
	additional := accountID != ""
	// Hold a lifetime single-owner lock BEFORE initial Google metadata
	// bootstrap. Otherwise concurrent Start Menu clicks can both begin
	// mounting before the short-lived projection lease is acquired.
	var owner *previewLease
	var ownerErr error
	if additional {
		ownerDir, e := additionalGoogleDir(accountID)
		if e != nil {
			return out, e
		}
		owner, ownerErr = acquirePreview(ownerDir + ".owner")
	} else {
		owner, ownerErr = acquireMyDriveViewerOwner()
	}
	if ownerErr != nil {
		return out, ownerErr
	}
	defer owner.Close()
	// Resolve the permitted state directory BEFORE any network request so
	// a previously authenticated account can reopen its hydrated files offline.
	var dir string
	if additional {
		dir, err = additionalGoogleDir(accountID)
		if err != nil {
			return
		}
	} else {
		appState, e := AppStateDir()
		if e != nil {
			return out, e
		}
		dir = filepath.Join(filepath.Dir(appState), "MyDriveReadOnly")
	}
	mountCtx, cancelMount := context.WithTimeout(ctx, 25*time.Second)
	if additional {
		_, err = CheckAdditionalMyDriveMount(mountCtx, c, s, clientID, accountID)
	} else {
		_, err = CheckMyDriveMount(mountCtx, c, s)
	}
	cancelMount()
	offlineStart := false
	if err != nil {
		if !offlineViewerCandidate(err) {
			return
		}
		offlineStart = true
	}
	// This verified local catalog also avoids two extra remote requests on
	// normal online startup. It refuses to adopt any unbound account.
	catalog, cacheErr := cachedViewerCatalog(dir, s, accountID)
	if cacheErr != nil {
		return out, cacheErr
	}
	account, root := catalog.account, catalog.root
	err = nil
	lease, err := acquirePreview(dir)
	if err != nil {
		return
	}
	defer lease.Close()
	desired, err := drive.LoadNamespaceIndex(filepath.Join(dir, "desired.json"), account, root, drive.DefaultNamespaceLimits())
	if err != nil {
		return
	}
	visibleInitial, _, e := visiblePersonalForAccount(dir, s, account, desired)
	if e != nil {
		return out, e
	}
	projectedCatalog, e := drive.ProjectWorkspaceLinks(visibleInitial)
	if e != nil {
		return out, e
	}
	p, err := openProjectionNamed(dir, account, projectedCatalog, personalHydration{c, account}, false, "My Drive (Read Only)")
	if err != nil {
		return
	}
	// Wait for an explicitly confirmed local rescue before disconnecting
	// the CFAPI root during application exit or Windows shutdown.
	var rescueWait sync.WaitGroup
	var rescueRunning atomic.Bool
	var localDiskSafety sync.Mutex // serialize private backup and explicit recovery
	quietLocalBackup := func() {
		if test {
			return
		}
		rescueWait.Add(1)
		go func() {
			defer rescueWait.Done()
			localDiskSafety.Lock()
			defer localDiskSafety.Unlock()
			if rescueRunning.Load() {
				return
			}
			if _, e := BackupUnknownPersonalFiles(p); e != nil {
				RecordAppStartupFailure(fmt.Errorf("background C: safety snapshot: %w", e))
			}
		}()
	}

	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	defer rescueWait.Wait()

	// Primary Z: now reuses the proven durable X: projection writer.
	// No separate acknowledgement dialogs or manual refresh are required.
	// Additional accounts remain independently isolated until enrolled.
	var personalSync *personalWriter
	if !test && !additional {
		personalSync, err = newPersonalWriter(p, c, s, dir, account)
		if err != nil {
			return out, err
		}
		if err = AllowLocalRenameOnBoundRoot(p); err != nil {
			return out, err
		}

	}
	// Existing personal roots may contain files created locally while the
	// viewer was read-only. Keep the root mounted for user recovery, but do
	// not reconcile cloud metadata into that directory until the local
	// changes have been copied out and checked by their owner.
	localWarning := auditPersonalView(p)
	if localWarning != nil && !errors.Is(localWarning, ErrPersonalLocalUnsynced) {
		return out, localWarning
	}
	if localWarning != nil {
		quietLocalBackup()
	} // no prompt, no Google API

	var reportLocation atomic.Value
	reportLocation.Store("")
	if localWarning != nil && !test {
		if path, _, e := CreatePersonalLocalReport(p); e == nil {
			reportLocation.Store(path)
		}
	}
	if !additional {
		if e := releasePendingGoogleAlias(); e != nil {
			return out, e
		}
	}
	sameRoot := p.state.LocalRoot
	var mapped CloudDriveLetter
	var letterErr error
	if additional {
		mapped, letterErr = AssignAdditionalGoogleLetter(p.fs.path, sameRoot, accountID)
	} else {
		mapped, letterErr = AssignPrimaryGoogleZ(p.fs.path, sameRoot)
	}
	if letterErr != nil {
		RecordAppStartupFailure(fmt.Errorf("map My Drive in This PC: %w", letterErr))
		if test {
			return out, letterErr
		}
	}
	quotaInfo := ProviderCapacity{Provider: "Google Drive", Account: "Google Drive", UnlimitedOrUnknown: true, Display: "Chưa có số liệu dung lượng Google."}
	quotaStale := true
	if cached, recorded, cacheErr := loadGoogleQuotaSnapshot(dir, account, time.Now()); cacheErr == nil {
		quotaInfo = personalCapacity(cached)
		quotaInfo.Display += " · số liệu gần nhất: " + recorded.Local().Format("02/01 15:04")
	}
	// Do not delay launching Explorer/tray to query Google storage. A separate
	// bounded worker refresh below runs even when metadata bootstrap timed out.
	quotaLabel := googleQuotaDriveLabel(quotaInfo, quotaStale)
	if additional {
		quotaLabel = "Google Drive"
		if quotaInfo.Account != "Google Drive" {
			quotaLabel += " · " + quotaInfo.Account
		}
	}
	if mapped.Letter != "" {
		if e := applyDriveIcon(mapped.Letter, "google", quotaLabel, p.fs.path); e != nil {
			RecordAppStartupFailure(fmt.Errorf("set Google Drive identity icon: %w", e))
		} else {
			notifyGoogleQuotaDriveLabel(mapped.Letter)
		}
	}
	workspace := p.fs.path
	if mapped.Letter != "" {
		workspace = mapped.Letter + `\`
	}

	exe, err := os.Executable()
	if err != nil {
		return
	}
	config, err := InstalledConfig()
	if err != nil {
		return
	}
	if registrationErr := RegisterDriveAddAccountVerb(exe); registrationErr != nil {
		RecordAppStartupFailure(fmt.Errorf("register Explorer Google account verb: %w", registrationErr))
	}
	command, err := startupCommandFor(exe, config, "--worker-my-drive-view")
	if err != nil {
		return
	}
	a := &trayApp{
		workspace:   workspace,
		command:     command,
		startupName: appStartupName,
		unified:     false,
		readonly:    true,
		twoWay:      personalSync != nil,

		localReport:  &reportLocation,
		rescueActive: &rescueRunning,
		rescueWait:   &rescueWait,
		rescueLocal: func() (string, int, error) {
			localDiskSafety.Lock()
			defer localDiskSafety.Unlock()
			return RescueUnknownPersonalFiles(p)
		},

		test: test,
		validateFolder: func() error {
			id, e := rootIdentity(p.fs.path)
			if e != nil || id != sameRoot {
				return errors.New("My Drive Cloud Files root replaced")
			}
			return nil
		},
	}
	stateLabel := " — chỉ xem"
	if personalSync != nil {
		stateLabel = " — đồng bộ hai chiều"
	}
	if offlineStart {
		stateLabel = " — offline · tự đồng bộ khi có mạng"
	}
	if localWarning != nil {
		stateLabel = " — có tệp chưa đồng bộ; giữ nguyên trên máy"
	}
	init := trayStatus{Text: "Google Drive · " + quotaInfo.Account + " (" + mapped.Letter + ")" + stateLabel, Report: WorkerReport{CloudQuota: quotaInfo.Display}}
	out, err = runTrayUI(ctx, a, init, func(workCtx context.Context, publish func(trayStatus)) error {
		if e := a.validateFolder(); e != nil {
			return e
		}
		// The personal Google Z: worker is the normal app entrypoint. Restart
		// independently authorized secondary accounts here; the isolated X:
		// test worker is no longer needed for login/startup.
		if !test && !additional {
			if oauthCfg, cfgErr := auth.ReadDesktopConfig(config); cfgErr == nil {
				if registry, regErr := auth.NewWindowsAccountRegistry(oauthCfg.ClientID); regErr == nil {
					if accounts, listErr := registry.List(); listErr == nil {
						for _, acct := range accounts {
							child := exec.Command(exe, "--view-google-account", acct.ID)
							if launchErr := child.Start(); launchErr != nil {
								RecordAppStartupFailure(fmt.Errorf("restore Google account viewer: %w", launchErr))
							} else {
								go func(cmd *exec.Cmd) { _ = cmd.Wait() }(child)
							}
						}
					}
				}
			}
		}
		r := WorkerReport{Workspace: p.fs.path, Files: len(desired.Nodes), CloudQuota: quotaInfo.Display}
		isOffline := offlineStart
		localGuarded := localWarning != nil

		statusLine := func() string {
			mode := "; chỉ xem"
			if personalSync != nil {
				mode = "; đồng bộ hai chiều"
			}
			if isOffline {
				mode = "; offline · tự đồng bộ khi có mạng"
			}
			return fmt.Sprintf("Google Drive · %s (%s) — %d mục%s", quotaInfo.Account, mapped.Letter, r.Files, mode)
		}
		publish(trayStatus{Text: statusLine(), Report: r})
		lastQuotaCheck := time.Time{}
		refreshQuota := func() {
			// The Google quota endpoint is independent of the large My Drive
			// namespace bootstrap and of upload/recovery. Never call it from
			// Explorer, a Cloud Files callback or the tray UI thread.
			lastQuotaCheck = time.Now()
			quotaCtx, stopQuota := context.WithTimeout(workCtx, 9*time.Second)
			q, quotaErr := c.AboutAccount(quotaCtx)
			stopQuota()
			if quotaErr != nil {
				return // offline: retain the clearly marked last-known value
			}
			if q.AccountID != account {
				RecordAppStartupFailure(errors.New("Google quota response account identity changed; no capacity published"))
				return
			}
			if validateGoogleQuota(account, q) != nil {
				return
			}
			quotaInfo = personalCapacity(q)
			quotaStale = false
			r.CloudQuota = quotaInfo.Display
			if e := saveGoogleQuotaSnapshot(dir, account, q, time.Now()); e != nil {
				RecordAppStartupFailure(fmt.Errorf("save verified Google capacity: %w", e))
			}
			if mapped.Letter != "" && !additional {
				nextLabel := googleQuotaDriveLabel(quotaInfo, false)
				if quotaLabel != nextLabel {
					if e := applyDriveIcon(mapped.Letter, "google", nextLabel, p.fs.path); e != nil {
						RecordAppStartupFailure(fmt.Errorf("update Google capacity label: %w", e))
					} else {
						quotaLabel = nextLabel
						notifyGoogleQuotaDriveLabel(mapped.Letter)
					}
				}
			}
			publish(trayStatus{Text: statusLine(), Report: r})
		}
		lastSafetyAudit := time.Now()

		// During a requested local recovery no Google catalog changes may
		// be applied to the same path. Resume automatically after re-audit.
		pollOnce := func() error {
			if rescueRunning.Load() {
				return ErrPersonalLocalUnsynced
			}

			pollCtx, stop := context.WithTimeout(workCtx, 90*time.Second)
			defer stop()
			// Keep new local edits durable on C: even if the first Google
			// enrollment/recovery request times out. The online path still
			// resolves an acknowledged Delete BEFORE scanning local changes.
			captureIfOffline := func(cause error) error {
				stats, result := capturePersonalWhenOffline(cause, func() (QueueCycleReport, error) {
					return personalSync.SyncOneCycle(pollCtx, desired, false)
				})
				if offlineViewerCandidate(cause) {
					r.Pending = stats.Pending
					r.Conflicts = stats.Conflicts
					r.Staged += stats.Captured
				}
				return result
			}
			if personalSync != nil {
				// Recover confirmed remote vault moves before scanning local edits:
				// an interrupted Explorer Delete leaves an absent enrolled path.
				// The ordinary C: capture must not block its namespace checkpoint.
				if err = personalSync.connect(pollCtx, desired); err != nil {
					return fmt.Errorf("Z account enrollment: %w", captureIfOffline(err))
				}
				if _, err = personalSync.ensureRecoveryVault(pollCtx); err != nil {
					return fmt.Errorf("Z recovery enrollment: %w", captureIfOffline(err))
				}
				if _, err = personalSync.syncPersonalDeletes(pollCtx); err != nil {
					return fmt.Errorf("Z recovery resume: %w", captureIfOffline(err))
				}
				localStats, syncErr := personalSync.SyncOneCycle(pollCtx, desired, true)
				r.Pending = localStats.Pending
				r.Conflicts = localStats.Conflicts
				r.Staged += localStats.Captured
				if syncErr != nil {
					return fmt.Errorf("Z content sync: %w", syncErr)
				}
				if _, _, err = personalSync.protect(); err != nil {
					return err
				}
				if err = ConfigurePersonalVaultDelete(personalSync); err != nil {
					return err
				}
				if err = AllowLocalRenameOnBoundRoot(p); err != nil {
					return err
				}
			}

			if localGuarded || time.Since(lastSafetyAudit) > 2*time.Minute {
				if auditErr := auditPersonalView(p); auditErr != nil {
					if !localGuarded && !test && errors.Is(auditErr, ErrPersonalLocalUnsynced) {
						if path, _, e := CreatePersonalLocalReport(p); e == nil {
							reportLocation.Store(path)
						}
					}
					if !localGuarded {
						quietLocalBackup()
					}
					localGuarded = true
					return auditErr
				}
				localGuarded = false
				reportLocation.Store("")

				lastSafetyAudit = time.Now()
			}
			currentAccount, e := c.AccountID(pollCtx)
			if e != nil {
				return e
			}
			if currentAccount != account {
				return errors.New("personal viewing account changed")
			}
			// Quota refresh is deliberately independent of namespace polling.
			next, _, e := drive.PollNamespace(pollCtx, c, desired, drive.DefaultNamespaceLimits())
			if e != nil {
				return e
			}
			visibleNext, _, e := visiblePersonalForAccount(dir, s, account, next)
			if e != nil {
				return e
			}
			projectionNext, e := drive.ProjectWorkspaceLinks(visibleNext)
			if e != nil {
				return e
			}
			if e = drive.SaveNamespaceIndex(filepath.Join(dir, "desired.json"), account, next, drive.DefaultNamespaceLimits()); e != nil {
				return e
			}
			desired = next
			projected, e := p.reconcile(projectionNext, false)
			if e != nil {
				return e
			}
			if personalSync != nil {
				if e = AllowLocalRenameOnBoundRoot(p); e != nil {
					return e
				}
			}
			if personalSync != nil {
				if e = ConfigurePersonalVaultDelete(personalSync); e != nil {
					return e
				}
			}

			_, refreshDeferred, e := p.refreshIncoming(pollCtx, projectionNext)
			if e != nil {
				return e
			}
			r.Files = len(next.Nodes)
			r.Cycles++
			r.Deferred = projected.Deferred + projected.Unsupported + projected.Retained + refreshDeferred
			isOffline = false
			publish(trayStatus{Text: statusLine(), Report: r})
			return nil
		}
		if test {
			if localGuarded {
				r.Cycles++ // Verified local-safety mode, not a Google sync.
				r.Deferred++
				publish(trayStatus{Text: "My Drive — có tệp cục bộ chưa đồng bộ; tránh chỉnh sửa trên ổ", Report: r})
				return nil
			}
			if offlineStart {
				r.Cycles++ // A local catalog/CFAPI reconnect, not a cloud sync.
				publish(trayStatus{Text: statusLine(), Report: r})
				return nil // All HTTP deliberately blocked by acceptance harness.
			}
			return pollOnce()
		}
		tick := time.NewTicker(12 * time.Second)
		defer tick.Stop()
		// File-close events wake only the private C: capture path. Ordinary
		// Drive polling remains every 12s; no Google API runs in callbacks.
		// A nil channel disables the extra case for read-only viewers.
		var closeWake <-chan struct{}
		if personalSync != nil {
			closeWake = personalSync.localWake
		}
		if personalSync != nil {
			// Native NTFS change notifications are more reliable than the
			// optional CFAPI close callback for ordinary editor writes.
			// Watch only the account-bound Cloud Files root; C: queue/cache
			// are outside it and cannot feed back into this notification.
			watchCtx, stopWatch := context.WithCancel(workCtx)
			var watchDone sync.WaitGroup
			watchDone.Add(1)
			go func() {
				defer watchDone.Done()
				if watchErr := watchPersonalRootChanges(watchCtx, p.fs.path, personalSync.localWake, nil); watchErr != nil &&
					watchCtx.Err() == nil {
					RecordAppStartupFailure(fmt.Errorf("Google local change watcher unavailable (periodic scan retained): %w", watchErr))
				}
			}()
			// Stop watcher and wait for its kernel handle to close before
			// the provider's CFAPI sync root is disconnected.
			defer watchDone.Wait()
			defer stopWatch()
		}
		lastCloseCapture := time.Time{}
		// Initial poll closes the gap between the bootstrap and tray launch.
		lastErrorFingerprint := ""
		pollCloudNow := true
		for {
			// Keep startup responsive: the tray has already been created.
			// Even if My Drive metadata or recovery is unavailable, the quota
			// endpoint can still update the Google capacity label.
			interval := 10 * time.Minute
			if quotaStale {
				interval = 2 * time.Minute
			}
			if !test && time.Since(lastQuotaCheck) >= interval {
				refreshQuota()
			}
			if e := workCtx.Err(); e != nil {
				return e
			}
			if pollCloudNow {
				if e := pollOnce(); e != nil {
					// Store a distinct actionable cause only once on C:.
					if fingerprint := safeDiagnosticReason(e); fingerprint != lastErrorFingerprint {
						RecordAppStartupFailure(fmt.Errorf("My Drive background sync: %w", e))
						lastErrorFingerprint = fingerprint
					}
					if errors.Is(e, ErrPersonalLocalUnsynced) {
						publish(trayStatus{Text: "My Drive — phát hiện tệp chưa đồng bộ; dữ liệu cục bộ được giữ nguyên", Report: r})
					} else {
						isOffline = true
						publish(trayStatus{Text: "My Drive — mất kết nối hoặc tạm hoãn; tệp cục bộ được giữ", Report: r})
					}
				}
			}
			pollCloudNow = false
			if e := workCtx.Err(); e != nil {
				return e
			}
			select {
			case <-workCtx.Done():
				return workCtx.Err()
			case <-tick.C:
				pollCloudNow = true
			case <-closeWake:
				// Internal reads and antivirus also cause Cloud Files close
				// events, so throttle the resulting C: inventory scans.
				if personalSync == nil || rescueRunning.Load() ||
					time.Since(lastCloseCapture) < 3*time.Second {
					continue
				}
				lastCloseCapture = time.Now()
				captureCtx, cancelCapture := context.WithTimeout(workCtx, 60*time.Second)
				stats, captureErr := personalSync.SyncOneCycle(captureCtx, desired, false)
				cancelCapture()
				if captureErr != nil {
					if fingerprint := safeDiagnosticReason(captureErr); fingerprint != lastErrorFingerprint {
						RecordAppStartupFailure(fmt.Errorf("save closed Google file locally: %w", captureErr))
						lastErrorFingerprint = fingerprint
					}
					publish(trayStatus{Text: "Google Drive — cần kiểm tra bộ nhớ tạm C:; tệp cục bộ được giữ", Report: r})
					continue
				}
				r.Pending = stats.Pending
				r.Conflicts = stats.Conflicts
				r.Staged += stats.Captured
				if stats.Captured != 0 {
					publish(trayStatus{Text: "Google Drive — đã lưu bản sửa trên máy; đang chờ đồng bộ", Report: r})
				}
				// On new durable local data, advance the Google upload without
				// waiting for the next 12s poll when the last session was healthy.
				// All read-only close events stay entirely local and coalesced.
				pollCloudNow = stats.Captured > 0 && !isOffline
			}
		}
	})
	return
}
