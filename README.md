# HND CloudDrive

[Code signing policy](docs/code-signing.md) · Unsigned preview / Bản thử nghiệm chưa ký số

[Tiếng Việt](README.vi.md) · [Design](docs/design.md) · [Test results](docs/validation.md) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

**Google Drive · Microsoft OneDrive · Dropbox** — Choose **Add account**, select a provider and review the permissions in your browser. OneDrive and Dropbox use rclone. Edits and deletions affect real cloud files. Full offline sync is opt-in and requires sufficient local space. For Dropbox, Copy cloud link uses an existing shared link only. Open Dropbox on the web to create a link and review access.

## [Download HND CloudDrive Full dev.97 for Windows x64](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.97/HNDCloudDrive-Full-0.1.0-dev.97-win-x64-Setup.exe)

**Unsigned preview.** [Build and release notes](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.97) · [SHA-256](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.97/SHA256SUMS.txt) · [Setup and limits](docs/full.md)

**Unreleased dev.99 (includes dev.98):** On Windows sign-in, the optional startup shortcut starts Full in the notification area instead of opening the main window. Launch from Start or the desktop, or click the tray icon to open it normally. Reconnect a Google account from its own drive card when Google requires sign-in. Ordinary expiry still refreshes silently. The local dev.99 release candidate is unsigned and built in `user-configured` mode: no project OAuth client is bundled for adding new Google accounts. The download above remains the existing dev.97 installer until a new release is published. [Reconnect and release checklist (Vietnamese)](docs/google-oauth-reconnect-release-checklist.vi.md).

