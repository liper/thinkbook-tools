//go:build windows

// Package filelock 通过 Windows Restart Manager 查询占用指定文件的进程，
// 并提供「先优雅关闭、超时强杀」的进程结束能力。
package filelock

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	modRstrtmgr = syscall.NewLazyDLL("rstrtmgr.dll")
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modUser32   = syscall.NewLazyDLL("user32.dll")

	procRmStartSession      = modRstrtmgr.NewProc("RmStartSession")
	procRmRegisterResources = modRstrtmgr.NewProc("RmRegisterResources")
	procRmGetList           = modRstrtmgr.NewProc("RmGetList")
	procRmEndSession        = modRstrtmgr.NewProc("RmEndSession")

	procOpenProcess               = modKernel32.NewProc("OpenProcess")
	procCloseHandle               = modKernel32.NewProc("CloseHandle")
	procQueryFullProcessImageName = modKernel32.NewProc("QueryFullProcessImageNameW")
	procTerminateProcess          = modKernel32.NewProc("TerminateProcess")
	procWaitForSingleObject       = modKernel32.NewProc("WaitForSingleObject")

	procEnumWindows          = modUser32.NewProc("EnumWindows")
	procGetWindowThreadPid   = modUser32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible      = modUser32.NewProc("IsWindowVisible")
	procGetWindowTextW       = modUser32.NewProc("GetWindowTextW")
	procPostMessageW         = modUser32.NewProc("PostMessageW")
)

const (
	errorMoreData = 234

	processTerminate               = 0x0001
	processQueryLimitedInformation = 0x1000
	synchronize                    = 0x00100000

	wmClose = 0x0010

	rmAppService  = 3
	rmAppCritical = 1000
)

// rmUniqueProcess 对应 RM_UNIQUE_PROCESS（FILETIME 按两个 DWORD 对齐，整体 12 字节）。
type rmUniqueProcess struct {
	ProcessID     uint32
	StartTimeLow  uint32
	StartTimeHigh uint32
}

type rmProcessInfo struct {
	Process          rmUniqueProcess
	AppName          [256]uint16
	ServiceShortName [64]uint16
	ApplicationType  uint32
	AppStatus        uint32
	TSSessionID      uint32
	Restartable      int32
}

// Locker 描述一个占用文件的进程。
type Locker struct {
	PID         uint32 `json:"pid"`
	AppName     string `json:"appName"`
	ImagePath   string `json:"imagePath"`
	WindowTitle string `json:"windowTitle"`
	ServiceName string `json:"serviceName"`
	IsService   bool   `json:"isService"`
	Restartable bool   `json:"restartable"`
	Critical    bool   `json:"critical"`
}

// 系统关键进程与自身进程禁止结束。
var protectedImages = map[string]bool{
	"system":          true,
	"registry":        true,
	"smss.exe":        true,
	"csrss.exe":       true,
	"wininit.exe":     true,
	"winlogon.exe":    true,
	"services.exe":    true,
	"lsass.exe":       true,
	"dwm.exe":         true,
	"fontdrvhost.exe": true,
	"svchost.exe":     true,
}

