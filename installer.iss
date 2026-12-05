; scrcpy fork - установщик (Inno Setup 6). Собирается в GitHub Actions командой ISCC.
; Внутрь кладутся scrcpy-fork.exe и готовая папка scrcpy (официальная сборка scrcpy для Windows с adb),
; поэтому после установки ничего скачивать не нужно (в том числе там, где GitHub недоступен).

#ifndef AppVersion
  #define AppVersion "dev"
#endif

[Setup]
AppId={{8B3F6A52-4C1E-4D6B-9F27-5E0A7C1D2B94}
AppName=scrcpy fork
AppVersion={#AppVersion}
AppPublisher=scrcpy fork
DefaultDirName={autopf}\scrcpy-fork
DefaultGroupName=scrcpy fork
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
PrivilegesRequiredOverridesAllowed=dialog
ArchitecturesInstallIn64BitMode=x64
WizardStyle=modern
SetupIconFile=icon.ico
UninstallDisplayIcon={app}\scrcpy-fork.exe
OutputDir=dist
OutputBaseFilename=Setup
Compression=lzma2/max
SolidCompression=yes
; если программа уже запущена (в том числе свёрнута в трей), установщик предложит закрыть её
AppMutex=scrcpy-fork-ctl
CloseApplications=yes
RestartApplications=no
ShowLanguageDialog=yes

[Languages]
Name: "russian"; MessagesFile: "compiler:Languages\Russian.isl"
Name: "english"; MessagesFile: "compiler:Default.isl"

[CustomMessages]
russian.GroupShortcuts=Дополнительные ярлыки:
russian.TaskDesktop=Создать ярлык на рабочем столе
russian.TaskStartMenu=Создать ярлык в меню Пуск
russian.GroupAfter=Параметры после установки:
russian.TaskReset=Сбросить настройки программы (оформление, телефон, PIN) после установки
russian.RunAfter=Запустить scrcpy fork после установки
english.GroupShortcuts=Additional shortcuts:
english.TaskDesktop=Create a desktop shortcut
english.TaskStartMenu=Create a Start menu shortcut
english.GroupAfter=After installation:
english.TaskReset=Reset program settings (appearance, phone, PIN) after installation
english.RunAfter=Launch scrcpy fork after installation

[Tasks]
Name: "desktopicon"; Description: "{cm:TaskDesktop}"; GroupDescription: "{cm:GroupShortcuts}"; Flags: unchecked
Name: "startmenuicon"; Description: "{cm:TaskStartMenu}"; GroupDescription: "{cm:GroupShortcuts}"
Name: "resetsettings"; Description: "{cm:TaskReset}"; GroupDescription: "{cm:GroupAfter}"; Flags: unchecked

[Files]
Source: "build\scrcpy-fork.exe"; DestDir: "{app}"; Flags: ignoreversion
; готовая папка scrcpy (scrcpy.exe, adb.exe, библиотеки); программа находит её сама и сама обновляет
Source: "build\scrcpy\*"; DestDir: "{app}\scrcpy"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{autoprograms}\scrcpy fork"; Filename: "{app}\scrcpy-fork.exe"; Tasks: startmenuicon
Name: "{autodesktop}\scrcpy fork"; Filename: "{app}\scrcpy-fork.exe"; Tasks: desktopicon

[Run]
Filename: "{app}\scrcpy-fork.exe"; Description: "{cm:RunAfter}"; Flags: nowait postinstall skipifsilent

[UninstallDelete]
Type: filesandordirs; Name: "{app}"
Type: filesandordirs; Name: "{localappdata}\scrcpy-fork"

[Code]
// Закрывает процессы из папки установки: adb.exe и scrcpy.exe держат свои файлы, и их нельзя заменить или удалить.
procedure StopOurProcesses();
var
  ResultCode: Integer;
  Cmd: String;
begin
  Cmd := '-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -Command "Get-Process -Name adb,scrcpy,scrcpy-fork -ErrorAction SilentlyContinue | ' +
         'Where-Object { $_.Path -like ''' + ExpandConstant('{app}') + '\*'' } | Stop-Process -Force"';
  Exec('powershell.exe', Cmd, '', SW_HIDE, ewWaitUntilTerminated, ResultCode);
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  StopOurProcesses();
  Result := '';
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  Dir, Json: String;
begin
  if CurStep = ssInstall then
  begin
    if WizardIsTaskSelected('resetsettings') then
    begin
      DeleteFile(ExpandConstant('{app}\ui.json'));
      DeleteFile(ExpandConstant('{app}\config.json'));
    end;
  end;
  if CurStep = ssPostInstall then
  begin
    // метка «здесь установлено»: по ней программа понимает, что мастер установки показывать не нужно
    Dir := ExpandConstant('{app}');
    StringChangeEx(Dir, '\', '\\', True);
    Json := '{"dir":"' + Dir + '","exe":"' + Dir + '\\scrcpy-fork.exe","version":"{#AppVersion}","time":"' + GetDateTimeString('yyyy-mm-dd hh:nn:ss', '-', ':') + '"}';
    SaveStringToFile(ExpandConstant('{app}\install.json'), Json, False);
  end;
end;

function InitializeUninstall(): Boolean;
begin
  StopOurProcesses();
  Result := True;
end;
