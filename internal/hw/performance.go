//go:build windows

package hw

import (
	"fmt"
	"time"
	"unsafe"
)

const (
	ioctlEnergyDYTC = 0x8310213C

	dytcCmdQuery          uint32 = 0x00000000
	dytcCmdGet            uint32 = 0x00000002
	dytcCmdSetQuiet       uint32 = 0x0013B001 // MMC (0xB) + LOW_POWER (0x3) + VALID
	dytcCmdSetBalanced    uint32 = 0x000FB001 // MMC (0xB) + BALANCE   (0xF)
	dytcCmdSetPerformance uint32 = 0x0012B001 // MMC (0xB) + PERFORM   (0x2) + VALID

	dytcModePerform  uint8 = 0x2
	dytcModeLowPower uint8 = 0x3
	dytcModeBalance  uint8 = 0xF
)

type PerfMode int

const (
	PerfUnknown PerfMode = iota
	PerfQuiet
	PerfBalanced
	PerfPerformance
)

func (m PerfMode) Label() string {
	switch m {
	case PerfQuiet:
		return "节能模式"
	case PerfBalanced:
		return "智能模式"
	case PerfPerformance:
		return "性能模式"
	default:
		return "未知状态"
	}
}

// ShortLabel 返回紧凑模式名，用于托盘标题等宽度受限的展示位置。
func (m PerfMode) ShortLabel() string {
	switch m {
	case PerfQuiet:
		return "节能"
	case PerfBalanced:
		return "智能"
	case PerfPerformance:
		return "性能"
	default:
		return "未知"
	}
}

func (m PerfMode) Description() string {
	switch m {
	case PerfQuiet:
		return "节能模式（静音省电、延长续航）"
	case PerfBalanced:
		return "智能模式（平衡性能与散热）"
	case PerfPerformance:
		return "性能模式（释放更高功耗与性能）"
	default:
		return "无法读取性能模式"
	}
}

type GUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

func (g GUID) String() string {
	return fmt.Sprintf("%08x-%04x-%04x-%02x%02x-%02x%02x%02x%02x%02x%02x",
		g.Data1, g.Data2, g.Data3,
		g.Data4[0], g.Data4[1],
		g.Data4[2], g.Data4[3], g.Data4[4], g.Data4[5], g.Data4[6], g.Data4[7])
}

var (
	// Windows 10/11 电源模式 Overlay GUID
	guidOverlayQuiet       = GUID{0x961cc777, 0x2547, 0x4f9d, [8]byte{0x81, 0x74, 0x7d, 0x86, 0x18, 0x1b, 0x8a, 0x7a}}
	guidOverlayBalanced    = GUID{} // 00000000-0000-0000-0000-000000000000
	guidOverlayPerformance = GUID{0xded574b5, 0x45a0, 0x4f42, [8]byte{0x87, 0x37, 0x46, 0x34, 0x5c, 0x09, 0xc2, 0x38}}

	procPowerGetEffectiveOverlayScheme = modPowrProf.NewProc("PowerGetEffectiveOverlayScheme")
	procPowerSetActiveOverlayScheme    = modPowrProf.NewProc("PowerSetActiveOverlayScheme")
)

type PerfModeInfo struct {
	Mode         PerfMode
	OverlayMode  PerfMode
	OverlayGUID  GUID
	OverlayAvail bool
	DYTCRaw      uint32
	DYTCFunc     uint8
	DYTCMode     uint8
	DYTCAvail    bool
}

func perfModeFromOverlayGUID(g GUID) PerfMode {
	switch g {
	case guidOverlayQuiet:
		return PerfQuiet
	case guidOverlayBalanced:
		return PerfBalanced
	case guidOverlayPerformance:
		return PerfPerformance
	default:
		return PerfUnknown
	}
}

func overlayGUIDForPerfMode(m PerfMode) (GUID, bool) {
	switch m {
	case PerfQuiet:
		return guidOverlayQuiet, true
	case PerfBalanced:
		return guidOverlayBalanced, true
	case PerfPerformance:
		return guidOverlayPerformance, true
	default:
		return GUID{}, false
	}
}

func dytcCmdForPerfMode(m PerfMode) (uint32, bool) {
	switch m {
	case PerfQuiet:
		return dytcCmdSetQuiet, true
	case PerfBalanced:
		return dytcCmdSetBalanced, true
	case PerfPerformance:
		return dytcCmdSetPerformance, true
	default:
		return 0, false
	}
}

