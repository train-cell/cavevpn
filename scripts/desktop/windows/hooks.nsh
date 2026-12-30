; What the installer does besides copying the window: the service, its guard and
; the driver. cavevpn-setup does that work, so an update, a failure and a removal
; behave the same with and without a window.
;
; scripts/desktop/windows/installer.sh puts the programs into SERVICE before
; Tauri builds the installer from its own template and this file.

!define SERVICE "${TAURIDIR}\..\..\..\target\windows-service"
; Only administrators can change this folder, and the service runs from no other.
!define CAVE_HOME "$PROGRAMFILES64\Cave VPN"
; Who may change it: programAccess in internal/platform/windows/protected.go.
!define CAVE_ACCESS "O:BAG:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)"

!define MUI_CUSTOMFUNCTION_GUIINIT ProposeAnUpdate
!define MUI_UNCONFIRMPAGE_TEXT_TOP "$(whatGoes)"

Var SetupCode
Var SetupSaid

; Tauri puts this between its pages, where strings and functions may stand.
; 1033 is English and 1032 is Greek.
!macro NSIS_HOOK_PREFINISHPAGE
  LangString onlyThere 1033 "Cave VPN is installed only in ${CAVE_HOME}, because nobody but an administrator can change programs there."
  LangString onlyThere 1032 "Το Cave VPN εγκαθίσταται μόνο στο ${CAVE_HOME}, γιατί εκεί μόνο ένας διαχειριστής μπορεί να αλλάξει προγράμματα."
  LangString noService 1033 "The service could not be installed, so nothing was changed."
  LangString noService 1032 "Η υπηρεσία δεν εγκαταστάθηκε, οπότε δεν άλλαξε τίποτα."
  LangString nobodyYet 1033 "Cave VPN is installed, but one step is left before you can use it."
  LangString nobodyYet 1032 "Το Cave VPN εγκαταστάθηκε, αλλά μένει ένα βήμα πριν το χρησιμοποιήσεις."
  LangString noDriver 1033 "Cave VPN is installed, but the WireGuard driver is missing, so it cannot connect yet.$\n$\nOnly the WireGuard project can sign the driver. Get wireguard.dll for amd64 from https://download.wireguard.com/wireguard-nt/, put it beside this installer and run the installer again."
  LangString noDriver 1032 "Το Cave VPN εγκαταστάθηκε, αλλά λείπει ο οδηγός του WireGuard και δεν μπορεί να συνδεθεί ακόμα.$\n$\nΤον οδηγό μπορεί να τον υπογράψει μόνο το έργο WireGuard. Πάρε το wireguard.dll για amd64 από το https://download.wireguard.com/wireguard-nt/, βάλ' το δίπλα σε αυτό το πρόγραμμα εγκατάστασης και τρέξε το ξανά."
  LangString whatGoes 1033 "This removes the window, the service and its block. A connection ends, and this computer uses its ordinary network again. Profiles and keys stay unless you choose otherwise."
  LangString whatGoes 1032 "Αφαιρούνται το παράθυρο, η υπηρεσία και το μπλοκάρισμα. Αν υπάρχει σύνδεση, κλείνει, και ο υπολογιστής χρησιμοποιεί ξανά το κανονικό του δίκτυο. Τα προφίλ και τα κλειδιά μένουν, εκτός αν διαλέξεις αλλιώς."
  LangString stillThere 1033 "The service could not be removed, so nothing else was removed either. Restart the computer and try again."
  LangString stillThere 1032 "Η υπηρεσία δεν αφαιρέθηκε, οπότε δεν αφαιρέθηκε ούτε κάτι άλλο. Κάνε επανεκκίνηση και δοκίμασε ξανά."

  ; The page about an older version proposes to uninstall it first. That would
  ; open the network of somebody who is connected, so an update comes first.
  Function ProposeAnUpdate
    ReadRegStr $ExistingVersion SHCTX "${UNINSTKEY}" "DisplayVersion"
    ${If} $ExistingVersion != ""
      nsis_tauri_utils::SemverCompare "${VERSION}" $ExistingVersion
      Pop $VersionCompareResult
      ${IfThen} $VersionCompareResult = 1 ${|} StrCpy $ReinstallPageCheck 2 ${|}
    ${EndIf}
  FunctionEnd

  ; The page for the folder takes no other one.
  Function .onVerifyInstDir
    ${IfThen} $INSTDIR != "${CAVE_HOME}" ${|} Abort ${|}
  FunctionEnd
!macroend

!macro StopWith text
  !insertmacro WriteErrorToConsole "${text}$\n"
  MessageBox MB_ICONSTOP "${text}" /SD IDOK
  SetErrorLevel 1
  Abort
