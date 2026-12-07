Unicode true

####
## Please note: Template replacements don't work in this file. They are provided with default defines like
## mentioned underneath.
## If the keyword is not defined, "wails_tools.nsh" will populate them.
## If they are defined here, "wails_tools.nsh" will not touch them. This allows you to use this project.nsi manually
## from outside of Wails for debugging and development of the installer.
## 
## For development first make a wails nsis build to populate the "wails_tools.nsh":
## > wails build --target windows/amd64 --nsis
## Then you can call makensis on this file with specifying the path to your binary:
## For a AMD64 only installer:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\bin\app.exe
## For a ARM64 only installer:
## > makensis -DARG_WAILS_ARM64_BINARY=..\..\bin\app.exe
## For a installer with both architectures:
## > makensis -DARG_WAILS_AMD64_BINARY=..\..\bin\app-amd64.exe -DARG_WAILS_ARM64_BINARY=..\..\bin\app-arm64.exe
####
## The following information is taken from the wails_tools.nsh file, but they can be overwritten here.
####
## !define INFO_PROJECTNAME    "my-project" # Default "RedSQLite"
## !define INFO_COMPANYNAME    "My Company" # Default "My Company"
## !define INFO_PRODUCTNAME    "My Product Name" # Default "My Product"
## !define INFO_PRODUCTVERSION "1.2.0"     # Default "0.1.0"
## !define INFO_COPYRIGHT      "(c) Now, My Company" # Default "© 2026, My Company"
###
## !define PRODUCT_EXECUTABLE  "Application.exe"      # Default "${INFO_PROJECTNAME}.exe"
## !define UNINST_KEY_NAME     "UninstKeyInRegistry"  # Default "${INFO_COMPANYNAME}${INFO_PRODUCTNAME}"
####
## !define REQUEST_EXECUTION_LEVEL "admin"            # Default "admin"  see also https://nsis.sourceforge.io/Docs/Chapter4.html
## !define WAILS_INSTALL_SCOPE     "user"             # Default "machine" - set to "user" for per-user install ($LOCALAPPDATA) without UAC prompt
####
## Include the wails tools
####
# 产品元数据在此显式定义，优先于 wails_tools.nsh 的模板默认值（"My Product"/"My Company"）。
# 改版本号时与 Taskfile.yml 的 APP_VERSION、build/windows/info.json 保持一致。
!define INFO_COMPANYNAME    "RedJACK"
!define INFO_PRODUCTNAME    "RedSQLite"
!define INFO_PRODUCTVERSION "1.2.0"
!define INFO_COPYRIGHT      "© 2026 RedJACK"

# wails_tools.nsh 里的提示文案默认是英文，这里换成中文（宏内是 !ifndef，先定义的生效）
!define WAILS_WIN10_REQUIRED "本产品仅支持 Windows 10（Server 2016）及更高版本。"
!define WAILS_ARCHITECTURE_NOT_SUPPORTED "本产品无法安装在当前的 Windows 架构上。支持：${ARCH}"
!define WAILS_INSTALL_WEBVIEW_DETAILPRINT "正在安装：WebView2 运行时"

!include "wails_tools.nsh"

# The version information for this two must consist of 4 parts
VIProductVersion "${INFO_PRODUCTVERSION}.0"
VIFileVersion    "${INFO_PRODUCTVERSION}.0"

VIAddVersionKey "CompanyName"     "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Installer"
VIAddVersionKey "ProductVersion"  "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion"     "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright"  "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName"     "${INFO_PRODUCTNAME}"

# Enable HiDPI support. https://nsis.sourceforge.io/Reference/ManifestDPIAware
ManifestDPIAware true

!include "MUI.nsh"

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
# !define MUI_WELCOMEFINISHPAGE_BITMAP "resources\leftimage.bmp" #Include this to add a bitmap on the left side of the Welcome Page. Must be a size of 164x314
!define MUI_FINISHPAGE_NOAUTOCLOSE # Wait on the INSTFILES page so the user can take a look into the details of the installation steps
!define MUI_ABORTWARNING # This will warn the user if they exit from the installer.

!insertmacro MUI_PAGE_WELCOME # Welcome to the installer page.
# !insertmacro MUI_PAGE_LICENSE "resources\eula.txt" # Adds a EULA page to the installer
!insertmacro MUI_PAGE_DIRECTORY # In which folder install page.
!insertmacro MUI_PAGE_INSTFILES # Installing page.
!insertmacro MUI_PAGE_FINISH # Finished installation page.

!insertmacro MUI_UNPAGE_INSTFILES # Uninstalling page

