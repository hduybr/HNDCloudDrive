[Setup]
AppId=HNDCloudDriveSample
AppName=HND CloudDrive Preview
AppVersion={#Version}
AppPublisher=Hoang Ngoc Duy
AppPublisherURL=https://github.com/hduybr/HNDCloudDrive
AppSupportURL=https://github.com/hduybr/HNDCloudDrive/issues
AppUpdatesURL=https://github.com/hduybr/HNDCloudDrive/releases
DefaultDirName={localappdata}\Programs\HNDCloudDrive-Preview
PrivilegesRequired=lowest
ArchitecturesAllowed=x64os
ArchitecturesInstallIn64BitMode=x64os
MinVersion=10.0.19041
DisableProgramGroupPage=yes
DisableDirPage=yes
DisableReadyPage=no
WizardStyle=modern
UninstallDisplayIcon={app}\HNDCloudDrive-Preview.exe
OutputDir=..\dist
OutputBaseFilename=HNDCloudDrive-Preview-{#Version}-win-x64-Setup
Compression=lzma2
SolidCompression=yes
CloseApplications=no
RestartApplications=no

[Messages]
ReadyLabel1=Install HND CloudDrive Preview for this user. It opens a temporary X: drive with sample files only. Google sign-in and sync are disabled.
FinishedHeadingLabel=HND CloudDrive Preview is ready

[Files]
Source: "..\dist\HNDCloudDrive-Preview.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\LICENSE"; DestDir: "{app}"; DestName: "LICENSE.txt"; Flags: ignoreversion
Source: "..\THIRD_PARTY_NOTICES.md"; DestDir: "{app}"; DestName: "THIRD_PARTY_NOTICES.txt"; Flags: ignoreversion
Source: "..\dist\GO-LICENSE.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "QuickStart.txt"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{userprograms}\HND CloudDrive Preview"; Filename: "{app}\HNDCloudDrive-Preview.exe"; WorkingDir: "{app}"

[Run]
Filename: "{app}\HNDCloudDrive-Preview.exe"; Description: "Open the X: sample drive"; Flags: postinstall nowait skipifsilent
