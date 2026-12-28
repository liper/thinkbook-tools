//go:build windows

package hw

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"unsafe"

	"thinkbook-tools/internal/winreg"
)

// SmartSense 人体存在感应（HPD）与 CapsLock / NumLock 屏幕提示 OSD 底层控制：
//   - 读取：HKLM 键值普通用户可直接读取（免管理员权限）
//   - 写入：需管理员权限；LnvSST.dll / SmartSenseController.exe 与 LenovoUtilityService.exe
//           均通过 RegNotifyChangeKeyValue 实时监听对应键，写入后即时生效，无需重启服务。

const (
	smartSenseHPDRegPath = `SYSTEM\CurrentControlSet\Services\SmartSense\Parameters\HPD`
	vantageToastRegPath  = `SYSTEM\CurrentControlSet\Services\LenovoFnAndFunctionKeys\VantageToast`
	fnCapRegPath         = `SYSTEM\CurrentControlSet\Services\LenovoFnAndFunctionKeys\Capbility`
)

// SmartSenseHPDInfo 描述 SmartSense 人体存在感应（HPD）当前状态与参数。
type SmartSenseHPDInfo struct {
	Supported        bool   `json:"supported"`
	ServiceRunning   bool   `json:"serviceRunning"`
	SensorType       uint32 `json:"sensorType"`
	SensorLabel      string `json:"sensorLabel"`
	FacialRegistered bool   `json:"facialRegistered"`
	Approach         bool   `json:"approach"`
	ApproachDistance uint32 `json:"approachDistance"`
	PresentLeave     bool   `json:"presentLeave"`
	LeaveWait        uint32 `json:"leaveWait"`
	LeaveDistance    uint32 `json:"leaveDistance"`
	Video            bool   `json:"video"`
	ACIdleTimeout    uint32 `json:"acIdleTimeout"`
	DCIdleTimeout    uint32 `json:"dcIdleTimeout"`
	ACVideoTimeout   uint32 `json:"acVideoTimeout"`
	DCVideoTimeout   uint32 `json:"dcVideoTimeout"`
}

// KeyboardOSDInfo 描述 CapsLock / NumLock 屏幕浮层提示开关状态。
type KeyboardOSDInfo struct {
	Supported      bool `json:"supported"`
	ServiceRunning bool `json:"serviceRunning"`
	ShowCapsLock   bool `json:"showCapsLock"`
	ShowNumLock    bool `json:"showNumLock"`
	HasNumLockKey  bool `json:"hasNumLockKey"`
}

func hpdSensorLabel(sensorType uint32) string {
	switch sensorType {
	case 2:
		return "ToF / 红外融合感应"
	case 1:
		return "视觉人体感应"
	default:
		if sensorType > 0 {
			return fmt.Sprintf("传感器类型 %d", sensorType)
		}
		return "未知传感器"
	}
}

// NormalizeHPDField 将键名归一化并校验目标值范围，防止误写未知或越界参数。
func NormalizeHPDField(field string, value uint32) (string, error) {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "approach":
		if value > 1 {
			return "", fmt.Errorf("Approach 仅支持 0 或 1")
		}
		return "Approach", nil
	case "approachdistance", "approach_distance":
		if value < 1 || value > 3 {
			return "", fmt.Errorf("ApproachDistance 仅支持 1（近）~ 3（远）")
		}
		return "ApproachDistance", nil
	case "presentleave", "present_leave", "leave":
		if value > 1 {
			return "", fmt.Errorf("PresentLeave 仅支持 0 或 1")
		}
		return "PresentLeave", nil
	case "leavewait", "leave_wait":
		if value < 1 || value > 3 {
			return "", fmt.Errorf("LeaveWait 仅支持 1（短）~ 3（长）")
		}
		return "LeaveWait", nil
	case "leavedistance", "leave_distance":
		if value < 1 || value > 3 {
			return "", fmt.Errorf("LeaveDistance 仅支持 1（近）~ 3（远）")
		}
		return "LeaveDistance", nil
	case "video", "videopause", "video_pause":
		if value > 1 {
			return "", fmt.Errorf("Video 仅支持 0 或 1")
		}
		return "Video", nil
	case "acidletimeout", "ac_idle_timeout":
		if value < 60 || value > 7200 {
			return "", fmt.Errorf("ACIdleTimeout 需在 60 ~ 7200 秒之间")
		}
		return "ACIdleTimeout", nil
	case "dcidletimeout", "dc_idle_timeout":
		if value < 60 || value > 7200 {
			return "", fmt.Errorf("DCIdleTimeout 需在 60 ~ 7200 秒之间")
		}
		return "DCIdleTimeout", nil
	case "acvideotimeout", "ac_video_timeout":
		if value < 30 || value > 3600 {
			return "", fmt.Errorf("ACVideoTimeout 需在 30 ~ 3600 秒之间")
		}
		return "ACVideoTimeout", nil
	case "dcvideotimeout", "dc_video_timeout":
		if value < 30 || value > 3600 {
			return "", fmt.Errorf("DCVideoTimeout 需在 30 ~ 3600 秒之间")
		}
		return "DCVideoTimeout", nil
	default:
		return "", fmt.Errorf("不支持的 SmartSense HPD 参数: %s", field)
	}
}

