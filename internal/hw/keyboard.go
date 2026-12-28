//go:build windows

package hw

import (
	"fmt"
	"time"
)

const (
	// 键盘背光 KBLC IOCTL（\\.\EnergyDrv）
	ioctlEnergyKBLC = 0x83102144

	kblcCmdGetCap       uint32 = 0x01
	kblcCmdGet1Level    uint32 = 0x12
	kblcCmdGet2Levels   uint32 = 0x22
	kblcCmdGet2LvAuto   uint32 = 0x32
	kblcCmdSet1LevelOff uint32 = 0x00000013
	kblcCmdSet1LevelOn  uint32 = 0x00010013
	kblcCmdSet2LvOff    uint32 = 0x00000023
	kblcCmdSet2LvLow    uint32 = 0x00010023
	kblcCmdSet2LvHigh   uint32 = 0x00020023
	kblcCmdSetAutoOff   uint32 = 0x00000033
	kblcCmdSetAutoLow   uint32 = 0x00010033
	kblcCmdSetAutoHigh  uint32 = 0x00020033
	kblcCmdSetAutoMode  uint32 = 0x00030033

	// 旧式单档键盘背光（HALS/SALS 0x831020E8 兜底）
	bitHalsLegacyBacklightSupported = 4
	bitHalsLegacyBacklightEnabled   = 5
	cmdSalsLegacyBacklightOn        = 0x08
	cmdSalsLegacyBacklightOff       = 0x09
)

// BacklightMode 表示键盘背光档位。
type BacklightMode int

const (
	BacklightUnknown BacklightMode = iota
	BacklightOff
	BacklightLow
	BacklightHigh
	BacklightAuto
)

func (m BacklightMode) Key() string {
	switch m {
	case BacklightOff:
		return "off"
	case BacklightLow:
		return "low"
	case BacklightHigh:
		return "high"
	case BacklightAuto:
		return "auto"
	default:
		return "unknown"
	}
}

func (m BacklightMode) Label() string {
	switch m {
	case BacklightOff:
		return "关闭"
	case BacklightLow:
		return "低亮"
	case BacklightHigh:
		return "高亮"
	case BacklightAuto:
		return "自动"
	default:
		return "未知"
	}
}

func ParseBacklightMode(s string) (BacklightMode, bool) {
	switch s {
	case "off", "0":
		return BacklightOff, true
	case "low", "1", "level1", "on":
		return BacklightLow, true
	case "high", "2", "level2":
		return BacklightHigh, true
	case "auto", "3":
		return BacklightAuto, true
	default:
		return BacklightUnknown, false
	}
}

// BacklightCapability 表示硬件支持的背光类型。
type BacklightCapability int

const (
	BacklightCapNone BacklightCapability = iota
	BacklightCapOneLevel
	BacklightCapTwoLevels
	BacklightCapTwoLevelsAuto
)

// KeyboardBacklightInfo 描述键盘背光当前状态与硬件能力。
type KeyboardBacklightInfo struct {
	Supported   bool
	Capability  BacklightCapability
	Mode        BacklightMode
	DisabledOff bool
	AutoSupport bool
	MaxLevel    int // 1 或 2
	LegacyHALS  bool
	CapRaw      uint32
	StatusRaw   uint32
}

func parseKBLCCapability(raw uint32) (BacklightCapability, bool) {
	if raw&0x1 == 0 {
		return BacklightCapNone, false
	}
	code := (raw >> 1) & 0xFFFF
	switch code {
	case 1:
		return BacklightCapOneLevel, true
	case 2:
		return BacklightCapTwoLevels, true
	case 3, 4:
		return BacklightCapTwoLevelsAuto, true
	default:
		if code > 0 {
			return BacklightCapTwoLevels, true
		}
		return BacklightCapNone, false
	}
}

// parseKBLCStatus 解析 IOCTL 0x83102144（cmd=0x12/0x22/0x32）的返回值：
// Bit 0 = 1 表示有效；右移 1 位后低 15 位（& 0x7FFF）为档位：
//   - 0x32（TwoLevelsAuto）：0x00010001=Off, 0x00010003=Low, 0x00010005=High, 0x00010007=Auto
//   - 0x22（TwoLevels）：0x00000001=Off, 0x00000003=Low, 0x00000005=High
//   - 0x12（OneLevel）：0x00000001=Off, 0x00000003=Low
func parseKBLCStatus(cap BacklightCapability, raw uint32) (mode BacklightMode, disabledOff bool, ok bool) {
	if raw&0x1 == 0 {
		return BacklightUnknown, false, false
	}
	shifted := raw >> 1
	lv := shifted & 0x7FFF
	switch cap {
	case BacklightCapOneLevel:
		if lv == 0 {
			return BacklightOff, false, true
		}
		return BacklightLow, false, true
	case BacklightCapTwoLevels:
		switch lv {
		case 0:
			return BacklightOff, false, true
		case 1:
			return BacklightLow, false, true
		case 2:
			return BacklightHigh, false, true
		default:
			return BacklightUnknown, false, false
		}
	case BacklightCapTwoLevelsAuto:
		// Bit 16 of raw（即 shifted 的 Bit 15 = 0x8000）表示固件当前启用自动/三态扩展协议
		switch lv {
		case 0:
			return BacklightOff, false, true
		case 1:
			return BacklightLow, false, true
		case 2:
			return BacklightHigh, false, true
		case 3:
			return BacklightAuto, false, true
		default:
			return BacklightUnknown, false, false
		}
	default:
		return BacklightUnknown, false, false
	}
}

