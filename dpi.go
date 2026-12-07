//go:build windows

package main

import (
	"sync"
	"syscall"
)

const (
	dpiAwarenessContextPerMonitorAware   = ^uintptr(2) // (DPI_AWARENESS_CONTEXT)-3
	dpiAwarenessContextPerMonitorAwareV2 = ^uintptr(3) // (DPI_AWARENESS_CONTEXT)-4
	processPerMonitorDpiAware            = 2           // PROCESS_PER_MONITOR_DPI_AWARE

	hresultAccessDenied = 0x80070005
	errorAccessDenied   = syscall.Errno(5)
)

var (
	modShcore = syscall.NewLazyDLL("shcore.dll")

	procSetProcessDpiAwarenessContext = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procGetWindowDpiAwarenessContext  = modUser32.NewProc("GetWindowDpiAwarenessContext")
	procAreDpiAwarenessContextsEqual  = modUser32.NewProc("AreDpiAwarenessContextsEqual")
	procGetDpiForWindow               = modUser32.NewProc("GetDpiForWindow")
	procSetProcessDPIAware            = modUser32.NewProc("SetProcessDPIAware")
	procSetProcessDpiAwareness        = modShcore.NewProc("SetProcessDpiAwareness")

	dpiInitOnce sync.Once
)

// enableDPIAwareness 在创建任何窗口或菜单前启用 Per-Monitor V2 高 DPI 感知，
// 避免在 150%/200% 等高分屏上右键菜单与弹窗被 DWM 按 96 DPI 模糊拉伸。
func enableDPIAwareness() {
	dpiInitOnce.Do(func() {
		if procSetProcessDpiAwarenessContext.Find() == nil {
			if ret, _, err := procSetProcessDpiAwarenessContext.Call(dpiAwarenessContextPerMonitorAwareV2); ret != 0 || err == errorAccessDenied {
				return
			}
			if ret, _, err := procSetProcessDpiAwarenessContext.Call(dpiAwarenessContextPerMonitorAware); ret != 0 || err == errorAccessDenied {
				return
			}
		}

		if procSetProcessDpiAwareness.Find() == nil {
			ret, _, _ := procSetProcessDpiAwareness.Call(processPerMonitorDpiAware)
			if ret == 0 || uint32(ret) == hresultAccessDenied {
				return
			}
		}

		if procSetProcessDPIAware.Find() == nil {
			procSetProcessDPIAware.Call()
		}
	})
}