# 按系统显示语言自动选择；都不匹配时用第一种。产品界面本身是中文，所以中文排在前面。
!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"

# .db / .sqlite / .sqlite3 / .db3 文件关联：注册一个 ProgID 并加进"打开方式"列表。
# 只写 OpenWithProgIds，不改这些扩展名的默认打开方式（不抢别的软件已经设好的默认程序）；
# 用户在"打开方式"里选一次"始终使用"即可设为默认。卸载时只清自己写的内容。
!define RS_FILECLASS "RedSQLite.Database"

!macro rs.associateExt EXT
    WriteRegStr SHELL_CONTEXT "Software\Classes\.${EXT}\OpenWithProgIds" "${RS_FILECLASS}" ""
!macroend

!macro rs.unassociateExt EXT
    DeleteRegValue SHELL_CONTEXT "Software\Classes\.${EXT}\OpenWithProgIds" "${RS_FILECLASS}"
    # 这个键只为我们而建：没有别的"打开方式"项了就一并删掉
    DeleteRegKey /ifempty SHELL_CONTEXT "Software\Classes\.${EXT}\OpenWithProgIds"
!macroend

!macro rs.registerFileClass
    WriteRegStr SHELL_CONTEXT "Software\Classes\${RS_FILECLASS}" "" "SQLite 数据库"
    WriteRegStr SHELL_CONTEXT "Software\Classes\${RS_FILECLASS}" "FriendlyAppName" "${INFO_PRODUCTNAME}"
    WriteRegStr SHELL_CONTEXT "Software\Classes\${RS_FILECLASS}\DefaultIcon" "" "$INSTDIR\${PRODUCT_EXECUTABLE},0"
    WriteRegStr SHELL_CONTEXT "Software\Classes\${RS_FILECLASS}\shell" "" "open"
    WriteRegStr SHELL_CONTEXT "Software\Classes\${RS_FILECLASS}\shell\open" "" "用 ${INFO_PRODUCTNAME} 打开"
    WriteRegStr SHELL_CONTEXT "Software\Classes\${RS_FILECLASS}\shell\open\command" "" `$\"$INSTDIR\${PRODUCT_EXECUTABLE}$\" $\"%1$\"`
    !insertmacro rs.associateExt "db"
    !insertmacro rs.associateExt "sqlite"
    !insertmacro rs.associateExt "sqlite3"
    !insertmacro rs.associateExt "db3"
    # 让资源管理器立刻刷新"打开方式"列表与图标（SHCNE_ASSOCCHANGED）
    System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, i 0, i 0)'
!macroend

!macro rs.unregisterFileClass
    !insertmacro rs.unassociateExt "db"
    !insertmacro rs.unassociateExt "sqlite"
    !insertmacro rs.unassociateExt "sqlite3"
    !insertmacro rs.unassociateExt "db3"
    DeleteRegKey SHELL_CONTEXT "Software\Classes\${RS_FILECLASS}"
    System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, i 0, i 0)'
!macroend

## The following two statements can be used to sign the installer and the uninstaller. The path to the binaries are provided in %1
#!uninstfinalize 'signtool --file "%1"'
#!finalize 'signtool --file "%1"'

Name "${INFO_PRODUCTNAME}"
OutFile "..\..\..\bin\${INFO_PROJECTNAME}-${ARCH}-installer.exe" # Name of the installer's file.
!if "${WAILS_INSTALL_SCOPE}" == "user"
    InstallDir "$LOCALAPPDATA\Programs\${INFO_PRODUCTNAME}"
!else
    InstallDir "$PROGRAMFILES64\${INFO_PRODUCTNAME}"
!endif
ShowInstDetails show # This will always show the installation details.

Function .onInit
   !insertmacro wails.checkArchitecture
FunctionEnd

Section
    !insertmacro wails.setShellContext

    !insertmacro wails.webview2runtime

    SetOutPath $INSTDIR
    
    !insertmacro wails.files

    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"
    CreateShortCut "$DESKTOP\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"

    !insertmacro wails.associateFiles
    !insertmacro wails.associateCustomProtocols

    !insertmacro rs.registerFileClass
    
    !insertmacro wails.writeUninstaller
SectionEnd

Section "uninstall" 
    !insertmacro wails.setShellContext

    RMDir /r "$AppData\${PRODUCT_EXECUTABLE}" # Remove the WebView2 DataPath

    RMDir /r $INSTDIR

    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    Delete "$DESKTOP\${INFO_PRODUCTNAME}.lnk"

    !insertmacro wails.unassociateFiles
    !insertmacro wails.unassociateCustomProtocols

    !insertmacro rs.unregisterFileClass

    !insertmacro wails.deleteUninstaller
SectionEnd
