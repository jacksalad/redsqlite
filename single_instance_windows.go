//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	procFindWindowW              = user32.NewProc("FindWindowW")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procAllowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")
)

// allowFirstInstanceForeground 在把启动参数交给已有实例之前，授权它把自己的窗口提到前台。
//
// Windows 只允许前台进程（或被它授权的进程）调用 SetForegroundWindow。双击 .db 文件时，
// 新进程由资源管理器拉起、持有前台权限，已在运行的实例却是后台进程——不授权的话它
// 只能让任务栏按钮闪烁，用户看到的就是"双击没反应"。本进程此刻还有前台权限，
// 趁交参数之前（application.New 内部交完就退出）先放行。
//
// 窗口类名/窗口名是 Wails 单实例的内部约定（wails-app-<UniqueID>-sic / -siw）；
// 找不到窗口（没有实例在运行，或将来 Wails 改了命名）就什么都不做，不影响参数传递。
func allowFirstInstanceForeground(uniqueID string) {
	class, err := windows.UTF16PtrFromString("wails-app-" + uniqueID + "-sic")
	if err != nil {
		return
	}
	name, err := windows.UTF16PtrFromString("wails-app-" + uniqueID + "-siw")
	if err != nil {
		return
	}
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(name)))
	if hwnd == 0 {
		return
	}
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return
	}
	procAllowSetForegroundWindow.Call(uintptr(pid))
}
