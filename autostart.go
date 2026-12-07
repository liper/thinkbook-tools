//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

const (
	hkeyCurrentUser = uintptr(0x80000001)
	keyQueryValue   = 0x0001
	keySetValue     = 0x0002
	regSZ           = 1

	runRegPath         = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName       = `ThinkBookTools`
	legacyRunValueName = `ThinkBookChargeTray`
)

var (
	modAdvapi32          = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = modAdvapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW = modAdvapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW   = modAdvapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW  = modAdvapi32.NewProc("RegDeleteValueW")
	procRegCloseKey      = modAdvapi32.NewProc("RegCloseKey")
)

func IsAutoStartEnabled() bool {
	subKey, _ := syscall.UTF16PtrFromString(runRegPath)
	valName, _ := syscall.UTF16PtrFromString(runValueName)

	var hKey uintptr
	ret, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKey)),
		0,
		keyQueryValue,
		uintptr(unsafe.Pointer(&hKey)),
	)
	if ret != 0 {
		return false
	}
	defer procRegCloseKey.Call(hKey)

	var typ uint32
	var size uint32
	ret, _, _ = procRegQueryValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(valName)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		0,
		uintptr(unsafe.Pointer(&size)),
	)
	return ret == 0 && typ == regSZ && size > 0
}

func SetAutoStart(enable bool) error {
	subKey, _ := syscall.UTF16PtrFromString(runRegPath)
	valName, _ := syscall.UTF16PtrFromString(runValueName)

	var hKey uintptr
	ret, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKey)),
		0,
		keySetValue,
		uintptr(unsafe.Pointer(&hKey)),
	)
	if ret != 0 {
		return fmt.Errorf("打开开机自启注册表项失败 (code=%d)", ret)
	}
	defer procRegCloseKey.Call(hKey)

	legacyValName, _ := syscall.UTF16PtrFromString(legacyRunValueName)

	if !enable {
		ret, _, _ = procRegDeleteValueW.Call(hKey, uintptr(unsafe.Pointer(valName)))
		procRegDeleteValueW.Call(hKey, uintptr(unsafe.Pointer(legacyValName)))
		if ret != 0 && ret != 2 { // ERROR_FILE_NOT_FOUND == 2
			return fmt.Errorf("移除开机自启项失败 (code=%d)", ret)
		}
		return nil
	}

	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	exePath, err = filepath.Abs(exePath)
	if err != nil {
		return err
	}
	data, err := syscall.UTF16FromString(`"` + exePath + `"`)
	if err != nil {
		return err
	}

	ret, _, _ = procRegSetValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(valName)),
		0,
		regSZ,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)*2),
	)
	if ret != 0 {
		return fmt.Errorf("写入开机自启项失败 (code=%d)", ret)
	}
	// 清理旧版应用名遗留的自启项，避免重复启动
	procRegDeleteValueW.Call(hKey, uintptr(unsafe.Pointer(legacyValName)))
	return nil
}