func parseRawDYTC(raw uint32) (mode PerfMode, fn uint8, rawMode uint8) {
	fn = uint8((raw >> 8) & 0xF)
	rawMode = uint8((raw >> 12) & 0xF)
	switch rawMode {
	case dytcModeLowPower:
		mode = PerfQuiet
	case dytcModeBalance:
		mode = PerfBalanced
	case dytcModePerform:
		mode = PerfPerformance
	default:
		mode = PerfUnknown
	}
	return mode, fn, rawMode
}

func getOverlayScheme() (GUID, error) {
	if err := procPowerGetEffectiveOverlayScheme.Find(); err != nil {
		return GUID{}, err
	}
	var g GUID
	ret, _, _ := procPowerGetEffectiveOverlayScheme.Call(uintptr(unsafe.Pointer(&g)))
	if ret != 0 {
		return GUID{}, fmt.Errorf("PowerGetEffectiveOverlayScheme 失败 (code=%d)", ret)
	}
	return g, nil
}

func setOverlayScheme(g GUID) error {
	if err := procPowerSetActiveOverlayScheme.Find(); err != nil {
		return err
	}
	ret, _, _ := procPowerSetActiveOverlayScheme.Call(uintptr(unsafe.Pointer(&g)))
	if ret != 0 {
		return fmt.Errorf("PowerSetActiveOverlayScheme 失败 (code=%d)", ret)
	}
	return nil
}

// GetPerformanceMode 读取当前性能模式。
// 优先以硬件 DYTC（\\.\EnergyDrv 0x8310213C）状态为准，驱动不可用时回退至 Windows 电源模式 Overlay。
func GetPerformanceMode() (PerfModeInfo, error) {
	var info PerfModeInfo

	g, overlayErr := getOverlayScheme()
	if overlayErr == nil {
		info.OverlayAvail = true
		info.OverlayGUID = g
		info.OverlayMode = perfModeFromOverlayGUID(g)
	}

	raw, dytcErr := sendEnergyIOCTL(ioctlEnergyDYTC, dytcCmdGet)
	if dytcErr == nil {
		info.DYTCAvail = true
		info.DYTCRaw = raw
		dMode, fn, rawMode := parseRawDYTC(raw)
		info.DYTCFunc = fn
		info.DYTCMode = rawMode
		if dMode != PerfUnknown {
			info.Mode = dMode
		}
	}

	if info.Mode == PerfUnknown && info.OverlayMode != PerfUnknown {
		info.Mode = info.OverlayMode
	}

	if !info.DYTCAvail && !info.OverlayAvail {
		return info, fmt.Errorf("读取性能模式失败（DYTC: %v; Windows 电源模式: %v）", dytcErr, overlayErr)
	}
	return info, nil
}

// SetPerformanceMode 双路联动切换性能模式：
// 1. 先切换 Windows 电源模式 Overlay（生效系统调度/EPP，并在联想服务在线时自动联动硬件 DYTC）；
// 2. 再回读硬件 DYTC，若未跟随变更（如已关闭/卸载联想服务），直接补发 DYTC_SET 确保硬件功耗墙生效。
func SetPerformanceMode(target PerfMode) (PerfModeInfo, error) {
	guid, ok := overlayGUIDForPerfMode(target)
	if !ok {
		return PerfModeInfo{Mode: PerfUnknown}, fmt.Errorf("不支持的目标性能模式")
	}
	dytcCmd, _ := dytcCmdForPerfMode(target)

	overlayErr := setOverlayScheme(guid)

	// 留出短暂时间让系统电源策略与硬件服务完成联动
	time.Sleep(150 * time.Millisecond)

	var dytcErr error
	raw, err := sendEnergyIOCTL(ioctlEnergyDYTC, dytcCmdGet)
	if err != nil {
		dytcErr = err
	} else {
		curMode, _, _ := parseRawDYTC(raw)
		if curMode != target {
			if _, err := sendEnergyIOCTL(ioctlEnergyDYTC, dytcCmd); err != nil {
				dytcErr = err
			} else {
				time.Sleep(100 * time.Millisecond)
			}
		}
	}

	info, readErr := GetPerformanceMode()
	if overlayErr != nil && dytcErr != nil {
		return info, fmt.Errorf("切换性能模式失败（Windows 电源模式: %v; DYTC: %v）", overlayErr, dytcErr)
	}
	if readErr != nil {
		return info, readErr
	}
	return info, nil
}
