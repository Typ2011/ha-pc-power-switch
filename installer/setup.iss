; Built by build.ps1, which passes AppVersion.
[Setup]
AppId={{B8D2A4E7-31C6-4F59-A0E3-7C94D15F2B86}
AppName=PC Power Switch
AppVersion={#AppVersion}
AppPublisher=PC Power Switch
DefaultDirName={autopf}\PC Power Switch
DisableDirPage=yes
DisableProgramGroupPage=yes
PrivilegesRequired=admin
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0
; PrepareToInstall stops the running program.
CloseApplications=no
SetupLogging=yes
WizardStyle=modern dynamic
WizardImageFile=panel.png
WizardImageFileDynamicDark=panel.png
WizardSmallImageFile=logo.png
WizardSmallImageFileDynamicDark=logo.png
SetupIconFile=icon.ico
UninstallDisplayIcon={app}\icon.ico
OutputDir=..\dist
OutputBaseFilename=PC-Power-Switch-Setup

[Languages]
Name: "en"; MessagesFile: "compiler:Default.isl"
Name: "de"; MessagesFile: "compiler:Languages\German.isl"

[CustomMessages]
en.PairAgain=Pair PC Power Switch again
de.PairAgain=PC Power Switch neu koppeln
en.Configuring=Starting PC Power Switch...
de.Configuring=PC Power Switch wird gestartet...
en.Failed=PC Power Switch could not be set up:
de.Failed=PC Power Switch konnte nicht eingerichtet werden:
en.ReadyToPair=This PC is ready to pair.%n%nIn Home Assistant, open Settings > Devices & services > Add integration and choose PC Power Switch.%n%nIf this PC is not listed there, enter its IP address: %1
de.ReadyToPair=Dieser PC ist bereit zum Koppeln.%n%nÖffne in Home Assistant Einstellungen > Geräte & Dienste > Integration hinzufügen und wähle PC Power Switch.%n%nFalls dieser PC dort nicht erscheint, gib seine IP-Adresse ein: %1
en.AlreadyPaired=PC Power Switch is running. This PC is still paired with Home Assistant.
de.AlreadyPaired=PC Power Switch läuft. Dieser PC ist weiterhin mit Home Assistant gekoppelt.

[Files]
Source: "icon.ico"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\agent\pc-power-switch.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\agent\popup.ps1"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{autoprograms}\{cm:PairAgain}"; Filename: "{app}\pc-power-switch.exe"; Parameters: "-setup reset"; IconFilename: "{app}\icon.ico"

[UninstallRun]
Filename: "{app}\pc-power-switch.exe"; Parameters: "-setup uninstall"; Flags: runhidden; RunOnceId: "Agent"

[UninstallDelete]
Type: files; Name: "{app}\key.txt"
Type: files; Name: "{app}\agent.log"

[Code]
var
  FinishedText: String;

function RunSetup(const Action: String; var Lines: TArrayOfString): Boolean;
var
  Code: Integer;
  Output: TExecOutput;
begin
  Result := ExecAndCaptureOutput(ExpandConstant('{app}\pc-power-switch.exe'), '-setup ' + Action,
    '', SW_SHOWNORMAL, ewWaitUntilTerminated, Code, Output);
  if not Result then begin
    SetArrayLength(Lines, 1);
    Lines[0] := SysErrorMessage(Code);
    exit;
  end;
  Lines := Output.StdOut;
  Result := Code = 0;
  Log(Action + ': exit code ' + IntToStr(Code) + #13#10 + StringJoin(#13#10, Lines));
end;

procedure RunTool(const Tool, Params: String);
var
  Code: Integer;
begin
  Exec(ExpandConstant('{sys}\') + Tool, Params, '', SW_HIDE, ewWaitUntilTerminated, Code);
end;

// Errors are ignored: on a first installation there is nothing to stop.
function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  // Disabled first, so its one-minute trigger cannot restart the program.
  RunTool('schtasks.exe', '/Change /DISABLE /TN PC-Power-Switch');
  RunTool('schtasks.exe', '/End /TN PC-Power-Switch');
  RunTool('taskkill.exe', '/F /IM pc-power-switch.exe');
  Sleep(1000);
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  Lines: TArrayOfString;
begin
  if CurStep <> ssPostInstall then
    exit;
  WizardForm.StatusLabel.Caption := CustomMessage('Configuring');
  if not RunSetup('install', Lines) then begin
    FinishedText := CustomMessage('Failed') + #13#10#13#10 + StringJoin(#13#10, Lines);
    SuppressibleMsgBox(FinishedText, mbError, MB_OK, IDOK);
    exit;
  end;
  if (GetArrayLength(Lines) > 1) and (Lines[0] = 'pairing') then
    FinishedText := FmtMessage(CustomMessage('ReadyToPair'), [Lines[1]])
  else
    FinishedText := CustomMessage('AlreadyPaired');
  if not WizardSilent then
    if not RunSetup('network', Lines) then
      MsgBox(StringJoin(#13#10, Lines), mbError, MB_OK);
end;

procedure CurPageChanged(CurPageID: Integer);
begin
  if (CurPageID = wpFinished) and (FinishedText <> '') then begin
    WizardForm.FinishedLabel.Caption := FinishedText;
    // Its height was set for the shorter default text.
    WizardForm.FinishedLabel.AdjustHeight;
  end;
end;