func kblcQueryCmd(cap BacklightCapability) uint32 {
	switch cap {
	case BacklightCapOneLevel:
		return kblcCmdGet1Level
	case BacklightCapTwoLevels:
		return kblcCmdGet2Levels
	case BacklightCapTwoLevelsAuto:
		return kblcCmdGet2LvAuto
	default:
		return 0
	}
}

func kblcSetCmd(cap BacklightCapability, target BacklightMode) (uint32, bool) {
	switch cap {
	case BacklightCapOneLevel:
		switch target {
		case BacklightOff:
			return kblcCmdSet1LevelOff, true
		case BacklightLow, BacklightHigh:
			return kblcCmdSet1LevelOn, true
		}
	case BacklightCapTwoLevels:
		switch target {
		case BacklightOff:
			return kblcCmdSet2LvOff, true
		case BacklightLow:
			return kblcCmdSet2LvLow, true
		case BacklightHigh:
			return kblcCmdSet2LvHigh, true
		}
	case BacklightCapTwoLevelsAuto:
		switch target {
		case BacklightOff:
			return kblcCmdSetAutoOff, true
		case BacklightLow:
			return kblcCmdSetAutoLow, true
		case BacklightHigh:
			return kblcCmdSetAutoHigh, true
		case BacklightAuto:
			return kblcCmdSetAutoMode, true
		}
	}
	return 0, false
}

// GetKeyboardBacklight 查询键盘背光能力与当前档位（免管理员权限）。
func GetKeyboardBacklight() (KeyboardBacklightInfo, error) {
	capRaw, err := sendEnergyIOCTL(ioctlEnergyKBLC, kblcCmdGetCap)
	if err == nil {
		if capType, ok := parseKBLCCapability(capRaw); ok {
			info := KeyboardBacklightInfo{
				Supported:   true,
				Capability:  capType,
				CapRaw:      capRaw,
				AutoSupport: capType == BacklightCapTwoLevelsAuto,
				MaxLevel:    2,
			}
			if capType == BacklightCapOneLevel {
				info.MaxLevel = 1
			}
			qCmd := kblcQueryCmd(capType)
			stRaw, stErr := sendEnergyIOCTL(ioctlEnergyKBLC, qCmd)
			if stErr != nil {
				return info, stErr
			}
			// 若支持 Auto 机型当前处于 0x22 子态（0x32 返回 0），自动回退读取 0x22
			if capType == BacklightCapTwoLevelsAuto && stRaw&0x1 == 0 {
				if fbRaw, fbErr := sendEnergyIOCTL(ioctlEnergyKBLC, kblcCmdGet2Levels); fbErr == nil && fbRaw&0x1 != 0 {
					stRaw = fbRaw
				}
			}
			info.StatusRaw = stRaw
			mode, disabledOff, parsed := parseKBLCStatus(capType, stRaw)
			if parsed {
				info.Mode = mode
				info.DisabledOff = disabledOff
			}
			return info, nil
		}
	}

	// 回退旧式 HALS 1 档背光位（Bit 4/5）
	halsRaw, halsErr := sendEnergyIOCTL(ioctlEnergySettings, cmdHalsQuery)
	if halsErr != nil {
		if err != nil {
			return KeyboardBacklightInfo{}, err
		}
		return KeyboardBacklightInfo{}, halsErr
	}
	if halsRaw&(1<<bitHalsLegacyBacklightSupported) != 0 {
		mode := BacklightOff
		if halsRaw&(1<<bitHalsLegacyBacklightEnabled) != 0 {
			mode = BacklightLow
		}
		return KeyboardBacklightInfo{
			Supported:  true,
			Capability: BacklightCapOneLevel,
			Mode:       mode,
			MaxLevel:   1,
			LegacyHALS: true,
			StatusRaw:  halsRaw,
		}, nil
	}
	return KeyboardBacklightInfo{Supported: false, CapRaw: capRaw}, nil
}

// SetKeyboardBacklight 切换键盘背光档位，并回读确认生效。
func SetKeyboardBacklight(target BacklightMode) (KeyboardBacklightInfo, error) {
	cur, err := GetKeyboardBacklight()
	if err != nil {
		return KeyboardBacklightInfo{}, err
	}
	if !cur.Supported {
		return cur, fmt.Errorf("当前硬件不支持键盘背光控制")
	}

	if cur.LegacyHALS {
		cmd := uint32(cmdSalsLegacyBacklightOff)
		want := BacklightOff
		if target != BacklightOff {
			cmd = cmdSalsLegacyBacklightOn
			want = BacklightLow
		}
		if _, err := sendEnergyIOCTL(ioctlEnergySettings, cmd); err != nil {
			return cur, err
		}
		for i := 0; i < 6; i++ {
			time.Sleep(50 * time.Millisecond)
			if next, err := GetKeyboardBacklight(); err == nil && next.Mode == want {
				return next, nil
			}
		}
		return GetKeyboardBacklight()
	}

	setCmd, ok := kblcSetCmd(cur.Capability, target)
	if !ok {
		return cur, fmt.Errorf("当前键盘背光不支持档位：%s", target.Label())
	}
	if _, err := sendEnergyIOCTL(ioctlEnergyKBLC, setCmd); err != nil {
		return cur, err
	}

	// 参照官方实现：发送后轮询回读最多 10 次 × 50ms 确认硬件状态同步
	for i := 0; i < 10; i++ {
		time.Sleep(50 * time.Millisecond)
		next, readErr := GetKeyboardBacklight()
		if readErr == nil && next.Mode == target {
			return next, nil
		}
	}
	return GetKeyboardBacklight()
}