!macroend

!macro RunSetup program what
  nsExec::ExecToStack '"${program}" ${what}'
  Pop $SetupCode
  Pop $SetupSaid
  DetailPrint "cavevpn-setup ${what}: $SetupCode $SetupSaid"
!macroend

; A folder that NSIS makes in Program Files can belong to the person who
; installs, and then every program of that person could exchange the service. So
; it gets its rights in the moment in which it is made, before anything is in
; it. Tauri has already made one here: it is empty after a first start and goes
; away. One with programs in it stays, and cavevpn-setup looks at its rights.
!macro MakeHome
  SetOutPath "$PLUGINSDIR" ; the folder in which a program stands cannot go away
  RMDir "${CAVE_HOME}"
  StrCpy $0 "${CAVE_ACCESS}"
  StrCpy $3 "${CAVE_HOME}"
  System::Call 'advapi32::ConvertStringSecurityDescriptorToSecurityDescriptorW(w r0, i 1, *p .r1, p 0) i .r4'
  ${If} $4 <> 0
    System::Call '*(&l4, p r1, i 0) p .r2'
    System::Call 'kernel32::CreateDirectoryW(w r3, p r2) i .r4'
    System::Free $2
    System::Call 'kernel32::LocalFree(p r1)'
  ${EndIf}
  ${IfNot} ${FileExists} "${CAVE_HOME}\*.*"
    !insertmacro StopWith "$(noService)"
  ${EndIf}
!macroend

!macro NSIS_HOOK_PREINSTALL
  ${If} $INSTDIR != "${CAVE_HOME}" ; /D= on the command line
    !insertmacro StopWith "$(onlyThere)"
  ${EndIf}
  !insertmacro CheckIfAppIsRunning "$INSTDIR\${MAINBINARYNAME}.exe" "${PRODUCTNAME}"

  ; The service first. If that fails there is no window without a service, and
  ; cavevpn-setup has put the version before back.
  !insertmacro MakeHome
  SetOutPath "${CAVE_HOME}\new"
  File "${SERVICE}\cavevpn-agent.exe"
  File "${SERVICE}\cavevpn.exe"
  File "${SERVICE}\cavevpn-setup.exe"
  File /nonfatal "${SERVICE}\unbound.exe"
  File /nonfatal "${SERVICE}\wireguard.dll"
  ; The service checks the signature of its maker before it loads this file.
  ${If} ${FileExists} "$EXEDIR\wireguard.dll"
    CopyFiles /SILENT "$EXEDIR\wireguard.dll" "${CAVE_HOME}\new\wireguard.dll"
  ${EndIf}
  !insertmacro RunSetup "${CAVE_HOME}\new\cavevpn-setup.exe" install
  SetOutPath "$PLUGINSDIR"
  RMDir /r "${CAVE_HOME}\new"
  ${If} $SetupCode != 0
    RMDir "${CAVE_HOME}"
    !insertmacro StopWith "$(noService)$\n$\n$SetupSaid"
  ${EndIf}
  SetOutPath $INSTDIR
!macroend

!macro NSIS_HOOK_POSTINSTALL
  StrCpy $0 $SetupSaid 4
  ${If} $0 != "done"
    MessageBox MB_ICONINFORMATION "$(nobodyYet)$\n$\n$SetupSaid" /SD IDOK
  ${ElseIfNot} ${FileExists} "$INSTDIR\wireguard.dll"
    MessageBox MB_ICONINFORMATION "$(noDriver)" /SD IDOK
  ${EndIf}
!macroend

!macro NSIS_HOOK_PREUNINSTALL
  !insertmacro CheckIfAppIsRunning "$INSTDIR\${MAINBINARYNAME}.exe" "${PRODUCTNAME}"
  ${If} ${FileExists} "$INSTDIR\cavevpn-setup.exe"
    !insertmacro RunSetup "$INSTDIR\cavevpn-setup.exe" uninstall
    ${If} $SetupCode != 0
      !insertmacro StopWith "$(stillThere)$\n$\n$SetupSaid"
    ${EndIf}
    ; A program cannot remove itself while it runs, nor the driver that it had
    ; loaded to take away the tunnel.
    Delete "$INSTDIR\cavevpn-setup.exe.old"
    Delete "$INSTDIR\wireguard.dll.old"
  ${EndIf}
!macroend

!macro NSIS_HOOK_POSTUNINSTALL
  ; Only if the person ticked it. The keys of the exits are in there.
  ${If} $DeleteAppDataCheckboxState = 1
  ${AndIf} $UpdateMode <> 1
    SetShellVarContext all
    RMDir /r "$APPDATA\Cave VPN"
  ${EndIf}
!macroend
