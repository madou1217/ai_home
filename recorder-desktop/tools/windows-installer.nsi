Unicode true
RequestExecutionLevel user
Name "AIH Recorder"
OutFile "${OUTPUT}"
InstallDir "$LOCALAPPDATA\Programs\AIH Recorder"
Icon "icons/recorder.ico"
UninstallIcon "icons/recorder.ico"
SetCompressor /SOLID lzma
!include "MUI2.nsh"
!insertmacro MUI_PAGE_INSTFILES
!define MUI_FINISHPAGE_RUN "$INSTDIR\AIH Recorder.exe"
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"
VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "AIH Recorder"
VIAddVersionKey "FileDescription" "AIH Recorder Setup"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "LegalCopyright" "AI Home"
!define REGPATH "Software\Microsoft\Windows\CurrentVersion\Uninstall\AIHRecorder"
Section
  SetOutPath "$INSTDIR"
  File /r "${BUNDLE}/*"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortcut "$SMPROGRAMS\AIH Recorder.lnk" "$INSTDIR\AIH Recorder.exe"
  WriteRegStr HKCU "${REGPATH}" "DisplayName" "AIH Recorder"
  WriteRegStr HKCU "${REGPATH}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${REGPATH}" "DisplayIcon" "$INSTDIR\AIH Recorder.exe"
  WriteRegStr HKCU "${REGPATH}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
SectionEnd
Section "Uninstall"
  Delete "$SMPROGRAMS\AIH Recorder.lnk"
  !include "${UNINSTALL_FILES}"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  DeleteRegKey HKCU "${REGPATH}"
SectionEnd
