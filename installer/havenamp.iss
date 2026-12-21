; Skrip Inno Setup 6 untuk HavenAMP (mendukung mode Core dan Full lewat /DFullBuild)
; Cara kompilasi:
;   Core: ISCC.exe /DAppVersion="1.8.1" installer\havenamp.iss
;   Full: ISCC.exe /DAppVersion="1.8.1" /DFullBuild installer\havenamp.iss

#ifndef AppVersion
  #define AppVersion "1.13.0"
#endif

#define AppName "HavenAMP"
#define AppPublisher "myubitanfidz"
#define AppURL "https://github.com/myubitanfidz/HavenAMP"
#define AppExeName "HavenAMP.exe"
#define HelperExeName "havenamp-hosts.exe"

#ifdef FullBuild
  #define EditionTag "full"
  #define EditionLabel "Full"
#else
  #define EditionTag "core"
  #define EditionLabel "Core"
#endif

[Setup]
AppId={{8E4F2C91-5B3A-4D7E-9A1C-3F6B8D2E4A10}
AppName={#AppName}
AppVersion={#AppVersion}
AppVerName={#AppName} {#AppVersion} ({#EditionLabel})
AppPublisher={#AppPublisher}
AppPublisherURL={#AppURL}
AppSupportURL={#AppURL}/issues
AppUpdatesURL={#AppURL}/releases

DefaultDirName=C:\HavenAMP
UsePreviousAppDir=yes
DisableDirPage=no
DefaultGroupName={#AppName}
DisableProgramGroupPage=yes

OutputDir=..\dist
OutputBaseFilename=HavenAMP-v{#AppVersion}-{#EditionTag}-windows-amd64-setup
SetupIconFile=..\build\windows\icon.ico
UninstallDisplayIcon={app}\{#AppExeName}
UninstallDisplayName={#AppName} {#AppVersion}

ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog

Compression=lzma2/ultra64
SolidCompression=yes
WizardStyle=modern

CloseApplications=force
CloseApplicationsFilter=HavenAMP.exe,havenamp-hosts.exe
RestartApplications=no

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Dirs]
Name: "{app}\www"
Name: "{app}\runtime\bin"
Name: "{app}\runtime\bin\php"
Name: "{app}\runtime\bin\mysql"
Name: "{app}\runtime\bin\nginx"
Name: "{app}\runtime\bin\adminer"

[Files]
Source: "..\build\bin\{#AppExeName}"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\build\bin\{#HelperExeName}"; DestDir: "{app}"; Flags: ignoreversion

#ifdef FullBuild
; php\current adalah junction runtime; jangan disalin jadi folder fisik.
Source: "..\build\bin\runtime\bin\*"; DestDir: "{app}\runtime\bin"; Excludes: "*.ini,*.conf,\php\current,\php\current\*"; Flags: ignoreversion recursesubdirs createallsubdirs
Source: "..\build\bin\runtime\bin\*.ini"; DestDir: "{app}\runtime\bin"; Excludes: "\php\current,\php\current\*"; Flags: onlyifdoesntexist recursesubdirs createallsubdirs
Source: "..\build\bin\runtime\bin\*.conf"; DestDir: "{app}\runtime\bin"; Excludes: "\php\current,\php\current\*"; Flags: onlyifdoesntexist recursesubdirs createallsubdirs
#endif

[Icons]
Name: "{group}\{#AppName}"; Filename: "{app}\{#AppExeName}"
Name: "{group}\Uninstall {#AppName}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\{#AppName}"; Filename: "{app}\{#AppExeName}"; Tasks: desktopicon

[Run]
Filename: "{app}\{#AppExeName}"; Description: "{cm:LaunchProgram,{#StringChange(AppName, '&', '&&')}}"; Flags: nowait postinstall skipifsilent

[UninstallDelete]
Type: filesandordirs; Name: "{app}\runtime\logs"
Type: filesandordirs; Name: "{app}\runtime\tmp"
Type: files; Name: "{app}\*.log"
Type: files; Name: "{app}\*.pid"

[Code]
const
  HavenAMPUninstallKey = 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{8E4F2C91-5B3A-4D7E-9A1C-3F6B8D2E4A10}_is1';

var
  CrossHiveInstallDir: String;

function ReadUninstallAppDir(const RootKey: Integer): String;
var
  DirValue: String;
begin
  Result := '';
  if RegQueryStringValue(RootKey, HavenAMPUninstallKey, 'Inno Setup: App Path', DirValue) then
    Result := Trim(DirValue)
  else if RegQueryStringValue(RootKey, HavenAMPUninstallKey, 'InstallLocation', DirValue) then
    Result := Trim(DirValue);

  if Result <> '' then
    Result := RemoveBackslashUnlessRoot(Result);
end;

function InitializeSetup(): Boolean;
var
  CurrentHive, OppositeHive: Integer;
  CurrentDir, OppositeDir, ModeLabel, Msg: String;
begin
  Result := True;
  CrossHiveInstallDir := '';

  if IsAdminInstallMode then
  begin
    CurrentHive := HKLM;
    OppositeHive := HKCU;
    ModeLabel := 'Current User (HKCU)';
  end
  else
  begin
    CurrentHive := HKCU;
    OppositeHive := HKLM;
    ModeLabel := 'All Users / Administrator (HKLM)';
  end;

  CurrentDir := ReadUninstallAppDir(CurrentHive);
  OppositeDir := ReadUninstallAppDir(OppositeHive);

  if (CurrentDir = '') and (OppositeDir <> '') then
  begin
    CrossHiveInstallDir := OppositeDir;
    Msg := 'HavenAMP sudah terpasang di mode instalasi berbeda (' + ModeLabel + ') pada lokasi:' + #13#10 +
      OppositeDir + #13#10#13#10 +
      'Melanjutkan tanpa mengarah ke folder tersebut dapat membuat instalasi ganda kosong di C:\HavenAMP.' + #13#10 +
      'Pilih Yes untuk mengarahkan folder tujuan secara otomatis ke lokasi sebelumnya (data runtime\ tetap aman),' + #13#10 +
      'atau No untuk membatalkan dan menjalankan ulang installer dengan mode elevasi yang sama.';
    if SuppressibleMsgBox(Msg, mbConfirmation, MB_YESNO, IDYES) = IDNO then
      Result := False;
  end;
end;

procedure InitializeWizard();
begin
  if (CrossHiveInstallDir <> '') and (ExpandConstant('{param:DIR|}') = '') then
    WizardForm.DirEdit.Text := CrossHiveInstallDir;
end;

function PSQuote(const S: String): String;
begin
  Result := S;
  StringChangeEx(Result, '''', '''''', True);
  Result := '''' + Result + '''';
end;

function RunPowerShell(const Script: String): Integer;
var
  ResultCode: Integer;
begin
  if not Exec(ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'),
    '-NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "' + Script + '"',
    '', SW_HIDE, ewWaitUntilTerminated, ResultCode) then
    ResultCode := -1;
  Result := ResultCode;
end;

{ Filter PowerShell: hanya proses yang executable-nya berada di bawah folder instalasi. }
function OwnedProcessFilter(const Names, AppDir: String): String;
begin
  Result := 'Get-Process -Name ' + Names + ' -ErrorAction SilentlyContinue | Where-Object { $_.Path -and $_.Path.StartsWith(' +
    PSQuote(AddBackslash(AppDir)) + ', [StringComparison]::OrdinalIgnoreCase) }';
end;

{ Shutdown halus MySQL lokal via mysqladmin agar InnoDB tidak perlu crash recovery. }
procedure ShutdownLocalMySQL(const AppDir: String);
var
  AdminExe: String;
  Port, ResultCode: Integer;
begin
  AdminExe := AddBackslash(AppDir) + 'runtime\bin\mysql\bin\mysqladmin.exe';
  if not FileExists(AdminExe) then
    Exit;
  if RunPowerShell('if (' + OwnedProcessFilter('mysqld', AppDir) + ') { exit 0 } else { exit 1 }') <> 0 then
    Exit;
  Port := StrToIntDef(GetIniString('mysqld', 'port', '3306', AddBackslash(AppDir) + 'runtime\etc\mysql\my.ini'), 0);
  if (Port < 1) or (Port > 65535) then
    Exit;
  Exec(AdminExe, '--protocol=tcp --ssl-mode=DISABLED --connect-timeout=3 -h 127.0.0.1 -P ' + IntToStr(Port) + ' -u root shutdown',
    '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
  RunPowerShell(OwnedProcessFilter('mysqld', AppDir) + ' | Wait-Process -Timeout 10 -ErrorAction SilentlyContinue');
end;

procedure StopOwnedProcesses(const AppDir: String);
begin
  ShutdownLocalMySQL(AppDir);
  RunPowerShell(OwnedProcessFilter('HavenAMP,nginx,php-cgi,mysqld,cloudflared,ngrok', AppDir) +
    ' | Stop-Process -Force -ErrorAction SilentlyContinue');
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  StopOwnedProcesses(ExpandConstant('{app}'));
  Result := '';
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
begin
  if CurUninstallStep = usUninstall then
    StopOwnedProcesses(ExpandConstant('{app}'));
end;
