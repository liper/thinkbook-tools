//go:build windows

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"thinkbook-tools/internal/applog"
	"thinkbook-tools/internal/autostart"
	"thinkbook-tools/internal/filelock"
	"thinkbook-tools/internal/hw"
	"thinkbook-tools/internal/reminder"
	"thinkbook-tools/internal/sysmon"
	"thinkbook-tools/internal/update"
)

type rpcRequest struct {
	ID     int64           `json:"id"`
	Type   string          `json:"type,omitempty"`
	Page   string          `json:"page,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	ID    int64  `json:"id"`
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

type rpcEvent struct {
	Event string `json:"event"`
	Data  any    `json:"data,omitempty"`
}

type uiStateSnapshot struct {
	Version          string             `json:"version"`
	ThemeMode        string             `json:"themeMode"`
	Theme            string             `json:"theme"`
	MicaSupported    bool               `json:"micaSupported"`
	Backdrop         string             `json:"backdrop"`
	ActiveBackdrop   string             `json:"activeBackdrop"`
	IsComposition    bool               `json:"isComposition"`
	InitialPage      string             `json:"initialPage"`
	SidebarCollapsed bool               `json:"sidebarCollapsed"`
	DevMode          bool               `json:"devMode"`
	Maximized        bool               `json:"maximized"`
	Power            uiPowerState       `json:"power"`
	Charge           uiChargeState      `json:"charge"`
	NightCharge      uiNightChargeState `json:"nightCharge"`
	Perf             uiPerfState        `json:"perf"`
	USB              uiUSBState         `json:"usb"`
	Flip             uiFlipState        `json:"flip"`
	Backlight        uiBacklightState   `json:"backlight"`
	Display          uiDisplayState     `json:"display"`
	Color            uiColorState       `json:"color"`
	Dolby            uiDolbyState       `json:"dolby"`
	HPD              uiHPDState         `json:"hpd"`
	OSD              uiOSDState         `json:"osd"`
	Bios             uiBiosState        `json:"bios"`
	Health           uiHealthState      `json:"health"`
	AutoScene        uiAutoSceneState   `json:"autoScene"`
	Taskbar          uiTaskbarState     `json:"taskbar"`
	FileLocker       uiFileLockerState  `json:"fileLocker"`
	Reminders        []uiReminderItem   `json:"reminders"`
	System           uiSystemState      `json:"system"`
}

type uiPowerState struct {
	PluggedIn bool `json:"pluggedIn"`
	Percent   int  `json:"percent"`
}

type uiChargeState struct {
	Mode           string `json:"mode"`
	Raw            uint32 `json:"raw"`
	Conservation   bool   `json:"conservation"`
	RapidCharge    bool   `json:"rapidCharge"`
	RapidSupported bool   `json:"rapidSupported"`
	Error          string `json:"error,omitempty"`
}

type uiNightChargeState struct {
	Supported             bool   `json:"supported"`
	Enabled               bool   `json:"enabled"`
	Effective             bool   `json:"effective"`
	ConservationExclusive bool   `json:"conservationExclusive"`
	Error                 string `json:"error,omitempty"`
}

type uiPerfState struct {
	Mode      string `json:"mode"`
	DYTCRaw   uint32 `json:"dytcRaw"`
	DYTCAvail bool   `json:"dytcAvail"`
	Error     string `json:"error,omitempty"`
}

type uiUSBState struct {
	Supported bool   `json:"supported"`
	Enabled   bool   `json:"enabled"`
	Error     string `json:"error,omitempty"`
}

type uiFlipState struct {
	Enabled   bool   `json:"enabled"`
	NeedAdmin bool   `json:"needAdmin"`
	Error     string `json:"error,omitempty"`
}

type uiBacklightState struct {
	Supported   bool   `json:"supported"`
	Mode        string `json:"mode"`
	AutoSupport bool   `json:"autoSupport"`
	MaxLevel    int    `json:"maxLevel"`
	DisabledOff bool   `json:"disabledOff"`
	Error       string `json:"error,omitempty"`
}

type uiDisplayState struct {
	DeviceName            string   `json:"deviceName"`
	Width                 uint32   `json:"width"`
	Height                uint32   `json:"height"`
	CurrentHz             uint32   `json:"currentHz"`
	PhysicalHz            uint32   `json:"physicalHz"`
	AvailableHz           []uint32 `json:"availableHz"`
	DynamicRefreshEnabled bool     `json:"dynamicRefreshEnabled"`
	IsInternal            bool     `json:"isInternal"`
	HDRSupported          bool     `json:"hdrSupported"`
	HDREnabled            bool     `json:"hdrEnabled"`
	BitsPerColor          uint32   `json:"bitsPerColor"`
	Error                 string   `json:"error,omitempty"`
}

type uiColorState struct {
	Available     bool                  `json:"available"`
	MonitorName   string                `json:"monitorName"`
	ActiveProfile string                `json:"activeProfile"`
	Profiles      []hw.ColorProfileItem `json:"profiles"`
	Error         string                `json:"error,omitempty"`
}

type uiDolbyState struct {
	Available    bool   `json:"available"`
	Enabled      bool   `json:"enabled"`
	Profile      int    `json:"profile"`
	ProfileKey   string `json:"profileKey"`
	ProfileLabel string `json:"profileLabel"`
	Version      string `json:"version,omitempty"`
	Error        string `json:"error,omitempty"`
}

type uiHPDState struct {
	Supported        bool   `json:"supported"`
	ServiceRunning   bool   `json:"serviceRunning"`
	SensorType       uint32 `json:"sensorType"`
	SensorLabel      string `json:"sensorLabel,omitempty"`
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
	IsAdmin          bool   `json:"isAdmin"`
	Error            string `json:"error,omitempty"`
}

type uiOSDState struct {
	Supported      bool   `json:"supported"`
	ServiceRunning bool   `json:"serviceRunning"`
	ShowCapsLock   bool   `json:"showCapsLock"`
	ShowNumLock    bool   `json:"showNumLock"`
	HasNumLockKey  bool   `json:"hasNumLockKey"`
	IsAdmin        bool   `json:"isAdmin"`
	Error          string `json:"error,omitempty"`
}

type uiBiosState struct {
	Items             []hw.BiosSettingItem `json:"items"`
	IsAdmin           bool                 `json:"isAdmin"`
	NeedAdmin         bool                 `json:"needAdmin"`
	CachedAt          string               `json:"cachedAt,omitempty"`
	Probed            bool                 `json:"probed"`
	ProbedAt          string               `json:"probedAt,omitempty"`
	BiosVersion       string               `json:"biosVersion,omitempty"`
	HiddenUnsupported int                  `json:"hiddenUnsupported,omitempty"`
	PendingReboot     bool                 `json:"pendingReboot"`
	PendingChanges    []string             `json:"pendingChanges,omitempty"`
	Error             string               `json:"error,omitempty"`
}

type uiHealthState struct {
	DesignCapacityMWh      uint32  `json:"designCapacityMWh"`
	FullChargedCapacityMWh uint32  `json:"fullChargedCapacityMWh"`
	CurrentCapacityMWh     uint32  `json:"currentCapacityMWh"`
	HealthPercent          float64 `json:"healthPercent"`
	CycleCount             uint32  `json:"cycleCount"`
	HasCycleCount          bool    `json:"hasCycleCount"`
	VoltageMV              uint32  `json:"voltageMV"`
	RateMW                 int32   `json:"rateMW"`
	HasRate                bool    `json:"hasRate"`
	TempC                  float64 `json:"tempC"`
	HasTemp                bool    `json:"hasTemp"`
	Chemistry              string  `json:"chemistry"`
	Manufacturer           string  `json:"manufacturer"`
	Serial                 string  `json:"serial"`
	ManufactureDate        string  `json:"manufactureDate"`
	FirstUseDate           string  `json:"firstUseDate"`
	Error                  string  `json:"error,omitempty"`
}

type uiAutoSceneState struct {
	Enabled       bool   `json:"enabled"`
	ACPerf        string `json:"acPerf"`
	DCPerf        string `json:"dcPerf"`
	ACHz          uint32 `json:"acHz"`
	DCHz          uint32 `json:"dcHz"`
	AutoDynamicHz bool   `json:"autoDynamicHz"`
	ACSummary     string `json:"acSummary"`
	DCSummary     string `json:"dcSummary"`
}

type uiTaskbarDisplay struct {
	Label        string `json:"label"`
	IsPrimary    bool   `json:"isPrimary"`
	SecondaryIdx int    `json:"secondaryIdx"`
	IsVertical   bool   `json:"isVertical"`
}

type uiTaskbarState struct {
	Enabled            bool               `json:"enabled"`
	DisplayMode        string             `json:"displayMode"`
	SecondaryIndex     int                `json:"secondaryIndex"`
	ShowNet            bool               `json:"showNet"`
	ShowPerf           bool               `json:"showPerf"`
	ShowBattery        bool               `json:"showBattery"`
	BatteryAutoHide    bool               `json:"batteryAutoHide"`
	Order              []string           `json:"order"`
	Displays           []uiTaskbarDisplay `json:"displays"`
	HasVerticalTaskbar bool               `json:"hasVerticalTaskbar"`
}

type uiFileLockerState struct {
	DragDropEnabled bool `json:"dragDropEnabled"`
}

type uiReminderItem struct {
	ID       string `json:"id"`
	Time     string `json:"time"`
	Text     string `json:"text"`
	Repeat   string `json:"repeat"`
	Weekdays []int  `json:"weekdays"`
	Summary  string `json:"summary"`
	NextFire string `json:"nextFire"`
}

type uiUpdateState struct {
	LatestTag string `json:"latestTag,omitempty"`
	LatestURL string `json:"latestURL,omitempty"`
	Error     string `json:"error,omitempty"`
}

type uiSystemState struct {
	Autostart bool          `json:"autostart"`
	LogPath   string        `json:"logPath"`
	LogDir    string        `json:"logDir"`
	LogLevel  string        `json:"logLevel"`
	DriverOK  bool          `json:"driverOk"`
	Update    uiUpdateState `json:"update"`
}

func chargeModeToKey(m hw.ChargeMode) string {
	switch m {
	case hw.ModeConservation:
		return "conservation"
	case hw.ModeRapid:
		return "rapid"
	case hw.ModeNormal:
		return "normal"
	default:
		return "unknown"
	}
}

func keyToChargeMode(s string) (hw.ChargeMode, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "conservation":
		return hw.ModeConservation, true
	case "normal":
		return hw.ModeNormal, true
	case "rapid":
		return hw.ModeRapid, true
	default:
		return hw.ModeUnknown, false
	}
}

func perfModeToKey(m hw.PerfMode) string {
	switch m {
	case hw.PerfQuiet:
		return "quiet"
	case hw.PerfBalanced:
		return "balanced"
	case hw.PerfPerformance:
		return "performance"
	default:
		return "none"
	}
}

func keyToPerfMode(s string) hw.PerfMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "quiet":
		return hw.PerfQuiet
	case "balanced":
		return hw.PerfBalanced
	case "performance":
		return hw.PerfPerformance
	default:
		return hw.PerfUnknown
	}
}

func displayModeToKey(m sysmon.DisplayMode) string {
	switch m {
	case sysmon.DisplaySecondary:
		return "secondary"
	case sysmon.DisplayAll:
		return "all"
	default:
		return "primary"
	}
}

func keyToDisplayMode(s string) sysmon.DisplayMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "secondary":
		return sysmon.DisplaySecondary
	case "all":
		return sysmon.DisplayAll
	default:
		return sysmon.DisplayPrimary
	}
}

func itemKindToKey(k sysmon.ItemKind) string {
	switch k {
	case sysmon.ItemPerf:
		return "perf"
	case sysmon.ItemBattery:
		return "battery"
	default:
		return "net"
	}
}

func keyToItemKind(s string) (sysmon.ItemKind, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "net":
		return sysmon.ItemNetSpeed, true
	case "perf":
		return sysmon.ItemPerf, true
	case "battery":
		return sysmon.ItemBattery, true
	default:
		return sysmon.ItemNetSpeed, false
	}
}

func collectFlipUIState() uiFlipState {
	flip, flipErr := hw.GetFlipToBoot()
	st := uiFlipState{Enabled: flip.Enabled}
	if flipErr != nil {
		if errors.Is(flipErr, hw.ErrNeedAdminPrivilege) {
			st.NeedAdmin = true
		} else {
			st.Error = flipErr.Error()
		}
	}
	return st
}

func collectHPDUIState(isAdmin bool) uiHPDState {
	hpd, hpdErr := hw.GetSmartSenseHPD()
	st := uiHPDState{
		Supported:        hpd.Supported,
		ServiceRunning:   hpd.ServiceRunning,
		SensorType:       hpd.SensorType,
		SensorLabel:      hpd.SensorLabel,
		FacialRegistered: hpd.FacialRegistered,
		Approach:         hpd.Approach,
		ApproachDistance: hpd.ApproachDistance,
		PresentLeave:     hpd.PresentLeave,
		LeaveWait:        hpd.LeaveWait,
		LeaveDistance:    hpd.LeaveDistance,
		Video:            hpd.Video,
		ACIdleTimeout:    hpd.ACIdleTimeout,
		DCIdleTimeout:    hpd.DCIdleTimeout,
		ACVideoTimeout:   hpd.ACVideoTimeout,
		DCVideoTimeout:   hpd.DCVideoTimeout,
		IsAdmin:          isAdmin,
	}
	if hpdErr != nil {
		st.Error = hpdErr.Error()
	}
	return st
}

func collectOSDUIState(isAdmin bool) uiOSDState {
	osd, osdErr := hw.GetKeyboardOSD()
	st := uiOSDState{
		Supported:      osd.Supported,
		ServiceRunning: osd.ServiceRunning,
		ShowCapsLock:   osd.ShowCapsLock,
		ShowNumLock:    osd.ShowNumLock,
		HasNumLockKey:  osd.HasNumLockKey,
		IsAdmin:        isAdmin,
	}
	if osdErr != nil {
		st.Error = osdErr.Error()
	}
	return st
}

func collectNightChargeUIState() uiNightChargeState {
	nc, ncErr := hw.GetNightCharge()
	st := uiNightChargeState{
		Supported:             nc.Supported,
		Enabled:               nc.Enabled,
		Effective:             nc.Effective,
		ConservationExclusive: nc.ConservationExclusive,
	}
	if ncErr != nil {
		st.Error = ncErr.Error()
	}
	return st
}

func collectTargetedPatch(mask uintptr) map[string]any {
	patch := make(map[string]any, 4)
	var mu sync.Mutex
	var wg sync.WaitGroup
	isAdmin := hw.IsCurrentProcessAdmin()

	if mask&reloadMaskBios != 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b := collectBiosUIState()
			mu.Lock()
			patch["bios"] = b
			mu.Unlock()
		}()
	}
	if mask&reloadMaskHPD != 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := collectHPDUIState(isAdmin)
			mu.Lock()
			patch["hpd"] = h
			mu.Unlock()
		}()
	}
	if mask&reloadMaskOSD != 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			o := collectOSDUIState(isAdmin)
			mu.Lock()
			patch["osd"] = o
			mu.Unlock()
		}()
	}
	if mask&reloadMaskFlip != 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f := collectFlipUIState()
			mu.Lock()
			patch["flip"] = f
			mu.Unlock()
		}()
	}
	wg.Wait()
	return patch
}

// collectLiveTelemetryPatch 仅采集 5 秒定时轮询真正会随时间变化的动态遥测项（电池/功率/温度、充放电与性能模式、背光、刷新率/HDR），
// 跳过 BIOS WMI（53 实例）、Dolby RPC、WCS 色彩配置、HPD/OSD 服务与自启注册表，大幅降低后台 CPU 与零 SSD 写入。
func collectLiveTelemetryPatch() map[string]any {
	patch := make(map[string]any, 8)
	var mu sync.Mutex
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		pwr := hw.GetSystemPowerInfo()
		charge, chargeErr := hw.GetBatteryMode()
		chSt := uiChargeState{
			Mode:           chargeModeToKey(charge.Mode),
			Raw:            charge.Raw,
			Conservation:   charge.Conservation,
			RapidCharge:    charge.RapidCharge,
			RapidSupported: charge.RapidSupported,
		}
		if chargeErr != nil {
			chSt.Error = chargeErr.Error()
		}
		ncSt := collectNightChargeUIState()
		perf, perfErr := hw.GetPerformanceMode()
		perfSt := uiPerfState{
			Mode:      perfModeToKey(perf.Mode),
			DYTCRaw:   perf.DYTCRaw,
			DYTCAvail: perf.DYTCAvail,
		}
		if perfErr != nil {
			perfSt.Error = perfErr.Error()
		}
		usb, usbErr := hw.GetUSBCharging()
		usbSt := uiUSBState{Supported: usb.Supported, Enabled: usb.Enabled}
		if usbErr != nil {
			usbSt.Error = usbErr.Error()
		}
		kbl, kblErr := hw.GetKeyboardBacklight()
		kblSt := uiBacklightState{
			Supported:   kbl.Supported,
			Mode:        kbl.Mode.Key(),
			AutoSupport: kbl.AutoSupport,
			MaxLevel:    kbl.MaxLevel,
			DisabledOff: kbl.DisabledOff,
		}
		if kblErr != nil {
			kblSt.Error = kblErr.Error()
		}

		mu.Lock()
		patch["power"] = uiPowerState{PluggedIn: pwr.PluggedIn, Percent: pwr.Percent}
		patch["charge"] = chSt
		patch["nightCharge"] = ncSt
		patch["perf"] = perfSt
		patch["usb"] = usbSt
		patch["backlight"] = kblSt
		mu.Unlock()
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		disp, dispErr := hw.GetInternalDisplayRefresh()
		dispSt := uiDisplayState{
			DeviceName:            disp.DeviceName,
			Width:                 disp.Width,
			Height:                disp.Height,
			CurrentHz:             disp.CurrentHz,
			PhysicalHz:            disp.PhysicalHz,
			AvailableHz:           disp.AvailableHz,
			DynamicRefreshEnabled: disp.DynamicRefreshEnabled,
			IsInternal:            disp.IsInternal,
			HDRSupported:          disp.HDRSupported,
			HDREnabled:            disp.HDREnabled,
			BitsPerColor:          disp.BitsPerColor,
		}
		if dispErr != nil {
			dispSt.Error = dispErr.Error()
		}
		mu.Lock()
		patch["display"] = dispSt
		mu.Unlock()
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		health, healthErr := hw.GetBatteryHealth()
		hSt := uiHealthState{
			DesignCapacityMWh:      health.DesignCapacityMWh,
			FullChargedCapacityMWh: health.FullChargedCapacityMWh,
			CurrentCapacityMWh:     health.CurrentCapacityMWh,
			HealthPercent:          health.HealthPercent,
			CycleCount:             health.CycleCount,
			HasCycleCount:          health.HasCycleCount,
			VoltageMV:              health.VoltageMV,
			RateMW:                 health.RateMW,
			HasRate:                health.HasRate,
			TempC:                  health.TempC,
			HasTemp:                health.HasTemp,
			Chemistry:              health.Chemistry,
			Manufacturer:           health.Manufacturer,
			Serial:                 health.Serial,
			ManufactureDate:        health.ManufactureDate,
			FirstUseDate:           health.FirstUseDate,
		}
		if healthErr != nil {
			hSt.Error = healthErr.Error()
		}
		mu.Lock()
		patch["health"] = hSt
		mu.Unlock()
	}()

	wg.Wait()
	return patch
}

func collectUIState(themeMode, theme string, micaSupported bool, backdrop, activeBackdrop string, isComposition bool, initialPage string, sidebarCollapsed, devMode, maximized bool, upd uiUpdateState) uiStateSnapshot {
	snap := uiStateSnapshot{
		Version:          appVersion,
		ThemeMode:        normalizeThemeMode(themeMode),
		Theme:            theme,
		MicaSupported:    micaSupported,
		Backdrop:         normalizeBackdropMode(backdrop),
		ActiveBackdrop:   activeBackdrop,
		IsComposition:    isComposition,
		InitialPage:      initialPage,
		SidebarCollapsed: sidebarCollapsed,
		DevMode:          devMode,
		Maximized:        maximized,
	}

	var (
		wg        sync.WaitGroup
		chargeErr error
		disp      hw.DisplayRefreshInfo
		isAdmin   = hw.IsCurrentProcessAdmin()
	)

	// 组 A：EnergyDrv 相关 IOCTL（组内顺序执行避免驱动并发争抢，与其余慢速 WMI/RPC 并行）
	wg.Add(1)
	go func() {
		defer wg.Done()
		pwr := hw.GetSystemPowerInfo()
		snap.Power = uiPowerState{PluggedIn: pwr.PluggedIn, Percent: pwr.Percent}

		var charge hw.BatteryModeInfo
		charge, chargeErr = hw.GetBatteryMode()
		snap.Charge = uiChargeState{
			Mode:           chargeModeToKey(charge.Mode),
			Raw:            charge.Raw,
			Conservation:   charge.Conservation,
			RapidCharge:    charge.RapidCharge,
			RapidSupported: charge.RapidSupported,
		}
		if chargeErr != nil {
			snap.Charge.Error = chargeErr.Error()
		}

		snap.NightCharge = collectNightChargeUIState()

		perf, perfErr := hw.GetPerformanceMode()
		snap.Perf = uiPerfState{
			Mode:      perfModeToKey(perf.Mode),
			DYTCRaw:   perf.DYTCRaw,
			DYTCAvail: perf.DYTCAvail,
		}
		if perfErr != nil {
			snap.Perf.Error = perfErr.Error()
		}

		usb, usbErr := hw.GetUSBCharging()
		snap.USB = uiUSBState{Supported: usb.Supported, Enabled: usb.Enabled}
		if usbErr != nil {
			snap.USB.Error = usbErr.Error()
		}

		kbl, kblErr := hw.GetKeyboardBacklight()
		snap.Backlight = uiBacklightState{
			Supported:   kbl.Supported,
			Mode:        kbl.Mode.Key(),
			AutoSupport: kbl.AutoSupport,
			MaxLevel:    kbl.MaxLevel,
			DisabledOff: kbl.DisabledOff,
		}
		if kblErr != nil {
			snap.Backlight.Error = kblErr.Error()
		}
	}()

	// 组 B：显示刷新率、HDR、色彩配置与插拔电联动
	wg.Add(1)
	go func() {
		defer wg.Done()
		var dispErr error
		disp, dispErr = hw.GetInternalDisplayRefresh()
		snap.Display = uiDisplayState{
			DeviceName:            disp.DeviceName,
			Width:                 disp.Width,
			Height:                disp.Height,
			CurrentHz:             disp.CurrentHz,
			PhysicalHz:            disp.PhysicalHz,
			AvailableHz:           disp.AvailableHz,
			DynamicRefreshEnabled: disp.DynamicRefreshEnabled,
			IsInternal:            disp.IsInternal,
			HDRSupported:          disp.HDRSupported,
			HDREnabled:            disp.HDREnabled,
			BitsPerColor:          disp.BitsPerColor,
		}
		if dispErr != nil {
			snap.Display.Error = dispErr.Error()
		}

		clr, clrErr := hw.GetDisplayColorInfo()
		profiles := clr.Profiles
		if profiles == nil {
			profiles = []hw.ColorProfileItem{}
		}
		snap.Color = uiColorState{
			Available:     clr.Available,
			MonitorName:   clr.MonitorName,
			ActiveProfile: clr.ActiveProfile,
			Profiles:      profiles,
		}
		if clrErr != nil {
			snap.Color.Error = clrErr.Error()
		}

		autoCfg := hw.LoadAutoSceneConfig(disp)
		snap.AutoScene = uiAutoSceneState{
			Enabled:       autoCfg.Enabled,
			ACPerf:        perfModeToKey(autoCfg.ACPerf),
			DCPerf:        perfModeToKey(autoCfg.DCPerf),
			ACHz:          autoCfg.ACHz,
			DCHz:          autoCfg.DCHz,
			AutoDynamicHz: autoCfg.AutoDynamicHz,
			ACSummary:     autoCfg.SummaryText(true),
			DCSummary:     autoCfg.SummaryText(false),
		}
	}()

	// 组 C：杜比音效 RPC
	wg.Add(1)
	go func() {
		defer wg.Done()
		dolby, dolbyErr := hw.GetDolbyStatus()
		snap.Dolby = uiDolbyState{
			Available:    dolby.Available,
			Enabled:      dolby.Enabled,
			Profile:      int(dolby.Profile),
			ProfileKey:   dolby.ProfileKey,
			ProfileLabel: dolby.ProfileLabel,
			Version:      dolby.Version,
		}
		if dolbyErr != nil {
			snap.Dolby.Error = dolbyErr.Error()
		}
	}()

	// 组 D：FlipToBoot / SmartSense HPD / 键盘 OSD（UEFI + 注册表 + SCM）
	wg.Add(1)
	go func() {
		defer wg.Done()
		snap.Flip = collectFlipUIState()
		snap.HPD = collectHPDUIState(isAdmin)
		snap.OSD = collectOSDUIState(isAdmin)
	}()

	// 组 E：BIOS WMI（单次查询相对最慢，独立并发）
	wg.Add(1)
	go func() {
		defer wg.Done()
		snap.Bios = collectBiosUIState()
	}()

	// 组 F：电池健康详情（SetupDi + 电池 IOCTL）
	wg.Add(1)
	go func() {
		defer wg.Done()
		health, healthErr := hw.GetBatteryHealth()
		snap.Health = uiHealthState{
			DesignCapacityMWh:      health.DesignCapacityMWh,
			FullChargedCapacityMWh: health.FullChargedCapacityMWh,
			CurrentCapacityMWh:     health.CurrentCapacityMWh,
			HealthPercent:          health.HealthPercent,
			CycleCount:             health.CycleCount,
			HasCycleCount:          health.HasCycleCount,
			VoltageMV:              health.VoltageMV,
			RateMW:                 health.RateMW,
			HasRate:                health.HasRate,
			TempC:                  health.TempC,
			HasTemp:                health.HasTemp,
			Chemistry:              health.Chemistry,
			Manufacturer:           health.Manufacturer,
			Serial:                 health.Serial,
			ManufactureDate:        health.ManufactureDate,
			FirstUseDate:           health.FirstUseDate,
		}
		if healthErr != nil {
			snap.Health.Error = healthErr.Error()
		}
	}()

	// 组 G：任务栏监控、定时提醒、文件占用配置与自启状态
	wg.Add(1)
	go func() {
		defer wg.Done()
		tbCfg := sysmon.LoadConfig().Normalize()
		displays := listTaskbarDisplays()
		uiDisplays := make([]uiTaskbarDisplay, 0, len(displays))
		hasVertical := false
		for _, d := range displays {
			if d.IsVertical {
				hasVertical = true
			}
			uiDisplays = append(uiDisplays, uiTaskbarDisplay{
				Label:        d.DisplayLabel(),
				IsPrimary:    d.IsPrimary,
				SecondaryIdx: d.SecondaryIdx,
				IsVertical:   d.IsVertical,
			})
		}
		snap.Taskbar = uiTaskbarState{
			Enabled:         tbCfg.Enabled,
			DisplayMode:     displayModeToKey(tbCfg.DisplayMode),
			SecondaryIndex:  tbCfg.SecondaryIndex,
			ShowNet:         tbCfg.ShowNet,
			ShowPerf:        tbCfg.ShowPerf,
			ShowBattery:     tbCfg.ShowBattery,
			BatteryAutoHide: tbCfg.BatteryAutoHide,
			Order: []string{
				itemKindToKey(tbCfg.Order[0]),
				itemKindToKey(tbCfg.Order[1]),
				itemKindToKey(tbCfg.Order[2]),
			},
			Displays:           uiDisplays,
			HasVerticalTaskbar: hasVertical,
		}

		snap.Reminders = loadUIReminders()
		snap.FileLocker = uiFileLockerState{DragDropEnabled: loadFileLockerDragDrop()}
		snap.System = uiSystemState{
			Autostart: autostart.IsEnabled(),
			LogPath:   applog.DefaultPath(),
			LogDir:    applog.DefaultDir(),
			LogLevel:  applog.LoadConfiguredLevel().String(),
			Update:    upd,
		}
	}()

	wg.Wait()
	snap.System.DriverOK = chargeErr == nil
	return snap
}

func collectBiosUIState() uiBiosState {
	return collectBiosUIStateWithForceSave(false)
}

func collectBiosUIStateWithForceSave(forceSave bool) uiBiosState {
	st := uiBiosState{
		Items:       []hw.BiosSettingItem{},
		IsAdmin:     hw.IsCurrentProcessAdmin(),
		BiosVersion: hw.CurrentBiosVersion(),
	}

	// 首次探测前不展示任何 BIOS 开关，待用户点击界面中央的「立即探测」后再展示经过实测的可修改项
	if _, probed := hw.LoadBiosCapabilities(); !probed {
		return st
	}

	items, err := hw.ListBiosSettings()
	if err == nil {
		if items == nil {
			items = []hw.BiosSettingItem{}
		}
		st.Items = items
		if forceSave {
			st.CachedAt = hw.SaveBiosCache(st.Items)
		} else {
			st.CachedAt = hw.SaveBiosCacheIfChanged(st.Items)
		}
	} else if errors.Is(err, hw.ErrNeedAdminPrivilege) {
		st.NeedAdmin = true
		if snap, cacheErr := hw.LoadBiosCache(); cacheErr == nil && len(snap.Items) > 0 {
			st.Items = snap.Items
			st.CachedAt = snap.Timestamp
		}
	} else {
		st.Error = err.Error()
	}

	var capSummary hw.BiosCapabilityApplySummary
	st.Items, capSummary = hw.ApplyBiosCapabilities(st.Items)
	st.Probed = capSummary.Probed
	st.ProbedAt = capSummary.ProbedAt
	if capSummary.BiosVersion != "" {
		st.BiosVersion = capSummary.BiosVersion
	}
	st.HiddenUnsupported = capSummary.HiddenUnsupported
	st.Items, st.PendingChanges = hw.ApplyBiosPendingOverlay(st.Items)
	st.PendingReboot = len(st.PendingChanges) > 0
	return st
}

func loadUIReminders() []uiReminderItem {
	store, err := reminder.DefaultStore()
	if err != nil {
		return []uiReminderItem{}
	}
	list, err := store.Load()
	if err != nil {
		return []uiReminderItem{}
	}
	now := time.Now()
	out := make([]uiReminderItem, 0, len(list))
	for _, r := range list {
		if r.Expired(now) {
			continue
		}
		nextStr := ""
		if due, ok := r.NextAfter(now); ok {
			nextStr = due.Format("01-02 15:04")
		}
		days := r.Weekdays
		if days == nil {
			days = []int{}
		}
		out = append(out, uiReminderItem{
			ID:       r.ID,
			Time:     r.Time,
			Text:     r.Text,
			Repeat:   string(r.Repeat),
			Weekdays: days,
			Summary:  r.Summary(),
			NextFire: nextStr,
		})
	}
	return out
}

func (w *settingsWindow) handleRPC(req rpcRequest) (any, error) {
	switch req.Method {
	case "getState":
		if snap, notice := w.takePreloadedState(true); snap != nil {
			if notice == nil {
				notice = consumePendingUINotice()
			}
			if notice != nil {
				w.postUI(func() {
					w.sendJSON(rpcEvent{Event: "notice", Data: notice})
				})
			}
			return *snap, nil
		}
		isComp := w.wv != nil && w.wv.IsComposition()
		snap := collectUIState(w.themePref, w.currentTheme(), w.micaSupported, w.backdropPref, w.activeBackdrop, isComp, w.initialPage, w.sidebarCollapsed.Load(), w.devUIPath != "", isWindowZoomed(w.hwnd), w.getUpdateState())
		if notice := consumePendingUINotice(); notice != nil {
			w.postUI(func() {
				w.sendJSON(rpcEvent{Event: "notice", Data: notice})
			})
		}
		return snap, nil

	case "windowMinimize":
		w.postUI(func() {
			if w.hwnd != 0 {
				procShowWindow.Call(w.hwnd, swMinimize)
			}
		})
		return map[string]any{"ok": true}, nil

	case "windowToggleMaximize":
		w.postUI(func() {
			if w.hwnd == 0 {
				return
			}
			if isWindowZoomed(w.hwnd) {
				procShowWindow.Call(w.hwnd, swRestore)
			} else {
				procShowWindow.Call(w.hwnd, swMaximize)
			}
		})
		return map[string]any{"ok": true}, nil

	case "windowClose":
		w.postUI(func() {
			if w.hwnd != 0 {
				procPostMessageW.Call(w.hwnd, wmClose, 0, 0)
			}
		})
		return map[string]any{"ok": true}, nil

	case "windowStartDrag":
		w.postUI(func() {
			if w.hwnd != 0 {
				procReleaseCapture.Call()
				procSendMessageW.Call(w.hwnd, wmNcLButtonDown, htCaption, 0)
			}
		})
		return map[string]any{"ok": true}, nil

	case "setSidebarCollapsed":
		var p struct {
			Collapsed bool `json:"collapsed"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		if err := w.setSidebarCollapsed(p.Collapsed); err != nil {
			return nil, err
		}
		return map[string]any{"collapsed": p.Collapsed}, nil

	case "setFileLockerDragDrop":
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		if err := saveFileLockerDragDrop(p.Enabled); err != nil {
			return nil, err
		}
		w.dragDropEnabled.Store(p.Enabled)
		w.postUI(func() {
			if p.Enabled {
				registerFileDropTarget(w)
			} else {
				revokeFileDropTarget(w)
				w.sendJSON(rpcEvent{Event: "fileLockerDragLeave"})
			}
		})
		return map[string]any{"dragDropEnabled": p.Enabled}, nil

	case "browseFileToCheck":
		path := browseFileToCheck(w.hwnd)
		return map[string]any{"path": path}, nil

	case "findFileLockers":
		var p struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		lockers, err := filelock.FindLockers(p.Path)
		if err != nil {
			return nil, err
		}
		return map[string]any{"path": p.Path, "lockers": lockers}, nil

	case "closeLockingProcesses":
		var p struct {
			Path string   `json:"path"`
			PIDs []uint32 `json:"pids"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		if len(p.PIDs) == 0 {
			return nil, errors.New("未选择要结束的进程")
		}
		return closeLockingProcesses(p.Path, p.PIDs)

	case "setWindowTheme":
		var p struct {
			ThemeMode string `json:"themeMode"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		eff, err := w.setThemeMode(p.ThemeMode)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"themeMode":      normalizeThemeMode(p.ThemeMode),
			"theme":          eff,
			"activeBackdrop": w.activeBackdrop,
		}, nil

	case "setWindowBackdrop":
		var p struct {
			Backdrop string `json:"backdrop"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		active, err := w.setBackdropMode(p.Backdrop)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"backdrop":       normalizeBackdropMode(p.Backdrop),
			"activeBackdrop": active,
			"isComposition":  w.wv != nil && w.wv.IsComposition(),
		}, nil

	case "setChargeMode":
		var p struct {
			Mode string `json:"mode"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		target, ok := keyToChargeMode(p.Mode)
		if !ok {
			return nil, fmt.Errorf("未知充电模式: %s", p.Mode)
		}
		info, err := hw.SetBatteryMode(target)
		if err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskHardware)
		return map[string]any{
			"mode":         chargeModeToKey(info.Mode),
			"matched":      info.Mode == target,
			"raw":          info.Raw,
			"conservation": info.Conservation,
			"rapidCharge":  info.RapidCharge,
			"nightCharge":  collectNightChargeUIState(),
		}, nil

	case "setNightCharge":
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		info, err := hw.SetNightCharge(p.Enabled)
		if err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskHardware)
		return map[string]any{
			"enabled":               info.Enabled,
			"effective":             info.Effective,
			"conservationExclusive": info.ConservationExclusive,
			"matched":               info.Enabled == p.Enabled,
		}, nil

	case "setPerfMode":
		var p struct {
			Mode string `json:"mode"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		target := keyToPerfMode(p.Mode)
		if target == hw.PerfUnknown {
			return nil, fmt.Errorf("未知性能模式: %s", p.Mode)
		}
		info, err := hw.SetPerformanceMode(target)
		if err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskHardware)
		return map[string]any{
			"mode":    perfModeToKey(info.Mode),
			"matched": info.Mode == target,
		}, nil

	case "setUSBCharging":
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		info, err := hw.SetUSBCharging(p.Enabled)
		if err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskHardware)
		return map[string]any{"enabled": info.Enabled}, nil

	case "toggleFlipToBoot":
		var p struct {
			Enabled bool `json:"enabled"`
			Toggle  bool `json:"toggle"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		cur, curErr := hw.GetFlipToBoot()
		if errors.Is(curErr, hw.ErrNeedAdminPrivilege) {
			mode := "off"
			if p.Toggle {
				mode = "toggle"
			} else if p.Enabled {
				mode = "on"
			}
			if err := hw.LaunchElevatedFlipSet(mode); err != nil {
				return nil, err
			}
			return map[string]any{"elevated": true}, nil
		}
		if curErr != nil {
			return nil, curErr
		}
		target := p.Enabled
		if p.Toggle {
			target = !cur.Enabled
		}
		next, err := hw.SetFlipToBoot(target)
		if err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskHardware)
		return map[string]any{"enabled": next.Enabled, "elevated": false}, nil

	case "setDisplayHz":
		var p struct {
			Hz uint32 `json:"hz"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		disp, err := hw.SetInternalDisplayRefresh(p.Hz)
		if err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskHardware)
		return map[string]any{
			"currentHz":             disp.CurrentHz,
			"physicalHz":            disp.PhysicalHz,
			"dynamicRefreshEnabled": disp.DynamicRefreshEnabled,
		}, nil

	case "setDisplayDynamicHz":
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		disp, err := hw.SetInternalDisplayDynamicRefresh(p.Enabled)
		if err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskHardware)
		return map[string]any{
			"currentHz":             disp.CurrentHz,
			"dynamicRefreshEnabled": disp.DynamicRefreshEnabled,
		}, nil

	case "setBacklight":
		var p struct {
			Mode string `json:"mode"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		target, ok := hw.ParseBacklightMode(strings.ToLower(strings.TrimSpace(p.Mode)))
		if !ok {
			return nil, fmt.Errorf("未知键盘背光模式: %s", p.Mode)
		}
		info, err := hw.SetKeyboardBacklight(target)
		if err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskHardware)
		return map[string]any{
			"mode":    info.Mode.Key(),
			"matched": info.Mode == target,
		}, nil

	case "setDisplayHDR":
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		disp, err := hw.SetInternalDisplayHDR(p.Enabled)
		if err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskHardware)
		return map[string]any{
			"hdrEnabled":   disp.HDREnabled,
			"bitsPerColor": disp.BitsPerColor,
		}, nil

	case "setColorProfile":
		var p struct {
			FileName string `json:"fileName"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		info, err := hw.SetDisplayColorProfile(p.FileName)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"activeProfile": info.ActiveProfile,
		}, nil

	case "setDolbyEnabled":
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		info, err := hw.SetDolbyEnabled(p.Enabled)
		if err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskHardware)
		return map[string]any{
			"enabled":      info.Enabled,
			"profileKey":   info.ProfileKey,
			"profileLabel": info.ProfileLabel,
			"matched":      info.Enabled == p.Enabled,
		}, nil

	case "setDolbyProfile":
		var p struct {
			Profile string `json:"profile"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		target, ok := hw.ParseDolbyProfile(p.Profile)
		if !ok {
			return nil, fmt.Errorf("未知杜比音效模式: %s", p.Profile)
		}
		info, err := hw.SetDolbyProfile(target)
		if err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskHardware)
		return map[string]any{
			"enabled":      info.Enabled,
			"profileKey":   info.ProfileKey,
			"profileLabel": info.ProfileLabel,
			"matched":      info.Profile == target,
		}, nil

	case "setHPDField":
		var p struct {
			Field string `json:"field"`
			Value uint32 `json:"value"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		_, err := hw.SetSmartSenseHPDField(p.Field, p.Value)
		if errors.Is(err, hw.ErrNeedAdminPrivilege) {
			if err := hw.LaunchElevatedHPDSet(p.Field, p.Value); err != nil {
				return nil, err
			}
			return map[string]any{"elevated": true}, nil
		}
		if err != nil {
			return nil, err
		}
		applog.Infof("hpd", "updated %s=%d", p.Field, p.Value)
		return map[string]any{"elevated": false, "hpd": collectHPDUIState(true)}, nil

	case "setOSDField":
		var p struct {
			Field   string `json:"field"`
			Enabled bool   `json:"enabled"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		_, err := hw.SetKeyboardOSDField(p.Field, p.Enabled)
		if errors.Is(err, hw.ErrNeedAdminPrivilege) {
			if err := hw.LaunchElevatedOSDSet(p.Field, p.Enabled); err != nil {
				return nil, err
			}
			return map[string]any{"elevated": true}, nil
		}
		if err != nil {
			return nil, err
		}
		applog.Infof("osd", "updated %s=%v", p.Field, p.Enabled)
		return map[string]any{"elevated": false, "osd": collectOSDUIState(true)}, nil

	case "refreshBios":
		return collectBiosUIStateWithForceSave(true), nil

	case "probeBiosCapabilities":
		if hw.IsCurrentProcessAdmin() {
			if _, err := hw.ProbeBiosCapabilities(); err != nil {
				return nil, err
			}
			return map[string]any{"elevated": false, "bios": collectBiosUIState()}, nil
		}
		if err := hw.LaunchElevatedBiosProbe(); err != nil {
			return nil, err
		}
		return map[string]any{"elevated": true}, nil

	case "readBiosElevated":
		st := collectBiosUIState()
		if st.IsAdmin || (!st.NeedAdmin && len(st.Items) > 0) {
			return map[string]any{"elevated": false, "bios": st}, nil
		}
		if err := hw.LaunchElevatedBiosSnapshot(); err != nil {
			return nil, err
		}
		return map[string]any{"elevated": true}, nil

	case "setBiosSetting":
		var p struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		if _, err := hw.ValidateBiosEdit(p.Name, p.Value); err != nil {
			return nil, err
		}
		if !hw.IsCurrentProcessAdmin() {
			if err := hw.LaunchElevatedBiosDialog(p.Name, p.Value); err != nil {
				return nil, err
			}
			return map[string]any{"elevated": true}, nil
		}
		item, err := hw.SetBiosSetting(p.Name, p.Value)
		if err != nil {
			return nil, err
		}
		applog.Infof("bios", "updated %s -> %s", p.Name, item.Value)
		return map[string]any{
			"elevated":   false,
			"needReboot": true,
			"item":       item,
			"bios":       collectBiosUIState(),
		}, nil

	case "rebootSystem":
		applog.Infof("bios", "system reboot requested from settings UI")
		cmd := exec.Command("shutdown.exe", "/r", "/t", "0")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("发起重启失败：%w", err)
		}
		return map[string]any{"rebooting": true}, nil

	case "saveAutoScene":
		var p struct {
			Enabled       bool   `json:"enabled"`
			ACPerf        string `json:"acPerf"`
			DCPerf        string `json:"dcPerf"`
			ACHz          uint32 `json:"acHz"`
			DCHz          uint32 `json:"dcHz"`
			AutoDynamicHz bool   `json:"autoDynamicHz"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		cfg := hw.AutoSceneConfig{
			Enabled:       p.Enabled,
			ACPerf:        keyToPerfMode(p.ACPerf),
			DCPerf:        keyToPerfMode(p.DCPerf),
			ACHz:          p.ACHz,
			DCHz:          p.DCHz,
			AutoDynamicHz: p.AutoDynamicHz,
		}
		if err := hw.SaveAutoSceneConfig(cfg); err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskAutoScene)
		return map[string]any{
			"acSummary": cfg.SummaryText(true),
			"dcSummary": cfg.SummaryText(false),
		}, nil

	case "applyAutoSceneNow":
		disp, _ := hw.GetInternalDisplayRefresh()
		cfg := hw.LoadAutoSceneConfig(disp)
		pwr := hw.GetSystemPowerInfo()
		res := hw.ApplyAutoScene(cfg, pwr.PluggedIn)
		if res.PerfErr != nil {
			return nil, res.PerfErr
		}
		if res.HzErr != nil {
			return nil, res.HzErr
		}
		notifyTrayReload(reloadMaskHardware)
		msg := res.Summary
		if msg == "" {
			msg = "当前状态已符合目标策略，无需变更"
		}
		return map[string]any{"summary": msg}, nil

	case "saveTaskbarConfig":
		var p struct {
			Enabled         bool     `json:"enabled"`
			DisplayMode     string   `json:"displayMode"`
			SecondaryIndex  int      `json:"secondaryIndex"`
			ShowNet         bool     `json:"showNet"`
			ShowPerf        bool     `json:"showPerf"`
			ShowBattery     bool     `json:"showBattery"`
			BatteryAutoHide bool     `json:"batteryAutoHide"`
			Order           []string `json:"order"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		cfg := sysmon.LoadConfig().Normalize()
		cfg.Enabled = p.Enabled
		cfg.DisplayMode = keyToDisplayMode(p.DisplayMode)
		cfg.SecondaryIndex = p.SecondaryIndex
		cfg.ShowNet = p.ShowNet
		cfg.ShowPerf = p.ShowPerf
		cfg.ShowBattery = p.ShowBattery
		cfg.BatteryAutoHide = true
		if len(p.Order) == 3 {
			var ord [3]sysmon.ItemKind
			valid := true
			for i, k := range p.Order {
				kind, ok := keyToItemKind(k)
				if !ok {
					valid = false
					break
				}
				ord[i] = kind
			}
			if valid {
				cfg.Order = ord
			}
		}
		cfg = cfg.Normalize()
		if err := sysmon.SaveConfig(cfg); err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskTaskbar)
		return map[string]any{"saved": true}, nil

	case "saveReminder":
		var p struct {
			ID       string `json:"id"`
			Time     string `json:"time"`
			Text     string `json:"text"`
			Repeat   string `json:"repeat"`
			Weekdays []int  `json:"weekdays"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		r := reminder.Reminder{
			ID:       strings.TrimSpace(p.ID),
			Time:     strings.TrimSpace(p.Time),
			Text:     strings.TrimSpace(p.Text),
			Repeat:   reminder.RepeatMode(strings.TrimSpace(p.Repeat)),
			Weekdays: p.Weekdays,
		}.Normalized()
		if err := r.Validate(); err != nil {
			return nil, err
		}
		if h, m, err := reminder.ParseTime(r.Time); err == nil {
			r.Time = fmt.Sprintf("%02d:%02d", h, m)
		}
		store, err := reminder.DefaultStore()
		if err != nil {
			return nil, err
		}
		list, _ := store.Load()
		if r.ID == "" {
			r.ID = reminder.NewID()
			r.CreatedAt = time.Now()
		}
		replaced := false
		for i, old := range list {
			if old.ID == r.ID {
				r.CreatedAt = old.CreatedAt
				list[i] = r
				replaced = true
				break
			}
		}
		if !replaced {
			list = append(list, r)
		}
		sort.SliceStable(list, func(i, j int) bool {
			if list[i].Time != list[j].Time {
				return list[i].Time < list[j].Time
			}
			return list[i].ID < list[j].ID
		})
		if err := store.Save(list); err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskReminders)
		return loadUIReminders(), nil

	case "deleteReminder":
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		store, err := reminder.DefaultStore()
		if err != nil {
			return nil, err
		}
		list, err := store.Load()
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		kept := make([]reminder.Reminder, 0, len(list))
		for _, r := range list {
			if r.ID != p.ID {
				kept = append(kept, r)
			}
		}
		if err := store.Save(kept); err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskReminders)
		return loadUIReminders(), nil

	case "setAutostart":
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		if err := autostart.SetEnabled(p.Enabled); err != nil {
			return nil, err
		}
		return map[string]any{"enabled": autostart.IsEnabled()}, nil

	case "checkUpdate":
		ctx, cancel := context.WithTimeout(context.Background(), updateRequestTimeout)
		defer cancel()
		rel, err := update.FetchLatest(ctx, update.DefaultRepo)
		if err != nil {
			if errors.Is(err, update.ErrNoRelease) {
				u := uiUpdateState{}
				w.setUpdateState(u)
				return map[string]any{"hasNew": false, "message": "暂无已发布的正式版本"}, nil
			}
			u := uiUpdateState{Error: err.Error()}
			w.setUpdateState(u)
			return nil, err
		}
		if update.IsNewer(appVersion, rel.Tag) {
			u := uiUpdateState{LatestTag: rel.Tag, LatestURL: rel.URL}
			w.setUpdateState(u)
			return map[string]any{"hasNew": true, "latestTag": rel.Tag, "latestURL": rel.URL}, nil
		}
		w.setUpdateState(uiUpdateState{})
		return map[string]any{"hasNew": false, "message": fmt.Sprintf("当前 %s 已是最新版本", appVersion)}, nil

	case "openUpdateURL":
		var p struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		if !isValidReleaseURL(p.URL) {
			return nil, errors.New("仅允许打开 github.com 官方发布页面")
		}
		openExternalURL(p.URL)
		return map[string]any{"opened": true}, nil

	case "setLogLevel":
		var p struct {
			Level string `json:"level"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		lv, ok := applog.ParseLevel(p.Level)
		if !ok {
			return nil, fmt.Errorf("无效日志级别: %s", p.Level)
		}
		if err := applog.SaveConfiguredLevel(lv); err != nil {
			return nil, err
		}
		notifyTrayReload(reloadMaskLogLevel)
		return map[string]any{"level": lv.String()}, nil

	case "readLogTail":
		var p struct {
			Lines int `json:"lines"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Lines <= 0 || p.Lines > 500 {
			p.Lines = 80
		}
		lines, err := applog.ReadTail(applog.DefaultPath(), p.Lines)
		if err != nil {
			if os.IsNotExist(err) {
				return map[string]any{"lines": []string{}}, nil
			}
			return nil, err
		}
		return map[string]any{"lines": lines}, nil

	case "openLogDir":
		openLogDir()
		return map[string]any{"opened": true}, nil

	case "clearLogs":
		lg := applog.New(applog.DefaultDir(), applog.LoadConfiguredLevel(), applog.DefaultMaxBytes, applog.DefaultMaxFiles)
		if err := lg.Clear(); err != nil {
			return nil, err
		}
		return map[string]any{"cleared": true}, nil

	default:
		return nil, fmt.Errorf("未知 RPC 方法: %s", req.Method)
	}
}
