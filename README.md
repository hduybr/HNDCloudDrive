# HND CloudDrive

[Tiếng Việt](README.vi.md) · [Design](docs/design.md) · [Test results](docs/validation.md) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

HND CloudDrive is an experimental Google Drive client for Windows 11 x64, written in Go. It uses the Windows Cloud Files API to show files in Explorer. The goal is to let people keep working on cached documents during network outages and make pending changes recoverable.

## [Download the Windows x64 sample installer (.exe)](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.60/HNDCloudDrive-Preview-0.1.0-dev.60-win-x64-Setup.exe)

[Release notes and SHA-256](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.60) · [Give feedback](https://github.com/hduybr/HNDCloudDrive/issues/new)

Open **HND CloudDrive Preview** from Start. Edit the generated `X:\HND-test.txt`, save and close the editor, then press **OK** to see your copy in History. Leave X: free. To uninstall, use Settings → Apps. The sample history stays on disk.

> **0.1.0-dev.60 · Sample files only.** The installer is unsigned. No Google sign-in, personal sync or Z: drive is available in this build. Tested on Windows 10 Pro 21H1 x64 with NTFS and Cloud Files. Four delete safeguards failed on that host and Windows 11 acceptance is pending. Never use real documents. Keep Windows protection enabled.

## Developer client features (source build only)

| Area | Current behavior |
| --- | --- |
| Explorer | A local Cloud Files root with a preferred Z: alias. The capacity bar reflects the local volume. Google quota is reported separately. |
| Offline reads | Previously cached binary files can be reopened without a network request. Uncached content still needs a connection. |
| Pending changes | Local snapshots, checksums, a persistent queue and guarded reconciliation. An uncertain upload must be reconciled before acknowledging it. |
| Google accounts | Desktop OAuth with PKCE and Windows DPAPI session storage. Additional accounts are for viewing. |
| Deletion | Only eligible, empty folders can enter the personal recovery flow. Ordinary file deletion and recursive deletion are intentionally restricted. See the [known failure](docs/validation.md#delete-safety). |
| Workspace | Docs, Sheets and Slides open through browser links. |

## Build and inspect locally

Use Windows 11 x64, NTFS, Git and Go 1.27.5. No Google credentials are needed to build, inspect the version or run the local suite. Start PowerShell in a clean checkout.

```powershell
go mod download
go mod verify
go vet ./...
go build -trimpath -o .\bin\HNDCloudDrive.exe ./cmd/clouddrive
.\bin\HNDCloudDrive.exe --version
go test -count=1 -timeout=180s ./...
```

The native tests register temporary sync roots and exercise real filesystem operations against generated files. Use a disposable profile on a local NTFS volume with Cloud Files available. A generic Windows CI runner does not replace testing on a Windows 11 desktop.

To explore the offline components first, run `go test -count=1 ./drive ./journal`. For a reproducible workload, see [measurements](docs/validation.md#idle-catalog-work).

## Developer client commands for local testing

Run these commands separately in PowerShell after building. The demo is also available on the Windows 10 test host where personal sync is blocked.

- `./bin/HNDCloudDrive.exe --local-demo` opens a temporary X: alias for a generated offline save and a verified recovery copy. Close the dialog to unmap X:. Each run keeps its own folder in `%LOCALAPPDATA%\HNDCloudDrive-Samples`. An occupied X: is left alone. While the dialog is open, only edits to `X:\HND-test.txt` are tracked. OK opens the session's History folder. Cancel closes the demo without opening History.
- `./bin/HNDCloudDrive.exe --local-demo-test` verifies both files through X: and disconnects without a dialog.
- `./bin/HNDCloudDrive.exe --local-check` checks native reads, staged writes, recovery and the delete veto. A nonzero exit blocks acceptance. Add `-ui` to display the report in Vietnamese.
- `./bin/HNDCloudDrive.exe --native-check` tests only reads, save and journal recovery. A successful result alone does not establish delete safety.

### Try a local recovery

1. Start the interactive demo. Change a few letters in `HND-test.txt` without changing the file length. Save and close the editor.
2. Press OK. Open the new text copy in History and compare it with your edit. The history folder sits beside the mapped folder and survives unmounting.
3. To test removal, use **only generated data**. Wait for a matching history copy before deleting the sample. Earlier copies are never replaced. Up to 64 versions including the starting copy, 1 MiB per version, are supported in each demo session.

The dialog waits for the final save before showing History. At the 64-version limit you can still close an unchanged file. If a new edit cannot be captured, use the working folder shown in the warning to copy it elsewhere. See [recovery measurements](docs/validation.md#offline-recovery).

An edit deleted before capture may still be lost. This demo exercises local recovery. It does not enable Google sync or fix the Windows 10 deletion bug.

## Before connecting to Google

Read [the data flow and consent guide](docs/design.md#google-access) and [the release checklist](docs/validation.md#release-checklist). The installer is built from `./cmd/preview` and excludes the full developer client. [Build instructions and test results](docs/validation.md).

## How to help

Start with the [open engineering tasks](docs/validation.md#release-checklist). Reports that include the Windows build, Cloud Files platform and a minimal test using synthetic files are particularly useful. Follow the [private reporting procedure](SECURITY.md) for potential data loss.

Maintained by [Hoàng Ngọc Duy](https://github.com/hduybr). [MIT](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES.md). Independent project, unaffiliated with Google or Microsoft.
