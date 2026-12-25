//go:build windows

// Package winreg 封装本项目需要的 Windows 注册表读写原语。
//
// 只暴露调用方真正关心的能力（DWORD / 字符串值 / 子键生命周期），
// 避免各处重复拼装 RegOpenKeyExW + RegQueryValueExW + RegCloseKey 序列。
package winreg

import (
	"fmt"
	"syscall"
	"unsafe"
)

// 注册表根键。
const (
	CurrentUser  = uintptr(0x80000001) // HKEY_CURRENT_USER
	LocalMachine = uintptr(0x80000002) // HKEY_LOCAL_MACHINE
)

const (
	typeDWORD = 4
	typeSZ    = 1

	keyQueryValue = 0x0001
	keySetValue   = 0x0002

	errorFileNotFound = 2
)

var (
	modAdvapi32          = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = modAdvapi32.NewProc("RegOpenKeyExW")
	procRegCreateKeyExW  = modAdvapi32.NewProc("RegCreateKeyExW")
	procRegQueryValueExW = modAdvapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW   = modAdvapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW  = modAdvapi32.NewProc("RegDeleteValueW")
	procRegCloseKey      = modAdvapi32.NewProc("RegCloseKey")
)

// Key 是已打开的注册表子键句柄，必须用 Close 释放。
type Key struct {
	handle uintptr
}

// Open 打开已存在的子键；writable 为 true 时请求写入权限。
func Open(root uintptr, path string, writable bool) (Key, error) {
	subKey, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return Key{}, err
	}
	sam := uint32(keyQueryValue)
	if writable {
		sam = keySetValue | keyQueryValue
	}
	var h uintptr
	ret, _, _ := procRegOpenKeyExW.Call(root, uintptr(unsafe.Pointer(subKey)), 0, uintptr(sam), uintptr(unsafe.Pointer(&h)))
	if ret != 0 {
		return Key{}, fmt.Errorf("打开注册表项失败: %s (code=%d)", path, ret)
	}
	return Key{handle: h}, nil
}

// Create 打开子键，不存在时创建。
func Create(root uintptr, path string, writable bool) (Key, error) {
	subKey, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return Key{}, err
	}
	sam := uint32(keyQueryValue)
	if writable {
		sam = keySetValue | keyQueryValue
	}
	var h uintptr
	ret, _, _ := procRegCreateKeyExW.Call(
		root,
		uintptr(unsafe.Pointer(subKey)),
		0,
		0,
		0,
		uintptr(sam),
		0,
		uintptr(unsafe.Pointer(&h)),
		0,
	)
	if ret != 0 {
		return Key{}, fmt.Errorf("创建注册表项失败: %s (code=%d)", path, ret)
	}
	return Key{handle: h}, nil
}

// Close 关闭子键句柄。
func (k *Key) Close() {
	if k.handle != 0 {
		procRegCloseKey.Call(k.handle)
		k.handle = 0
	}
}

// GetDWORD 读取 DWORD 值，缺失或类型不符时返回 false。
func (k Key) GetDWORD(name string) (uint32, bool) {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, false
	}
	var typ, val uint32
	size := uint32(unsafe.Sizeof(val))
	ret, _, _ := procRegQueryValueExW.Call(
		k.handle,
		uintptr(unsafe.Pointer(p)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&val)),
		uintptr(unsafe.Pointer(&size)),
	)
	if ret != 0 || typ != typeDWORD {
		return 0, false
	}
	return val, true
}

// SetDWORD 写入 DWORD 值。
func (k Key) SetDWORD(name string, val uint32) error {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	ret, _, _ := procRegSetValueExW.Call(
		k.handle,
		uintptr(unsafe.Pointer(p)),
		0,
		typeDWORD,
		uintptr(unsafe.Pointer(&val)),
		unsafe.Sizeof(val),
	)
	if ret != 0 {
		return fmt.Errorf("写入注册表值失败: %s (code=%d)", name, ret)
	}
	return nil
}

// HasStringValue 判断值是否存在且为非空 REG_SZ。
func (k Key) HasStringValue(name string) bool {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	var typ, size uint32
	ret, _, _ := procRegQueryValueExW.Call(
		k.handle,
		uintptr(unsafe.Pointer(p)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		0,
		uintptr(unsafe.Pointer(&size)),
	)
	return ret == 0 && typ == typeSZ && size > 0
}

// GetStringValue 读取非空 REG_SZ 值，缺失、类型不符或为空时返回 false。
func (k Key) GetStringValue(name string) (string, bool) {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false
	}
	var typ, size uint32
	ret, _, _ := procRegQueryValueExW.Call(
		k.handle,
		uintptr(unsafe.Pointer(p)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		0,
		uintptr(unsafe.Pointer(&size)),
	)
	if ret != 0 || typ != typeSZ || size < 2 {
		return "", false
	}
	buf := make([]uint16, (size+1)/2)
	ret, _, _ = procRegQueryValueExW.Call(
		k.handle,
		uintptr(unsafe.Pointer(p)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if ret != 0 || typ != typeSZ {
		return "", false
	}
	n := int(size / 2)
	for n > 0 && buf[n-1] == 0 {
		n--
	}
	if n == 0 {
		return "", false
	}
	return syscall.UTF16ToString(buf[:n]), true
}

// SetStringValue 写入以 NUL 结尾的 REG_SZ 值。
func (k Key) SetStringValue(name, value string) error {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	data, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	ret, _, _ := procRegSetValueExW.Call(
		k.handle,
		uintptr(unsafe.Pointer(p)),
		0,
		typeSZ,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)*2),
	)
	if ret != 0 {
		return fmt.Errorf("写入注册表值失败: %s (code=%d)", name, ret)
	}
	return nil
}

// DeleteValue 删除值；值不存在视为成功。
func (k Key) DeleteValue(name string) error {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	ret, _, _ := procRegDeleteValueW.Call(k.handle, uintptr(unsafe.Pointer(p)))
	if ret != 0 && ret != errorFileNotFound {
		return fmt.Errorf("删除注册表值失败: %s (code=%d)", name, ret)
	}
	return nil
}

// GetDWORD 从根键按完整路径读取 DWORD，缺失或类型不符时返回 defaultVal。
func GetDWORD(root uintptr, path, name string, defaultVal uint32) uint32 {
	k, err := Open(root, path, false)
	if err != nil {
		return defaultVal
	}
	defer k.Close()
	if v, ok := k.GetDWORD(name); ok {
		return v
	}
	return defaultVal
}
