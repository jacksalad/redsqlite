//go:build !windows

package main

// allowFirstInstanceForeground 是 Windows 专用的前台授权（见 single_instance_windows.go）；
// 其他平台的窗口管理器没有这个限制，这里什么都不做。
func allowFirstInstanceForeground(string) {}
