//go:build windows

package main

import (
	"fmt"
	"sort"
	"syscall"
	"unsafe"
)

const (
	qdcOnlyActivePaths                = 0x00000002
	displayConfigDeviceInfoGetSrcName = 1
	displayConfigOutputTechInternal   = 0x80000000

	displayDeviceAttachedToDesktop = 0x00000001
	displayDevicePrimaryDevice     = 0x00000004

	enumCurrentSettings = ^uint32(0) // (DWORD)-1
	dmDisplayFrequency  = 0x00400000
	cdsUpdateRegistry   = 0x00000001
	dispChangeSuccess   = 0
)

var (
	procGetDisplayConfigBufferSizes = modUser32.NewProc("GetDisplayConfigBufferSizes")
	procQueryDisplayConfig          = modUser32.NewProc("QueryDisplayConfig")
	procDisplayConfigGetDeviceInfo  = modUser32.NewProc("DisplayConfigGetDeviceInfo")
	procEnumDisplayDevicesW         = modUser32.NewProc("EnumDisplayDevicesW")
	procEnumDisplaySettingsW        = modUser32.NewProc("EnumDisplaySettingsW")
	procChangeDisplaySettingsExW    = modUser32.NewProc("ChangeDisplaySettingsExW")
)

type displayConfigPathSourceInfo struct {
	AdapterID   luid
	ID          uint32
	ModeInfoIdx uint32
	StatusFlags uint32
}

type displayConfigPathTargetInfo struct {
	AdapterID        luid
	ID               uint32
	ModeInfoIdx      uint32
	OutputTechnology uint32
	Rotation         uint32
	Scaling          uint32
	RefreshRateNum   uint32
	RefreshRateDen   uint32
	ScanLineOrdering uint32
	TargetAvailable  int32
	StatusFlags      uint32
}

type displayConfigPathInfo struct {
	SourceInfo displayConfigPathSourceInfo
	TargetInfo displayConfigPathTargetInfo
	Flags      uint32
}

type displayConfigModeInfo struct {
	InfoType  uint32
	ID        uint32
	AdapterID luid
	Payload   [48]byte
}

type displayConfigDeviceInfoHeader struct {
	Type      uint32
	Size      uint32
	AdapterID luid
	ID        uint32
}

type displayConfigSourceDeviceName struct {
	Header            displayConfigDeviceInfoHeader
	ViewGdiDeviceName [32]uint16
}

type displayDeviceW struct {
	Cb           uint32
	DeviceName   [32]uint16
	DeviceString [128]uint16
	StateFlags   uint32
	DeviceID     [128]uint16
	DeviceKey    [128]uint16
}

type devModeW struct {
	DeviceName         [32]uint16
	SpecVersion        uint16
	DriverVersion      uint16
	Size               uint16
	DriverExtra        uint16
	Fields             uint32
	PositionX          int32
	PositionY          int32
	DisplayOrientation uint32
	DisplayFixedOutput uint32
	Color              int16
	Duplex             int16
	YResolution        int16
	TTOption           int16
	Collate            int16
	FormName           [32]uint16
	LogPixels          uint16
	BitsPerPel         uint32
	PelsWidth          uint32
	PelsHeight         uint32
	DisplayFlags       uint32
	DisplayFrequency   uint32
	ICMMethod          uint32
	ICMIntent          uint32
	MediaType          uint32
	DitherType         uint32
	Reserved1          uint32
	Reserved2          uint32
	PanningWidth       uint32
	PanningHeight      uint32
}

type DisplayRefreshInfo struct {
	DeviceName  string
	IsInternal  bool
	Width       uint32
	Height      uint32
	CurrentHz   uint32
	AvailableHz []uint32
	LowHz       uint32
	HighHz      uint32
}

func (d DisplayRefreshInfo) SupportsMultiHz() bool {
	return d.LowHz > 0 && d.HighHz > d.LowHz
}

