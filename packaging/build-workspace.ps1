# Windows x64. Build a clean, user-configured Workspace installer.
param([string]$Compiler = "$env:LOCALAPPDATA\Programs\Inno Setup 6\ISCC.exe")
$ErrorActionPreference='Stop'
Push-Location (Split-Path -Parent $PSScriptRoot)
try {
    $changes=git status --porcelain
    if ($LASTEXITCODE -or $changes) { throw 'Use a clean checkout' }
    $source=Get-Content -Raw -Encoding UTF8 cmd\workspace-desktop\main_windows.go
    if ($source -notmatch 'var Version = "(\d+\.\d+\.\d+-dev\.(\d+))"') {throw 'Missing version'}
    $version=$Matches[1]
    $build=$Matches[2]
    if (!(Test-Path -LiteralPath $Compiler)) {throw 'Install Inno Setup 6 or pass -Compiler'}
    if ($env:GOFLAGS) {throw 'Clear GOFLAGS before packaging'}
    $env:CGO_ENABLED='0'
    $env:GOARCH='amd64'
    $env:GOOS='windows'
    $name="HNDCloudDrive-Workspace-$version-win-x64-Setup.exe"
    if(Test-Path "dist\$name"){throw 'Use a fresh checkout for a new build'}
    $null=New-Item dist -ItemType Directory -Force
    go test -count=1 ./auth ./workspace/... ./workspaceproduct ./cmd/workspace-desktop
    if($LASTEXITCODE){throw 'Workspace tests failed'}
    go test -count=1 -run '^TestWorkspace' ./wincloud
    if($LASTEXITCODE){throw 'Windows checks failed'}
    $stamp=[DateTimeOffset]::Now.ToOffset([TimeSpan]::FromHours(7)).ToString('yyyy-MM-ddTHH:mm:sszzz')
    $out='dist\HNDCloudDrive-Workspace.exe'
    go build -buildvcs=true -trimpath "-ldflags=-H=windowsgui -X main.BuildStamp=$stamp" -o $out ./cmd/workspace-desktop
    if($LASTEXITCODE){throw 'Build failed'}
    Copy-Item -LiteralPath (Join-Path (go env GOROOT) 'LICENSE') -Destination dist\GO-LICENSE.txt
    & $Compiler /Q "/DVersion=$version" "/DBuildNo=$build" "/DStamp=$stamp" packaging\workspace.iss
    if($LASTEXITCODE){throw 'Inno Setup failed'}
    $sha=(Get-FileHash "dist\$name" -Algorithm SHA256).Hash.ToLowerInvariant()
    "$sha  $name" | Set-Content -Encoding ascii dist\SHA256SUMS.txt
    "HND CloudDrive Workspace $version | $stamp | $(git rev-parse HEAD)" | Set-Content -Encoding ascii dist\BUILD.txt
    Get-Content dist\BUILD.txt,dist\SHA256SUMS.txt
} finally {Pop-Location}
