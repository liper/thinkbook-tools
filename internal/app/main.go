//go:build windows

package app

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"thinkbook-tools/internal/applog"
	"thinkbook-tools/internal/hw"
	"thinkbook-tools/internal/reminder"
)

const (
	attachParentProcess = ^uintptr(0) // (DWORD)-1
	fileTypeUnknown     = 0
)

var (
	procAttachConsole = modKernel32.NewProc("AttachConsole")
	procGetFileType   = modKernel32.NewProc("GetFileType")
)

func hasValidStdHandle(which int) bool {
	h, err := syscall.GetStdHandle(which)
	if err != nil || h == 0 || h == syscall.InvalidHandle {
		return false
	}
	ft, _, _ := procGetFileType.Call(uintptr(h))
	return ft != fileTypeUnknown
}

func attachParentConsole() {
	stdoutOK := hasValidStdHandle(syscall.STD_OUTPUT_HANDLE)
	stderrOK := hasValidStdHandle(syscall.STD_ERROR_HANDLE)
	if stdoutOK && stderrOK {
		return
	}
	ret, _, _ := procAttachConsole.Call(attachParentProcess)
	if ret == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		if !stdoutOK {
			os.Stdout = f
		}
		if !stderrOK {
			os.Stderr = f
		}
	}
}

func runFlipSetSilent(mode string) int {
	_ = applog.Init()
	var target bool
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "on", "1", "true", "enable":
		target = true
	case "off", "0", "false", "disable":
		target = false
	default:
		info, err := hw.GetFlipToBoot()
		if err != nil {
			applog.Warnf("flip", "elevated read failed: %v", err)
			publishUINoticeWithMask(uiNoticePayload{
				Title:    "开盖开机",
				PillText: "读取失败",
				PillTone: "danger",
				Message:  "无法读取开盖开机状态：" + err.Error(),
			}, reloadMaskFlip)
			return 1
		}
		target = !info.Enabled
	}

	next, err := hw.SetFlipToBoot(target)
	if err != nil {
		applog.Warnf("flip", "elevated set target=%v failed: %v", target, err)
		publishUINoticeWithMask(uiNoticePayload{
			Title:    "开盖开机",
			PillText: "切换失败",
			PillTone: "danger",
			Message:  "切换失败：" + err.Error(),
		}, reloadMaskFlip)
		return 1
	}
	applog.Infof("flip", "elevated updated flipToBoot=%v", next.Enabled)
	notifyTrayReload(reloadMaskHardware)
	action := "关闭"
	if next.Enabled {
		action = "开启"
	}
	publishUINoticeWithMask(uiNoticePayload{
		Title:    "开盖开机",
		PillText: "已更新",
		PillTone: "success",
		Message:  fmt.Sprintf("已将「开盖开机」设为%s。", action),
	}, reloadMaskFlip)
	return 0
}

func runBiosSetGUIDialog(name, value string) int {
	_ = applog.Init()
	meta, err := hw.ValidateBiosEdit(name, value)
	if err != nil {
		applog.Warnf("bios", "elevated validate %s=%s failed: %v", name, value, err)
		publishUINoticeWithMask(uiNoticePayload{
			Title:    "BIOS 设置",
			PillText: "无法修改",
			PillTone: "danger",
			Message:  err.Error(),
		}, reloadMaskBios)
		return 1
	}

	curVal := "未知"
	if items, listErr := hw.ListBiosSettings(); listErr == nil {
		for _, it := range items {
			if it.Name == name {
				curVal = it.Value
				break
			}
		}
	}

	targetAction := "关闭"
	if strings.EqualFold(value, meta.OnValue) || (value != meta.OffValue && !strings.EqualFold(value, "Disable") && !strings.EqualFold(value, "Disabled")) {
		targetAction = "开启"
	}

	item, err := hw.SetBiosSetting(name, value)
	if err != nil {
		applog.Warnf("bios", "elevated set %s=%s failed: %v", name, value, err)
		publishUINoticeWithMask(uiNoticePayload{
			Title:    "修改 BIOS 失败",
			PillText: "操作失败",
			PillTone: "danger",
			Message:  err.Error(),
		}, reloadMaskBios)
		return 1
	}
	applog.Infof("bios", "elevated updated %s: %s -> %s (pendingReboot=%v)", name, curVal, item.Value, item.PendingReboot)
	publishUINoticeWithMask(uiNoticePayload{
		Title:       "BIOS 设置",
		PillText:    "需重启生效",
		PillTone:    "accent",
		Message:     fmt.Sprintf("已将「%s」设为%s。", meta.Label, targetAction),
		Detail:      "请重启电脑使设置生效。",
		Action:      "biosReboot",
		ActionLabel: "立即重启",
	}, reloadMaskBios)
	return 0
}

