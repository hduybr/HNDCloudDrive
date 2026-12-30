# Changelog

## 0.1.0-dev.99 (unreleased)

- Optional Windows sign-in startup uses a dedicated background launch mode. When the notification icon is ready, the main window stays hidden. If the tray is unavailable, retry without forcing the panel into the foreground.
- Manual launch and tray interaction continue to open the existing panel. Upgrade retains the application's own optional startup shortcut without changing unrelated shortcuts. dev.99 contains the dev.98 account-bound Google reconnection changes.

## 0.1.0-dev.98 (unreleased)

- Give each Google Drive account its own **Sign in to Google again…** action when its saved grant no longer works. A temporary network interruption is not a reason to replace the grant.
- Check the Google Drive permission ID before saving a replacement grant. Cancelling or choosing a different account leaves the original drive mapping and cached data in place. This change does not add access scopes or change the OneDrive and Dropbox sign-in flows.
- For build provenance, use the generated `BUILD.txt` to distinguish `user-configured` source builds from an `integrated-desktop` release. See [Google OAuth reconnect and release checklist](docs/google-oauth-reconnect-release-checklist.vi.md).

## 0.1.0-dev.80 - 2026-12-20

- Add a Google account from the Explorer context menu of a connected HND drive. Copy an existing Google Drive link or open the selected My Drive item in a browser to manage sharing. No permissions are changed by the app.

## 0.1.0-dev.79 - 2026-12-20

- Cache and draw both drive images directly in the panel buffer. Open a mounted drive without waiting for another account's sign-in or quota checks. Discard pending requests when the mount changes.

## 0.1.0-dev.78 - 2026-12-20

- Identify mounted accounts in This PC by email and a per-user drive icon. Read-only shares use an RO prefix.

## 0.1.0-dev.77 - 2026-12-20

- Switch between Vietnamese, English and Simplified Chinese from the Full title bar. The choice is saved per Windows user.
- Add optional Authenticode signing and timestamp verification for Full and Setup. This preview remains unsigned. Google verification is pending.

## 0.1.0-dev.76 - 2026-12-20

- Replace the Full account list and button grid with a compact Windows drive panel. Add the HND cloud and disk icon to the application and installer.
- Double-click to open a drive. Use a right-click or the overflow button for actions specific to that account. Keep shared drives read-only. Page through additional drives with the wheel or keyboard.
- Fetch account storage in the background, check the returned identity, and display the actual Google quota when available. Keep the previous drive letter for actions queued during refresh.
- Add an About panel with author, version and local build time. The HND icon opens privacy and safe exit. Keep offline confirmation, pending-upload protection and automatic sync preferences.

## 0.1.0-dev.75 - 2026-12-20

- Protect refused file deletions on older Cloud Files builds. Restore the original file by handle only after checking for competing delete access. Keep the personal provider platform gate.
- Check for active writers before manual offline runs, reject ambiguous directory listings and reserve download space without crediting unrelated local files.
- Move offline identity checks off the panel worker and distinguish deletion and all-files-changed safeguards. Preserve recovery history, conflict copies and the per-account opt-in.

## 0.1.0-dev.74 - 2026-12-20

- Add optional five-minute background reconciliation after a successful manual offline copy. Remember the setting per account, wait for pending uploads, defer recent saves and open writers, and keep the first copy manual.
- Skip occupied drive letters on first authorization, including Z:. Existing accounts keep their assigned letters.
- Exercise the pinned rclone engine on temporary local trees, including Vietnamese paths, simultaneous edits and deletion on either side. Set HND_TEST_RCLONE to the verified rclone.exe path to run this test.

## 0.1.0-dev.73 - 2026-12-20

- Integrate a dedicated public Google Desktop OAuth client into the official Windows installer at build time. Start browser sign-in without a JSON chooser, preserve existing profiles and add privacy information in the app. Google approval for broad use is pending.

## 0.1.0-dev.72 - 2026-12-20

- Reject Windows reserved names consistently before offline reconciliation, including device names with extensions, superscript digits and control characters. The previous check behaved differently on Windows 10 and Windows Server. Use this build instead of dev.71.

## 0.1.0-dev.71 - 2026-12-20

- Retry transient OAuth errors without asking for Google consent. Refresh an early-rejected access token once and verify account identity before persistence.
- Add read-only Shared with me and Shared drive mounts, plus opt-in manual offline reconciliation for ordinary My Drive files. Preserve simultaneous edits as numbered conflict copies and stop on detected deletions. See [setup and safety](docs/full.md).

## 0.1.0-dev.70 - 2026-12-20

- Introduce Full for My Drive with independent account letters, on-demand cache, recursive folders, native Google document links and asynchronous writes. See [setup and safety](docs/full.md).

## 0.1.0-dev.69 - 2026-12-20

- Recognize the pinned volume GUID and DOS path for Z: and clean up the exact mapping created by this process. Restore the verified local folder before online checks.
- Accept precomposed Vietnamese filenames, preserve existing ASCII identities and coalesce file change notifications. Review existing skipped files before upgrading.
- Show the version and ICT build time in the title bar and reflect the saved login in the main window.

