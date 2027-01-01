param([string]$Version,[string]$Output)
$ErrorActionPreference='Stop'
if ($Version -notmatch '^(\d+)\.(\d+)\.(\d+)-dev\.(\d+)$') { throw 'Invalid version' }
$parts=@{Major=[uint16]$Matches[1];Minor=[uint16]$Matches[2];Patch=[uint16]$Matches[3];Build=[uint16]$Matches[4]}
$config=@{
    FixedFileInfo=@{FileVersion=$parts;ProductVersion=$parts;FileFlagsMask='3f';FileOS='040004';FileType='01'}
    StringFileInfo=@{CompanyName='Hoang Ngoc Duy';ProductName='HND CloudDrive Full';FileDescription='HND CloudDrive Full';OriginalFilename='HNDCloudDrive-Full.exe';FileVersion=$Version;ProductVersion=$Version}
    VarFileInfo=@{Translation=@{LangID='0409';CharsetID='04B0'}}
    IconPath='wincloud/assets/HNDCloudDrive.ico'
}
$json=Join-Path $PWD 'dist/full-version.json'
[IO.File]::WriteAllText($json,($config|ConvertTo-Json -Depth 6),[Text.UTF8Encoding]::new($false))
go run github.com/josephspurrier/goversioninfo/cmd/goversioninfo@v1.7.0 -64 -o $Output $json
if($LASTEXITCODE -or !(Test-Path $Output)){throw 'Version resource failed'}