func runCLI(args []string) int {
	cmd := strings.ToLower(strings.TrimSpace(args[0]))
	if cmd == "ui" || cmd == "--ui" || cmd == "window" {
		page := ""
		if len(args) > 1 {
			page = args[1]
		}
		return runSettingsWindow(page)
	}
	if cmd == "flip" && len(args) > 1 && strings.ToLower(strings.TrimSpace(args[1])) == "gui" {
		return runFlipSetSilent("toggle")
	}
	if cmd == "flip" && len(args) >= 3 && strings.ToLower(strings.TrimSpace(args[1])) == "set-silent" {
		return runFlipSetSilent(args[2])
	}
	if cmd == "bios" && len(args) >= 4 && strings.ToLower(strings.TrimSpace(args[1])) == "set-gui" {
		return runBiosSetGUIDialog(strings.TrimSpace(args[2]), strings.TrimSpace(args[3]))
	}
	if cmd == "bios" && len(args) >= 2 && strings.ToLower(strings.TrimSpace(args[1])) == "probe-silent" {
		_ = applog.Init()
		cache, err := hw.ProbeBiosCapabilities()
		if err != nil {
			applog.Warnf("bios", "elevated probe failed: %v", err)
			publishUINoticeWithMask(uiNoticePayload{
				Title:    "BIOS 探测失败",
				PillText: "探测失败",
				PillTone: "danger",
				Message:  err.Error(),
			}, reloadMaskBios)
			return 1
		}
		writable, unsupported := 0, 0
		for _, c := range cache.Items {
			if c.Writable {
				writable++
			} else {
				unsupported++
			}
		}
		applog.Infof("bios", "elevated probe finished version=%s writable=%d unsupported=%d", cache.BiosVersion, writable, unsupported)
		notifySettingsWindowReload(reloadMaskBios)
		return 0
	}
	if cmd == "bios" && len(args) >= 2 && strings.ToLower(strings.TrimSpace(args[1])) == "snapshot" {
		_ = applog.Init()
		items, err := hw.ListBiosSettings()
		if err != nil {
			applog.Warnf("bios", "elevated snapshot failed: %v", err)
			return 1
		}
		hw.SaveBiosCache(items)
		applog.Infof("bios", "elevated snapshot saved %d items", len(items))
		notifySettingsWindowReload(reloadMaskBios)
		return 0
	}
	if cmd == "hpd" && len(args) >= 4 && strings.ToLower(strings.TrimSpace(args[1])) == "set-silent" {
		_ = applog.Init()
		val, err := strconv.ParseUint(strings.TrimSpace(args[3]), 10, 32)
		if err != nil {
			return 2
		}
		if _, err := hw.SetSmartSenseHPDField(args[2], uint32(val)); err != nil {
			applog.Warnf("hpd", "elevated set %s=%d failed: %v", args[2], val, err)
			publishUINoticeWithMask(uiNoticePayload{
				Title:    "人体存在感应",
				PillText: "修改失败",
				PillTone: "danger",
				Message:  err.Error(),
			}, reloadMaskHPD)
			return 1
		}
		applog.Infof("hpd", "elevated updated %s=%d", args[2], val)
		notifySettingsWindowReload(reloadMaskHPD)
		return 0
	}
	if cmd == "osd" && len(args) >= 4 && strings.ToLower(strings.TrimSpace(args[1])) == "set-silent" {
		_ = applog.Init()
		en := strings.ToLower(strings.TrimSpace(args[3]))
		enabled := en == "on" || en == "1" || en == "true" || en == "enable"
		if _, err := hw.SetKeyboardOSDField(args[2], enabled); err != nil {
			applog.Warnf("osd", "elevated set %s=%v failed: %v", args[2], enabled, err)
			publishUINoticeWithMask(uiNoticePayload{
				Title:    "按键状态屏幕提示",
				PillText: "修改失败",
				PillTone: "danger",
				Message:  err.Error(),
			}, reloadMaskOSD)
			return 1
		}
		applog.Infof("osd", "elevated updated %s=%v", args[2], enabled)
		notifySettingsWindowReload(reloadMaskOSD)
		return 0
	}

	attachParentConsole()

	switch cmd {
	case "status", "get":
		exitCode := 0
		info, err := hw.GetBatteryMode()
		if err != nil {
			fmt.Fprintf(os.Stderr, "充电模式读取失败: %v\n", err)
			exitCode = 1
		} else {
			fmt.Printf("当前充电模式: %s (raw=0x%08X, conservation=%v, rapid=%v, rapidSupported=%v)\n",
				info.Mode.Label(), info.Raw, info.Conservation, info.RapidCharge, info.RapidSupported)
		}
		if nc, err := hw.GetNightCharge(); err == nil {
			fmt.Printf("夜间充电模式: supported=%v, enabled=%v, effective=%v (cap=0x%X, st=0x%X)\n",
				nc.Supported, nc.Enabled, nc.Effective, nc.CapRaw, nc.StateRaw)
		}
		perf, perfErr := hw.GetPerformanceMode()
		if perfErr != nil {
			fmt.Fprintf(os.Stderr, "性能模式读取失败: %v\n", perfErr)
			exitCode = 1
		} else {
			fmt.Printf("当前性能模式: %s (dytc=0x%08X, dytcAvail=%v, overlay=%s)\n",
				perf.Mode.Label(), perf.DYTCRaw, perf.DYTCAvail, perf.OverlayGUID.String())
		}
		pwr := hw.GetSystemPowerInfo()
		if pwr.Percent >= 0 {
			fmt.Printf("电池电量: %d%% (已插电=%v)\n", pwr.Percent, pwr.PluggedIn)
		}
		if usb, err := hw.GetUSBCharging(); err == nil {
			fmt.Printf("关机 USB 供电: supported=%v, enabled=%v (HALS=0x%08X)\n", usb.Supported, usb.Enabled, usb.Raw)
		} else {
			fmt.Printf("关机 USB 供电: 读取失败 (%v)\n", err)
		}
		if flip, err := hw.GetFlipToBoot(); err == nil {
			fmt.Printf("开盖开机 (Flip to Boot): enabled=%v (attrs=0x%X, bytes=%X)\n", flip.Enabled, flip.Attributes, flip.RawBytes)
		} else if errors.Is(err, hw.ErrNeedAdminPrivilege) {
			fmt.Println("开盖开机 (Flip to Boot): 需管理员权限读取（以管理员运行 status 或执行 flip gui）")
		} else {
			fmt.Printf("开盖开机 (Flip to Boot): 读取失败 (%v)\n", err)
		}
		disp, dispErr := hw.GetInternalDisplayRefresh()
		if dispErr == nil {
			fmt.Printf("内置屏刷新率: %s %dx%d @ %dHz (物理=%dHz, 动态=%v, 可选=%v)\n",
				disp.DeviceName, disp.Width, disp.Height, disp.CurrentHz, disp.PhysicalHz, disp.DynamicRefreshEnabled, disp.AvailableHz)
			if disp.HDRSupported {
				fmt.Printf("内置屏 DisplayHDR: supported=true, enabled=%v, %d-bit\n", disp.HDREnabled, disp.BitsPerColor)
			} else {
				fmt.Println("内置屏 DisplayHDR: supported=false")
			}
		}
		if kbl, err := hw.GetKeyboardBacklight(); err == nil {
			fmt.Printf("键盘背光: supported=%v, mode=%s (auto=%v, maxLevel=%d, cap=0x%X, st=0x%X)\n",
				kbl.Supported, kbl.Mode.Label(), kbl.AutoSupport, kbl.MaxLevel, kbl.CapRaw, kbl.StatusRaw)
		}
		if clr, err := hw.GetDisplayColorInfo(); err == nil && clr.Available {
			fmt.Printf("内置屏原厂色彩配置: active=%s (共 %d 套)\n", clr.ActiveProfile, len(clr.Profiles))
		}
		if dolby, err := hw.GetDolbyStatus(); err == nil && dolby.Available {
			fmt.Printf("杜比音效 (Dolby DAX3): enabled=%v, profile=%s (%d), ver=%s\n",
				dolby.Enabled, dolby.ProfileLabel, int(dolby.Profile), dolby.Version)
		}
		if hpd, err := hw.GetSmartSenseHPD(); err == nil && hpd.Supported {
			fmt.Printf("SmartSense 人体存在感应: running=%v, sensor=%s, 靠近唤醒=%v(距离%d), 离开锁屏=%v(等待%d/距离%d), 视频暂停=%v\n",
				hpd.ServiceRunning, hpd.SensorLabel, hpd.Approach, hpd.ApproachDistance, hpd.PresentLeave, hpd.LeaveWait, hpd.LeaveDistance, hpd.Video)
		}
		if osd, err := hw.GetKeyboardOSD(); err == nil && osd.Supported {
			fmt.Printf("键盘状态 OSD 提示: running=%v, CapsLock=%v, NumLock=%v\n",
				osd.ServiceRunning, osd.ShowCapsLock, osd.ShowNumLock)
		}
		if biosItems, err := hw.ListBiosSettings(); err == nil {
			fmt.Printf("BIOS 固件开关 (WMI): 已读取 %d 项（执行 bios list 查看详情）\n", len(biosItems))
		}
		autoCfg := hw.LoadAutoSceneConfig(disp)
		fmt.Printf("插拔电自动联动: enabled=%v (插电=%s, 离电=%s)\n", autoCfg.Enabled, autoCfg.SummaryText(true), autoCfg.SummaryText(false))
		if health, err := hw.GetBatteryHealth(); err == nil {
			fmt.Println("--- 电池健康详情 ---")
			fmt.Println(health.DetailReport())
		} else {
			fmt.Printf("电池健康度: 读取失败 (%v)\n", err)
		}
		return exitCode

	case "health":
		health, err := hw.GetBatteryHealth()
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取电池健康度失败: %v\n", err)
			return 1
		}
		fmt.Println(health.DetailReport())
		return 0

	case "conservation", "conserve", "smart", "on":
		return cliSwitch(hw.ModeConservation)

	case "normal", "off":
		return cliSwitch(hw.ModeNormal)

	case "rapid", "fast":
		return cliSwitch(hw.ModeRapid)

	case "night", "overnight":
		sub := "status"
		if len(args) > 1 {
			sub = strings.ToLower(strings.TrimSpace(args[1]))
		}
		switch sub {
		case "status", "get":
			nc, err := hw.GetNightCharge()
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取夜间充电模式失败: %v\n", err)
				return 1
			}
			fmt.Printf("夜间充电模式: supported=%v, enabled=%v, effective=%v (cap=0x%X, st=0x%X)\n",
				nc.Supported, nc.Enabled, nc.Effective, nc.CapRaw, nc.StateRaw)
			return 0
		case "on", "enable", "1":
			nc, err := hw.SetNightCharge(true)
			if err != nil {
				fmt.Fprintf(os.Stderr, "开启夜间充电模式失败: %v\n", err)
				return 1
			}
			fmt.Printf("夜间充电模式已切换: enabled=%v, effective=%v\n", nc.Enabled, nc.Effective)
			if !nc.Enabled {
				return 1
			}
			return 0
		case "off", "disable", "0":
			nc, err := hw.SetNightCharge(false)
			if err != nil {
				fmt.Fprintf(os.Stderr, "关闭夜间充电模式失败: %v\n", err)
				return 1
			}
			fmt.Printf("夜间充电模式已切换: enabled=%v\n", nc.Enabled)
			if nc.Enabled {
				return 1
			}
			return 0
		default:
			fmt.Fprintf(os.Stderr, "未知 night 参数: %s（可选: status|on|off）\n", args[1])
			return 2
		}

	case "quiet", "eco", "low":
		return cliSwitchPerf(hw.PerfQuiet)

	case "balanced", "auto":
		return cliSwitchPerf(hw.PerfBalanced)

	case "performance", "beast":
		return cliSwitchPerf(hw.PerfPerformance)

	case "perf":
		if len(args) < 2 {
			return cliPerfStatus()
		}
		switch strings.ToLower(strings.TrimSpace(args[1])) {
		case "status", "get":
			return cliPerfStatus()
		case "quiet", "eco", "low":
			return cliSwitchPerf(hw.PerfQuiet)
		case "balanced", "smart", "auto":
			return cliSwitchPerf(hw.PerfBalanced)
		case "performance", "high", "beast":
			return cliSwitchPerf(hw.PerfPerformance)
		default:
			fmt.Fprintf(os.Stderr, "未知性能模式参数: %s（可选: status|quiet|balanced|performance）\n", args[1])
			return 2
		}

	case "usb":
		sub := "status"
		if len(args) > 1 {
			sub = strings.ToLower(strings.TrimSpace(args[1]))
		}
		switch sub {
		case "status", "get":
			usb, err := hw.GetUSBCharging()
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取关机 USB 供电失败: %v\n", err)
				return 1
			}
			fmt.Printf("关机 USB 供电: supported=%v, enabled=%v (HALS=0x%08X)\n", usb.Supported, usb.Enabled, usb.Raw)
			return 0
		case "on", "enable", "1":
			usb, err := hw.SetUSBCharging(true)
			if err != nil {
				fmt.Fprintf(os.Stderr, "开启关机 USB 供电失败: %v\n", err)
				return 1
			}
			fmt.Printf("关机 USB 供电已切换: enabled=%v (HALS=0x%08X)\n", usb.Enabled, usb.Raw)
			if !usb.Enabled {
				return 1
			}
			return 0
		case "off", "disable", "0":
			usb, err := hw.SetUSBCharging(false)
			if err != nil {
				fmt.Fprintf(os.Stderr, "关闭关机 USB 供电失败: %v\n", err)
				return 1
			}
			fmt.Printf("关机 USB 供电已切换: enabled=%v (HALS=0x%08X)\n", usb.Enabled, usb.Raw)
			if usb.Enabled {
				return 1
			}
			return 0
		default:
			fmt.Fprintf(os.Stderr, "未知 usb 参数: %s（可选: status|on|off）\n", args[1])
			return 2
		}

	case "flip":
		sub := "status"
		if len(args) > 1 {
			sub = strings.ToLower(strings.TrimSpace(args[1]))
		}
		switch sub {
		case "status", "get":
			flip, err := hw.GetFlipToBoot()
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取开盖开机状态失败: %v\n", err)
				return 1
			}
			fmt.Printf("开盖开机 (Flip to Boot): enabled=%v (attrs=0x%X, bytes=%X)\n", flip.Enabled, flip.Attributes, flip.RawBytes)
			return 0
		case "on", "enable", "1":
			flip, err := hw.SetFlipToBoot(true)
			if err != nil {
				fmt.Fprintf(os.Stderr, "开启开盖开机失败: %v\n", err)
				return 1
			}
			fmt.Printf("开盖开机已切换: enabled=%v\n", flip.Enabled)
			return 0
		case "off", "disable", "0":
			flip, err := hw.SetFlipToBoot(false)
			if err != nil {
				fmt.Fprintf(os.Stderr, "关闭开盖开机失败: %v\n", err)
				return 1
			}
			fmt.Printf("开盖开机已切换: enabled=%v\n", flip.Enabled)
			return 0
		default:
			fmt.Fprintf(os.Stderr, "未知 flip 参数: %s（可选: status|on|off|gui）\n", args[1])
			return 2
		}

	case "hz":
		sub := "status"
		if len(args) > 1 {
			sub = strings.ToLower(strings.TrimSpace(args[1]))
		}
		if sub == "status" || sub == "get" {
			disp, err := hw.GetInternalDisplayRefresh()
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取内置屏刷新率失败: %v\n", err)
				return 1
			}
			fmt.Printf("内置屏刷新率: %s %dx%d @ %dHz (物理=%dHz, 动态=%v, internal=%v, 可选=%v)\n",
				disp.DeviceName, disp.Width, disp.Height, disp.CurrentHz, disp.PhysicalHz, disp.DynamicRefreshEnabled, disp.IsInternal, disp.AvailableHz)
			return 0
		}
		if sub == "dynamic" || sub == "drr" {
			if len(args) < 3 {
				disp, err := hw.GetInternalDisplayRefresh()
				if err != nil {
					fmt.Fprintf(os.Stderr, "读取动态刷新率失败: %v\n", err)
					return 1
				}
				fmt.Printf("动态刷新率 (DRR): enabled=%v (%s)\n", disp.DynamicRefreshEnabled, disp.StatusHint())
				return 0
			}
			switch strings.ToLower(strings.TrimSpace(args[2])) {
			case "on", "enable", "1":
				disp, err := hw.SetInternalDisplayDynamicRefresh(true)
				if err != nil {
					fmt.Fprintf(os.Stderr, "开启动态刷新率失败: %v\n", err)
					return 1
				}
				fmt.Printf("已开启动态刷新率 (%s)\n", disp.StatusHint())
				return 0
			case "off", "disable", "0":
				disp, err := hw.SetInternalDisplayDynamicRefresh(false)
				if err != nil {
					fmt.Fprintf(os.Stderr, "关闭动态刷新率失败: %v\n", err)
					return 1
				}
				fmt.Printf("已关闭动态刷新率 (%s)\n", disp.StatusHint())
				return 0
			default:
				fmt.Fprintf(os.Stderr, "无效参数: %s（可选: hz dynamic [on|off]）\n", args[2])
				return 2
			}
		}
		hzNum, err := strconv.Atoi(strings.TrimSuffix(sub, "hz"))
		if err != nil || hzNum <= 0 {
			fmt.Fprintf(os.Stderr, "无效刷新率参数: %s（例如: hz status / hz 60 / hz 120）\n", args[1])
			return 2
		}
		disp, err := hw.SetInternalDisplayRefresh(uint32(hzNum))
		if err != nil {
			fmt.Fprintf(os.Stderr, "切换刷新率失败: %v\n", err)
			return 1
		}
		fmt.Printf("已切换内置屏刷新率至: %dHz (%s)\n", disp.CurrentHz, disp.DeviceName)
		return 0

	case "scene":
		sub := "status"
		if len(args) > 1 {
			sub = strings.ToLower(strings.TrimSpace(args[1]))
		}
		disp, _ := hw.GetInternalDisplayRefresh()
		cfg := hw.LoadAutoSceneConfig(disp)
		switch sub {
		case "status", "get":
			fmt.Printf("插拔电自动联动: enabled=%v (插电=%s, 离电=%s)\n",
				cfg.Enabled, cfg.SummaryText(true), cfg.SummaryText(false))
			return 0
		case "on", "enable", "1":
			cfg.Enabled = true
			if err := hw.SaveAutoSceneConfig(cfg); err != nil {
				fmt.Fprintf(os.Stderr, "保存配置失败: %v\n", err)
				return 1
			}
			pwr := hw.GetSystemPowerInfo()
			res := hw.ApplyAutoScene(cfg, pwr.PluggedIn)
			fmt.Printf("已开启插拔电自动联动 (插电=%s, 离电=%s)\n", cfg.SummaryText(true), cfg.SummaryText(false))
			if res.Summary != "" {
				fmt.Println(res.Summary)
			}
			return 0
		case "off", "disable", "0":
			cfg.Enabled = false
			if err := hw.SaveAutoSceneConfig(cfg); err != nil {
				fmt.Fprintf(os.Stderr, "保存配置失败: %v\n", err)
				return 1
			}
			fmt.Println("已关闭插拔电自动联动")
			return 0
		case "apply":
			pwr := hw.GetSystemPowerInfo()
			res := hw.ApplyAutoScene(cfg, pwr.PluggedIn)
			if res.PerfErr != nil {
				fmt.Fprintf(os.Stderr, "性能模式应用失败: %v\n", res.PerfErr)
				return 1
			}
			if res.HzErr != nil {
				fmt.Fprintf(os.Stderr, "刷新率应用失败: %v\n", res.HzErr)
				return 1
			}
			if res.Summary != "" {
				fmt.Println(res.Summary)
			} else {
				fmt.Println("当前已符合目标联动策略，无需变更")
			}
			return 0
		default:
			fmt.Fprintf(os.Stderr, "未知 scene 参数: %s（可选: status|on|off|apply）\n", args[1])
			return 2
		}

	case "kbl", "backlight":
		sub := "status"
		if len(args) > 1 {
			sub = strings.ToLower(strings.TrimSpace(args[1]))
		}
		if sub == "status" || sub == "get" {
			info, err := hw.GetKeyboardBacklight()
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取键盘背光失败: %v\n", err)
				return 1
			}
			fmt.Printf("键盘背光: supported=%v, mode=%s (auto=%v, maxLevel=%d, cap=0x%X, st=0x%X)\n",
				info.Supported, info.Mode.Label(), info.AutoSupport, info.MaxLevel, info.CapRaw, info.StatusRaw)
			return 0
		}
		target, ok := hw.ParseBacklightMode(sub)
		if !ok {
			fmt.Fprintf(os.Stderr, "未知 kbl 参数: %s（可选: status|off|low|high|auto）\n", args[1])
			return 2
		}
		info, err := hw.SetKeyboardBacklight(target)
		if err != nil {
			fmt.Fprintf(os.Stderr, "切换键盘背光失败: %v\n", err)
			return 1
		}
		fmt.Printf("键盘背光已切换至: %s\n", info.Mode.Label())
		return 0

	case "hdr":
		sub := "status"
		if len(args) > 1 {
			sub = strings.ToLower(strings.TrimSpace(args[1]))
		}
		switch sub {
		case "status", "get":
			disp, err := hw.GetInternalDisplayRefresh()
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取 HDR 状态失败: %v\n", err)
				return 1
			}
			fmt.Printf("内置屏 DisplayHDR: supported=%v, enabled=%v, %d-bit\n", disp.HDRSupported, disp.HDREnabled, disp.BitsPerColor)
			return 0
		case "on", "enable", "1":
			disp, err := hw.SetInternalDisplayHDR(true)
			if err != nil {
				fmt.Fprintf(os.Stderr, "开启 HDR 失败: %v\n", err)
				return 1
			}
			fmt.Printf("内置屏 DisplayHDR 已切换: enabled=%v\n", disp.HDREnabled)
			return 0
		case "off", "disable", "0":
			disp, err := hw.SetInternalDisplayHDR(false)
			if err != nil {
				fmt.Fprintf(os.Stderr, "关闭 HDR 失败: %v\n", err)
				return 1
			}
			fmt.Printf("内置屏 DisplayHDR 已切换: enabled=%v\n", disp.HDREnabled)
			return 0
		default:
			fmt.Fprintf(os.Stderr, "未知 hdr 参数: %s（可选: status|on|off）\n", args[1])
			return 2
		}

	case "color":
		sub := "status"
		if len(args) > 1 {
			sub = strings.TrimSpace(args[1])
		}
		low := strings.ToLower(sub)
		if low == "status" || low == "get" || low == "list" {
			info, err := hw.GetDisplayColorInfo()
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取色彩配置失败: %v\n", err)
				return 1
			}
			fmt.Printf("当前默认色彩配置: %s\n", info.ActiveProfile)
			for _, p := range info.Profiles {
				mark := "  "
				if strings.EqualFold(p.FileName, info.ActiveProfile) {
					mark = "* "
				}
				fmt.Printf("%s%-28s  %s\n", mark, p.FileName, p.Label)
			}
			return 0
		}
		info, err := hw.GetDisplayColorInfo()
		if err != nil {
			fmt.Fprintf(os.Stderr, "读取色彩配置失败: %v\n", err)
			return 1
		}
		target := sub
		for _, p := range info.Profiles {
			if strings.EqualFold(p.FileName, sub) || strings.EqualFold(p.Tag, sub) || strings.Contains(strings.ToLower(p.FileName), low) {
				target = p.FileName
				break
			}
		}
		next, err := hw.SetDisplayColorProfile(target)
		if err != nil {
			fmt.Fprintf(os.Stderr, "切换色彩配置失败: %v\n", err)
			return 1
		}
		fmt.Printf("内置屏色彩配置已切换至: %s\n", next.ActiveProfile)
		return 0

	case "dolby":
		sub := "status"
		if len(args) > 1 {
			sub = strings.ToLower(strings.TrimSpace(args[1]))
		}
		switch sub {
		case "status", "get":
			info, err := hw.GetDolbyStatus()
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取杜比音效状态失败: %v\n", err)
				return 1
			}
			fmt.Printf("杜比音效: available=%v, enabled=%v, profile=%s (%s, id=%d), version=%s\n",
				info.Available, info.Enabled, info.ProfileLabel, info.ProfileKey, int(info.Profile), info.Version)
			return 0
		case "on", "enable", "1":
			info, err := hw.SetDolbyEnabled(true)
			if err != nil {
				fmt.Fprintf(os.Stderr, "开启杜比音效失败: %v\n", err)
				return 1
			}
			fmt.Printf("杜比音效已切换: enabled=%v, profile=%s\n", info.Enabled, info.ProfileLabel)
			if !info.Enabled {
				return 1
			}
			return 0
		case "off", "disable", "0":
			info, err := hw.SetDolbyEnabled(false)
			if err != nil {
				fmt.Fprintf(os.Stderr, "关闭杜比音效失败: %v\n", err)
				return 1
			}
			fmt.Printf("杜比音效已切换: enabled=%v, profile=%s\n", info.Enabled, info.ProfileLabel)
			if info.Enabled {
				return 1
			}
			return 0
		case "profile", "mode":
			if len(args) < 3 {
				fmt.Fprintln(os.Stderr, "请指定杜比模式: dynamic|game|movie|music|voice|custom（或 0-5）")
				return 2
			}
			target, ok := hw.ParseDolbyProfile(args[2])
			if !ok {
				fmt.Fprintf(os.Stderr, "未知杜比模式: %s（可选: dynamic|game|movie|music|voice|custom）\n", args[2])
				return 2
			}
			info, err := hw.SetDolbyProfile(target)
			if err != nil {
				fmt.Fprintf(os.Stderr, "切换杜比模式失败: %v\n", err)
				return 1
			}
			fmt.Printf("杜比模式已切换至: %s (%s)\n", info.ProfileLabel, info.ProfileKey)
			return 0
		default:
			if target, ok := hw.ParseDolbyProfile(sub); ok {
				info, err := hw.SetDolbyProfile(target)
				if err != nil {
					fmt.Fprintf(os.Stderr, "切换杜比模式失败: %v\n", err)
					return 1
				}
				fmt.Printf("杜比模式已切换至: %s (%s)\n", info.ProfileLabel, info.ProfileKey)
				return 0
			}
			fmt.Fprintf(os.Stderr, "未知 dolby 参数: %s（可选: status|on|off|profile <dynamic|movie|music|game|voice|custom>）\n", args[1])
			return 2
		}

	case "bios":
		sub := "list"
		if len(args) > 1 {
			sub = strings.ToLower(strings.TrimSpace(args[1]))
		}
		switch sub {
		case "list", "status", "get":
			items, err := hw.ListBiosSettings()
			if err != nil {
				if errors.Is(err, hw.ErrNeedAdminPrivilege) {
					fmt.Fprintln(os.Stderr, "读取 BIOS 设置需要管理员权限（ROOT\\WMI）；请以管理员身份运行或在主界面 BIOS 固件页一键提权读取")
				} else {
					fmt.Fprintf(os.Stderr, "读取 BIOS 设置失败: %v\n", err)
				}
				return 1
			}
			hw.SaveBiosCache(items)
			fmt.Printf("共读取 %d 项 BIOS 设置（当前管理员权限=%v）：\n", len(items), hw.IsCurrentProcessAdmin())
			for _, it := range items {
				tag := "只读"
				if it.Editable {
					tag = "可改"
				}
				fmt.Printf("  [%s][%-8s] %-34s = %-12s  %s\n", tag, it.Category, it.Name, it.Value, it.Label)
			}
			return 0
		case "probe":
			cache, err := hw.ProbeBiosCapabilities()
			if err != nil {
				if errors.Is(err, hw.ErrNeedAdminPrivilege) {
					fmt.Fprintln(os.Stderr, "探测 BIOS 可写能力需要管理员权限（ROOT\\WMI）；请以管理员身份运行或在主界面点击「检测可修改项」")
				} else {
					fmt.Fprintf(os.Stderr, "探测 BIOS 可写能力失败: %v\n", err)
				}
				return 1
			}
			items, _ := hw.ListBiosSettings()
			writable, unsupported := 0, 0
			fmt.Printf("BIOS 版本: %s（探测时间: %s，仅测试并已 Discard，未写入 NVRAM）\n", cache.BiosVersion, cache.ProbedAt)
			for _, it := range items {
				c, ok := cache.Items[it.Name]
				if !ok {
					continue
				}
				tag := "不支持"
				if c.Writable {
					tag = "可修改"
					writable++
				} else {
					unsupported++
				}
				fmt.Printf("  [%s] %-26s 当前=%-10s 开关=%s/%s (%s)\n", tag, it.Name, it.Value, c.OnValue, c.OffValue, c.Reason)
			}
			fmt.Printf("汇总: %d 项可修改，%d 项固件不支持（界面将自动隐藏不支持项）\n", writable, unsupported)
			return 0
		case "set":
			if len(args) < 4 {
				fmt.Fprintln(os.Stderr, "用法: thinkbook-tools.exe bios set <Name> <Value>")
				return 2
			}
			name := strings.TrimSpace(args[2])
			value := strings.TrimSpace(args[3])
			item, err := hw.SetBiosSetting(name, value)
			if err != nil {
				fmt.Fprintf(os.Stderr, "修改 BIOS 设置失败: %v\n", err)
				return 1
			}
			fmt.Printf("已保存 BIOS 设置: %s = %s（重启电脑后生效）\n", item.Name, item.Value)
			return 0
		default:
			fmt.Fprintf(os.Stderr, "未知 bios 参数: %s（可选: list|set <Name> <Value>|set-gui <Name> <Value>）\n", args[1])
			return 2
		}

	case "hpd", "smartsense":
		sub := "status"
		if len(args) > 1 {
			sub = strings.ToLower(strings.TrimSpace(args[1]))
		}
		switch sub {
		case "status", "get":
			info, err := hw.GetSmartSenseHPD()
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取 SmartSense HPD 失败: %v\n", err)
				return 1
			}
			fmt.Printf("SmartSense HPD: supported=%v, serviceRunning=%v, sensor=%s (%d)\n",
				info.Supported, info.ServiceRunning, info.SensorLabel, info.SensorType)
			fmt.Printf("  靠近唤醒 (Approach)       = %v (距离档位=%d)\n", info.Approach, info.ApproachDistance)
			fmt.Printf("  离开锁屏 (PresentLeave)   = %v (等待档位=%d, 距离档位=%d)\n", info.PresentLeave, info.LeaveWait, info.LeaveDistance)
			fmt.Printf("  视频暂停 (Video)          = %v (AC=%ds, DC=%ds)\n", info.Video, info.ACVideoTimeout, info.DCVideoTimeout)
			fmt.Printf("  空闲超时 (IdleTimeout)    = AC %ds / DC %ds\n", info.ACIdleTimeout, info.DCIdleTimeout)
			return 0
		case "set":
			if len(args) < 4 {
				fmt.Fprintln(os.Stderr, "用法: thinkbook-tools.exe hpd set <Approach|ApproachDistance|PresentLeave|LeaveWait|LeaveDistance|Video> <数值>")
				return 2
			}
			val, err := strconv.ParseUint(strings.TrimSpace(args[3]), 10, 32)
			if err != nil {
				fmt.Fprintf(os.Stderr, "无效数值: %s\n", args[3])
				return 2
			}
			if _, err := hw.SetSmartSenseHPDField(args[2], uint32(val)); err != nil {
				if errors.Is(err, hw.ErrNeedAdminPrivilege) {
					fmt.Fprintln(os.Stderr, "修改 SmartSense HPD 需要管理员权限")
				} else {
					fmt.Fprintf(os.Stderr, "修改 SmartSense HPD 失败: %v\n", err)
				}
				return 1
			}
			fmt.Printf("已更新 SmartSense HPD: %s = %d（服务实时生效）\n", args[2], val)
			return 0
		default:
			fmt.Fprintf(os.Stderr, "未知 hpd 参数: %s（可选: status|set <字段> <值>）\n", args[1])
			return 2
		}

	case "osd":
		sub := "status"
		if len(args) > 1 {
			sub = strings.ToLower(strings.TrimSpace(args[1]))
		}
		if sub == "status" || sub == "get" {
			info, err := hw.GetKeyboardOSD()
			if err != nil {
				fmt.Fprintf(os.Stderr, "读取 OSD 状态失败: %v\n", err)
				return 1
			}
			fmt.Printf("键盘状态 OSD 提示: supported=%v, serviceRunning=%v, CapsLock=%v, NumLock=%v\n",
				info.Supported, info.ServiceRunning, info.ShowCapsLock, info.ShowNumLock)
			return 0
		}
		if len(args) < 3 {
			fmt.Fprintln(os.Stderr, "用法: thinkbook-tools.exe osd <caps|num> <on|off>")
			return 2
		}
		valStr := strings.ToLower(strings.TrimSpace(args[2]))
		var enable bool
		switch valStr {
		case "on", "enable", "1", "true":
			enable = true
		case "off", "disable", "0", "false":
			enable = false
		default:
			fmt.Fprintf(os.Stderr, "无效开关参数: %s（可选: on|off）\n", args[2])
			return 2
		}
		info, err := hw.SetKeyboardOSDField(sub, enable)
		if err != nil {
			if errors.Is(err, hw.ErrNeedAdminPrivilege) {
				fmt.Fprintln(os.Stderr, "修改键盘状态 OSD 开关需要管理员权限")
			} else {
				fmt.Fprintf(os.Stderr, "修改 OSD 开关失败: %v\n", err)
			}
			return 1
		}
		fmt.Printf("键盘状态 OSD 已更新: CapsLock=%v, NumLock=%v（服务实时生效）\n", info.ShowCapsLock, info.ShowNumLock)
		return 0

	case "reminders", "reminder":
		return cliListReminders()

	case "log", "logs":
		return cliLog(args[1:])

	case "-v", "--version", "version":
		fmt.Printf("thinkbook-tools %s\n", appVersion)
		return 0

	case "-h", "--help", "help":
		fmt.Printf("ThinkBook Tools %s\n", appVersion)
		fmt.Println("用法:")
		fmt.Println("  thinkbook-tools.exe                 启动系统托盘图标")
		fmt.Println("  thinkbook-tools.exe ui [power|display|input|bios|scene|taskbar|reminder|system] 打开 WinUI 3 独立设置窗口")
		fmt.Println("  thinkbook-tools.exe status          查看当前充电模式、性能模式、USB/开盖开机、刷新率与电池健康")
		fmt.Println("  thinkbook-tools.exe health          仅查看电池健康报告")
		fmt.Println("  thinkbook-tools.exe conservation    切换至养护模式")
		fmt.Println("  thinkbook-tools.exe normal          切换至常规模式")
		fmt.Println("  thinkbook-tools.exe rapid           切换至智能快充")
		fmt.Println("  thinkbook-tools.exe night [status|on|off]     查询或开关夜间充电模式")
		fmt.Println("  thinkbook-tools.exe quiet           切换至节能模式")
		fmt.Println("  thinkbook-tools.exe balanced        切换至智能模式")
		fmt.Println("  thinkbook-tools.exe performance     切换至性能模式")
		fmt.Println("  thinkbook-tools.exe perf [status|quiet|balanced|performance]")
		fmt.Println("  thinkbook-tools.exe usb [status|on|off]       查询或开关关机 USB 供电")
		fmt.Println("  thinkbook-tools.exe flip [status|on|off|gui]  查询或开关开盖开机（需管理员权限）")
		fmt.Println("  thinkbook-tools.exe kbl [status|off|low|high|auto] 查询或切换键盘背光")
		fmt.Println("  thinkbook-tools.exe hz [status|60|120|dynamic on|off] 查询或切换内置屏刷新率/动态刷新率")
		fmt.Println("  thinkbook-tools.exe hdr [status|on|off]       查询或开关内置屏 DisplayHDR")
		fmt.Println("  thinkbook-tools.exe color [status|list|<名称>] 查询或切换原厂 ICC 色域配置")
		fmt.Println("  thinkbook-tools.exe dolby [status|on|off|profile <dynamic|game|movie|music|voice|custom>] 控制杜比音效")
		fmt.Println("  thinkbook-tools.exe hpd [status|set <字段> <值>] 查看或修改 SmartSense 人体存在感应")
		fmt.Println("  thinkbook-tools.exe osd [status|caps <on|off>|num <on|off>] 查看或开关 Caps/NumLock 屏幕提示")
		fmt.Println("  thinkbook-tools.exe bios [list|set <Name> <Value>] 查看或修改白名单 BIOS 固件开关")
		fmt.Println("  thinkbook-tools.exe scene [status|on|off|apply] 查询或开关插拔电自动联动")
		fmt.Println("  thinkbook-tools.exe reminders       查看已保存的定时提醒与下次触发时间")
		fmt.Println("  thinkbook-tools.exe log [path|open|tail [N]|level [debug|info|warn|error]|clear] 查看或管理运行日志")
		return 0

	default:
		fmt.Fprintf(os.Stderr, "未知参数: %s（使用 --help 查看用法）\n", args[0])
		return 2
	}
}

