Unicode true
AllowSkipFiles off
ManifestDPIAware true
SetCompressor /SOLID lzma
Name "AstrLink"
RequestExecutionLevel user
!define APP_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\com.astrlink.desktop"
!define PROTOCOL "Software\Classes\astrlink"
!define PAYLOAD "..\build\windows-amd64"
InstallDir "$LOCALAPPDATA\Programs\AstrLink"
InstallDirRegKey HKCU "${APP_KEY}" "InstallLocation"
OutFile "${PAYLOAD}\astrlink-setup-${VERSION}-amd64.exe"
!define MUI_FINISHPAGE_RUN "$INSTDIR\AstrLink.exe"
!define MUI_FINISHPAGE_SHOWREADME
!define MUI_FINISHPAGE_SHOWREADME_TEXT "Create desktop shortcut"
!define MUI_FINISHPAGE_SHOWREADME_FUNCTION CreateDesktopShortcut
!include "MUI2.nsh"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
!insertmacro MUI_LANGUAGE "SimpChinese"
!include "..\build\staging\payload.nsh"
!include "windows.nsh"

Function .onInit
  SetShellVarContext current
  !insertmacro customInit
FunctionEnd

Function CreateDesktopShortcut
  CreateShortcut "$DESKTOP\AstrLink.lnk" "$INSTDIR\AstrLink.exe"
FunctionEnd

; Only change the machine once the user has confirmed the final $INSTDIR.
Section "-AstrLinkProcesses"
  Call AstrLinkStopProcesses
SectionEnd

Section "-AstrLinkPrerequisites"
  Call EnsureWebView2
  !insertmacro AstrLinkInstallVcRuntime
  !insertmacro AstrLinkRemoveLegacyInstall
SectionEnd

Section
  ClearErrors
  SetOutPath "$INSTDIR"
  ${If} ${Errors}
    SetErrorLevel 1603
    Abort
  ${EndIf}
  ; Prerequisites and legacy removal can take long enough for a relaunch.
  Call AstrLinkStopProcesses
  ClearErrors
  Call AstrLinkCheckManagedDirs
  File /r /x "astrlink-setup-*.exe" "${PAYLOAD}\*"
  ${If} ${Errors}
    SetErrorLevel 1603
    Abort
  ${EndIf}
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  ${If} ${Errors}
    SetErrorLevel 1603
    Abort
  ${EndIf}
  WriteRegStr HKCU "${APP_KEY}" "DisplayName" "AstrLink"
  WriteRegStr HKCU "${APP_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${APP_KEY}" "DisplayIcon" "$INSTDIR\AstrLink.exe"
  WriteRegStr HKCU "${APP_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${APP_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "${APP_KEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "${APP_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${APP_KEY}" "NoRepair" 1
  WriteRegStr HKCU "${PROTOCOL}" "" "URL:AstrLink"
  WriteRegStr HKCU "${PROTOCOL}" "URL Protocol" ""
  WriteRegStr HKCU "${PROTOCOL}\DefaultIcon" "" "$INSTDIR\AstrLink.exe,0"
  WriteRegStr HKCU "${PROTOCOL}\shell\open\command" "" '"$INSTDIR\AstrLink.exe" "%1"'
  CreateShortcut "$SMPROGRAMS\AstrLink.lnk" "$INSTDIR\AstrLink.exe"
  ExecWait '"$INSTDIR\AstrLink.exe" "--nsgo-register-toast=$SMPROGRAMS\AstrLink.lnk"' $0
  !insertmacro customInstall
SectionEnd

Section "Uninstall"
  SetShellVarContext current
  ReadRegStr $0 HKCU "${APP_KEY}" "InstallLocation"
  ${If} $0 != "$INSTDIR"
    SetErrorLevel 1603
    Abort
  ${EndIf}
  !insertmacro customUnInstall
  ExecWait '"$INSTDIR\AstrLink.exe" --nsgo-unregister-toast'
  ; The toast helper just ran the image we checked in customUnInstall.
  ; Check its delete access again before removing any of the payload.
  Call un.AstrLinkCheckManagedDirs
  Push "$INSTDIR\AstrLink.exe"
  Call un.AstrLinkWaitForFile
  Pop $0
  ${If} $0 != 1
    MessageBox MB_OK|MB_ICONSTOP "AstrLink.exe is still in use. Close any programs using it and retry uninstalling." /SD IDOK
    SetErrorLevel 1603
    Abort
  ${EndIf}
  ClearErrors
  Call un.AstrLinkCheckManagedDirs
  !insertmacro AstrLinkRemoveFiles
  ${If} ${Errors}
  ${OrIf} ${FileExists} "$INSTDIR\AstrLink.exe"
    MessageBox MB_OK|MB_ICONSTOP "Unable to remove AstrLink files. Close any programs using them and retry uninstalling." /SD IDOK
    SetErrorLevel 1603
    Abort
  ${EndIf}
  !insertmacro AstrLinkRemoveEmptyDirs
  Call un.AstrLinkRemoveLoginEntry
  Delete "$SMPROGRAMS\AstrLink.lnk"
  Delete "$DESKTOP\AstrLink.lnk"
  ReadRegStr $0 HKCU "${PROTOCOL}\shell\open\command" ""
  ${If} $0 == '"$INSTDIR\AstrLink.exe" "%1"'
    DeleteRegKey HKCU "${PROTOCOL}"
  ${EndIf}
  DeleteRegKey HKCU "${APP_KEY}"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
SectionEnd
