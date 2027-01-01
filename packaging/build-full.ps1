# Windows x64. Build Full. Only supply a dedicated, distributable Desktop app client.
param([string]$Compiler = "$env:LOCALAPPDATA\Programs\Inno Setup 6\ISCC.exe", [string]$PublicDesktopJson = "",
    [string]$SigningThumbprint = "", [string]$TimestampUrl = "")
$ErrorActionPreference='Stop'
$signatureMode='unsigned-preview'
if ($SigningThumbprint -or $TimestampUrl) {
    if ($SigningThumbprint -notmatch '^[0-9a-f]{40}$' -or $TimestampUrl -notmatch '^https://\S+$') {
        throw 'Signing requires the certificate thumbprint and an HTTPS RFC3161 timestamp URL'
    }
    $cert=Get-ChildItem Cert:\CurrentUser\My -CodeSigningCert | Where-Object {
        $_.Thumbprint -eq $SigningThumbprint -and $_.HasPrivateKey -and $_.NotBefore -le (Get-Date) -and $_.NotAfter -gt (Get-Date)
    }
    if (!$cert) { throw 'No matching current signing certificate with private key' }
    $tool=(Get-Command signtool.exe -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source
    $signatureMode='authenticode-sha256'
}
function Invoke-HndSignature([string]$File) {
    if (!$SigningThumbprint) { return }
    & $tool sign /sha1 $SigningThumbprint /fd SHA256 /tr $TimestampUrl /td SHA256 $File
    if ($LASTEXITCODE) { throw 'Signing failed' }
    & $tool verify /pa /all /v $File
    if ($LASTEXITCODE) { throw 'Signature verification failed' }
    $sig=Get-AuthenticodeSignature -FilePath $File
    if ($sig.Status -ne 'Valid' -or $sig.SignerCertificate.Thumbprint -ne $SigningThumbprint -or !$sig.TimeStamperCertificate) {
        throw 'Invalid signer or missing timestamp'
    }
}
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
    $env:HND_TEST_RCLONE=(Resolve-Path dist\rclone.exe).Path
    go test -count=1 ./auth ./cmd/full
    if($LASTEXITCODE){throw 'Full tests failed'}
    go test -count=1 -run '^Test(Full|Workspace|Viewer)' ./wincloud
    if($LASTEXITCODE){throw 'Windows checks failed'}
    $stamp=[DateTimeOffset]::Now.ToOffset([TimeSpan]::FromHours(7)).ToString('yyyy-MM-ddTHH:mm:sszzz')
    $out='dist\HNDCloudDrive-Full.exe'
    $options=@()
    $mode='user-configured'
    $temp=$null
    try {
        if ($PublicDesktopJson) {
            if (!(Test-Path -LiteralPath $PublicDesktopJson -PathType Leaf)) {throw 'Desktop config unavailable'}
            try {
                $sourceJson=[IO.File]::ReadAllText((Resolve-Path -LiteralPath $PublicDesktopJson).Path) | ConvertFrom-Json
            } catch {throw 'Invalid Desktop config'}
            $client=$sourceJson.installed
            if ($sourceJson.web -or $client.client_id -cnotmatch '^[0-9]+-[a-z0-9_-]+\.apps\.googleusercontent\.com$' -or
                $client.client_secret -cnotmatch '^[A-Za-z0-9_-]{10,200}$') { throw 'Expected a public Windows Desktop client' }
            # No account, token, project metadata or endpoint is carried over.
            $minimal=@{installed=@{client_id=$client.client_id;client_secret=$client.client_secret}} | ConvertTo-Json -Compress
            $temp=New-Item -ItemType Directory -Path (Join-Path ([IO.Path]::GetTempPath()) ('hnd-build-'+[guid]::NewGuid().ToString('N')))
            $src=(Resolve-Path 'auth\desktop_windows.go').Path
            $generated=Join-Path $temp.FullName 'desktop_windows.go'
            $overlay=Join-Path $temp.FullName 'overlay.json'
            $utf8=[Text.UTF8Encoding]::new($false)
            $template=[IO.File]::ReadAllText($src)
            $marker='var releaseDesktop = ""'
            if (!$template.Contains($marker)) { throw 'Desktop template mismatch' }
            $code=$template.Replace($marker,('var releaseDesktop = '+[char]96+$minimal+[char]96))
            [IO.File]::WriteAllText($generated,$code,$utf8)
            $replace=@{}
            $replace[$src]=$generated
            [IO.File]::WriteAllText($overlay,(@{Replace=$replace}|ConvertTo-Json -Depth 4),$utf8)
            $options=@("-overlay=$overlay")
            $mode='integrated-desktop'
        }
        $resource=Join-Path $PWD 'cmd\full\brand_windows_amd64.syso'
        if(Test-Path $resource){throw 'Icon resource already exists'}
        try {
            & ./packaging/full-version.ps1 -Version $version -Output $resource
            if($LASTEXITCODE){throw 'Icon resource failed'}
            go build @options -buildvcs=true -trimpath "-ldflags=-H=windowsgui -X main.BuildStamp=$stamp" -o $out ./cmd/full
            if($LASTEXITCODE){throw 'Build failed'}
        } finally {
            if(Test-Path $resource){Remove-Item -LiteralPath $resource -Force}
        }
        if ($PublicDesktopJson) {
            $binary=[Text.Encoding]::ASCII.GetString([IO.File]::ReadAllBytes((Resolve-Path $out)))
            if (!$binary.Contains($minimal)) {throw 'Missing integrated Desktop client'}
        }
    } finally {
        if($temp){ Remove-Item -LiteralPath $temp.FullName -Recurse -Force }
    }
    Invoke-HndSignature $out
    Copy-Item -LiteralPath (Join-Path (go env GOROOT) 'LICENSE') -Destination dist\GO-LICENSE.txt -Force
    & $Compiler /Q "/DVersion=$version" "/DBuildNo=$build" "/DStamp=$stamp" packaging\full.iss
    if($LASTEXITCODE){throw 'Inno Setup failed'}
    foreach ($exe in @($out,"dist\$name")) {
        $meta=(Get-Item $exe).VersionInfo
        if ($meta.ProductName.TrimEnd([char]32) -cne 'HND CloudDrive Full' -or $meta.ProductVersion.TrimEnd([char]32) -cne $version) {throw "Unexpected product metadata: $exe"}
    }
    Invoke-HndSignature "dist\$name"
    $sha=(Get-FileHash "dist\$name" -Algorithm SHA256).Hash.ToLowerInvariant()
    "$sha  $name" | Set-Content -Encoding ascii dist\SHA256SUMS.txt
    "HND CloudDrive Full $version | $stamp | $(git rev-parse HEAD) | $mode | $signatureMode" | Set-Content -Encoding ascii dist\BUILD.txt
    Get-Content dist\BUILD.txt,dist\SHA256SUMS.txt
} finally {Pop-Location}
