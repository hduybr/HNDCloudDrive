# Contributing

Start with a small reproducible case from the [validation checklist](docs/validation.md). For a potential security or data loss issue, read [SECURITY.md](SECURITY.md) first.

Use a clean Windows 11 x64 profile and synthetic fixtures. Keep local test state on a single NTFS volume. Do not point tests at an existing sync root. Run these commands from a checkout with Go 1.27.5.

```powershell
go mod download
go mod verify
gofmt -l .
go vet ./...
go test -count=1 -timeout=180s ./...
go build -trimpath -o .\bin\HNDCloudDrive.exe ./cmd/clouddrive
```

A native failure needs investigation even if portable tests pass. Report the exact Windows build, failing test and any skipped checks. For performance changes report the same benchmark, toolchain and number of samples before and after.

Keep changes focused. Add a regression test where practical. Never overwrite a conflicting version, discard an unacknowledged snapshot or retry an uncertain mutation without reconciliation. Do not include local profiles, binaries, credentials or raw diagnostic data.

By contributing, you agree that your contribution may be distributed under this project's MIT license.
