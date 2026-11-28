[Setup]
AppId={{6L903538-42B1-4596-G479-BJ779F21A65D}
AppName=HID
AppVersion=3.0.8
AppPublisher=HID
AppPublisherURL=https://github.com/hiddify/hiddify-next
AppSupportURL=https://github.com/hiddify/hiddify-next
AppUpdatesURL=https://github.com/hiddify/hiddify-next
DefaultDirName={autopf64}\HID
DisableProgramGroupPage=yes
OutputDir=..\..\out
OutputBaseFilename=HID-Windows-Setup-x64
Compression=lzma2/max
SolidCompression=yes
SetupIconFile=resources\app_icon.ico
WizardStyle=modern
PrivilegesRequired=lowest
ArchitecturesAllowed=x64
ArchitecturesInstallIn64BitMode=x64
CloseApplications=force

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"
Name: "chinesesimplified"; MessagesFile: "compiler:Languages\ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"
Name: "launchAtStartup"; Description: "Auto Start HID"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
Source: "..\..\build\windows\x64\runner\Release\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{autoprograms}\HID"; Filename: "{app}\HID.exe"
Name: "{autodesktop}\HID"; Filename: "{app}\HID.exe"; Tasks: desktopicon
Name: "{userstartup}\HID"; Filename: "{app}\HID.exe"; WorkingDir: "{app}"; Tasks: launchAtStartup

[Run]
Filename: "{app}\HID.exe"; Description: "{cm:LaunchProgram,HID}"; Flags: nowait postinstall skipifsilent

[Code]
function InitializeSetup(): Boolean;
var
  ResultCode: Integer;
begin
  Exec('taskkill', '/F /IM HID.exe', '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
  Exec('taskkill', '/F /IM Hiddify.exe', '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
  Result := True;
end;