func findInternalDisplayDeviceName() (string, bool) {
	if procGetDisplayConfigBufferSizes.Find() == nil &&
		procQueryDisplayConfig.Find() == nil &&
		procDisplayConfigGetDeviceInfo.Find() == nil {
		var numPaths, numModes uint32
		ret, _, _ := procGetDisplayConfigBufferSizes.Call(
			qdcOnlyActivePaths,
			uintptr(unsafe.Pointer(&numPaths)),
			uintptr(unsafe.Pointer(&numModes)),
		)
		if ret == 0 && numPaths > 0 && numModes > 0 {
			paths := make([]displayConfigPathInfo, numPaths)
			modes := make([]displayConfigModeInfo, numModes)
			ret, _, _ = procQueryDisplayConfig.Call(
				qdcOnlyActivePaths,
				uintptr(unsafe.Pointer(&numPaths)),
				uintptr(unsafe.Pointer(&paths[0])),
				uintptr(unsafe.Pointer(&numModes)),
				uintptr(unsafe.Pointer(&modes[0])),
				0,
			)
			if ret == 0 {
				for i := uint32(0); i < numPaths; i++ {
					if paths[i].TargetInfo.OutputTechnology == displayConfigOutputTechInternal {
						var src displayConfigSourceDeviceName
						src.Header.Type = displayConfigDeviceInfoGetSrcName
						src.Header.Size = uint32(unsafe.Sizeof(src))
						src.Header.AdapterID = paths[i].SourceInfo.AdapterID
						src.Header.ID = paths[i].SourceInfo.ID
						if r2, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&src))); r2 == 0 {
							name := syscall.UTF16ToString(src.ViewGdiDeviceName[:])
							if name != "" {
								return name, true
							}
						}
					}
				}
			}
		}
	}

	// 回退：选取主显示器
	for i := uint32(0); i < 16; i++ {
		var dd displayDeviceW
		dd.Cb = uint32(unsafe.Sizeof(dd))
		ret, _, _ := procEnumDisplayDevicesW.Call(0, uintptr(i), uintptr(unsafe.Pointer(&dd)), 0)
		if ret == 0 {
			break
		}
		if dd.StateFlags&displayDeviceAttachedToDesktop == 0 {
			continue
		}
		if dd.StateFlags&displayDevicePrimaryDevice != 0 {
			return syscall.UTF16ToString(dd.DeviceName[:]), false
		}
	}
	return "", false
}

func pickLowHighHz(freqs []uint32) (low, high uint32) {
	if len(freqs) == 0 {
		return 0, 0
	}
	high = freqs[len(freqs)-1]
	// 优先选择 60Hz 作为低刷档位；若不支持 60Hz 则取 >= 48Hz 的最小值
	for _, f := range freqs {
		if f == 60 {
			low = 60
			break
		}
	}
	if low == 0 {
		for _, f := range freqs {
			if f >= 48 {
				low = f
				break
			}
		}
	}
	if low == 0 {
		low = freqs[0]
	}
	return low, high
}

