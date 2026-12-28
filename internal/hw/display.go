//go:build windows

package hw

import (
	"encoding/binary"
	"fmt"
	"sort"
	"syscall"
	"unsafe"
)

const (
	qdcOnlyActivePaths                = 0x00000002
	qdcVirtualRefreshRateAware        = 0x00000040
	displayConfigDeviceInfoGetSrcName = 1
	displayConfigDeviceInfoGetTgtName = 2
	displayConfigDeviceInfoGetAdvClr  = 9
	displayConfigDeviceInfoSetAdvClr  = 10
	displayConfigOutputTechInternal   = 0x80000000
	displayConfigModeInfoTypeTarget   = 2
	displayConfigPathSupportVirtMode  = 0x00000008
	displayConfigPathBoostRefreshRate = 0x00000010

	sdcUseSuppliedDisplayConfig = 0x00000020
	sdcApply                    = 0x00000080
	sdcSaveToDatabase           = 0x00000200
	sdcAllowChanges             = 0x00000400
	sdcVirtualRefreshRateAware  = 0x00020000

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
	procSetDisplayConfig            = modUser32.NewProc("SetDisplayConfig")
	procDisplayConfigGetDeviceInfo  = modUser32.NewProc("DisplayConfigGetDeviceInfo")
	procDisplayConfigSetDeviceInfo  = modUser32.NewProc("DisplayConfigSetDeviceInfo")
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

type displayConfigTargetDeviceName struct {
	Header                        displayConfigDeviceInfoHeader
	Flags                         uint32
	OutputTechnology              uint32
	EdidManufactureID             uint16
	EdidProductCodeID             uint16
	ConnectorInstance             uint32
	MonitorFriendlyDeviceName     [64]uint16
	MonitorDevicePath             [128]uint16
}

type displayConfigGetAdvancedColorInfo struct {
	Header              displayConfigDeviceInfoHeader
	Value               uint32
	ColorEncoding       uint32
	BitsPerColorChannel uint32
}

type displayConfigSetAdvancedColorState struct {
	Header              displayConfigDeviceInfoHeader
	EnableAdvancedColor uint32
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
	DeviceName            string
	IsInternal            bool
	Width                 uint32
	Height                uint32
	CurrentHz             uint32
	PhysicalHz            uint32
	DynamicRefreshEnabled bool
	AvailableHz           []uint32
	LowHz                 uint32
	HighHz                uint32
	HDRSupported          bool
	HDREnabled            bool
	BitsPerColor          uint32
}

func (d DisplayRefreshInfo) SupportsMultiHz() bool {
	return d.LowHz > 0 && d.HighHz > d.LowHz
}

// EffectiveHz 返回当前生效的上限物理刷新率（开启 DRR 时优先返回物理上限而非虚拟降频值）。
func (d DisplayRefreshInfo) EffectiveHz() uint32 {
	if d.DynamicRefreshEnabled && d.PhysicalHz > 0 {
		return d.PhysicalHz
	}
	if d.CurrentHz > 0 {
		return d.CurrentHz
	}
	return d.PhysicalHz
}

func (d DisplayRefreshInfo) StatusHint() string {
	hz := d.EffectiveHz()
	if d.DynamicRefreshEnabled {
		if hz > 0 {
			return fmt.Sprintf("当前 %dHz · 动态", hz)
		}
		return "当前 动态刷新率"
	}
	if hz > 0 {
		return fmt.Sprintf("当前 %dHz", hz)
	}
	return "刷新率未知"
}

func roundRationalHz(num, den uint32) uint32 {
	if num == 0 || den == 0 {
		return 0
	}
	return uint32((uint64(num) + uint64(den)/2) / uint64(den))
}

func halveRational(num, den uint32) (uint32, uint32) {
	if num == 0 || den == 0 {
		return num, den
	}
	if num%2 == 0 {
		return num / 2, den
	}
	return num, den * 2
}

// targetModeVSyncFreq 从 DISPLAYCONFIG_MODE_INFO(Target) 的 DISPLAYCONFIG_VIDEO_SIGNAL_INFO 提取物理 vSyncFreq。
func targetModeVSyncFreq(m displayConfigModeInfo) (num, den uint32, ok bool) {
	if m.InfoType != displayConfigModeInfoTypeTarget {
		return 0, 0, false
	}
	num = binary.LittleEndian.Uint32(m.Payload[16:20])
	den = binary.LittleEndian.Uint32(m.Payload[20:24])
	return num, den, num > 0 && den > 0
}

func targetModeIndex(p displayConfigPathInfo) uint32 {
	if p.Flags&displayConfigPathSupportVirtMode != 0 {
		return p.TargetInfo.ModeInfoIdx & 0xFFFF
	}
	return p.TargetInfo.ModeInfoIdx
}

func queryActiveDisplayCCD(qFlags uint32) ([]displayConfigPathInfo, []displayConfigModeInfo, error) {
	if procGetDisplayConfigBufferSizes.Find() != nil || procQueryDisplayConfig.Find() != nil {
		return nil, nil, fmt.Errorf("系统不支持 CCD DisplayConfig API")
	}
	var numPaths, numModes uint32
	ret, _, _ := procGetDisplayConfigBufferSizes.Call(
		uintptr(qFlags),
		uintptr(unsafe.Pointer(&numPaths)),
		uintptr(unsafe.Pointer(&numModes)),
	)
	if ret != 0 || numPaths == 0 || numModes == 0 {
		return nil, nil, fmt.Errorf("GetDisplayConfigBufferSizes 失败 (code=%d)", ret)
	}
	paths := make([]displayConfigPathInfo, numPaths)
	modes := make([]displayConfigModeInfo, numModes)
	ret, _, _ = procQueryDisplayConfig.Call(
		uintptr(qFlags),
		uintptr(unsafe.Pointer(&numPaths)),
		uintptr(unsafe.Pointer(&paths[0])),
		uintptr(unsafe.Pointer(&numModes)),
		uintptr(unsafe.Pointer(&modes[0])),
		0,
	)
	if ret != 0 {
		return nil, nil, fmt.Errorf("QueryDisplayConfig 失败 (code=%d)", ret)
	}
	return paths[:numPaths], modes[:numModes], nil
}

func getPathSourceDeviceName(p displayConfigPathInfo) string {
	if procDisplayConfigGetDeviceInfo.Find() != nil {
		return ""
	}
	var src displayConfigSourceDeviceName
	src.Header.Type = displayConfigDeviceInfoGetSrcName
	src.Header.Size = uint32(unsafe.Sizeof(src))
	src.Header.AdapterID = p.SourceInfo.AdapterID
	src.Header.ID = p.SourceInfo.ID
	if r2, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&src))); r2 == 0 {
		return syscall.UTF16ToString(src.ViewGdiDeviceName[:])
	}
	return ""
}

