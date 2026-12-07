//go:build windows

package main

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

const (
	energyDrvPath = `\\.\EnergyDrv`

	ioctlEnergyBatteryChargeMode = 0x831020F8

	cmdGetBatteryMode  uint32 = 0xFF
	cmdConservationOn  uint32 = 0x03
	cmdConservationOff uint32 = 0x05
	cmdRapidChargeOn   uint32 = 0x07
	cmdRapidChargeOff  uint32 = 0x08

	bitRapidChargeState     = 2
	bitConservationState    = 5
	bitRapidChargeSupported = 17
)

type ChargeMode int

const (
	ModeUnknown ChargeMode = iota
	ModeNormal
	ModeConservation
	ModeRapid
)

func (m ChargeMode) Label() string {
	switch m {
	case ModeConservation:
		return "养护模式"
	case ModeRapid:
		return "智能快充"
	case ModeNormal:
		return "常规模式"
	default:
		return "未知状态"
	}
}

func (m ChargeMode) Description() string {
	switch m {
	case ModeConservation:
		return "养护模式（限制充电上限，保护电池寿命）"
	case ModeRapid:
		return "智能快充（快速补电）"
	case ModeNormal:
		return "常规模式（正常充至 100%）"
	default:
		return "无法读取硬件充电模式"
	}
}

type BatteryModeInfo struct {
	Raw            uint32
	Mode           ChargeMode
	Conservation   bool
	RapidCharge    bool
	RapidSupported bool
}

type SystemPowerInfo struct {
	PluggedIn bool
	Percent   int // -1 表示未知
}

var (
	modKernel32              = syscall.NewLazyDLL("kernel32.dll")
	procGetSystemPowerStatus = modKernel32.NewProc("GetSystemPowerStatus")
)

type systemPowerStatus struct {
	ACLineStatus        byte
	BatteryFlag         byte
	BatteryLifePercent  byte
	SystemStatusFlag    byte
	BatteryLifeTime     uint32
	BatteryFullLifeTime uint32
}

func openEnergyDrv() (syscall.Handle, error) {
	pathPtr, err := syscall.UTF16PtrFromString(energyDrvPath)
	if err != nil {
		return syscall.InvalidHandle, err
	}
	handle, err := syscall.CreateFile(
		pathPtr,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE,
		nil,
		syscall.OPEN_EXISTING,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return syscall.InvalidHandle, fmt.Errorf("打开 %s 失败（请确认已安装 Lenovo ACPI Virtual Power Controller 驱动）: %w", energyDrvPath, err)
	}
	return handle, nil
}

func sendEnergyIOCTL(ioctl uint32, cmd uint32) (uint32, error) {
	handle, err := openEnergyDrv()
	if err != nil {
		return 0, err
	}
	defer syscall.CloseHandle(handle)

	inBuf := cmd
	var outBuf [2]uint32
	var bytesReturned uint32

	err = syscall.DeviceIoControl(
		handle,
		ioctl,
		(*byte)(unsafe.Pointer(&inBuf)),
		uint32(unsafe.Sizeof(inBuf)),
		(*byte)(unsafe.Pointer(&outBuf[0])),
		uint32(unsafe.Sizeof(outBuf)),
		&bytesReturned,
		nil,
	)
	if err != nil {
		return 0, fmt.Errorf("DeviceIoControl(ioctl=0x%08X, cmd=0x%08X) 调用失败: %w", ioctl, cmd, err)
	}
	return outBuf[0], nil
}

func sendEnergyCmd(cmd uint32) (uint32, error) {
	return sendEnergyIOCTL(ioctlEnergyBatteryChargeMode, cmd)
}

func parseRawBatteryMode(raw uint32) BatteryModeInfo {
	info := BatteryModeInfo{
		Raw:            raw,
		Conservation:   (raw & (1 << bitConservationState)) != 0,
		RapidCharge:    (raw & (1 << bitRapidChargeState)) != 0,
		RapidSupported: (raw & (1 << bitRapidChargeSupported)) != 0,
	}

	switch {
	case info.Conservation:
		info.Mode = ModeConservation
	case info.RapidCharge:
		info.Mode = ModeRapid
	default:
		info.Mode = ModeNormal
	}
	return info
}

func GetBatteryMode() (BatteryModeInfo, error) {
	raw, err := sendEnergyCmd(cmdGetBatteryMode)
	if err != nil {
		return BatteryModeInfo{Mode: ModeUnknown}, err
	}
	return parseRawBatteryMode(raw), nil
}

func SetBatteryMode(target ChargeMode) (BatteryModeInfo, error) {
	cur, err := GetBatteryMode()
	if err != nil {
		return BatteryModeInfo{Mode: ModeUnknown}, err
	}

	var cmds []uint32
	switch target {
	case ModeConservation:
		if cur.RapidCharge {
			cmds = append(cmds, cmdRapidChargeOff)
		}
		if !cur.Conservation {
			cmds = append(cmds, cmdConservationOn)
		}
	case ModeRapid:
		if !cur.RapidSupported {
			return cur, fmt.Errorf("当前固件不支持智能快充")
		}
		if cur.Conservation {
			cmds = append(cmds, cmdConservationOff)
		}
		if !cur.RapidCharge {
			cmds = append(cmds, cmdRapidChargeOn)
		}
	case ModeNormal:
		if cur.Conservation {
			cmds = append(cmds, cmdConservationOff)
		}
		if cur.RapidCharge {
			cmds = append(cmds, cmdRapidChargeOff)
		}
	default:
		return cur, fmt.Errorf("不支持的目标模式")
	}

	for i, cmd := range cmds {
		if _, err := sendEnergyCmd(cmd); err != nil {
			return BatteryModeInfo{Mode: ModeUnknown}, err
		}
		if i+1 < len(cmds) {
			time.Sleep(80 * time.Millisecond)
		}
	}

	// 留出短暂时间让 EC 同步状态后再回读确认
	time.Sleep(100 * time.Millisecond)
	return GetBatteryMode()
}

func GetSystemPowerInfo() SystemPowerInfo {
	var s systemPowerStatus
	ret, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&s)))
	if ret == 0 {
		return SystemPowerInfo{Percent: -1}
	}
	pct := -1
	if s.BatteryLifePercent <= 100 {
		pct = int(s.BatteryLifePercent)
	}
	return SystemPowerInfo{
		PluggedIn: s.ACLineStatus == 1,
		Percent:   pct,
	}
}
