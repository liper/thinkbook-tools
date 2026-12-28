//go:build windows

package hw

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unsafe"
)

const (
	wcsProfileManagementScopeCurrentUser = 1
	wcsClassMonitor                      = 0x6D6E7472 // 'mntr'
	cptICC                               = 0
	cpstNone                             = 0
	wcsProfileSubTypeDefault             = 0
)

var (
	procLocalFree = modKernel32.NewProc("LocalFree")

	// Windows 10 2004+ / Windows 11 现代色彩管线 API（直接驱动 MHC2 3x3 广色域矩阵与 VCGT LUT 实时生效）
	procColorProfileGetDisplayDefault        = modMscms.NewProc("ColorProfileGetDisplayDefault")
	procColorProfileGetDisplayList           = modMscms.NewProc("ColorProfileGetDisplayList")
	procColorProfileAddDisplayAssociation    = modMscms.NewProc("ColorProfileAddDisplayAssociation")
	procColorProfileSetDisplayDefaultAssoc   = modMscms.NewProc("ColorProfileSetDisplayDefaultAssociation")
	procWcsSetUsePerUserProfiles             = modMscms.NewProc("WcsSetUsePerUserProfiles")
	procWcsGetDefaultColorProfile            = modMscms.NewProc("WcsGetDefaultColorProfile")
	procWcsSetDefaultColorProfile            = modMscms.NewProc("WcsSetDefaultColorProfile")
	procWcsAssociateColorProfile             = modMscms.NewProc("WcsAssociateColorProfileWithDevice")
	procInstallColorProfileW                 = modMscms.NewProc("InstallColorProfileW")
	procWcsSetCalibrationMgmtState           = modMscms.NewProc("WcsSetCalibrationManagementState")
	procInternalRefreshCalibration           = modMscms.NewProc("InternalRefreshCalibration")
	procEnumColorProfilesW                   = modMscms.NewProc("EnumColorProfilesW")
)

type icmEnumTypeW struct {
	DwSize           uint32
	DwVersion        uint32
	DwFields         uint32
	PDeviceName      *uint16
	DwMediaType      uint32
	DwDitheringMode  uint32
	DwResolution     [2]uint32
	DwCMMType        uint32
	DwClass          uint32
	DwDataColorSpace uint32
	DwConnectionSp   uint32
	DwSignature      uint32
	DwPlatform       uint32
	DwProfileFlags   uint32
	DwManufacturer   uint32
	DwModel          uint32
	DwAttributes     [2]uint32
	DwRenderingInt   uint32
	DwCreator        uint32
	DwDeviceClass    uint32
}

const (
	enumTypeVersion = 0x0300
	etDeviceName    = 0x00000001
	etClass         = 0x00000020
)

// ColorProfileItem 描述单个已关联的显示器原厂/系统 ICC 色彩配置。
type ColorProfileItem struct {
	FileName string `json:"fileName"`
	Label    string `json:"label"`
	Tag      string `json:"tag"`
}

// DisplayColorInfo 描述内置屏原厂色彩配置文件状态。
type DisplayColorInfo struct {
	Available     bool               `json:"available"`
	MonitorName   string             `json:"monitorName"`
	DevicePath    string             `json:"devicePath"`
	DeviceKey     string             `json:"deviceKey"`
	ActiveProfile string             `json:"activeProfile"`
	Profiles      []ColorProfileItem `json:"profiles"`
}

func luidToUintptr(id luid) uintptr {
	return uintptr(uint64(id.LowPart) | (uint64(uint32(id.HighPart)) << 32))
}

func utf16PtrToString(p uintptr) string {
	if p == 0 {
		return ""
	}
	const maxLen = 512
	var out []uint16
	for i := 0; i < maxLen; i++ {
		ch := *(*uint16)(unsafe.Pointer(p + uintptr(i)*2))
		if ch == 0 {
			break
		}
		out = append(out, ch)
	}
	return syscall.UTF16ToString(out)
}

// resolveMonitorDeviceKey 通过 EnumDisplayDevicesW(gdiDevName, 0, &mon, 0) 获取 WCS 接口所需的注册表 DeviceKey，
// 形如 \Registry\Machine\System\CurrentControlSet\Control\Class\{4d36e96e-...}\0002。
func resolveMonitorDeviceKey(gdiDevName string) string {
	if gdiDevName == "" {
		return ""
	}
	devPtr, err := syscall.UTF16PtrFromString(gdiDevName)
	if err != nil {
		return ""
	}
	var mon displayDeviceW
	mon.Cb = uint32(unsafe.Sizeof(mon))
	ok, _, _ := procEnumDisplayDevicesW.Call(uintptr(unsafe.Pointer(devPtr)), 0, uintptr(unsafe.Pointer(&mon)), 0)
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(mon.DeviceKey[:])
}

