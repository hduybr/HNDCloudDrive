# Run from a clean checkout on Windows x64. No credentials are required.
param([string]$Compiler = "$env:LOCALAPPDATA\Programs\Inno Setup 6\ISCC.exe")
$ErrorActionPreference = 'Stop'
Push-Location (Split-Path -Parent $PSScriptRoot)
try {
    if (!(Test-Path -LiteralPath $Compiler -PathType Leaf)) { throw 'Pass the path to ISCC.exe with -Compiler' }
    $source = Get-Content -Raw -Encoding utf8 wincloud/app_install_windows.go
    if ($source -notmatch 'const AppVersion = "(\d+\.\d+\.\d+-dev\.\d+)"') { throw 'Missing preview version' }
    $version = $Matches[1]
    $stamp = [DateTimeOffset]::Now.ToOffset([TimeSpan]::FromHours(7)).ToString('yyyy-MM-ddTHH:mm:sszzz')
    $null = New-Item -ItemType Directory -Path dist -Force
    $app = 'dist\HNDCloudDrive-Preview.exe'
    go test -count=1 ./auth ./cmd/preview ./journal
    if ($LASTEXITCODE) { throw 'Preview tests failed' }
    go test -count=1 -run '^Test(Demo|Viewer|Workspace)' ./wincloud
    if ($LASTEXITCODE) { throw 'Sample tests failed' }
    go build -trimpath "-ldflags=-H=windowsgui -X hnd/clouddrive/wincloud.BuildStamp=$stamp" -o $app ./cmd/preview
    if ($LASTEXITCODE) { throw 'Build failed' }
    Copy-Item -LiteralPath (Join-Path (go env GOROOT) 'LICENSE') -Destination dist\GO-LICENSE.txt
    & $Compiler /Q "/DVersion=$version" packaging\preview.iss
    if ($LASTEXITCODE) { throw 'Installer compilation failed' }
    $name = "HNDCloudDrive-Preview-$version-win-x64-Setup.exe"
    $sha = (Get-FileHash "dist\$name" -Algorithm SHA256).Hash.ToLowerInvariant()
    "$sha  $name" | Set-Content -Encoding ascii dist\SHA256SUMS.txt
    Write-Output "$stamp $name $sha"
} finally {
    Pop-Location
}
