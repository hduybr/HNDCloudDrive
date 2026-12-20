[Setup]
AppId=HNDCloudDriveWorkspace
AppName=HND CloudDrive Workspace
AppVersion={#Version}
AppVerName=HND CloudDrive Workspace {#Version} ({#Stamp})
VersionInfoVersion=0.1.0.{#BuildNo}
VersionInfoDescription=HND CloudDrive Workspace {#Version} {#Stamp}
UsePreviousAppDir=no
AllowUNCPath=no
AppPublisher=Hoang Ngoc Duy
AppPublisherURL=https://github.com/hduybr/HNDCloudDrive
AppSupportURL=https://github.com/hduybr/HNDCloudDrive/issues
AppUpdatesURL=https://github.com/hduybr/HNDCloudDrive/releases
DefaultDirName={localappdata}\Programs\HNDCloudDrive-Workspace
PrivilegesRequired=lowest
ArchitecturesAllowed=x64os
ArchitecturesInstallIn64BitMode=x64os
MinVersion=10.0.19041
DisableProgramGroupPage=yes
DisableDirPage=yes
DisableReadyPage=no
WizardStyle=modern
UninstallDisplayIcon={app}\HNDCloudDrive-Workspace.exe
OutputDir=..\dist
OutputBaseFilename=HNDCloudDrive-Workspace-{#Version}-win-x64-Setup
Compression=lzma2
SolidCompression=yes
CloseApplications=no
AppMutex=Local\HNDCloudDriveScopedWorkspace
RestartApplications=no

[Messages]
ReadyLabel1=Install HND CloudDrive Workspace for this user. Use a separate sync folder and your own Google Desktop OAuth JSON. Test copies only.
FinishedHeadingLabel=HND CloudDrive Workspace is ready

[Files]
Source: "..\dist\HNDCloudDrive-Workspace.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\LICENSE"; DestDir: "{app}"; DestName: "LICENSE.txt"; Flags: ignoreversion
Source: "..\THIRD_PARTY_NOTICES.md"; DestDir: "{app}"; DestName: "THIRD_PARTY_NOTICES.txt"; Flags: ignoreversion
Source: "..\dist\GO-LICENSE.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "Workspace.txt"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{userprograms}\HND CloudDrive Workspace"; Filename: "{app}\HNDCloudDrive-Workspace.exe"; WorkingDir: "{app}"

Name: "{userdesktop}\HND CloudDrive Workspace"; Filename: "{app}\HNDCloudDrive-Workspace.exe"; WorkingDir: "{app}"

[Run]
Filename: "{app}\HNDCloudDrive-Workspace.exe"; Description: "Open HND CloudDrive Workspace"; Flags: postinstall nowait skipifsilent
