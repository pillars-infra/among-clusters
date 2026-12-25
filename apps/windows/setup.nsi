; Installs Pillars for the current user, without administrator rights, and starts it.
; Built by scripts/windows-app.sh, which defines VERSION, NUMBERS, ICON, PROGRAM and OUTPUT.
Unicode true
!define KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\Pillars"
Name "Pillars"
OutFile "${OUTPUT}"
InstallDir "$LOCALAPPDATA\Programs\Pillars"
RequestExecutionLevel user
SetCompressor /SOLID lzma
Icon "${ICON}"
UninstallIcon "${ICON}"
AutoCloseWindow true
ShowInstDetails nevershow
ShowUninstDetails nevershow
Page instfiles
UninstPage uninstConfirm
UninstPage instfiles

LoadLanguageFile "${NSISDIR}\Contrib\Language files\English.nlf"
LoadLanguageFile "${NSISDIR}\Contrib\Language files\SimpChinese.nlf"
LangString BUSY ${LANG_ENGLISH} "Pillars is still running. Quit it from its menu, then try again."
LangString BUSY ${LANG_SIMPCHINESE} "Pillars 还在运行。请在它的菜单里退出，然后重试。"
LangString ASK ${LANG_ENGLISH} "Pillars will be removed. This computer's identity and shares are kept. To delete them too, choose “Leave this network for good” in the Pillars menu first."
LangString ASK ${LANG_SIMPCHINESE} "即将卸载 Pillars。这台电脑的身份和分享设置会保留；想一起删除的话，请先在 Pillars 菜单里选“永久退出这个网络”。"
UninstallText $(ASK)

VIProductVersion "${NUMBERS}.0"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductName" "Pillars"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileDescription" "Pillars Setup"
VIAddVersionKey /LANG=${LANG_ENGLISH} "CompanyName" "Reachieve LLC"
VIAddVersionKey /LANG=${LANG_ENGLISH} "LegalCopyright" "Reachieve LLC"
VIAddVersionKey /LANG=${LANG_ENGLISH} "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=${LANG_ENGLISH} "ProductVersion" "${VERSION}"

; Asks a running Pillars to say goodbye to the network, and waits for it.
!macro CLOSE un
Function ${un}Close
  StrCpy $1 0
  again:
    IfFileExists "$INSTDIR\Pillars.exe" 0 done
    FindWindow $0 "PillarsNotificationIcon"
    StrCmp $0 0 +2
      SendMessage $0 0x0010 0 0 /TIMEOUT=6000
    ClearErrors
    Delete "$INSTDIR\Pillars.exe"
    IfErrors 0 done
    IntOp $1 $1 + 1
    Sleep 300
    IntCmp $1 40 0 again 0
    MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION $(BUSY) /SD IDCANCEL IDRETRY retry
    SetErrorLevel 1
    Abort
  retry:
    StrCpy $1 0
    Goto again
  done:
FunctionEnd
!macroend
!insertmacro CLOSE ""
!insertmacro CLOSE "un."

Section
  SetOutPath "$INSTDIR"
  Call Close
  File "/oname=Pillars.exe" "${PROGRAM}"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortcut "$SMPROGRAMS\Pillars.lnk" "$INSTDIR\Pillars.exe"
  WriteRegStr HKCU "${KEY}" "DisplayName" "Pillars"
  WriteRegStr HKCU "${KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${KEY}" "DisplayIcon" "$INSTDIR\Pillars.exe"
  WriteRegStr HKCU "${KEY}" "Publisher" "Reachieve LLC"
  WriteRegStr HKCU "${KEY}" "URLInfoAbout" "https://pilrs.org/"
  WriteRegStr HKCU "${KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegStr HKCU "${KEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
  WriteRegDWORD HKCU "${KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${KEY}" "NoRepair" 1
  IfSilent +2
    Exec '"$INSTDIR\Pillars.exe"'
SectionEnd

Section "Uninstall"
  Call un.Close
  Delete "$INSTDIR\Uninstall.exe"
  Delete "$SMPROGRAMS\Pillars.lnk"
  RMDir "$INSTDIR"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "Pillars"
  DeleteRegKey HKCU "${KEY}"
SectionEnd