// NormalizeOSDField 将 OSD 键名归一化为 ShowCapslkOSD 或 ShowNumlkOSD。
func NormalizeOSDField(field string) (regName string, cliKey string, label string, err error) {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "caps", "capslock", "showcapslkosd":
		return "ShowCapslkOSD", "caps", "CapsLock 大写锁定提示", nil
	case "num", "numlock", "shownumlkosd":
		return "ShowNumlkOSD", "num", "NumLock 数字锁定提示", nil
	default:
		return "", "", "", fmt.Errorf("不支持的 OSD 开关项: %s（可选: caps|num）", field)
	}
}

func isRegAccessDenied(err error) bool {
	return err != nil && strings.Contains(err.Error(), "code=5")
}

// GetSmartSenseHPD 免管理员读取当前 SmartSense 人体存在感应（HPD）配置。
func GetSmartSenseHPD() (SmartSenseHPDInfo, error) {
	var info SmartSenseHPDInfo
	info.ServiceRunning = isServiceRunning("SmartSense")

	k, err := winreg.Open(winreg.LocalMachine, smartSenseHPDRegPath, false)
	if err != nil {
		// 未安装 SmartSense 驱动时视为不支持，不视为致命错误
		if strings.Contains(err.Error(), "code=2") {
			return info, nil
		}
		return info, err
	}
	defer k.Close()

	capVal, hasCap := k.GetDWORD("Capability")
	info.Supported = hasCap && capVal != 0
	if st, ok := k.GetDWORD("SensorType"); ok {
		info.SensorType = st
		info.SensorLabel = hpdSensorLabel(st)
	}
	if v, ok := k.GetDWORD("FacialFeatureRegistered"); ok {
		info.FacialRegistered = v != 0
	}
	if v, ok := k.GetDWORD("Approach"); ok {
		info.Approach = v != 0
	}
	if v, ok := k.GetDWORD("ApproachDistance"); ok {
		info.ApproachDistance = v
	}
	if v, ok := k.GetDWORD("PresentLeave"); ok {
		info.PresentLeave = v != 0
	}
	if v, ok := k.GetDWORD("LeaveWait"); ok {
		info.LeaveWait = v
	}
	if v, ok := k.GetDWORD("LeaveDistance"); ok {
		info.LeaveDistance = v
	}
	if v, ok := k.GetDWORD("Video"); ok {
		info.Video = v != 0
	}
	if v, ok := k.GetDWORD("ACIdleTimeout"); ok {
		info.ACIdleTimeout = v
	}
	if v, ok := k.GetDWORD("DCIdleTimeout"); ok {
		info.DCIdleTimeout = v
	}
	if v, ok := k.GetDWORD("ACVideoTimeout"); ok {
		info.ACVideoTimeout = v
	}
	if v, ok := k.GetDWORD("DCVideoTimeout"); ok {
		info.DCVideoTimeout = v
	}
	return info, nil
}

