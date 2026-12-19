; PCTether Windows installer (Inno Setup 6)
; Output: ..\release\PCTetherSetup-v0.1.1.exe
;
; The Android SDK platform-tools folder below supplies adb.exe and its helper
; DLLs. Change PlatformTools if your SDK is installed elsewhere.

#define PlatformTools "C:\Users\kali\AppData\Local\Android\Sdk\platform-tools"
#define AppVersion "0.1.1"
#define ApkName "PCTether-v0.1.1-android.apk"

[Setup]
AppId={{7D4F3B6A-2C8E-4F45-9B1A-5E6D7C8F9A10}
AppName=PCTether
AppVersion={#AppVersion}
AppVerName=PCTether {#AppVersion}
AppPublisher=PCTether
AppPublisherURL=https://github.com/DevUs-lab/PCTether
AppSupportURL=https://github.com/DevUs-lab/PCTether/issues
AppUpdatesURL=https://github.com/DevUs-lab/PCTether/releases
DefaultDirName={autopf}\PCTether
DefaultGroupName=PCTether
DisableProgramGroupPage=yes
DisableWelcomePage=yes
PrivilegesRequired=admin
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
OutputDir=..\release
OutputBaseFilename=PCTetherSetup-v{#AppVersion}
SetupIconFile=..\pctether-icons\windows\pctether.ico
UninstallDisplayIcon={app}\pctether.exe
UninstallDisplayName=PCTether
Compression=lzma2/max
SolidCompression=yes
WizardStyle=modern
CloseApplications=yes
RestartApplications=no
DirExistsWarning=no
UsePreviousAppDir=yes
VersionInfoVersion={#AppVersion}.0
VersionInfoProductVersion={#AppVersion}
VersionInfoDescription=PCTether USB Tether Setup
VersionInfoProductName=PCTether
VersionInfoCompany=PCTether

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "Create a &Desktop shortcut"; GroupDescription: "Shortcuts:"; Flags: checkedonce
Name: "startupicon"; Description: "Start PCTether automatically when I &sign in"; GroupDescription: "Startup:"; Flags: unchecked
Name: "apkcopy"; Description: "Copy the Android phone app (&APK) to the PCTether folder"; GroupDescription: "Phone app:"; Flags: checkedonce

[Files]
Source: "..\pctether\pctether.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\pctether\wintun.dll"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PlatformTools}\adb.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PlatformTools}\AdbWinApi.dll"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PlatformTools}\AdbWinUsbApi.dll"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\release\windows\Start-PCTether.ps1"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\release\windows\Stop-PCTether.ps1"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\release\README-WINDOWS.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\release\{#ApkName}"; DestDir: "{app}"; Tasks: apkcopy; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\PCTether"; Filename: "{app}\pctether.exe"; Parameters: "tray"; WorkingDir: "{app}"; Comment: "PCTether USB tether tray app"; IconFilename: "{app}\pctether.exe"
Name: "{autodesktop}\PCTether"; Filename: "{app}\pctether.exe"; Parameters: "tray"; WorkingDir: "{app}"; Comment: "PCTether USB tether tray app"; IconFilename: "{app}\pctether.exe"; Tasks: desktopicon
Name: "{commonstartup}\PCTether"; Filename: "{app}\pctether.exe"; Parameters: "tray"; WorkingDir: "{app}"; Comment: "PCTether USB tether tray app"; IconFilename: "{app}\pctether.exe"; Tasks: startupicon

[Run]
Filename: "{app}\pctether.exe"; Parameters: "tray"; WorkingDir: "{app}"; Description: "Start PCTether in the notification area"; Flags: nowait postinstall skipifsilent

[UninstallRun]
Filename: "{sys}\WindowsPowerShell\v1.0\powershell.exe"; Parameters: "-NoProfile -ExecutionPolicy Bypass -File ""{app}\Stop-PCTether.ps1"""; Flags: runhidden waituntilterminated; RunOnceId: "StopPCTether"

[UninstallDelete]
Type: dirifempty; Name: "{app}"

[Code]
function FindWindowW(lpClassName, lpWindowName: string): HWND;
  external 'FindWindowW@user32.dll stdcall';
function PostMessageW(hWnd: HWND; Msg: Cardinal; wParam, lParam: Longword): BOOL;
  external 'PostMessageW@user32.dll stdcall';

function FindTrayWindow(): HWND;
begin
  Result := FindWindowW('PCTetherTrayWindow', 'PCTether');
end;

procedure StopRunningTray();
var
  H: HWND;
  I, ResultCode: Integer;
begin
  H := FindTrayWindow();
  if H <> 0 then begin
    { Same as tray menu -> Exit: stop tunnel, restore network, quit. }
    PostMessageW(H, $0111, 1004, 0);
    for I := 1 to 40 do begin
      Sleep(250);
      if FindTrayWindow() = 0 then
        Break;
    end;
  end;
  if FindTrayWindow() <> 0 then
    Exec(ExpandConstant('{win}\System32\taskkill.exe'), '/F /IM pctether.exe',
      '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  StopRunningTray();
  Result := '';
end;