[**Windows 11 setup video** · 1:25 · Vietnamese · MP4](https://github.com/hduybr/HNDCloudDrive/raw/refs/heads/main/docs/media/dev93/HND-CloudDrive-Windows11-dev93.mp4) · [Step-by-step guide · EN / VI](docs/windows-11.md) · [Test evidence and limitations](docs/validation.md)

<img src="docs/media/dev93/google.png" width="48%" alt="Two Google Drive accounts on Windows"> <img src="docs/media/dev93/others.png" width="48%" alt="OneDrive and Dropbox mounted together">

*Actual dev.93 screens from a second PC. Account addresses and usage are masked. Drive letters vary. A second OneDrive sign-in can still encounter Microsoft rate limits.*

### Using Full

- Right-click a connected HND drive in This PC to add a Google account. Right-click a single uploaded file or folder in My Drive to copy its existing link or open Google Drive to share. On Windows 11, check **Show more options**. Copying does not grant access. Review the account, recipients and permissions on Google before sharing. Requires a connection and an unambiguous path. Shared mounts and shortcuts are excluded.
- This PC shows your Google email on each mounted drive (long labels may be shortened). RO marks read-only shares. Hide these labels before sharing screenshots.
- Select the flag beside HND CloudDrive to switch between Việt Nam, English, 简体中文, 日本語 and 한국어. Windows saves the choice for your account. System dialogs and Setup use their own languages.
- Wait for Workspace uploads to finish and close it to free Z:. Install Full and approve WinFsp if required. Choose **Thêm tài khoản → Google Drive** to launch the Google account chooser. The official dev.97 installer includes a dedicated Desktop client. No JSON file is needed. Google review is pending. If Google warns or blocks access, stop and wait for approval. The `drive` scope allows reading, creating, changing and deleting Drive files. Only proceed with a trusted project and installer.
- Double-click a drive to open it. Right-click or select **⋯** for drive actions. Select the HND icon for privacy and exit, or **Giới thiệu** for author, build and release time. Storage usage is for the Google account and may include other Google services.
- New accounts prefer Z: and skip occupied drive letters. **+ Thêm tài khoản** adds Y: or another available letter. Recursive on-demand access replaces the Workspace 64-file and 5 MiB limits. Google documents open as links. Provider quotas and local cache space still apply.
- **Edits and deletions affect your actual Drive.** Test with copies and keep independent backups. Closing the window keeps the app running in the notification area. Click its icon to reopen it. Before a manual upgrade, close files, wait for uploads, then select **Exit**. Workspace and Viewer are separate products.
- **Open files offline.** When a drive is idle, Full can switch to local copies and recheck the account in the background. Before going offline, right-click an online file and choose **Always keep on this device**. **Free up space** removes a safely stored local copy. With less than 5 GiB free, Full pauses automatic read caching and normally opens the offline drive read-only.
- **Offline edits.** On reconnect, tracked edits are uploaded as separate files marked **HND offline** in the account root. The originals stay in place. Review new, renamed or deleted items manually via **Open local copies**. Try this on copies first and keep independent backups.
- **Full updates from dev.96 onwards.** Click the HND logo → **Check for updates**. Full checks the public GitHub Releases API at startup and every 24 hours while running. This sends a standard web request with no account tokens, email addresses or filenames. A red dot indicates a newer Windows x64 preview in the 0.1.0-dev channel.
- Select **Later** to keep working, or close open files and choose **Update now**. The app checks the installer against GitHub asset digests and SHA256SUMS.txt before closing the drives and opening interactive Setup. If a transfer, sign-in or open file blocks the upgrade, finish it and try again. Keep Windows protections enabled. The checksum verifies the download. The preview is still unsigned. Older builds need one manual upgrade.
- **Mục dùng chung…** mounts Shared with me or a Shared drive read-only for this session. **Đồng bộ ngay** makes a separate local copy of regular My Drive files. After the first successful copy, choose **Tự đồng bộ** and Yes to sync this account every five minutes while mounted, or run it manually. Automatic sync is off by default. See [conflicts and deletion safeguards](docs/full.md) and [privacy](https://hduybr.github.io/HNDCloudDrive/privacy.html).

## [Download Workspace dev.69 for Windows x64](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.69/HNDCloudDrive-Workspace-0.1.0-dev.69-win-x64-Setup.exe)

**Unsigned preview. Use disposable copies only.** [Build time and release notes](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.69) · [SHA-256](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.69/SHA256SUMS.txt) · [Feedback](https://github.com/hduybr/HNDCloudDrive/issues/new)

Workspace installs beside Viewer dev.65. Close Workspace before updating. Review the folder first. Previously skipped Vietnamese filenames can now sync. Verify the installer hash and keep Windows protections enabled. Open **HND CloudDrive Workspace**, select **Sign in with Google**, choose your own Desktop OAuth JSON once and grant `drive.file`. Enable the Drive API and add the account to Test users for a project in Testing.

- Select **Open folder** or use Z: when available. Create and close `Example.txt`. Keep the app running and wait for the check or select **Check now**. Minimize to continue syncing.
- Up to 64 top-level files of 5 MiB each. Use English or precomposed Vietnamese names with extensions (100 UTF-8 bytes maximum). Subfolders, delete propagation, joining another computer and full My Drive sync are unsupported.
- Drive stores app-managed .bin versions. Keep independent originals. Do not edit the backing structure on the web. See [setup and limits](docs/workspace.md).

## [Download HND CloudDrive Preview for Windows x64 (.exe)](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.65/HNDCloudDrive-Preview-0.1.0-dev.65-win-x64-Setup.exe)

**Version:** 0.1.0-dev.65  
**Build:** 18 December 2026, 22:40:22 (UTC+07:00)  
**Maintainer:** Hoàng Ngọc Duy

[Release notes](https://github.com/hduybr/HNDCloudDrive/releases/tag/v0.1.0-dev.65) · [SHA-256 checksums](https://github.com/hduybr/HNDCloudDrive/releases/download/v0.1.0-dev.65/SHA256SUMS.txt) · [All releases](https://github.com/hduybr/HNDCloudDrive/releases) · [Give feedback](https://github.com/hduybr/HNDCloudDrive/issues/new)

> **Development preview — metadata-only Google Drive access.** The installer is unsigned. Keep Windows security protections enabled. Windows 11 desktop acceptance is pending.

### What you can try today

- Sign in with your own eligible Desktop OAuth configuration, view Google Drive quota and browse file and folder metadata.
- Reconnect using a saved OAuth configuration.
- Switch between Vietnamese (default) and English in Settings.
- Try the independent X: sample drive without signing in.

The preview does not download document contents, upload files, modify or delete Google Drive data, mount a personal Z: drive, or perform two-way synchronization.

### Install or update

1. Download the Windows x64 installer above and verify its SHA-256.
2. Close any running HND CloudDrive Preview instance.
3. Run the installer to install or update in place.
4. Open **HND CloudDrive Preview** from Start.

In-place updates are intended to preserve existing viewer sessions. If authorization expires, choose **Sign in to Google** to reconnect. Uninstall via Windows Settings → Apps; sample recovery history remains on disk.

### Verify the installer

Open PowerShell in the download folder:

    Get-FileHash -Algorithm SHA256 -Path ".\HNDCloudDrive-Preview-0.1.0-dev.65-win-x64-Setup.exe"

Expected SHA-256:

    f3e24e3523d10d975f6850606fc479ba1dbbcbd374a41fd5fece6a6478edf44b

Do not run the installer if the checksum differs. A matching checksum does not replace digital signature verification.

### Sign in to Google Drive

No shared OAuth client is bundled. Use a trusted Google Cloud project you control.

1. Enable Google Drive API and configure Google Auth Platform. For External apps in Testing mode, add your account as a test user.
2. Configure the scope `https://www.googleapis.com/auth/drive.metadata.readonly` in Data Access.
3. Create a **Desktop app** OAuth client and download its JSON configuration.
4. Open the preview, select **Sign in to Google**, and choose the JSON on first use.
5. Review the application identity and permissions in your browser. Stop if the project is unexpected or permissions are broader.
6. Return to the viewer for quota and My Drive. Double-click folders to browse or files to see details.

The viewer uses the system browser, PKCE, a local callback and current-user Windows DPAPI to protect its saved configuration and session. Metadata access may cover the account. Opening or refreshing the viewer does not automatically launch browser sign-in. Choose **Sign in to Google** to reconnect.

**Forget session** removes local saved configuration and session, not the original JSON or Google's grant. Revoke access separately through [Google Account connections](https://myaccount.google.com/connections).

See the [Google Drive viewer setup and privacy guide](https://github.com/hduybr/HNDCloudDrive/blob/v0.1.0-dev.65/docs/viewer.md).

### Try the local sample without signing in

Select **Sample** and leave X: available. Edit the generated `X:\HND-test.txt`, save and close the editor, then press **OK** to inspect the recovery copy in History. Use generated files only.

Dev.65 adds a developer workspace self-test (`--workspace-self-test`) using generated files, temporary regular folders, non-overwriting version copies, SHA verification and simulated lost-acknowledgement recovery. It does not access Google Drive or establish production sync or permanent backup safety.

### Known limitations and safety

All four native deletion checks now pass on the Windows 10 test host. The personal Cloud Files provider still requires Windows 11. Full uses WinFsp. [Controlled two-way tests](docs/validation.md) cover generated files only. Windows 11 desktop acceptance remains open. Never place personal documents in the X: sample drive or use this preview as your only backup.

### Updates and feedback

Check [GitHub Releases](https://github.com/hduybr/HNDCloudDrive/releases) for newer previews and verify each installer checksum. Report ordinary issues through [GitHub Issues](https://github.com/hduybr/HNDCloudDrive/issues/new), including preview version, Windows build, expected behavior and reproduction steps using synthetic data.

For security or potential data loss, follow the [private reporting procedure](SECURITY.md). Never publish sensitive logs, account names, real file names or IDs, OAuth JSON, authorization codes, tokens, callback URLs or personal documents.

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

For the public metadata-only preview, read the [viewer setup and privacy guide](https://github.com/hduybr/HNDCloudDrive/blob/v0.1.0-dev.65/docs/viewer.md). For the separate developer client, read [the data flow and consent guide](docs/design.md#google-access) and [the release checklist](docs/validation.md#release-checklist). The installer is built from `./cmd/preview` and excludes the full developer client. [Build instructions and test results](docs/validation.md).

## How to help

Start with the [open engineering tasks](docs/validation.md#release-checklist). Reports that include the Windows build, Cloud Files platform and a minimal test using synthetic files are particularly useful. Follow the [private reporting procedure](SECURITY.md) for potential data loss.

Maintained by [Hoàng Ngọc Duy](https://github.com/hduybr). [MIT](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES.md). Independent project, unaffiliated with Google or Microsoft.
