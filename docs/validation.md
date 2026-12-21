# Validation record · 2026-12-21

## Full preview · [dev.96](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.96)

[Windows release source](https://github.com/hduybr/HNDCloudDrive/commit/92fa215fa9f54b02c007c0c833cfe6e89203c788) includes localized language names, text rendering changes and update notifications. Full dev.95 was tested locally. Older installations need one manual upgrade to receive the built-in checker.

| Check | Evidence | Limits |
| --- | --- | --- |
| Regression | Go vet and module verification passed. With HND_TEST_RCLONE configured, 541 test results passed and none failed. The opt-in WinFsp comparison passed separately. | The process-owner probe skips its standalone invocation and runs as a child. |
| Rendering and alerts | The five language menus and update actions passed tests. A synthetic GDI frame exercised 100%, 125% and 150% mapping. Windows created the badged icon. | This does not cover every display or guarantee notification delivery under Windows Focus settings. |
| Update safety | Tests rejected modified, oversized, truncated and mismatched downloads. Simulated sync, sign-in, in-use files, active uploads and missing statistics all blocked the update exit. | Checksums verify integrity against GitHub. The installer has no Authenticode signature. |
| Installed build | Setup upgraded dev.95 on Windows x64. The running binary matched the local build and four mounted volumes returned. | No system restart or account-wide sync was requested. |
| Public download | The release list initially lagged publication. A subsequent check using a simulated dev.95 version found dev.96. The updater downloaded and checked the public installer, confirmed its Internet zone and write lock, then discarded the test copy. A dev.96 check offered no update. BUILD.txt and SHA256SUMS.txt matched the local files. | The post-publication check stopped before launching Setup. The interactive installer handoff to a future release has not been tested end to end. |

To repeat the local update tests from Windows x64, run `go test -count=1 ./internal/previewupdate ./wincloud ./cmd/full -run 'Test(PreviewChannel|Update|LocalizedPanelFrame|ExitPreflight)'`. These tests use synthetic data. The live public download was a separate release check.

## Full preview · [dev.94](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.94)

On Windows x64, Go vet and module verification passed. With HND_TEST_RCLONE set to the pinned rclone 1.76.1 executable, the regression run passed 522 tests across 13 packages with zero failures. The owner probe runs as a child process. The opt-in WinFsp comparison ran separately and passed. [Release source](https://github.com/hduybr/HNDCloudDrive/commit/4397ffe08a710e1e27c1fa9139e8cc69e9d43920).

### Reopening after 122 seconds

Two temporary read-only WinFsp mounts used independent loopback HTTP fixtures. Each directory listing had an artificial 80 ms delay. Each 128 KiB read was checked byte for byte. The file and folder were in different directories. The timings below are one paired observation on Windows 10 x64, excluding Explorer rendering and application startup.

| Operation | 2-minute cache | 5-minute cache |
| --- | ---: | ---: |
| First file read | 133.2 ms | 133.2 ms |
| First folder listing | 86.0 ms | 86.6 ms |
| Repeat file read after 122 s | 88.8 ms | 9.7 ms |
| Repeat folder listing after 122 s | 85.5 ms | 1.9 ms |
| Source listings on repeat | 2 | 0 |

Subsequent warm file reads had similar medians (0.52 and 0.51 ms across 30 samples). The 95th percentile varied from 1.05 to 4.20 ms in this run. The benefit is specific to avoided listing requests. Real provider latency, large directories and missed change notifications were outside this fixture. Production mounts retain 10-second polling. An update from another device can remain unseen until cache expiry if notifications fail.

To repeat the comparison with WinFsp installed, set HND_TEST_RCLONE as described below and run from the checkout in PowerShell.

```powershell
$env:HND_BROWSE_COMPARE = '1'
try {
    go test -count=1 -timeout=210s -v ./cmd/full -run '^TestBrowseWinFspComparison$'
} finally {
    Remove-Item Env:HND_BROWSE_COMPARE
}
```

The published installer and both metadata files were downloaded and verified against the build outputs. The installation check confirmed four mounted volumes after application launch. No operating system restart was performed for this build.

## Full preview · [dev.93](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.93)

| Check | Observed result | Limit |
| --- | --- | --- |
| Windows 11 x64 installation | Downloaded installer hash matched the release. Setup completed and the panel opened. [Recording and steps](windows-11.md) | No private OAuth flow shown. Installer unsigned. |
| Windows regression suite | Go vet passed. 520 test results passed, zero failures, with HND_TEST_RCLONE set. TestOwnerProcessProbe skips its standalone invocation and runs as a child. | Local maintainer run on the [release source](https://github.com/hduybr/HNDCloudDrive/commit/4d85b4cab9ad3438343ff655c3171a742573ae81). |
| Language selection | Japanese and Korean selections persisted in Windows settings. Vietnamese was restored. | UI checks do not establish translation quality. |
| Multiple accounts | Two Google drives, one OneDrive and one Dropbox drive visible on a separate PC. | A second Microsoft account remained unverified after HTTP 429 responses. |

### Reproduce the regression run

From a Windows x64 checkout of the release tag, follow [the contributor setup](../CONTRIBUTING.md). Use the pinned rclone executable verified against the project's engine hash. In PowerShell, replace the example path with the verified executable path.

```powershell
$env:HND_TEST_RCLONE = (Resolve-Path .\dist\rclone.exe).Path
go vet ./...
go test -count=1 -timeout=180s ./...
```

### Earlier recovery testing · interim results

By 04:51 ICT on December 21, the separate Windows test harness had verified 13 unique cycles, seven uploads and six downloads. The test used generated data in a restricted scope. It blocked network access for the test engine, checked that the offline copy remained intact, restored connectivity and verified both copies after automatic reconciliation. One interrupted cycle resumed after sleep. The first cycle crossed a reboot and a verifier authorization error (401). The independent recheck matched the pre-reboot SHA-256 to local and cloud bytes. Retries count once per cycle.

This is a checkpoint from earlier builds, not a completed 48-hour run or a dev.93 endurance result. No full personal account was enrolled for this test.

### Performance and known limits

A synthetic four-drive benchmark with a fixed 120 ms delay per connection measured 241 ms with three workers and 121 ms with four. Single real-device observations for all four drive letters were 3.25 s on dev.91 and 3.41 s on dev.92. These observations do not demonstrate faster real-world startup or file opening. Network conditions and cached data matter.

For reproducible feedback, include the Windows build, app version, provider, number of drives, expected behavior and actual result. Use invented filenames. Report [security or data loss](../SECURITY.md) privately.

## Full and native regression tests · 0.1.0-dev.75

Windows 10 x64 laptop, NTFS. The four tests listed under [earlier delete results](#earlier-delete-results) failed before the change. A metadata handle could close while another handle from the same process still had delete access. The compatibility guard now reopens the same file without delete sharing before releasing temporary read-only protection. It does not grant a delete, unlock personal Cloud Files setup on older Windows, or change the WinFsp online drive's delete policy.

- All four previously failing tests plus the guarded round trip and identity/attribute test passed 300 consecutive iterations each. The final suite includes an additional check with a live DELETE handle.
- With HND_TEST_RCLONE set to the verified Windows x64 rclone 1.76.1 executable, 479 tests passed across 13 packages, zero failed. TestOwnerProcessProbe runs as a subprocess and skips standalone. Module verification, tidy diff, Go vet and the Go advisory check passed.
- The offline test used a unique generated folder on Google Drive and a temporary NTFS tree. Its root and child IDs were checked before replication. Only the engine lost connectivity through a local rejecting proxy, while an independent Drive API read confirmed the original bytes. No laptop network settings changed.
- The automatic reconciliation path deferred a fresh save. After reconnect, a same-length edit and a nested 6,660,000-byte binary with Vietnamese names matched the downloaded bytes. A remote update reached the local copy. Simultaneous edits produced both conflict versions on each side.
- Removing the local sample stopped the run and retained the remote content. Restoring it allowed the next run. Moving a remote sample to Trash left the original bytes on disk. The generated test root was then verified in Trash.
- This exercises the reconciliation code directly, without enabling automatic sync of an entire personal account. A separate pinned-engine test confirms that changing every existing file, including a one-file tree, triggers a safety stop. Windows 11 desktop testing, long-duration use and Google approval remain open.

## Earlier results · 2026-12-18

## Metadata viewer · 0.1.0-dev.61

A real Google Desktop OAuth flow completed on Windows 10 Pro 21H1 x64. The app obtained quota and a nonempty My Drive listing. Two fresh processes restored the saved session and fetched both again without interactive login. No account identifiers, filenames, credentials or callback URLs are included in this report. This verifies one configured account. It does not establish public OAuth approval, token lifetime, Windows 11 compatibility or full sync safety.

The full suite with seed 6118 returned 179 passes and the same four native delete failures across eight packages. New tests cover metadata-only consent, encrypted local storage and forgetting, request restrictions, paged listings, quota and Windows picker layout. Folder paging and permission mismatch tests use synthetic responses. See [viewer setup and privacy](viewer.md).

## Windows sample installer · 0.1.0-dev.60

The installer contains the sample executable built from `./cmd/preview`, instructions, notices and license files. The developer client is excluded. The preview entry point accepts no arguments for normal use, `--about` for program information and `--self-test` for a local mounting check. Other arguments return exit code 2.

On Windows 10 Pro 21H1, the full suite with shuffle seed 6018 returned 174 passes and the same four delete failures in eight packages. Both new entry point tests passed. A per-user install, Start shortcut target, file hash, sample self-test, rejection of setup and login, and uninstall were checked on this laptop. This does not establish Windows 11 compatibility or safe personal sync.

The [published installer](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.60) was downloaded without GitHub authentication (HTTP 200, 6,207,992 bytes). Its SHA-256 matched the locally tested build and the published checksum. After installation the Start shortcut opened X:, a second invocation refused to displace it, and the final 27-byte edit matched the history copy by SHA-256 after closing X:. Uninstall of the same installer was tested separately and preserved the generated history.

To build the sample installer from source, use Go 1.27.5 and Inno Setup 6 on Windows x64. From the repository root, run `./packaging/build-preview.ps1` with the optional `-Compiler` path to ISCC.exe. The script tests the sample, builds the GUI and writes the installer and SHA256SUMS.txt under dist. The build embeds local build time. Checksums apply to a specific download.

## Developer preview · 0.1.0-dev.59

Windows baseline. Windows 10 Pro 21H1 build 19043.1237, Cloud Files 19041.1081 integration 800, amd64, NTFS. This is a compatibility result on an older platform. Windows 11 desktop acceptance remains open.

| Check | Result |
| --- | --- |
| Go 1.27.5 module verification, vet and Windows GUI compile | Passed |
| Staticcheck v0.8.2 correctness, simplification and unused checks | Passed with `-checks "SA*,S*,U*,-ST*"`. Style rules excluded. |
| govulncheck v1.11.0 after Go and dependency updates | No known findings reported in this scan |
| Local suite, seven packages | 172 passed, 4 failed, 0 skipped per run (176 top-level tests, shuffle seeds 5918 and 5902) |
| Local trial | Updated the per-user demo with a dev.58 backup. Verified the two shortcut targets and arguments. No production installer, live Google account or upload. |
| Demo | Five automated X: mounts and removals passed before installation and one more after installation. The installed interactive test also passed. |
| Recovery | Reopened the journal and restored 27 bytes to a new file without consuming the pending job. Tests cover corruption, existing destinations, stale jobs and changed file identity. |

Build dev.59 was stamped 2026-12-18 18:07:07 UTC+07. In the installed demo, a test wrote 27 new bytes to the generated document and sent OK within 10 ms. The process exited successfully, X: was gone and History contained exactly two files. The final copy matched the edited bytes by SHA-256.

## Offline recovery

On dev.58, a simulated clock rollback placed older pending data after a newer save. A malformed unrelated manifest also prevented copying a known intact job. Both cases reproduced before the fix and passed on dev.59. The logical ordering applies to newly queued saves under a single journal owner. It cannot infer the intended order of previously misordered jobs. Recovery by exact job still validates the requested record and payload. Enumerating or uploading a damaged queue remains blocked.

Five new tests cover rollback across reopen, independent recovery, path confinement, deduplication at capacity and the 64-version demo limit. At capacity a new edit remains in the working file. Older snapshots are retained. The limit test does not simulate a physically full disk.

```powershell
go test -run '^$' -bench '^BenchmarkRestoreCopy64$' -benchmem -benchtime=400ms -count=5 ./journal
```

Median of five runs on the same laptop with the same benchmark added to both versions. Each iteration restores a tiny generated document from 64 pending records to a new path and removes the output. Queue setup is excluded.

| Per recovery | dev.58 | dev.59 |
| --- | ---: | ---: |
| Elapsed | 3.381 ms | 1.372 ms |
| Allocated bytes | 179,654 | 39,215 |
| Allocations | 944 | 48 |

This measures local recovery overhead only. Large files, network transfer and Google sync were not benchmarked.

## Local history on Windows 10 (dev.58)

The installed interactive demo was tested with a generated 27-byte replacement, deliberately the same length as the original. The tester waited for the second history file, checked its SHA-256, removed the generated source, closed X: and verified the copy again. The copy remained intact after unmount. This checks recovery **after capture**. A save immediately followed by deletion before capture is still at risk.

Five new tests cover same-length edits followed by deletion, an immediate close, unrelated file exclusion, oversized edits and hard links. Repeat with `go test -count=5 -run '^TestDemo' ./wincloud`. Do not use real credentials or personal files.

## Earlier delete results

The external delete command removed generated placeholders even after the provider callback returned a refusal. In an isolated diagnostic, rename was blocked, delete still removed the file and the provider reported no acknowledgement error. Checking command exit status alone is insufficient. **Do not use the preview with personal data.**

Reproduce in an isolated Windows profile with `go test -count=1 -timeout=180s -v ./wincloud`. These four historical failures are retained as regression tests.

- `TestBoundGoogleRootAllowsExplorerRenameButStillDeniesUnjournaledDelete`
- `TestPersonalDeleteAfterSameSizeLocalEditPreservesUserData`
- `TestPersonalCleanBinaryDeleteFailsClosedUntilDurableSnapshotSafe`
- `TestCloudFilesGuardDeniesExternalDeleteAndRenameWithoutExplorerHang`

The command entry point refuses setup and sync on Cloud Files builds below 22000. On newer builds it also checks a new isolated sync root under the user cache. A separate Windows process attempts to delete a generated placeholder. Only a provider callback plus an unchanged file identity and matching bytes can pass. A second attempt follows a same-size edit if the first check passed. A timeout, missing callback or uncertain outcome prevents startup.

On this Windows 10 host, `--local-check` detected the loss of the generated file and returned exit code 1. The setup test and mount restoration commands also refused to start. This does not repair the underlying Windows behavior or certify newer systems. The four originally failing tests exercise the native provider directly. See [Microsoft's report on 21H1](https://learn.microsoft.com/en-us/answers/questions/523647/cloud-filter-api-delete-callback-deletes-a-file-re).

## Idle catalog work

```powershell
go test -run '^$' -bench BenchmarkIdleNamespacePoll4000 -benchmem -benchtime=750ms -count=5 ./drive
```

Median of five runs on the same Intel Core i5-1335U laptop with Go 1.27.5. The fixture is a synthetic 4,000-file catalog and an empty change feed. No network traffic or document payloads are measured.

| Metric per poll | dev.55 source | dev.56 candidate |
| --- | ---: | ---: |
| Time | 5.252 ms | 2.885 ms |
| Allocated bytes | 3,930,814 | 1,654,608 |
| Allocations | 40,128 | 20,053 |

The catalog validation walk now memoizes depth and avoids recreating the entire reachable catalog. The final candidate also includes dependency updates. Repeat on a representative workload before drawing conclusions about battery use, transfer rates or startup time.

## Release checklist

- [ ] **P0** Reproduce all four delete tests on clean Windows 11 x64 NTFS profiles. Check file identity and bytes after same-length edits, open handles, rename and immediate delete. Require a verified recoverable snapshot before expanding deletion support.
- [ ] **P0** Simulate process termination, loss of connectivity, full disks and revoked authorization during capture, upload and recovery. Verify exact transaction IDs and retained local bytes after restart.
- [ ] **P0** Exercise concurrent Office saves, changed remote versions, empty files, conflict copies, large resumable uploads and nested folders with synthetic accounts. No silent overwrite or removal.
- [ ] Verify startup after first sign-in, explicit opt-out, installer rollback, uninstall and a preoccupied Z: on fresh Windows 11 profiles.
- [ ] Document the privacy policy and consent screen. Complete provider review and code signing before distributing a client that can connect to Google. The unsigned sample is restricted to local fixtures. Publish checksums for each release.
- [ ] Measure cold startup, cache hits, large queues, throttling and idle CPU separately. Keep personal paths and provider identifiers out of reports.