func friendlyColorProfileLabel(fileName string) (label string, tag string, order int) {
	base := strings.TrimSuffix(fileName, filepath.Ext(fileName))
	up := strings.ToUpper(base)
	switch {
	case strings.HasSuffix(up, "_DEFAULT") || up == "DEFAULT":
		return "默认色彩（Default）", "Default", 10
	case strings.HasSuffix(up, "_NATIVE") || up == "NATIVE":
		return "原生色域（Native）", "Native", 20
	case strings.HasSuffix(up, "_SRGB") || up == "SRGB":
		return "sRGB（日常与网页）", "sRGB", 30
	case strings.HasSuffix(up, "_DISPLAYP3") || up == "DISPLAYP3":
		return "Display P3（创意设计）", "Display P3", 40
	case strings.HasSuffix(up, "_DCIP3") || up == "DCIP3":
		return "DCI-P3（影视观影）", "DCI-P3", 50
	case strings.HasSuffix(up, "_ADOBERGB") || up == "ADOBERGB":
		return "Adobe RGB（印刷修图）", "Adobe RGB", 60
	case strings.HasSuffix(up, "_REC709") || up == "REC709":
		return "Rec.709（视频剪辑）", "Rec.709", 70
	case strings.HasSuffix(up, "_DICOM_OFFICE") || up == "DICOM_OFFICE":
		return "办公护眼（DICOM Office）", "办公护眼", 80
	case strings.HasSuffix(up, "_DICOM_DIM") || up == "DICOM_DIM":
		return "暗光护眼（DICOM Dim）", "暗光护眼", 90
	default:
		return base, base, 100
	}
}

func modernGetDisplayDefaultProfile(adapterID luid, sourceID uint32) string {
	if procColorProfileGetDisplayDefault.Find() != nil {
		return ""
	}
	var namePtr uintptr
	hr, _, _ := procColorProfileGetDisplayDefault.Call(
		wcsProfileManagementScopeCurrentUser,
		luidToUintptr(adapterID),
		uintptr(sourceID),
		cptICC,
		cpstNone,
		uintptr(unsafe.Pointer(&namePtr)),
	)
	if int32(hr) < 0 || namePtr == 0 {
		return ""
	}
	defer procLocalFree.Call(namePtr)
	return filepath.Base(utf16PtrToString(namePtr))
}

func modernGetDisplayProfileList(adapterID luid, sourceID uint32) []string {
	if procColorProfileGetDisplayList.Find() != nil {
		return nil
	}
	var listPtr uintptr
	var count uint32
	hr, _, _ := procColorProfileGetDisplayList.Call(
		wcsProfileManagementScopeCurrentUser,
		luidToUintptr(adapterID),
		uintptr(sourceID),
		uintptr(unsafe.Pointer(&listPtr)),
		uintptr(unsafe.Pointer(&count)),
	)
	if int32(hr) < 0 || listPtr == 0 || count == 0 {
		return nil
	}
	defer procLocalFree.Call(listPtr)
	out := make([]string, 0, count)
	ptrSize := unsafe.Sizeof(uintptr(0))
	for i := uint32(0); i < count; i++ {
		strPtr := *(*uintptr)(unsafe.Pointer(listPtr + uintptr(i)*ptrSize))
		if name := filepath.Base(utf16PtrToString(strPtr)); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func wcsGetDefaultProfile(deviceKey string) string {
	if deviceKey == "" || procWcsGetDefaultColorProfile.Find() != nil {
		return ""
	}
	devPtr, err := syscall.UTF16PtrFromString(deviceKey)
	if err != nil {
		return ""
	}
	buf := make([]uint16, 260)
	ok, _, _ := procWcsGetDefaultColorProfile.Call(
		wcsProfileManagementScopeCurrentUser,
		uintptr(unsafe.Pointer(devPtr)),
		cptICC,
		cpstNone,
		wcsProfileSubTypeDefault,
		uintptr(len(buf)*2),
		uintptr(unsafe.Pointer(&buf[0])),
	)
	if ok == 0 {
		return ""
	}
	return filepath.Base(syscall.UTF16ToString(buf))
}

func enumAssociatedMonitorProfiles(deviceKey string) []string {
	if deviceKey == "" || procEnumColorProfilesW.Find() != nil {
		return nil
	}
	devPtr, err := syscall.UTF16PtrFromString(deviceKey)
	if err != nil {
		return nil
	}
	et := icmEnumTypeW{
		DwSize:      uint32(unsafe.Sizeof(icmEnumTypeW{})),
		DwVersion:   enumTypeVersion,
		DwFields:    etDeviceName | etClass,
		PDeviceName: devPtr,
		DwClass:     wcsClassMonitor,
	}
	var bufSize uint32
	var count uint32
	procEnumColorProfilesW.Call(0, uintptr(unsafe.Pointer(&et)), 0, uintptr(unsafe.Pointer(&bufSize)), uintptr(unsafe.Pointer(&count)))
	if bufSize < 4 {
		return nil
	}
	buf := make([]uint16, bufSize/2+2)
	ok, _, _ := procEnumColorProfilesW.Call(0, uintptr(unsafe.Pointer(&et)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bufSize)), uintptr(unsafe.Pointer(&count)))
	if ok == 0 {
		return nil
	}
	var res []string
	start := 0
	for i := 0; i < len(buf); i++ {
		if buf[i] == 0 {
			if i == start {
				break
			}
			name := filepath.Base(syscall.UTF16ToString(buf[start:i]))
			if name != "" {
				res = append(res, name)
			}
			start = i + 1
		}
	}
	return res
}

func discoverFactoryCalibrationProfiles() map[string]string {
	dirs := []string{
		`C:\ProgramData\Lenovo\SmartColorAddin\AddinData\icc\ColorCalibration`,
	}
	found := make(map[string]string)
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext == ".icm" || ext == ".icc" {
				found[strings.ToLower(e.Name())] = filepath.Join(dir, e.Name())
			}
		}
	}
	return found
}