func findInternalPathIndex(paths []displayConfigPathInfo) (idx int, isInternal bool) {
	for i := range paths {
		if paths[i].TargetInfo.OutputTechnology == displayConfigOutputTechInternal {
			return i, true
		}
	}
	if len(paths) > 0 {
		return 0, false
	}
	return -1, false
}

func getPathTargetDevicePath(p displayConfigPathInfo) (monitorPath string, friendlyName string) {
	if procDisplayConfigGetDeviceInfo.Find() != nil {
		return "", ""
	}
	var tgt displayConfigTargetDeviceName
	tgt.Header.Type = displayConfigDeviceInfoGetTgtName
	tgt.Header.Size = uint32(unsafe.Sizeof(tgt))
	tgt.Header.AdapterID = p.TargetInfo.AdapterID
	tgt.Header.ID = p.TargetInfo.ID
	if rc, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&tgt))); rc == 0 {
		return syscall.UTF16ToString(tgt.MonitorDevicePath[:]), syscall.UTF16ToString(tgt.MonitorFriendlyDeviceName[:])
	}
	return "", ""
}

func getPathAdvancedColorInfo(p displayConfigPathInfo) (hdrSupported, hdrEnabled bool, bpc uint32) {
	if procDisplayConfigGetDeviceInfo.Find() != nil {
		return false, false, 0
	}
	var ac displayConfigGetAdvancedColorInfo
	ac.Header.Type = displayConfigDeviceInfoGetAdvClr
	ac.Header.Size = uint32(unsafe.Sizeof(ac))
	ac.Header.AdapterID = p.TargetInfo.AdapterID
	ac.Header.ID = p.TargetInfo.ID
	if rc, _, _ := procDisplayConfigGetDeviceInfo.Call(uintptr(unsafe.Pointer(&ac))); rc == 0 {
		return (ac.Value & 1) != 0, (ac.Value & 2) != 0, ac.BitsPerColorChannel
	}
	return false, false, 0
}

func findInternalMonitorTarget() (adapterID luid, sourceID uint32, targetID uint32, gdiDevName string, devicePath string, friendlyName string, isInternal bool, ok bool) {
	paths, _, err := queryActiveDisplayCCD(qdcOnlyActivePaths)
	if err != nil {
		return luid{}, 0, 0, "", "", "", false, false
	}
	idx, internal := findInternalPathIndex(paths)
	if idx < 0 {
		return luid{}, 0, 0, "", "", "", false, false
	}
	p := paths[idx]
	srcName := getPathSourceDeviceName(p)
	mPath, fName := getPathTargetDevicePath(p)
	return p.TargetInfo.AdapterID, p.SourceInfo.ID, p.TargetInfo.ID, srcName, mPath, fName, internal, true
}