// GetInternalDisplayRefresh 查询笔记本内置屏（回退主屏）的当前及可用刷新率。
func GetInternalDisplayRefresh() (DisplayRefreshInfo, error) {
	devName, isInternal := findInternalDisplayDeviceName()
	if devName == "" {
		return DisplayRefreshInfo{}, fmt.Errorf("未找到活动显示器")
	}

	devPtr, _ := syscall.UTF16PtrFromString(devName)
	var cur devModeW
	cur.Size = uint16(unsafe.Sizeof(cur))
	ret, _, _ := procEnumDisplaySettingsW.Call(
		uintptr(unsafe.Pointer(devPtr)),
		uintptr(enumCurrentSettings),
		uintptr(unsafe.Pointer(&cur)),
	)
	if ret == 0 {
		return DisplayRefreshInfo{}, fmt.Errorf("读取显示器 %s 当前模式失败", devName)
	}

	freqSet := make(map[uint32]struct{})
	for m := uint32(0); ; m++ {
		var dm devModeW
		dm.Size = uint16(unsafe.Sizeof(dm))
		ok, _, _ := procEnumDisplaySettingsW.Call(
			uintptr(unsafe.Pointer(devPtr)),
			uintptr(m),
			uintptr(unsafe.Pointer(&dm)),
		)
		if ok == 0 {
			break
		}
		if dm.PelsWidth == cur.PelsWidth &&
			dm.PelsHeight == cur.PelsHeight &&
			dm.BitsPerPel == cur.BitsPerPel &&
			dm.DisplayOrientation == cur.DisplayOrientation &&
			dm.DisplayFrequency > 0 {
			freqSet[dm.DisplayFrequency] = struct{}{}
		}
	}

	freqs := make([]uint32, 0, len(freqSet))
	for f := range freqSet {
		freqs = append(freqs, f)
	}
	sort.Slice(freqs, func(i, j int) bool { return freqs[i] < freqs[j] })

	low, high := pickLowHighHz(freqs)
	return DisplayRefreshInfo{
		DeviceName:  devName,
		IsInternal:  isInternal,
		Width:       cur.PelsWidth,
		Height:      cur.PelsHeight,
		CurrentHz:   cur.DisplayFrequency,
		AvailableHz: freqs,
		LowHz:       low,
		HighHz:      high,
	}, nil
}

// SetInternalDisplayRefresh 切换内置屏刷新率（仅修改 DisplayFrequency，不改变分辨率与缩放）。
func SetInternalDisplayRefresh(targetHz uint32) (DisplayRefreshInfo, error) {
	if targetHz == 0 {
		return GetInternalDisplayRefresh()
	}
	info, err := GetInternalDisplayRefresh()
	if err != nil {
		return info, err
	}
	if info.CurrentHz == targetHz {
		return info, nil
	}

	supported := false
	for _, f := range info.AvailableHz {
		if f == targetHz {
			supported = true
			break
		}
	}
	if !supported {
		return info, fmt.Errorf("显示器 %s 在当前分辨率下不支持 %dHz", info.DeviceName, targetHz)
	}

	devPtr, _ := syscall.UTF16PtrFromString(info.DeviceName)
	var dm devModeW
	dm.Size = uint16(unsafe.Sizeof(dm))
	if ret, _, _ := procEnumDisplaySettingsW.Call(
		uintptr(unsafe.Pointer(devPtr)),
		uintptr(enumCurrentSettings),
		uintptr(unsafe.Pointer(&dm)),
	); ret == 0 {
		return info, fmt.Errorf("读取当前显示设置失败")
	}

	dm.Fields |= dmDisplayFrequency
	dm.DisplayFrequency = targetHz

	rc, _, _ := procChangeDisplaySettingsExW.Call(
		uintptr(unsafe.Pointer(devPtr)),
		uintptr(unsafe.Pointer(&dm)),
		0,
		cdsUpdateRegistry,
		0,
	)
	if int32(rc) != dispChangeSuccess {
		// 部分驱动不接受附加标志位，回退仅设置 DM_DISPLAYFREQUENCY
		dm.Fields = dmDisplayFrequency
		rc, _, _ = procChangeDisplaySettingsExW.Call(
			uintptr(unsafe.Pointer(devPtr)),
			uintptr(unsafe.Pointer(&dm)),
			0,
			cdsUpdateRegistry,
			0,
		)
	}
	if int32(rc) != dispChangeSuccess {
		return info, fmt.Errorf("切换刷新率至 %dHz 失败 (code=%d)", targetHz, int32(rc))
	}
	after, err := GetInternalDisplayRefresh()
	if err != nil {
		return after, err
	}
	if after.CurrentHz != targetHz {
		return after, fmt.Errorf("驱动已返回成功但刷新率仍为 %dHz（目标 %dHz）", after.CurrentHz, targetHz)
	}
	return after, nil
}