// GetDisplayColorInfo 获取内置屏已关联的色彩配置文件及当前默认配置（免管理员权限）。
func GetDisplayColorInfo() (DisplayColorInfo, error) {
	adapterID, sourceID, _, gdiDevName, devPath, friendly, _, ok := findInternalMonitorTarget()
	if !ok {
		return DisplayColorInfo{}, fmt.Errorf("未检测到活动内置屏")
	}
	devKey := resolveMonitorDeviceKey(gdiDevName)

	// 优先使用 Windows 11 原生 ColorProfile* API，回退 WCS DeviceKey API
	active := modernGetDisplayDefaultProfile(adapterID, sourceID)
	if active == "" {
		active = wcsGetDefaultProfile(devKey)
	}
	names := modernGetDisplayProfileList(adapterID, sourceID)
	if len(names) == 0 {
		names = enumAssociatedMonitorProfiles(devKey)
	}

	// 补充原厂目录中匹配当前面板 ID（如 LEN8AD7 -> 8AD7）的 .icm 文件
	panelToken := ""
	parts := strings.Split(devPath, "#")
	if len(parts) >= 2 && len(parts[1]) >= 4 {
		panelToken = strings.ToUpper(parts[1][len(parts[1])-4:])
	}

	seen := make(map[string]struct{}, len(names))
	var rawList []string
	for _, n := range names {
		key := strings.ToLower(n)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		rawList = append(rawList, n)
	}
	if active != "" {
		key := strings.ToLower(active)
		if _, dup := seen[key]; !dup {
			seen[key] = struct{}{}
			rawList = append(rawList, active)
		}
	}
	for k, full := range discoverFactoryCalibrationProfiles() {
		if _, dup := seen[k]; dup {
			continue
		}
		base := filepath.Base(full)
		if panelToken == "" || strings.Contains(strings.ToUpper(base), panelToken) {
			seen[k] = struct{}{}
			rawList = append(rawList, base)
		}
	}

	type sortableItem struct {
		item  ColorProfileItem
		order int
	}
	items := make([]sortableItem, 0, len(rawList))
	for _, fn := range rawList {
		lbl, tag, ord := friendlyColorProfileLabel(fn)
		items = append(items, sortableItem{
			item:  ColorProfileItem{FileName: fn, Label: lbl, Tag: tag},
			order: ord,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].order != items[j].order {
			return items[i].order < items[j].order
		}
		return strings.ToLower(items[i].item.FileName) < strings.ToLower(items[j].item.FileName)
	})

	profiles := make([]ColorProfileItem, 0, len(items))
	for _, it := range items {
		profiles = append(profiles, it.item)
	}
	if active == "" && len(profiles) > 0 {
		active = profiles[0].FileName
	}

	return DisplayColorInfo{
		Available:     len(profiles) > 0,
		MonitorName:   friendly,
		DevicePath:    devPath,
		DeviceKey:     devKey,
		ActiveProfile: active,
		Profiles:      profiles,
	}, nil
}