func cliPerfStatus() int {
	perf, err := hw.GetPerformanceMode()
	if err != nil {
		fmt.Fprintf(os.Stderr, "性能模式读取失败: %v\n", err)
		return 1
	}
	fmt.Printf("当前性能模式: %s (dytc=0x%08X, dytcAvail=%v, overlay=%s)\n",
		perf.Mode.Label(), perf.DYTCRaw, perf.DYTCAvail, perf.OverlayGUID.String())
	return 0
}

func cliSwitchPerf(target hw.PerfMode) int {
	perf, err := hw.SetPerformanceMode(target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "性能模式切换失败: %v\n", err)
		return 1
	}
	fmt.Printf("已切换性能模式至: %s (dytc=0x%08X, overlay=%s)\n",
		perf.Mode.Label(), perf.DYTCRaw, perf.OverlayGUID.String())
	if perf.Mode != target {
		fmt.Fprintf(os.Stderr, "警告: 回读性能模式为 %s，与目标 %s 不一致\n", perf.Mode.Label(), target.Label())
		return 1
	}
	return 0
}

func cliSwitch(target hw.ChargeMode) int {
	info, err := hw.SetBatteryMode(target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "切换失败: %v\n", err)
		return 1
	}
	fmt.Printf("已切换至: %s (raw=0x%08X)\n", info.Mode.Label(), info.Raw)
	if info.Mode != target {
		fmt.Fprintf(os.Stderr, "警告: 硬件回读模式为 %s，与目标 %s 不一致\n", info.Mode.Label(), target.Label())
		return 1
	}
	return 0
}

