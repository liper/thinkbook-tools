//go:build windows

package app

import (
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"thinkbook-tools/internal/applog"
)

const (
	trayWindowClassName     = "ThinkBookToolsClass"
	settingsWindowClassName = "ThinkBookToolsSettingsWindow"

	ipcReloadMsgName     = "ThinkBookTools_ReloadState"
	ipcNavigateMsgName   = "ThinkBookTools_NavigatePage"
	ipcRevealMsgName     = "ThinkBookTools_RevealSettings"
	ipcForceCloseMsgName = "ThinkBookTools_ForceCloseSettings"

	reloadMaskHardware  uintptr = 1 << 0
	reloadMaskAutoScene uintptr = 1 << 1
	reloadMaskTaskbar   uintptr = 1 << 2
	reloadMaskReminders uintptr = 1 << 3
	reloadMaskLogLevel  uintptr = 1 << 4
	reloadMaskUpdate    uintptr = 1 << 5
	reloadMaskBios      uintptr = 1 << 6
	reloadMaskHPD       uintptr = 1 << 7
	reloadMaskOSD       uintptr = 1 << 8
	reloadMaskFlip      uintptr = 1 << 9
	reloadMaskTargeted  uintptr = reloadMaskBios | reloadMaskHPD | reloadMaskOSD | reloadMaskFlip
	reloadMaskAll       uintptr = reloadMaskHardware | reloadMaskAutoScene | reloadMaskTaskbar | reloadMaskReminders | reloadMaskLogLevel | reloadMaskUpdate | reloadMaskTargeted

	pageIDPower      uintptr = 0
	pageIDScene      uintptr = 1
	pageIDTaskbar    uintptr = 2
	pageIDReminder   uintptr = 3
	pageIDSystem     uintptr = 4
	pageIDBios       uintptr = 5
	pageIDDisplay    uintptr = 6
	pageIDInput      uintptr = 7
	pageIDFileLocker uintptr = 8

	swShow    = 5
	swRestore = 9
	wmClose   = 0x0010
)

var (
	ipcMsgOnce       sync.Once
	ipcReloadMsg     uint32
	ipcNavigateMsg   uint32
	ipcRevealMsg     uint32
	ipcForceCloseMsg uint32

	procIsIconic                 = modUser32.NewProc("IsIconic")
	procAllowSetForegroundWindow = modUser32.NewProc("AllowSetForegroundWindow")
	procGetWindowThreadProcessId = modUser32.NewProc("GetWindowThreadProcessId")
)

func ensureIPCMessages() {
	ipcMsgOnce.Do(func() {
		p1, _ := syscall.UTF16PtrFromString(ipcReloadMsgName)
		r1, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(p1)))
		ipcReloadMsg = uint32(r1)

		p2, _ := syscall.UTF16PtrFromString(ipcNavigateMsgName)
		r2, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(p2)))
		ipcNavigateMsg = uint32(r2)

		p3, _ := syscall.UTF16PtrFromString(ipcRevealMsgName)
		r3, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(p3)))
		ipcRevealMsg = uint32(r3)

		p4, _ := syscall.UTF16PtrFromString(ipcForceCloseMsgName)
		r4, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(p4)))
		ipcForceCloseMsg = uint32(r4)
	})
}

func pageNameToID(page string) uintptr {
	switch strings.ToLower(strings.TrimSpace(page)) {
	case "display", "media", "audio", "color", "dolby":
		return pageIDDisplay
	case "input", "device", "keyboard", "hpd", "osd":
		return pageIDInput
	case "bios", "firmware":
		return pageIDBios
	case "scene", "autoscene":
		return pageIDScene
	case "taskbar", "monitor":
		return pageIDTaskbar
	case "reminder", "reminders":
		return pageIDReminder
	case "system", "about", "settings":
		return pageIDSystem
	case "filelocker", "filelock", "locker":
		return pageIDFileLocker
	default:
		return pageIDPower
	}
}

func pageIDToName(id uintptr) string {
	switch id {
	case pageIDDisplay:
		return "display"
	case pageIDInput:
		return "input"
	case pageIDBios:
		return "bios"
	case pageIDScene:
		return "scene"
	case pageIDTaskbar:
		return "taskbar"
	case pageIDReminder:
		return "reminder"
	case pageIDSystem:
		return "system"
	case pageIDFileLocker:
		return "filelocker"
	default:
		return "power"
	}
}

