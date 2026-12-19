; Owl Windows Installer (NSIS MUI2)
; Supports English & Simplified Chinese, per-user install (no UAC admin needed),
; WebView2 Runtime detection, Start Menu & optional Desktop shortcuts, and clean Uninstall.

Unicode True

!include "MUI2.nsh"
!include "FileFunc.nsh"
!include "LogicLib.nsh"

!ifndef APP_NAME
  !define APP_NAME "Owl"
!endif
!ifndef APP_VERSION
  !define APP_VERSION "0.1.0"
!endif
!ifndef APP_PUBLISHER
  !define APP_PUBLISHER "Owl Open Source"
!endif
!ifndef APP_EXE
  !define APP_EXE "Owl.exe"
!endif
!ifndef SRC_EXE
  !define SRC_EXE "..\..\bin\owl-windows-amd64.exe"
!endif
!ifndef ICON_FILE
  !define ICON_FILE "owl.ico"
!endif
!ifndef OUT_FILE
  !define OUT_FILE "..\..\dist\Owl-0.1.0-windows-amd64-setup.exe"
!endif

!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APP_NAME}"
!define WEBVIEW2_CLIENT_GUID "{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

Name "${APP_NAME} ${APP_VERSION}"
OutFile "${OUT_FILE}"
InstallDir "$LOCALAPPDATA\${APP_NAME}"
InstallDirRegKey HKCU "${UNINST_KEY}" "InstallLocation"
RequestExecutionLevel user
SetCompressor /SOLID lzma

!define MUI_ABORTWARNING
!define MUI_ICON "${ICON_FILE}"
!define MUI_UNICON "${ICON_FILE}"
!define MUI_FINISHPAGE_RUN "$INSTDIR\${APP_EXE}"
!define MUI_FINISHPAGE_RUN_TEXT "$(LaunchAppText)"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_LICENSE "..\..\LICENSE"
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH

!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES

!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"

LangString LaunchAppText ${LANG_ENGLISH} "Launch ${APP_NAME} now"
LangString LaunchAppText ${LANG_SIMPCHINESE} "立即启动 ${APP_NAME}"
LangString SecCoreName ${LANG_ENGLISH} "${APP_NAME} Core Application (Required)"
LangString SecCoreName ${LANG_SIMPCHINESE} "${APP_NAME} 主程序（必选）"
LangString SecDesktopName ${LANG_ENGLISH} "Create Desktop Shortcut"
LangString SecDesktopName ${LANG_SIMPCHINESE} "创建桌面快捷方式"
LangString WebView2Warn ${LANG_ENGLISH} "Microsoft Edge WebView2 Runtime was not detected. ${APP_NAME} requires WebView2 on Windows. Open the official download page now?"
LangString WebView2Warn ${LANG_SIMPCHINESE} "未检测到 Microsoft Edge WebView2 运行时（${APP_NAME} 桌面窗口依赖）。是否现在打开微软官方下载页？"

Section "$(SecCoreName)" SecCore
  SectionIn RO
  SetOutPath "$INSTDIR"
  File "/oname=${APP_EXE}" "${SRC_EXE}"
  File "/oname=owl.ico" "${ICON_FILE}"

  WriteUninstaller "$INSTDIR\Uninstall.exe"

  ; Start Menu shortcuts
  CreateDirectory "$SMPROGRAMS\${APP_NAME}"
  CreateShortCut "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\owl.ico" 0
  CreateShortCut "$SMPROGRAMS\${APP_NAME}\Uninstall ${APP_NAME}.lnk" "$INSTDIR\Uninstall.exe" "" "$INSTDIR\owl.ico" 0

  ; Add/Remove Programs registration (HKCU per-user)
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayName" "${APP_NAME}"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayVersion" "${APP_VERSION}"
  WriteRegStr HKCU "${UNINST_KEY}" "Publisher" "${APP_PUBLISHER}"
  WriteRegStr HKCU "${UNINST_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINST_KEY}" "DisplayIcon" "$INSTDIR\owl.ico"
  WriteRegStr HKCU "${UNINST_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINST_KEY}" "NoRepair" 1

  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  IntFmt $0 "0x%08X" $0
  WriteRegDWORD HKCU "${UNINST_KEY}" "EstimatedSize" "$0"

  ; Detect Microsoft Edge WebView2 Runtime (64-bit / 32-bit / per-user keys)
  ReadRegStr $R0 HKLM "SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\${WEBVIEW2_CLIENT_GUID}" "pv"
  ${If} $R0 == ""
    ReadRegStr $R0 HKLM "SOFTWARE\Microsoft\EdgeUpdate\Clients\${WEBVIEW2_CLIENT_GUID}" "pv"
  ${EndIf}
  ${If} $R0 == ""
    ReadRegStr $R0 HKCU "Software\Microsoft\EdgeUpdate\Clients\${WEBVIEW2_CLIENT_GUID}" "pv"
  ${EndIf}
  ${If} $R0 == ""
    MessageBox MB_YESNO|MB_ICONINFORMATION "$(WebView2Warn)" IDYES open_wv2 IDNO done_wv2
    open_wv2:
      ExecShell "open" "https://developer.microsoft.com/en-us/microsoft-edge/webview2/"
    done_wv2:
  ${EndIf}
SectionEnd

Section "$(SecDesktopName)" SecDesktop
  CreateShortCut "$DESKTOP\${APP_NAME}.lnk" "$INSTDIR\${APP_EXE}" "" "$INSTDIR\owl.ico" 0
SectionEnd

Section "Uninstall"
  Delete "$DESKTOP\${APP_NAME}.lnk"
  Delete "$SMPROGRAMS\${APP_NAME}\${APP_NAME}.lnk"
  Delete "$SMPROGRAMS\${APP_NAME}\Uninstall ${APP_NAME}.lnk"
  RMDir "$SMPROGRAMS\${APP_NAME}"

  Delete "$INSTDIR\${APP_EXE}"
  Delete "$INSTDIR\owl.ico"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"

  DeleteRegKey HKCU "${UNINST_KEY}"
SectionEnd
