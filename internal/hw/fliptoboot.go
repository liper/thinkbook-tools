//go:build windows

package hw

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	flipToBootVarName = "FBSWIF"
	flipToBootGUID    = "{d743491e-f484-4952-a87d-8d5dd189b70c}"

	uefiAttrDefault = 0x00000007 // NON_VOLATILE | BOOTSERVICE_ACCESS | RUNTIME_ACCESS

	tokenAdjustPrivileges = 0x0020
	tokenQuery            = 0x0008
	sePrivilegeEnabled    = 0x00000002

	errorPrivilegeNotHeld = 1314
	errorNotAllAssigned   = 1300
	swShowNormal          = 1
)

var (
	ErrNeedAdminPrivilege = errors.New("需要管理员权限以访问 UEFI 固件变量")

	procGetCurrentProcess     = modKernel32.NewProc("GetCurrentProcess")
	procGetFirmwareEnvVarExW  = modKernel32.NewProc("GetFirmwareEnvironmentVariableExW")
	procSetFirmwareEnvVarExW  = modKernel32.NewProc("SetFirmwareEnvironmentVariableExW")
	procOpenProcessToken      = modAdvapi32.NewProc("OpenProcessToken")
	procLookupPrivilegeValueW = modAdvapi32.NewProc("LookupPrivilegeValueW")
	procAdjustTokenPrivileges = modAdvapi32.NewProc("AdjustTokenPrivileges")
	procShellExecuteW         = modShell32.NewProc("ShellExecuteW")
)

type luid struct {
	LowPart  uint32
	HighPart int32
}

type luidAndAttributes struct {
	Luid       luid
	Attributes uint32
}

type tokenPrivileges struct {
	PrivilegeCount uint32
	Privileges     [1]luidAndAttributes
}

type FlipToBootInfo struct {
	Enabled    bool
	Attributes uint32
	RawBytes   []byte
}

func enableSystemEnvironmentPrivilege() error {
	hProc, _, _ := procGetCurrentProcess.Call()
	var hToken uintptr
	ret, _, err := procOpenProcessToken.Call(
		hProc,
		tokenAdjustPrivileges|tokenQuery,
		uintptr(unsafe.Pointer(&hToken)),
	)
	if ret == 0 {
		return fmt.Errorf("打开进程令牌失败: %w", err)
	}
	defer syscall.CloseHandle(syscall.Handle(hToken))

	privName, _ := syscall.UTF16PtrFromString("SeSystemEnvironmentPrivilege")
	var id luid
	ret, _, err = procLookupPrivilegeValueW.Call(0, uintptr(unsafe.Pointer(privName)), uintptr(unsafe.Pointer(&id)))
	if ret == 0 {
		return fmt.Errorf("查询 SeSystemEnvironmentPrivilege 失败: %w", err)
	}

	tp := tokenPrivileges{
		PrivilegeCount: 1,
		Privileges: [1]luidAndAttributes{
			{Luid: id, Attributes: sePrivilegeEnabled},
		},
	}
	ret, _, err = procAdjustTokenPrivileges.Call(
		hToken,
		0,
		uintptr(unsafe.Pointer(&tp)),
		uintptr(unsafe.Sizeof(tp)),
		0,
		0,
	)
	if ret == 0 {
		return fmt.Errorf("启用 UEFI 特权失败: %w", err)
	}
	if errno, ok := err.(syscall.Errno); ok && errno == errorNotAllAssigned {
		return ErrNeedAdminPrivilege
	}
	return nil
}

func GetFlipToBoot() (FlipToBootInfo, error) {
	if err := enableSystemEnvironmentPrivilege(); err != nil {
		return FlipToBootInfo{}, err
	}

	namePtr, _ := syscall.UTF16PtrFromString(flipToBootVarName)
	guidPtr, _ := syscall.UTF16PtrFromString(flipToBootGUID)

	buf := make([]byte, 32)
	var attrs uint32
	n, _, err := procGetFirmwareEnvVarExW.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(guidPtr)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&attrs)),
	)
	if n == 0 {
		if errno, ok := err.(syscall.Errno); ok && errno == errorPrivilegeNotHeld {
			return FlipToBootInfo{}, ErrNeedAdminPrivilege
		}
		return FlipToBootInfo{}, fmt.Errorf("读取 UEFI 变量 %s 失败: %w", flipToBootVarName, err)
	}

	raw := make([]byte, n)
	copy(raw, buf[:n])
	return FlipToBootInfo{
		Enabled:    raw[0] != 0,
		Attributes: attrs,
		RawBytes:   raw,
	}, nil
}

func SetFlipToBoot(enable bool) (FlipToBootInfo, error) {
	cur, err := GetFlipToBoot()
	if err != nil {
		return FlipToBootInfo{}, err
	}

	payload := make([]byte, len(cur.RawBytes))
	copy(payload, cur.RawBytes)
	if len(payload) == 0 {
		payload = make([]byte, 3)
	}
	if enable {
		payload[0] = 0x01
	} else {
		payload[0] = 0x00
	}

	attrs := cur.Attributes
	if attrs == 0 {
		attrs = uefiAttrDefault
	}

	namePtr, _ := syscall.UTF16PtrFromString(flipToBootVarName)
	guidPtr, _ := syscall.UTF16PtrFromString(flipToBootGUID)

	ret, _, callErr := procSetFirmwareEnvVarExW.Call(
		uintptr(unsafe.Pointer(namePtr)),
		uintptr(unsafe.Pointer(guidPtr)),
		uintptr(unsafe.Pointer(&payload[0])),
		uintptr(len(payload)),
		uintptr(attrs),
	)
	if ret == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno == errorPrivilegeNotHeld {
			return FlipToBootInfo{}, ErrNeedAdminPrivilege
		}
		return FlipToBootInfo{}, fmt.Errorf("写入 UEFI 变量 %s 失败: %w", flipToBootVarName, callErr)
	}

	return GetFlipToBoot()
}

// LaunchElevatedFlipSet 以 UAC 提权方式静默设置或切换「开盖开机」（mode: on | off | toggle）。
func LaunchElevatedFlipSet(mode string) error {
	switch mode {
	case "on", "off", "toggle":
	default:
		mode = "toggle"
	}
	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exePath)
	params, _ := syscall.UTF16PtrFromString("flip set-silent " + mode)

	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		0,
		0, // SW_HIDE
	)
	if ret <= 32 {
		if errors.Is(callErr, syscall.Errno(1223)) {
			return fmt.Errorf("已取消管理员提权授权")
		}
		return fmt.Errorf("请求管理员权限失败（code=%d）: %w", ret, callErr)
	}
	return nil
}

func LaunchElevatedFlipDialog() error {
	return LaunchElevatedFlipSet("toggle")
}
