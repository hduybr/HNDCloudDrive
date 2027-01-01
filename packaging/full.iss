[Setup]
AppId=HNDCloudDriveFull
AppName=HND CloudDrive Full
AppVersion={#Version}
AppVerName=HND CloudDrive Full {#Version} ({#Stamp})
VersionInfoVersion=0.1.0.{#BuildNo}
VersionInfoProductName=HND CloudDrive Full
VersionInfoProductVersion=0.1.0.{#BuildNo}
VersionInfoProductTextVersion={#Version}
VersionInfoTextVersion={#Version}
VersionInfoDescription=HND CloudDrive Full {#Version} {#Stamp}
UsePreviousAppDir=no
UsePreviousTasks=no
AllowUNCPath=no
AppPublisher=Hoang Ngoc Duy
AppPublisherURL=https://github.com/hduybr/HNDCloudDrive
AppSupportURL=https://github.com/hduybr/HNDCloudDrive/issues
AppUpdatesURL=https://github.com/hduybr/HNDCloudDrive/releases
DefaultDirName={localappdata}\Programs\HNDCloudDrive-Full
PrivilegesRequired=lowest
ArchitecturesAllowed=x64os
ArchitecturesInstallIn64BitMode=x64os
MinVersion=10.0.19041
DisableProgramGroupPage=yes
DisableDirPage=yes
DisableReadyPage=no
WizardStyle=modern
SetupIconFile=..\wincloud\assets\HNDCloudDrive.ico
UninstallDisplayIcon={app}\HNDCloudDrive-Full.exe
OutputDir=..\dist
OutputBaseFilename=HNDCloudDrive-Full-{#Version}-win-x64-Setup
Compression=lzma2/fast
SolidCompression=yes
CloseApplications=no
AppMutex=Local\HNDCloudDriveFull
RestartApplications=no

[Messages]
ReadyLabel1=Install HND CloudDrive Full for this user. Choose Google Drive, OneDrive or Dropbox after setup. Microsoft and Dropbox sign-in use rclone. File changes and deletions affect the connected cloud account. Google sign-in on source builds may require a Desktop OAuth JSON. If missing, WinFsp will be downloaded and installed with Windows approval.
FinishedHeadingLabel=HND CloudDrive Full is ready

[Files]
Source: "..\dist\HNDCloudDrive-Full.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\LICENSE"; DestDir: "{app}"; DestName: "LICENSE.txt"; Flags: ignoreversion
Source: "..\THIRD_PARTY_NOTICES.md"; DestDir: "{app}"; DestName: "THIRD_PARTY_NOTICES.txt"; Flags: ignoreversion
Source: "..\dist\GO-LICENSE.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\dist\rclone.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\dist\rclone-README.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\docs\full.md"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\docs\google-oauth-reconnect-release-checklist.vi.md"; DestDir: "{app}"; Flags: ignoreversion

[Tasks]
Name: "startup"; Description: "Start HND CloudDrive Full in the notification area when I sign in to Windows"; Flags: unchecked

[Icons]
Name: "{userstartup}\HND CloudDrive Full"; Filename: "{app}\HNDCloudDrive-Full.exe"; Parameters: "--startup"; WorkingDir: "{app}"; Tasks: startup; Check: CanWriteStartupShortcut; Flags: runminimized
Name: "{userprograms}\HND CloudDrive Full"; Filename: "{app}\HNDCloudDrive-Full.exe"; WorkingDir: "{app}"

Name: "{userdesktop}\HND CloudDrive Full"; Filename: "{app}\HNDCloudDrive-Full.exe"; WorkingDir: "{app}"

[UninstallRun]
Filename: "{app}\HNDCloudDrive-Full.exe"; Parameters: "--remove-explorer-menus"; Flags: runhidden waituntilterminated skipifdoesntexist

[Run]
Filename: "{app}\HNDCloudDrive-Full.exe"; Description: "Open HND CloudDrive Full"; Flags: postinstall nowait skipifsilent

[Code]
// Startup is an opt-in shortcut, not a Run registry entry. Never create or
// modify a similarly named shortcut belonging to a different executable.
function StartupShortcutPath: String;
begin
  Result := ExpandConstant('{userstartup}\HND CloudDrive Full.lnk');
end;

function OwnStartupShortcut: Boolean;
var
  Shell, Shortcut: Variant;
  Target, Args: String;
begin
  Result := False;
  if not FileExists(StartupShortcutPath) then Exit;
  try
    Shell := CreateOleObject('WScript.Shell');
    Shortcut := Shell.CreateShortcut(StartupShortcutPath);
    Target := Shortcut.TargetPath;
    Args := Shortcut.Arguments;
    Result := (CompareText(Target, ExpandConstant('{localappdata}\Programs\HNDCloudDrive-Full\HNDCloudDrive-Full.exe')) = 0) and
      ((Args = '') or (Args = '--startup'));
  except
    Result := False;
  end;
end;

function CanWriteStartupShortcut: Boolean;
begin
  Result := not FileExists(StartupShortcutPath) or OwnStartupShortcut;
end;

procedure InitializeWizard;
begin
  // Migrate the actual old shortcut, not a stale saved install preference.
  // Explicit command-line task selection remains authoritative.
  if (ExpandConstant('{param:TASKS|}') = '') and (ExpandConstant('{param:MERGETASKS|}') = '') and OwnStartupShortcut then
    WizardSelectTasks('startup');
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if (CurStep = ssPostInstall) and not WizardIsTaskSelected('startup') and OwnStartupShortcut then
    DeleteFile(StartupShortcutPath);
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Status: Integer;
  Package: String;
begin
  Result := '';
  if FileExists(ExpandConstant('{pf32}\WinFsp\bin\winfsp-x64.dll')) or
     FileExists(ExpandConstant('{pf64}\WinFsp\bin\winfsp-x64.dll')) then Exit;
  Result := 'Install WinFsp 2.2 from https://winfsp.dev and run Setup again.';
  if WizardSilent then Exit;
  try
    DownloadTemporaryFile('https://github.com/winfsp/winfsp/releases/download/v2.2/winfsp-2.2.26323.msi', 'winfsp.msi', '36ce01f9eedbbe6842b7fb4bedc79d7d4f71983e8aceb6877b46a07b331c7e19', nil);
    Package := ExpandConstant('{tmp}\winfsp.msi');
    if ShellExec('runas', ExpandConstant('{sys}\msiexec.exe'), '/i "' + Package + '" /norestart', '', SW_SHOW, ewWaitUntilTerminated, Status) then begin
      if Status = 0 then Result := '';
      if Status = 3010 then begin
        NeedsRestart := True;
        Result := 'Restart Windows to finish installing WinFsp.';
      end;
    end;
  except
    Result := 'WinFsp download or verification failed. Install from https://winfsp.dev and rerun Setup.';
  end;
end;