func findWindowByClass(className string) uintptr {
	cls, err := syscall.UTF16PtrFromString(className)
	if err != nil {
		return 0
	}
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
	return hwnd
}

// notifyTrayReload 通知常驻托盘主进程立即重载指定模块的状态与配置。
func notifyTrayReload(mask uintptr) {
	ensureIPCMessages()
	if ipcReloadMsg == 0 {
		return
	}
	if hwnd := findWindowByClass(trayWindowClassName); hwnd != 0 {
		procPostMessageW.Call(hwnd, uintptr(ipcReloadMsg), mask, 0)
	}
}

func currentSettingsWindowClassName() string {
	if resolveDevUIPath() != "" {
		return settingsWindowClassName + "Dev"
	}
	return settingsWindowClassName
}

// notifySettingsWindowReload 通知已打开的独立设置窗口刷新实时状态（同时兼容正式与开发模式窗口，方便 UAC 提权子进程通知）。
func notifySettingsWindowReload(mask uintptr) {
	ensureIPCMessages()
	if ipcReloadMsg == 0 {
		return
	}
	for _, cls := range []string{settingsWindowClassName, settingsWindowClassName + "Dev"} {
		if hwnd := findWindowByClass(cls); hwnd != 0 {
			procPostMessageW.Call(hwnd, uintptr(ipcReloadMsg), mask, 0)
		}
	}
}

// focusExistingSettingsWindow 若独立设置窗口已存在（包括隐藏保活态），则瞬间唤醒置顶并跳转到目标页。
func focusExistingSettingsWindow(page string) bool {
	ensureIPCMessages()
	hwnd := findWindowByClass(currentSettingsWindowClassName())
	if hwnd == 0 {
		return false
	}
	var pid uint32
	if procGetWindowThreadProcessId.Find() == nil {
		procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	}
	if pid != 0 && procAllowSetForegroundWindow.Find() == nil {
		procAllowSetForegroundWindow.Call(uintptr(pid))
	}
	var pageParam uintptr
	if strings.TrimSpace(page) != "" {
		pageParam = pageNameToID(page) + 1
	}
	if ipcRevealMsg != 0 {
		procPostMessageW.Call(hwnd, uintptr(ipcRevealMsg), pageParam, 0)
		return true
	}
	if ret, _, _ := procIsIconic.Call(hwnd); ret != 0 {
		procShowWindow.Call(hwnd, swRestore)
	} else {
		procShowWindow.Call(hwnd, swShowNormal)
	}
	procSetForegroundWindow.Call(hwnd)
	if page != "" && ipcNavigateMsg != 0 {
		procPostMessageW.Call(hwnd, uintptr(ipcNavigateMsg), pageNameToID(page), 0)
	}
	return true
}

// closeSettingsWindow 通知已存在（含隐藏保活态）的独立设置窗口彻底退出（托盘退出时调用）。
func closeSettingsWindow() {
	ensureIPCMessages()
	for _, cls := range []string{settingsWindowClassName, settingsWindowClassName + "Dev"} {
		if hwnd := findWindowByClass(cls); hwnd != 0 {
			if ipcForceCloseMsg != 0 {
				procPostMessageW.Call(hwnd, uintptr(ipcForceCloseMsg), 0, 0)
			} else {
				procPostMessageW.Call(hwnd, wmClose, 0, 0)
			}
		}
	}
}

// openSettingsWindow 打开（或激活置顶）独立的 WinUI 3 设置窗口。
// 采用按需同 exe 子进程模式：关闭设置窗口即彻底释放 WebView2 内存，不影响托盘常驻稳定性。
func openSettingsWindow(page string) {
	if focusExistingSettingsWindow(page) {
		return
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		applog.Warnf("ui", "resolve executable failed: %v", err)
		return
	}
	args := []string{"ui"}
	if p := strings.TrimSpace(page); p != "" {
		args = append(args, p)
	}
	// 注意：本程序以 -H=windowsgui 构建，不能设置 SysProcAttr.HideWindow=true，
	// 否则 Windows 会将子进程首次 ShowWindow(SW_SHOWNORMAL) 强制替换为 SW_HIDE，导致首次点击不显示窗口。
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		applog.Warnf("ui", "launch settings window failed: %v", err)
		return
	}
	if cmd.Process != nil {
		if procAllowSetForegroundWindow.Find() == nil {
			procAllowSetForegroundWindow.Call(uintptr(cmd.Process.Pid))
		}
		_ = cmd.Process.Release()
	}
}