func cliListReminders() int {
	store, err := reminder.DefaultStore()
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取提醒列表失败: %v\n", err)
		return 1
	}
	list, err := store.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取提醒列表失败: %v\n", err)
		return 1
	}
	if len(list) == 0 {
		fmt.Println("暂无定时提醒")
		return 0
	}
	now := time.Now()
	for _, r := range list {
		next := "无（已错过）"
		if due, ok := r.NextAfter(now); ok {
			next = due.Format("2006-01-02 15:04")
		}
		fmt.Printf("%s  %s  [%s]  下次: %s\n", r.Time, r.Text, r.Summary(), next)
	}
	fmt.Printf("共 %d 条，存储位置: %s\n", len(list), store.Path)
	return 0
}

func cliLog(subArgs []string) int {
	sub := "path"
	if len(subArgs) > 0 {
		sub = strings.ToLower(strings.TrimSpace(subArgs[0]))
	}
	switch sub {
	case "path", "status":
		fmt.Printf("日志文件: %s\n当前级别: %s\n", applog.DefaultPath(), applog.LoadConfiguredLevel())
		return 0

	case "open":
		openLogDir()
		fmt.Printf("已打开日志目录: %s\n", applog.DefaultDir())
		return 0

	case "tail":
		n := 50
		if len(subArgs) > 1 {
			v, err := strconv.Atoi(strings.TrimSpace(subArgs[1]))
			if err != nil || v <= 0 {
				fmt.Fprintf(os.Stderr, "无效的行数参数: %s\n", subArgs[1])
				return 2
			}
			n = v
		}
		lines, err := applog.ReadTail(applog.DefaultPath(), n)
		if err != nil {
			if os.IsNotExist(err) {
				fmt.Printf("暂无日志文件（位置: %s）\n", applog.DefaultPath())
				return 0
			}
			fmt.Fprintf(os.Stderr, "读取日志失败: %v\n", err)
			return 1
		}
		if len(lines) == 0 {
			fmt.Println("日志为空")
			return 0
		}
		for _, line := range lines {
			fmt.Println(line)
		}
		return 0

	case "level":
		if len(subArgs) < 2 {
			fmt.Printf("当前日志级别: %s\n", applog.LoadConfiguredLevel())
			return 0
		}
		lv, ok := applog.ParseLevel(subArgs[1])
		if !ok {
			fmt.Fprintf(os.Stderr, "无效日志级别: %s（可选: debug|info|warn|error）\n", subArgs[1])
			return 2
		}
		if err := applog.SaveConfiguredLevel(lv); err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err)
			return 1
		}
		fmt.Printf("已将日志级别设为: %s（重启托盘程序后生效）\n", lv)
		return 0

	case "clear":
		lg := applog.New(applog.DefaultDir(), applog.LoadConfiguredLevel(), applog.DefaultMaxBytes, applog.DefaultMaxFiles)
		if err := lg.Clear(); err != nil {
			fmt.Fprintf(os.Stderr, "清空日志失败: %v\n", err)
			return 1
		}
		fmt.Printf("已清空日志目录: %s\n", applog.DefaultDir())
		return 0

	default:
		fmt.Fprintf(os.Stderr, "未知 log 参数: %s（可选: path|open|tail [N]|level [debug|info|warn|error]|clear）\n", subArgs[0])
		return 2
	}
}

// Run 是应用入口：不带子命令时启动系统托盘，带子命令时执行 CLI 并返回退出码。
func Run(args []string) int {
	if len(args) > 0 {
		return runCLI(args)
	}
	if err := runTray(); err != nil {
		showMessageBox("ThinkBook Tools - 启动失败", err.Error(), mbOK|mbIconError)
		return 1
	}
	return 0
}
