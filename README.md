# HND CloudDrive

[Tiếng Việt](README.vi.md) · [Design](docs/design.md) · [Test results](docs/validation.md) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

HND CloudDrive is an experimental Google Drive client for Windows 11 x64, written in Go. It uses the Windows Cloud Files API to show files in Explorer. The goal is to let people keep working on cached documents during network outages and make pending changes recoverable.

> **Developer preview 0.1.0-dev.56.** Use generated data in a disposable Windows profile. Four deletion safeguards failed on a Windows 10 test machine. Setup and sync now refuse that platform. Windows 11 acceptance is still pending. Keep independent backups and do not connect an everyday Drive account.

## What is implemented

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

## Before connecting to Google

Read [the data flow and consent guide](docs/design.md#google-access) and [the release checklist](docs/validation.md#release-checklist). This repository contains source and synthetic tests. It ships no credentials, signed installer or private test fixtures.

## How to help

Start with the [open engineering tasks](docs/validation.md#release-checklist). Reports that include the Windows build, Cloud Files platform and a minimal test using synthetic files are particularly useful. Follow the [private reporting procedure](SECURITY.md) for potential data loss.

Maintained by [Hoàng Ngọc Duy](https://github.com/hduybr). [MIT](LICENSE) · [Third-party notices](THIRD_PARTY_NOTICES.md). Independent project, unaffiliated with Google or Microsoft.
