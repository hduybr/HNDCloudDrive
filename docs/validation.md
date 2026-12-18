# Validation record · 2026-12-18

Developer preview 0.1.0-dev.56. Windows 10 Pro 21H1 build 19043.1237, Cloud Files 19041.1081 integration 800, amd64, NTFS. This is a compatibility result on an older platform. Windows 11 desktop acceptance remains open.

| Check | Result |
| --- | --- |
| Go 1.27.5 module verification, vet and Windows GUI compile | Passed |
| Staticcheck v0.8.2 correctness, simplification and unused checks | Passed with `-checks "SA*,S*,U*,-ST*"`. Style rules excluded. |
| govulncheck v1.11.0 after Go and dependency updates | No known findings reported in this scan |
| Local suite, seven packages | 157 passed, 4 failed, 0 skipped (top-level tests) |
| Provider, account and installer validation | No live Google account, live upload, installation or upgrade attempted |

## Delete safety

The external delete command removed generated placeholders even after the provider callback returned a refusal. In an isolated diagnostic, rename was blocked, delete still removed the file and the provider reported no acknowledgement error. Checking command exit status alone is insufficient. **Do not use the preview with personal data.**

Reproduce in an isolated Windows profile with `go test -count=1 -timeout=180s -v ./wincloud`. The four failed tests on this host are retained.

- `TestBoundGoogleRootAllowsExplorerRenameButStillDeniesUnjournaledDelete`
- `TestPersonalDeleteAfterSameSizeLocalEditPreservesUserData`
- `TestPersonalCleanBinaryDeleteFailsClosedUntilDurableSnapshotSafe`
- `TestCloudFilesGuardDeniesExternalDeleteAndRenameWithoutExplorerHang`

The command entry point refuses setup and sync on Cloud Files builds below 22000. This reduces exposure on the observed platform. It does not repair the Windows 10 behavior or prove the guard on newer systems. Tests exercise the underlying provider directly.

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
- [ ] Document the privacy policy and consent screen. Complete provider review and code signing before distributing binaries. Publish checksums for each release.
- [ ] Measure cold startup, cache hits, large queues, throttling and idle CPU separately. Keep personal paths and provider identifiers out of reports.