// SetSmartSenseHPDField 写入单条 SmartSense HPD 配置（需管理员权限，写后服务实时监听生效）。
func SetSmartSenseHPDField(field string, value uint32) (SmartSenseHPDInfo, error) {
	regName, err := NormalizeHPDField(field, value)
	if err != nil {
		return SmartSenseHPDInfo{}, err
	}
	k, err := winreg.Open(winreg.LocalMachine, smartSenseHPDRegPath, true)
	if err != nil {
		if isRegAccessDenied(err) {
			return SmartSenseHPDInfo{}, ErrNeedAdminPrivilege
		}
		return SmartSenseHPDInfo{}, err
	}
	defer k.Close()

	if err := k.SetDWORD(regName, value); err != nil {
		if isRegAccessDenied(err) {
			return SmartSenseHPDInfo{}, ErrNeedAdminPrivilege
		}
		return SmartSenseHPDInfo{}, err
	}
	return GetSmartSenseHPD()
}

// GetKeyboardOSD 免管理员读取 CapsLock / NumLock 屏幕提示 OSD 开关状态。
func GetKeyboardOSD() (KeyboardOSDInfo, error) {
	var info KeyboardOSDInfo
	info.ServiceRunning = isServiceRunning("LenovoFnAndFunctionKeys")

	k, err := winreg.Open(winreg.LocalMachine, vantageToastRegPath, false)
	if err != nil {
		if strings.Contains(err.Error(), "code=2") {
			return info, nil
		}
		return info, err
	}
	defer k.Close()

	caps, hasCaps := k.GetDWORD("ShowCapslkOSD")
	num, hasNum := k.GetDWORD("ShowNumlkOSD")
	info.Supported = hasCaps || hasNum
	info.ShowCapsLock = caps != 0
	info.ShowNumLock = num != 0

	if capKey, capErr := winreg.Open(winreg.LocalMachine, fnCapRegPath, false); capErr == nil {
		defer capKey.Close()
		if v, ok := capKey.GetDWORD("SupportNumlkKey"); ok {
			info.HasNumLockKey = v != 0
		}
	}
	return info, nil
}

// SetKeyboardOSDField 写入 CapsLock 或 NumLock 屏幕提示 OSD 开关（需管理员权限，写后实时生效）。
func SetKeyboardOSDField(field string, enabled bool) (KeyboardOSDInfo, error) {
	regName, _, _, err := NormalizeOSDField(field)
	if err != nil {
		return KeyboardOSDInfo{}, err
	}
	k, err := winreg.Open(winreg.LocalMachine, vantageToastRegPath, true)
	if err != nil {
		if isRegAccessDenied(err) {
			return KeyboardOSDInfo{}, ErrNeedAdminPrivilege
		}
		return KeyboardOSDInfo{}, err
	}
	defer k.Close()

	var v uint32
	if enabled {
		v = 1
	}
	if err := k.SetDWORD(regName, v); err != nil {
		if isRegAccessDenied(err) {
			return KeyboardOSDInfo{}, ErrNeedAdminPrivilege
		}
		return KeyboardOSDInfo{}, err
	}
	return GetKeyboardOSD()
}

func launchElevatedSilentArgs(paramStr string) error {
	exePath, err := osExecutablePath()
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exePath)
	params, _ := syscall.UTF16PtrFromString(paramStr)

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

func osExecutablePath() (string, error) {
	var buf [syscall.MAX_PATH]uint16
	procGetModuleFileNameW := modKernel32.NewProc("GetModuleFileNameW")
	n, _, err := procGetModuleFileNameW.Call(0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return "", fmt.Errorf("获取当前程序路径失败: %w", err)
	}
	return syscall.UTF16ToString(buf[:n]), nil
}

// LaunchElevatedHPDSet 通过 UAC 按需提权静默修改单条 SmartSense HPD 配置并刷新界面。
func LaunchElevatedHPDSet(field string, value uint32) error {
	regName, err := NormalizeHPDField(field, value)
	if err != nil {
		return err
	}
	return launchElevatedSilentArgs(fmt.Sprintf("hpd set-silent %s %d", regName, value))
}

// LaunchElevatedOSDSet 通过 UAC 按需提权静默修改 CapsLock / NumLock OSD 开关并刷新界面。
func LaunchElevatedOSDSet(field string, enabled bool) error {
	_, cliKey, _, err := NormalizeOSDField(field)
	if err != nil {
		return err
	}
	val := "off"
	if enabled {
		val = "on"
	}
	return launchElevatedSilentArgs(fmt.Sprintf("osd set-silent %s %s", cliKey, val))
}
