# Windows x64. Build a clean, user-configured Full installer.
param([string]$Compiler = "$env:LOCALAPPDATA\Programs\Inno Setup 6\ISCC.exe")
$ErrorActionPreference='Stop'
Push-Location (Split-Path -Parent $PSScriptRoot)
try {
    $changes=git status --porcelain
    if ($LASTEXITCODE -or $changes) { throw 'Use a clean checkout' }
    $source=Get-Content -Raw -Encoding UTF8 cmd\full\main_windows.go
    if ($source -notmatch 'const Version = "(\d+\.\d+\.\d+-dev\.(\d+))"') {throw 'Missing version'}
    $version=$Matches[1]
    $build=$Matches[2]
    if (!(Test-Path -LiteralPath $Compiler)) {throw 'Install Inno Setup 6 or pass -Compiler'}
    if ($env:GOFLAGS) {throw 'Clear GOFLAGS before packaging'}
    $env:CGO_ENABLED='0'
    $env:GOARCH='amd64'
    $env:GOOS='windows'
    $name="HNDCloudDrive-Full-$version-win-x64-Setup.exe"
    if(Test-Path "dist\$name"){throw 'Use a fresh checkout for a new build'}
    $null=New-Item dist -ItemType Directory -Force
        $zip = Join-Path $PWD 'dist\rclone.zip'
    if (!(Test-Path $zip)) {
        Invoke-WebRequest -UseBasicParsing 'https://github.com/rclone/rclone/releases/download/v1.76.1/rclone-v1.76.1-windows-amd64.zip' -OutFile $zip
    }
    if((Get-FileHash $zip).Hash -ne 'dd427474e0cdb8bf1461c742340c893f153ec7bede92e5c1c80659248ec1dfa8'){throw 'Wrong rclone archive'}
    $path = Join-Path $PWD ('dist\vendor-'+[guid]::NewGuid().ToString('N'))
    Expand-Archive -LiteralPath $zip -DestinationPath $path
    Copy-Item "$path\rclone-v1.76.1-windows-amd64\rclone.exe" dist\rclone.exe -Force
    Copy-Item "$path\rclone-v1.76.1-windows-amd64\README.txt" dist\rclone-README.txt -Force
    if((Get-FileHash dist\rclone.exe).Hash -ne 'a85e45ea173c71fba29698c784a2af6173a3baafc522e67b409c3de6c4ad80c7'){throw 'Wrong engine'}
    go test -count=1 ./auth ./cmd/full
    if($LASTEXITCODE){throw 'Full tests failed'}
    go test -count=1 -run '^Test(Full|Workspace|Viewer)' ./wincloud
    if($LASTEXITCODE){throw 'Windows checks failed'}
    $stamp=[DateTimeOffset]::Now.ToOffset([TimeSpan]::FromHours(7)).ToString('yyyy-MM-ddTHH:mm:sszzz')
    $out='dist\HNDCloudDrive-Full.exe'
    go build -buildvcs=true -trimpath "-ldflags=-H=windowsgui -X main.BuildStamp=$stamp" -o $out ./cmd/full
    if($LASTEXITCODE){throw 'Build failed'}
    Copy-Item -LiteralPath (Join-Path (go env GOROOT) 'LICENSE') -Destination dist\GO-LICENSE.txt
    & $Compiler /Q "/DVersion=$version" "/DBuildNo=$build" "/DStamp=$stamp" packaging\full.iss
    if($LASTEXITCODE){throw 'Inno Setup failed'}
    $sha=(Get-FileHash "dist\$name" -Algorithm SHA256).Hash.ToLowerInvariant()
    "$sha  $name" | Set-Content -Encoding ascii dist\SHA256SUMS.txt
    "HND CloudDrive Full $version | $stamp | $(git rev-parse HEAD)" | Set-Content -Encoding ascii dist\BUILD.txt
    Get-Content dist\BUILD.txt,dist\SHA256SUMS.txt
} finally {Pop-Location}