func findInternalDisplayCCD() (devName string, isInternal bool, dynamicOn bool, physicalHz uint32, hdrSupported bool, hdrEnabled bool, bpc uint32) {
	paths, modes, err := queryActiveDisplayCCD(qdcOnlyActivePaths | qdcVirtualRefreshRateAware)
	if err != nil {
		// Win10 不支持 QDC_VIRTUAL_REFRESH_RATE_AWARE 时回退基础查询
		paths, modes, err = queryActiveDisplayCCD(qdcOnlyActivePaths)
	}
	if err == nil {
		if idx, internal := findInternalPathIndex(paths); idx >= 0 {
			p := paths[idx]
			name := getPathSourceDeviceName(p)
			if name != "" {
				dyn := (p.Flags & displayConfigPathBoostRefreshRate) != 0
				var phys uint32
				tidx := targetModeIndex(p)
				if int(tidx) < len(modes) {
					if num, den, ok := targetModeVSyncFreq(modes[tidx]); ok {
						phys = roundRationalHz(num, den)
					}
				}
				if phys == 0 {
					phys = roundRationalHz(p.TargetInfo.RefreshRateNum, p.TargetInfo.RefreshRateDen)
				}
				hSup, hOn, bits := getPathAdvancedColorInfo(p)
				return name, internal, dyn, phys, hSup, hOn, bits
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
			return syscall.UTF16ToString(dd.DeviceName[:]), false, false, 0, false, false, 0
		}
	}
	return "", false, false, 0, false, false, 0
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

// GetInternalDisplayRefresh 查询笔记本内置屏（回退主屏）的当前、可用刷新率、动态刷新率及 HDR 状态。
func GetInternalDisplayRefresh() (DisplayRefreshInfo, error) {
	devName, isInternal, dynamicOn, physicalHz, hdrSup, hdrOn, bpc := findInternalDisplayCCD()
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
	if physicalHz == 0 {
		physicalHz = cur.DisplayFrequency
	}
	return DisplayRefreshInfo{
		DeviceName:            devName,
		IsInternal:            isInternal,
		Width:                 cur.PelsWidth,
		Height:                cur.PelsHeight,
		CurrentHz:             cur.DisplayFrequency,
		PhysicalHz:            physicalHz,
		DynamicRefreshEnabled: dynamicOn,
		AvailableHz:           freqs,
		LowHz:                 low,
		HighHz:                high,
		HDRSupported:          hdrSup,
		HDREnabled:            hdrOn,
		BitsPerColor:          bpc,
	}, nil
}

// SetInternalDisplayHDR 开关笔记本内置屏（回退主屏）的 Windows DisplayHDR 高级色彩状态（免管理员权限）。
func SetInternalDisplayHDR(enable bool) (DisplayRefreshInfo, error) {
	info, err := GetInternalDisplayRefresh()
	if err != nil {
		return info, err
	}
	if !info.HDRSupported {
		return info, fmt.Errorf("当前内置屏不支持 DisplayHDR")
	}
	if info.HDREnabled == enable {
		return info, nil
	}
	if procDisplayConfigSetDeviceInfo.Find() != nil {
		return info, fmt.Errorf("当前系统不支持 DisplayConfigSetDeviceInfo API")
	}

	adapterID, _, targetID, _, _, _, _, ok := findInternalMonitorTarget()
	if !ok {
		return info, fmt.Errorf("未找到活动内置屏目标路径")
	}

	var req displayConfigSetAdvancedColorState
	req.Header.Type = displayConfigDeviceInfoSetAdvClr
	req.Header.Size = uint32(unsafe.Sizeof(req))
	req.Header.AdapterID = adapterID
	req.Header.ID = targetID
	if enable {
		req.EnableAdvancedColor = 1
	}

	rc, _, _ := procDisplayConfigSetDeviceInfo.Call(uintptr(unsafe.Pointer(&req)))
	if rc != 0 {
		action := "关闭"
		if enable {
			action = "开启"
		}
		return info, fmt.Errorf("%s DisplayHDR 失败 (code=%d)", action, rc)
	}
	return GetInternalDisplayRefresh()
}

// SetInternalDisplayRefresh 切换内置屏固定刷新率（仅修改 DisplayFrequency，不改变分辨率与缩放）。
func SetInternalDisplayRefresh(targetHz uint32) (DisplayRefreshInfo, error) {
	if targetHz == 0 {
		return GetInternalDisplayRefresh()
	}
	info, err := GetInternalDisplayRefresh()
	if err != nil {
		return info, err
	}
	if info.CurrentHz == targetHz && !info.DynamicRefreshEnabled {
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

// SetInternalDisplayDynamicRefresh 仅开关 Windows 11 原生「动态刷新率（DRR）」，
// 不修改当前基础物理刷新率、分辨率或多屏拓扑。
func SetInternalDisplayDynamicRefresh(enable bool) (DisplayRefreshInfo, error) {
	info, err := GetInternalDisplayRefresh()
	if err != nil {
		return info, err
	}
	if info.DynamicRefreshEnabled == enable {
		return info, nil
	}
	if procSetDisplayConfig.Find() != nil {
		return info, fmt.Errorf("当前系统不支持 SetDisplayConfig API")
	}

	paths, modes, err := queryActiveDisplayCCD(qdcOnlyActivePaths | qdcVirtualRefreshRateAware)
	if err != nil {
		return info, fmt.Errorf("读取动态刷新率配置失败（需要 Windows 11 及以上系统）: %w", err)
	}
	idx, _ := findInternalPathIndex(paths)
	if idx < 0 {
		return info, fmt.Errorf("未找到活动内置屏显示路径")
	}

	origFlags := paths[idx].Flags
	origNum := paths[idx].TargetInfo.RefreshRateNum
	origDen := paths[idx].TargetInfo.RefreshRateDen

	physNum, physDen := origNum, origDen
	tidx := targetModeIndex(paths[idx])
	if int(tidx) < len(modes) {
		if n, d, ok := targetModeVSyncFreq(modes[tidx]); ok {
			physNum, physDen = n, d
		}
	}
	physHz := roundRationalHz(physNum, physDen)

	type drrAttempt struct {
		flags    uint32
		num, den uint32
		sdcFlags uint32
	}

	baseSDC := uint32(sdcApply | sdcUseSuppliedDisplayConfig | sdcVirtualRefreshRateAware | sdcSaveToDatabase)
	var attempts []drrAttempt
	if enable {
		halfNum, halfDen := halveRational(physNum, physDen)
		boostFlags := origFlags | displayConfigPathBoostRefreshRate
		// 优先使用标准 Windows 11 DRR 组合（虚拟半频 + 物理高刷 + BOOST 标志），
		// 若部分驱动期望保持原 RefreshRate 或允许系统自动匹配则依次回退。
		attempts = []drrAttempt{
			{flags: boostFlags, num: halfNum, den: halfDen, sdcFlags: baseSDC},
			{flags: boostFlags, num: origNum, den: origDen, sdcFlags: baseSDC | sdcAllowChanges},
			{flags: boostFlags, num: halfNum, den: halfDen, sdcFlags: baseSDC | sdcAllowChanges},
		}
	} else {
		clearFlags := origFlags &^ displayConfigPathBoostRefreshRate
		// 关闭 DRR 时同步把虚拟刷新率恢复为物理上限刷新率，避免误掉回低刷新率
		attempts = []drrAttempt{
			{flags: clearFlags, num: physNum, den: physDen, sdcFlags: baseSDC},
			{flags: clearFlags, num: physNum, den: physDen, sdcFlags: baseSDC | sdcAllowChanges},
		}
	}

	var lastCode uintptr
	applied := false
	for _, att := range attempts {
		paths[idx].Flags = att.flags
		paths[idx].TargetInfo.RefreshRateNum = att.num
		paths[idx].TargetInfo.RefreshRateDen = att.den
		rc, _, _ := procSetDisplayConfig.Call(
			uintptr(len(paths)),
			uintptr(unsafe.Pointer(&paths[0])),
			uintptr(len(modes)),
			uintptr(unsafe.Pointer(&modes[0])),
			uintptr(att.sdcFlags),
		)
		lastCode = rc
		if rc == 0 {
			applied = true
			break
		}
	}

	if !applied {
		if enable && physHz > 0 && physHz < 100 {
			return info, fmt.Errorf("开启系统动态刷新率失败（当前为 %dHz，需先设为高刷如 120Hz，code=%d）", physHz, lastCode)
		}
		action := "关闭"
		if enable {
			action = "开启"
		}
		return info, fmt.Errorf("%s系统动态刷新率失败 (code=%d)", action, lastCode)
	}

	after, err := GetInternalDisplayRefresh()
	if err != nil {
		return after, err
	}
	if after.DynamicRefreshEnabled != enable {
		if enable && physHz > 0 && physHz < 100 {
			return after, fmt.Errorf("当前为 %dHz，Windows 11 动态刷新率需在高刷档位下启用", physHz)
		}
		return after, fmt.Errorf("驱动已返回成功但动态刷新率仍为 %v（目标 %v）", after.DynamicRefreshEnabled, enable)
	}
	return after, nil
}