## 0.1.0-dev.68 - 2026-12-20

- Add Workspace Desktop with explicit Google Desktop client import, protected sign-in, local Z: access when free and scoped versioned files. Viewer dev.65 remains available separately.
- Include the dedicated per-user installer, ICT build metadata, account checks, conflict and reconnect tests. See [limits and setup](docs/workspace.md).

## 0.1.0-dev.65 · Isolated Windows 10 workspace diagnostic

- Add an offline regular-folder self-test for append-only copies. It uses three generated same-length saves, readback hashes and retry after a simulated lost acknowledgement.
- No Drive API, no drive letter and no personal files are involved. The Google viewer is unchanged and still metadata-only.

## 0.1.0-dev.64 · Clarify real Google access and validate Windows 10 groundwork

- Keep the read-only Google limit and sample X: distinction visible after sign-in, in both languages.
- Test exact least-privilege OAuth scope handling for a future opt-in file workspace; no new scope is requested by this preview.
- Keep setup, personal mounts and sync disabled. Existing Google viewer sessions remain separate and compatible.

## 0.1.0-dev.63 · Reconnect the read-only Google viewer

- If a saved Google authorization expires or is revoked, select Sign in to Google to reconnect without reselecting the Desktop OAuth JSON. Reopening or refreshing never opens the browser automatically.
- Do not remove the previous protected session if reconnection is canceled or fails. Successful read-only authorization replaces it only after account details and the first listing are verified. No changes to personal sync, Drive permissions, or Windows safety gates.
- Harden the native deletion test harness so an unrelated child-process error cannot be counted as Cloud Files protection. Four Windows 10 deletion cases remain blocked; this is test coverage, not a runtime fix.

## 0.1.0-dev.62 · Preview language setting

- Switch between Tiếng Việt and English from Settings without reopening the preview. Vietnamese is the default, and the preference is remembered for the viewer, sample, and About.
- Store the language separately from the local OAuth session. Keep the read-only metadata and sample-only boundaries unchanged.

## 0.1.0-dev.61 · Google Drive metadata viewer

- Sign in with a local Desktop OAuth configuration. View account storage and browse My Drive folders with metadata-only permission.
- Restore an encrypted session on reopen. Forget the viewer's copies without touching the developer client or original JSON.
- Restrict Drive requests to account and listing reads. No personal Z: mount, downloads, uploads or sync. Keep the X: sample separate.

## 0.1.0-dev.60 · Windows sample preview

- Add a per-user x64 installer with a Start shortcut and Windows uninstall entry. The preview executable opens the generated X: sample directly and rejects account, setup and sync commands.
- Add bilingual sample instructions, separate install and data folders, and an installer checksum. Removing the preview leaves sample history intact.
- Keep the developer client out of the installer. Four Windows 10 delete safeguards still fail. Never use personal data.

## 0.1.0-dev.59

- Preserve pending save order across clock rollback and restart. Restore one verified version without parsing unrelated manifests, even when another record is damaged. A corrupt queue still blocks uploads.
- Check for duplicate saves before enforcing the demo limit. Complete the final checkpoint before opening History. Show the working folder if a save exceeds the size or count limit.
- Add five regression tests and a reproducible 64-version restore benchmark. Keep the Windows 10 sync block in place.

## 0.1.0-dev.58

- Save verified versions of the tracked demo document outside X: while its dialog is open. OK opens History and closes the drive.
- Capture a final save during normal shutdown and reject hard-linked inputs. Limit the local trial to 64 versions including the initial one, up to 1 MiB each.
- Add five Windows tests and document same-length recovery after deletion. Keep personal sync blocked on Windows 10.

## 0.1.0-dev.57

- Add a credential-free local demo on a temporary X: and a separate safety report in Vietnamese.
- Require an isolated delete test before enabling personal sync on supported systems. Keep the Windows 10 block and all four failing reproductions.
- Recover a selected journal version without overwriting an existing file or acknowledging a pending upload. Snapshot Windows file identities before comparing paths.
- Index nonempty folders once during delete enrollment and skip ineligible files before resolving paths. Release newly registered empty roots when initialization fails.
- Record the [Windows validation results](docs/validation.md). No installer is published.

## 0.1.0-dev.56

Initial source preview prepared from a local dev.55 snapshot. No signed release has been issued.

- Check the Cloud Files platform before installation or synchronization. Keep version, diagnostic, about and removal commands available.
- Verify the checksums of legacy cache hits as well as managed cache hits.
- Reduce work during an idle catalog poll by memoizing parent depths and avoiding unnecessary fallback hashes. Use Unicode collision maps instead of comparing every sibling pair.
- Isolate recovery and first-login tests, correct duplicate fixture cleanup and exercise invalid startup paths explicitly.
- Update Go dependencies and document the four unresolved deletion checks on the Windows 10 test host.

See [validation evidence](docs/validation.md) before evaluating the preview.