// FindLockers 返回当前打开（占用）指定文件的进程列表；文件不存在时返回错误。
func FindLockers(path string) ([]Locker, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(abs); err != nil {
		return nil, fmt.Errorf("文件不存在或无法访问：%s", abs)
	} else if st.IsDir() {
		return nil, fmt.Errorf("暂不支持文件夹，请拖入文件：%s", abs)
	}

	var session uint32
	var key [33]uint16
	if r, _, _ := procRmStartSession.Call(
		uintptr(unsafe.Pointer(&session)), 0, uintptr(unsafe.Pointer(&key[0])),
	); r != 0 {
		return nil, fmt.Errorf("RmStartSession 失败 (code=%d)", r)
	}
	defer procRmEndSession.Call(uintptr(session))

	filePtr, err := syscall.UTF16PtrFromString(abs)
	if err != nil {
		return nil, err
	}
	if r, _, _ := procRmRegisterResources.Call(
		uintptr(session), 1, uintptr(unsafe.Pointer(&filePtr)),
		0, 0, 0, 0,
	); r != 0 {
		return nil, fmt.Errorf("RmRegisterResources 失败 (code=%d)", r)
	}

	var needed, count, reboot uint32
	r, _, _ := procRmGetList.Call(
		uintptr(session), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&count)), 0,
		uintptr(unsafe.Pointer(&reboot)),
	)
	var infos []rmProcessInfo
	if r == errorMoreData && needed > 0 {
		infos = make([]rmProcessInfo, needed)
		count = needed
		r, _, _ = procRmGetList.Call(
			uintptr(session), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&count)),
			uintptr(unsafe.Pointer(&infos[0])), uintptr(unsafe.Pointer(&reboot)),
		)
	}
	if r != 0 {
		return nil, fmt.Errorf("RmGetList 失败 (code=%d)", r)
	}

	self := uint32(os.Getpid())
	out := make([]Locker, 0, count)
	for i := uint32(0); i < count; i++ {
		info := &infos[i]
		pid := info.Process.ProcessID
		l := Locker{
			PID:         pid,
			AppName:     syscall.UTF16ToString(info.AppName[:]),
			ServiceName: syscall.UTF16ToString(info.ServiceShortName[:]),
			IsService:   info.ApplicationType == rmAppService,
			Restartable: info.Restartable != 0,
		}
		l.ImagePath = processImagePath(pid)
		base := strings.ToLower(filepath.Base(l.ImagePath))
		l.Critical = pid == self || info.ApplicationType == rmAppCritical || protectedImages[base]
		l.WindowTitle = firstWindowTitle(pid)
		if l.AppName == "" {
			l.AppName = base
		}
		out = append(out, l)
	}
	return out, nil
}

func processImagePath(pid uint32) string {
	h, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return ""
	}
	defer procCloseHandle.Call(h)
	buf := make([]uint16, 32768)
	size := uint32(len(buf))
	if ret, _, _ := procQueryFullProcessImageName.Call(
		h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)),
	); ret != 0 && size > 0 {
		return syscall.UTF16ToString(buf[:size])
	}
	return ""
}

func firstWindowTitle(pid uint32) string {
	var found string
	cb := syscall.NewCallback(func(hwnd uintptr, l uintptr) uintptr {
		var wpid uint32
		procGetWindowThreadPid.Call(hwnd, uintptr(unsafe.Pointer(&wpid)))
		if wpid != pid {
			return 1
		}
		if vis, _, _ := procIsWindowVisible.Call(hwnd); vis == 0 {
			return 1
		}
		buf := make([]uint16, 512)
		if n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); n > 0 {
			found = syscall.UTF16ToString(buf[:n])
			return 0
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)
	return found
}

// Terminate 先向目标进程的可见顶层窗口发送 WM_CLOSE 请求正常退出，
// grace 时间内未退出再强制结束。禁止结束自身进程。
func Terminate(pid uint32, grace time.Duration) error {
	if pid == uint32(os.Getpid()) {
		return fmt.Errorf("不能结束自身进程")
	}
	h, _, _ := procOpenProcess.Call(processTerminate|processQueryLimitedInformation|synchronize, 0, uintptr(pid))
	if h == 0 {
		return fmt.Errorf("无法打开进程 %d（权限不足或已退出）", pid)
	}
	defer procCloseHandle.Call(h)

	cb := syscall.NewCallback(func(hwnd uintptr, l uintptr) uintptr {
		var wpid uint32
		procGetWindowThreadPid.Call(hwnd, uintptr(unsafe.Pointer(&wpid)))
		if wpid == pid {
			if vis, _, _ := procIsWindowVisible.Call(hwnd); vis != 0 {
				procPostMessageW.Call(hwnd, wmClose, 0, 0)
			}
		}
		return 1
	})
	procEnumWindows.Call(cb, 0)

	deadline := time.Now().Add(grace)
	for time.Now().Before(deadline) {
		if r, _, _ := procWaitForSingleObject.Call(h, 100); r == 0 {
			return nil
		}
	}
	if ret, _, _ := procTerminateProcess.Call(h, 1); ret == 0 {
		return fmt.Errorf("强制结束进程 %d 失败", pid)
	}
	procWaitForSingleObject.Call(h, 1000)
	return nil
}