// SetDisplayColorProfile 通过 Windows 11 原生 ColorProfile API + WCS DeviceKey 免管理员切换内置屏默认色彩配置，
// 立即生效 MHC2 硬件广色域矩阵与 VCGT 校准曲线。
func SetDisplayColorProfile(fileName string) (DisplayColorInfo, error) {
	fileName = filepath.Base(strings.TrimSpace(fileName))
	if fileName == "" {
		return DisplayColorInfo{}, fmt.Errorf("色彩配置文件名不能为空")
	}
	adapterID, sourceID, _, gdiDevName, _, _, _, ok := findInternalMonitorTarget()
	if !ok {
		return DisplayColorInfo{}, fmt.Errorf("未检测到活动内置屏")
	}
	devKey := resolveMonitorDeviceKey(gdiDevName)

	// 若尚未安装在系统 color 目录但存在于原厂校色目录，先安装该配置
	spoolPath := filepath.Join(os.Getenv("SystemRoot"), "System32", "spool", "drivers", "color", fileName)
	if _, statErr := os.Stat(spoolPath); statErr != nil {
		if src, found := discoverFactoryCalibrationProfiles()[strings.ToLower(fileName)]; found && procInstallColorProfileW.Find() == nil {
			if srcPtr, err := syscall.UTF16PtrFromString(src); err == nil {
				procInstallColorProfileW.Call(0, uintptr(unsafe.Pointer(srcPtr)))
			}
		}
	}

	profPtr, err := syscall.UTF16PtrFromString(fileName)
	if err != nil {
		return DisplayColorInfo{}, err
	}

	// 确保当前显示器启用每用户色彩配置
	if devKey != "" && procWcsSetUsePerUserProfiles.Find() == nil {
		if keyPtr, kErr := syscall.UTF16PtrFromString(devKey); kErr == nil {
			procWcsSetUsePerUserProfiles.Call(uintptr(unsafe.Pointer(keyPtr)), wcsClassMonitor, 1)
		}
	}

	applied := false
	var lastErr error

	// 路径 1（优先）：Windows 10 2004+ / Windows 11 原生现代显示色彩管线 API（直接驱动 MHC2 + VCGT 即时硬件切换）
	if procColorProfileSetDisplayDefaultAssoc.Find() == nil {
		luidVal := luidToUintptr(adapterID)
		if procColorProfileAddDisplayAssociation.Find() == nil {
			procColorProfileAddDisplayAssociation.Call(
				wcsProfileManagementScopeCurrentUser,
				uintptr(unsafe.Pointer(profPtr)),
				luidVal,
				uintptr(sourceID),
				1, // setAsDefault = TRUE
				0, // associateAsAdvancedColor = FALSE
			)
		}
		hr, _, _ := procColorProfileSetDisplayDefaultAssoc.Call(
			wcsProfileManagementScopeCurrentUser,
			uintptr(unsafe.Pointer(profPtr)),
			cptICC,
			cpstNone,
			luidVal,
			uintptr(sourceID),
		)
		if int32(hr) >= 0 {
			applied = true
		} else {
			lastErr = fmt.Errorf("ColorProfileSetDisplayDefaultAssociation 失败 (hr=0x%08X)", uint32(hr))
		}
	}

	// 路径 2（兼容 Win10 早期版本 / 同步 WCS 注册表状态）：使用正确的 DeviceKey
	if devKey != "" && procWcsSetDefaultColorProfile.Find() == nil {
		if keyPtr, kErr := syscall.UTF16PtrFromString(devKey); kErr == nil {
			if procWcsAssociateColorProfile.Find() == nil {
				procWcsAssociateColorProfile.Call(
					wcsProfileManagementScopeCurrentUser,
					uintptr(unsafe.Pointer(profPtr)),
					uintptr(unsafe.Pointer(keyPtr)),
				)
			}
			rc, _, callErr := procWcsSetDefaultColorProfile.Call(
				wcsProfileManagementScopeCurrentUser,
				uintptr(unsafe.Pointer(keyPtr)),
				cptICC,
				cpstNone,
				wcsProfileSubTypeDefault,
				uintptr(unsafe.Pointer(profPtr)),
			)
			if rc != 0 {
				applied = true
			} else if !applied {
				lastErr = fmt.Errorf("WcsSetDefaultColorProfile 失败: %w", callErr)
			}
		}
	}

	if !applied {
		if lastErr != nil {
			return DisplayColorInfo{}, lastErr
		}
		return DisplayColorInfo{}, fmt.Errorf("切换色彩配置 %s 失败", fileName)
	}

	// 触发系统校准重载，保证 VCGT 与 MHC2 立即生效
	if procWcsSetCalibrationMgmtState.Find() == nil {
		procWcsSetCalibrationMgmtState.Call(1)
	}
	if procInternalRefreshCalibration.Find() == nil {
		procInternalRefreshCalibration.Call(0, 0)
	}

	return GetDisplayColorInfo()
}
