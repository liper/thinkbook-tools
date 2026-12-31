//go:build windows

package app

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"thinkbook-tools/internal/applog"
	"thinkbook-tools/internal/autostart"
	"thinkbook-tools/internal/hw"
	"thinkbook-tools/internal/reminder"
	"thinkbook-tools/internal/sysmon"
	"thinkbook-tools/internal/update"
)

const (
	wmDestroy               = 0x0002
	wmEndSession            = 0x0016
	wmNull                  = 0x0000
	wmTimer                 = 0x0113
	wmPowerBroadcast        = 0x0218
	pbtApmPowerStatusChange = 0x000A
	pbtApmResumeAutomatic   = 0x0012
	pbtPowerSettingChange   = 0x8013
	deviceNotifyWindowHdl   = 0x00000000
	wmApp                   = 0x8000
	wmTrayCallback          = wmApp + 1
	wmTrayUICallback        = wmApp + 3

	wmLButtonUp = 0x0202
	wmRButtonUp = 0x0205

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo    = 0x00000001
	niifError   = 0x00000003
	niifNoSound = 0x00000010

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfDisabled  = 0x00000002
	mfChecked   = 0x00000008
	mfSeparator = 0x00000800

	miimState   = 0x00000001
	miimID      = 0x00000002
	miimSubMenu = 0x00000004
	miimString  = 0x00000040
	miimBitmap  = 0x00000080
	mfsGrayed   = 0x00000003
	mfsDisabled = 0x00000003

	mimStyle      = 0x00000010
	mnsCheckOrBmp = 0x04000000

	tpmRightButton = 0x0002
	tpmNoNotify    = 0x0080
	tpmReturnCmd   = 0x0100
	tpmBottomAlign = 0x0020

	swpNoSize     = 0x0001
	swpNoZOrder   = 0x0004
	swpNoActivate = 0x0010

	menuIDStatus          = 1001
	menuIDConservation    = 1002
	menuIDNormal          = 1003
	menuIDRapid           = 1004
	menuIDRefresh         = 1005
	menuIDAutoStart       = 1006
	menuIDExit            = 1007
	menuIDPerfQuiet       = 1011
	menuIDPerfBalanced    = 1012
	menuIDPerfPerformance = 1013
	menuIDBatteryHealth   = 1014
	menuIDUSBCharging     = 1015
	menuIDFlipToBoot      = 1016
	menuIDAutoScene       = 1017
	menuIDOpenLogs        = 1018
	menuIDCheckUpdate     = 1019
	menuIDOpenUI          = 1020
	menuIDKblOff          = 1021
	menuIDKblLow          = 1022
	menuIDKblHigh         = 1023
	menuIDKblAuto         = 1024
	menuIDNightCharge     = 1025
	menuIDDolbyToggle     = 1026

	timerRefreshID = 1
	refreshMs      = 15000

	errorAlreadyExists = 183
	mbOK               = 0x00000000
	mbYesNo            = 0x00000004
	mbIconInformation  = 0x00000040
	mbIconQuestion     = 0x00000020
	mbIconError        = 0x00000010
	mbSetForeground    = 0x00010000
	mbTopmost          = 0x00040000
	idYes              = 6
)

var (
	modUser32                            = syscall.NewLazyDLL("user32.dll")
	modShell32                           = syscall.NewLazyDLL("shell32.dll")
	modKernel32                          = syscall.NewLazyDLL("kernel32.dll")
	procGetModuleHandleW                 = modKernel32.NewProc("GetModuleHandleW")
	procCreateMutexW                     = modKernel32.NewProc("CreateMutexW")
	procRegisterClassExW                 = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW                  = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow                    = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW                   = modUser32.NewProc("DefWindowProcW")
	procGetMessageW                      = modUser32.NewProc("GetMessageW")
	procTranslateMessage                 = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW                 = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage                  = modUser32.NewProc("PostQuitMessage")
	procPostMessageW                     = modUser32.NewProc("PostMessageW")
	procRegisterWindowMessage            = modUser32.NewProc("RegisterWindowMessageW")
	procSetTimer                         = modUser32.NewProc("SetTimer")
	procKillTimer                        = modUser32.NewProc("KillTimer")
	procCreatePopupMenu                  = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW                      = modUser32.NewProc("AppendMenuW")
	procInsertMenuItemW                  = modUser32.NewProc("InsertMenuItemW")
	procSetMenuInfo                      = modUser32.NewProc("SetMenuInfo")
	procDestroyMenu                      = modUser32.NewProc("DestroyMenu")
	procTrackPopupMenuEx                 = modUser32.NewProc("TrackPopupMenuEx")
	procGetCursorPos                     = modUser32.NewProc("GetCursorPos")
	procSetWindowPos                     = modUser32.NewProc("SetWindowPos")
	procSetForegroundWindow              = modUser32.NewProc("SetForegroundWindow")
	procMessageBoxW                      = modUser32.NewProc("MessageBoxW")
	procRegisterPowerSettingNotification = modUser32.NewProc("RegisterPowerSettingNotification")
	procUnregisterPowerSettingNotif      = modUser32.NewProc("UnregisterPowerSettingNotification")
	procShellNotifyIconW                 = modShell32.NewProc("Shell_NotifyIconW")
)

type point struct {
	X, Y int32
}

type msg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type wndClassEx struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

type menuItemInfo struct {
	CbSize        uint32
	FMask         uint32
	FType         uint32
	FState        uint32
	WID           uint32
	HSubMenu      uintptr
	HbmpChecked   uintptr
	HbmpUnchecked uintptr
	DwItemData    uintptr
	DwTypeData    *uint16
	Cch           uint32
	HbmpItem      uintptr
}

type menuInfo struct {
	CbSize          uint32
	FMask           uint32
	DwStyle         uint32
	CyMax           uint32
	HbrBack         uintptr
	DwContextHelpID uint32
	DwMenuData      uintptr
}

type trayApp struct {
	hwnd                   uintptr
	taskbarCreatedID       uint32
	appIcon                uintptr
	appIconSize            int
	appIconLight           bool
	state                  hw.BatteryModeInfo
	nightCharge            hw.NightChargeInfo
	perf                   hw.PerfModeInfo
	usb                    hw.USBChargingInfo
	backlight              hw.KeyboardBacklightInfo
	dolby                  hw.DolbyStatusInfo
	health                 hw.BatteryHealthInfo
	flip                   hw.FlipToBootInfo
	disp                   hw.DisplayRefreshInfo
	autoScene              hw.AutoSceneConfig
	power                  hw.SystemPowerInfo
	lastErr                error
	nightChargeErr         error
	perfErr                error
	usbErr                 error
	backlightErr           error
	dolbyErr               error
	healthErr              error
	flipErr                error
	dispErr                error
	vpcWatcher             *hw.VPCEventWatcher
	lastOverTempNotify     time.Time
	lastPowerKnown         bool
	lastPluggedIn          bool
	autoSceneRunning       bool
	autoScenePending       bool
	autoScenePendingPlug   bool
	autoScenePendingNotify bool
	menuOpen               bool
	refreshInFlight        atomic.Bool
	refreshPending         atomic.Bool
	refreshPendingNotify   atomic.Bool
	uiMu                   sync.Mutex
	uiCalls                []func()

	reminders       []reminder.Reminder
	reminderStore   reminder.Store
	reminderFired   map[string]string
	reminderMu      sync.Mutex
	reminderLoadErr error

	taskbarCfg sysmon.Config
	taskbarMon *taskbarMonitorManager

	updateRelease         update.Release
	updateErr             error
	updateChecking        bool
	updateLastCheck       time.Time
	updateNotifiedVersion string
	updateStopCh          chan struct{}
}

var globalTray *trayApp

func acquireSingleInstance() (syscall.Handle, bool) {
	name, _ := syscall.UTF16PtrFromString(`Local\ThinkBookTools_SingleInstance`)
	h, _, err := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return 0, true
	}
	if errno, ok := err.(syscall.Errno); ok && errno == errorAlreadyExists {
		syscall.CloseHandle(syscall.Handle(h))
		return 0, false
	}
	return syscall.Handle(h), true
}

func showMessageBox(title, text string, flags uint32) int {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(text)
	ret, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), uintptr(flags))
	return int(ret)
}

func copyUTF16(dst []uint16, s string) {
	for i := range dst {
		dst[i] = 0
	}
	src, err := syscall.UTF16FromString(s)
	if err != nil {
		return
	}
	maxLen := len(dst) - 1
	if len(src)-1 < maxLen {
		maxLen = len(src) - 1
	}
	for i := 0; i < maxLen; i++ {
		dst[i] = src[i]
	}
}

func runTray() (retErr error) {
	lg := applog.Init()
	defer applog.Close()
	defer func() {
		if r := recover(); r != nil {
			writeCrashRecord("tray-main", r, debug.Stack())
			retErr = fmt.Errorf("未捕获异常: %v", r)
		}
	}()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	enableDPIAwareness()
	ensureIPCMessages()
	applog.Infof("tray", "startup version=%s pid=%d level=%s log=%s", appVersion, os.Getpid(), lg.Level(), lg.Path())

	// 放在单实例检查之前：即使旧版本仍在运行，启动新版本也能顺带修正自启路径。
	if updated, err := autostart.SyncPath(); err != nil {
		applog.Warnf("autostart", "sync path failed: %v", err)
	} else if updated {
		applog.Infof("autostart", "startup path updated to current executable")
	}

	mutexHandle, ok := acquireSingleInstance()
	if !ok {
		applog.Infof("tray", "another instance is already running, opening settings window")
		openSettingsWindow("")
		return nil
	}
	if mutexHandle != 0 {
		defer syscall.CloseHandle(mutexHandle)
	}

	trayIconSize := getSmallIconSizeForWindow(0)
	if trayIconSize < 32 {
		trayIconSize = 32
	}
	trayLight := isTaskbarLightTheme()
	app := &trayApp{
		appIcon:      CreateAppIconForTheme(trayIconSize, trayLight),
		appIconSize:  trayIconSize,
		appIconLight: trayLight,
	}
	defer DestroyIconHandle(app.appIcon)
	globalTray = app

	taskbarMsgName, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	rMsg, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(taskbarMsgName)))
	app.taskbarCreatedID = uint32(rMsg)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("ThinkBookToolsClass")
	winTitle, _ := syscall.UTF16PtrFromString("ThinkBookTools")

	wc := wndClassEx{
		CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		LpfnWndProc:   syscall.NewCallback(trayWndProc),
		HInstance:     hInst,
		HIcon:         app.appIcon,
		HIconSm:       app.appIcon,
		LpszClassName: className,
	}
	atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return fmt.Errorf("注册窗口类失败: %w", err)
	}

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(winTitle)),
		0,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("创建隐藏窗口失败: %w", err)
	}
	app.hwnd = hwnd

	app.refreshState()
	app.autoScene = hw.LoadAutoSceneConfig(app.disp)
	app.taskbarCfg = sysmon.LoadConfig()
	app.taskbarMon = newTaskbarMonitorManager(hwnd)
	defer app.taskbarMon.Stop()
	app.syncTaskbarChargeTarget()
	app.taskbarMon.ApplyConfig(app.taskbarCfg)
	app.loadReminders()
	if app.power.Percent >= 0 {
		app.lastPowerKnown = true
		app.lastPluggedIn = app.power.PluggedIn
	}
	if err := app.addTrayIcon(); err != nil {
		procDestroyWindow.Call(hwnd)
		return err
	}
	defer app.removeTrayIcon()

	if app.reminderLoadErr != nil {
		app.updateTrayIcon("提醒列表读取失败", app.reminderLoadErr.Error(), niifError|niifNoSound)
	}
	app.startReminderLoop()
	app.loadUpdateState()
	app.startUpdateLoop()
	app.startVPCEventWatcher()
	defer app.stopVPCEventWatcher()

	procSetTimer.Call(hwnd, timerRefreshID, refreshMs, 0)
	defer procKillTimer.Call(hwnd, timerRefreshID)

	if procRegisterPowerSettingNotification.Find() == nil {
		hPowerNotif, _, _ := procRegisterPowerSettingNotification.Call(
			hwnd,
			uintptr(unsafe.Pointer(&hw.ACDCPowerSourceGUID)),
			deviceNotifyWindowHdl,
		)
		if hPowerNotif != 0 && procUnregisterPowerSettingNotif.Find() == nil {
			defer procUnregisterPowerSettingNotif.Call(hPowerNotif)
		}
	}

	var m msg
	for {
		ret, _, callErr := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			applog.Infof("tray", "message loop exited ret=%d err=%v", int32(ret), callErr)
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	applog.Infof("tray", "shutdown complete")
	return nil
}

func trayWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	app := globalTray
	if app != nil {
		if app.taskbarCreatedID != 0 && message == app.taskbarCreatedID {
			applog.Infof("tray", "TaskbarCreated received (explorer restarted), re-adding tray icon and taskbar monitor")
			_ = app.addTrayIcon()
			if app.taskbarMon != nil {
				app.taskbarMon.OnDisplayOrTaskbarChanged()
			}
			app.refreshStateAsync(false)
			return 0
		}
		if ipcReloadMsg != 0 && message == ipcReloadMsg {
			app.handleExternalReload(wParam)
			return 0
		}

		switch message {
		case wmTaskbarSample:
			if app.taskbarMon != nil {
				app.taskbarMon.OnSampleReady()
			}
			return 0

		case wmTaskbarOpenConfig:
			openSettingsWindow("taskbar")
			return 0

		case wmDisplayChange:
			applog.Infof("tray", "WM_DISPLAYCHANGE received")
			if app.taskbarMon != nil {
				app.taskbarMon.OnDisplayOrTaskbarChanged()
			}
			return 0

		case wmSettingChange, wmDwmColorizationColorChanged:
			applog.Debugf("tray", "theme/setting change message=0x%X", message)
			app.ensureAppIconTheme()
			app.updateTrayIcon("", "", 0)
			if app.taskbarMon != nil {
				app.taskbarMon.OnThemeChanged()
			}
			return 0

		case wmTrayCallback:
			evt := uint32(lParam & 0xFFFF)
			switch evt {
			case wmLButtonUp:
				openSettingsWindow("")
			case wmRButtonUp:
				app.showContextMenu()
			}
			return 0

		case wmTrayUICallback:
			app.drainMainUI()
			return 0

		case wmTimer:
			if wParam == timerRefreshID {
				app.refreshStateAsync(false)
				app.checkReminders()
				if app.taskbarMon != nil {
					app.taskbarMon.SyncPlacement()
				}
			}
			return 0

		case wmPowerBroadcast:
			applog.Debugf("tray", "WM_POWERBROADCAST event=0x%X", wParam)
			app.refreshStateAsync(true)
			return 1

		case wmEndSession:
			if wParam != 0 {
				applog.Infof("tray", "WM_ENDSESSION received (system logoff/shutdown), shutting down")
				procDestroyWindow.Call(hwnd)
			}
			return 0

		case wmDestroy:
			applog.Infof("tray", "WM_DESTROY received, stopping taskbar monitor and posting quit")
			closeSettingsWindow()
			app.stopUpdateLoop()
			if app.taskbarMon != nil {
				app.taskbarMon.Stop()
			}
			procPostQuitMessage.Call(0)
			return 0
		}
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func (a *trayApp) postMainUI(fn func()) {
	a.uiMu.Lock()
	a.uiCalls = append(a.uiCalls, fn)
	a.uiMu.Unlock()
	if a.hwnd != 0 {
		procPostMessageW.Call(a.hwnd, wmTrayUICallback, 0, 0)
	}
}

func (a *trayApp) drainMainUI() {
	a.uiMu.Lock()
	calls := a.uiCalls
	a.uiCalls = nil
	a.uiMu.Unlock()
	for _, fn := range calls {
		fn()
	}
}

func (a *trayApp) checkPowerTransition() {
	if a.power.Percent < 0 {
		return
	}
	plugged := a.power.PluggedIn
	if !a.lastPowerKnown {
		a.lastPowerKnown = true
		a.lastPluggedIn = plugged
		return
	}
	if plugged == a.lastPluggedIn {
		return
	}
	a.lastPluggedIn = plugged
	if a.autoScene.Enabled {
		a.triggerAutoSceneAsync(plugged, true)
	}
}

func (a *trayApp) triggerAutoSceneAsync(pluggedIn bool, notify bool) {
	if a.autoSceneRunning {
		a.autoScenePending = true
		a.autoScenePendingPlug = pluggedIn
		a.autoScenePendingNotify = notify
		return
	}
	cfg := a.autoScene
	a.autoSceneRunning = true
	settle := time.Duration(0)
	if notify {
		// 电源插拔瞬间等待 Windows 与显卡驱动完成自身的 AC/DC 状态切换，避免刷新率被覆盖
		settle = 450 * time.Millisecond
	}
	go func() {
		defer recoverAndLogPanic("auto-scene")
		applog.Infof("autoscene", "apply start plugged=%v notify=%v", pluggedIn, notify)
		res := hw.ApplyAutoSceneWithSettle(cfg, pluggedIn, settle)
		if res.HzErr != nil || res.PerfErr != nil {
			applog.Warnf("autoscene", "apply finished with error plugged=%v hzErr=%v perfErr=%v summary=%q", pluggedIn, res.HzErr, res.PerfErr, res.Summary)
		} else if res.Summary != "" {
			applog.Infof("autoscene", "apply ok plugged=%v summary=%q", pluggedIn, res.Summary)
		}
		a.postMainUI(func() {
			a.autoSceneRunning = false
			if res.PerfErr == nil && res.PerfInfo.Mode != hw.PerfUnknown {
				a.perf = res.PerfInfo
				a.perfErr = nil
			}
			if res.DispInfo.DeviceName != "" {
				a.disp = res.DispInfo
				a.dispErr = nil
			}
			if notify {
				if res.HzErr != nil {
					a.updateTrayIcon("插拔电刷新率切换失败", res.HzErr.Error(), niifError|niifNoSound)
				} else if res.PerfErr != nil {
					a.updateTrayIcon("插拔电性能模式切换失败", res.PerfErr.Error(), niifError|niifNoSound)
				} else if res.Summary != "" {
					a.updateTrayIcon("ThinkBook Tools", res.Summary, niifInfo|niifNoSound)
				} else {
					a.updateTrayIcon("", "", 0)
				}
			} else {
				a.updateTrayIcon("", "", 0)
			}
			notifySettingsWindowReload(reloadMaskHardware)
			if a.autoScenePending {
				nextPlug := a.autoScenePendingPlug
				nextNotify := a.autoScenePendingNotify
				a.autoScenePending = false
				if a.autoScene.Enabled {
					a.triggerAutoSceneAsync(nextPlug, nextNotify)
				}
			}
		})
	}()
}

func (a *trayApp) syncTaskbarChargeTarget() {
	if a.taskbarMon == nil {
		return
	}
	target := 100
	if a.lastErr == nil && a.state.Conservation {
		target = 80
	}
	a.taskbarMon.SetChargeTargetPercent(target)
}

type trayHardwareSnapshot struct {
	state          hw.BatteryModeInfo
	lastErr        error
	nightCharge    hw.NightChargeInfo
	nightChargeErr error
	perf           hw.PerfModeInfo
	perfErr        error
	usb            hw.USBChargingInfo
	usbErr         error
	backlight      hw.KeyboardBacklightInfo
	backlightErr   error
	dolby          hw.DolbyStatusInfo
	dolbyErr       error
	health         hw.BatteryHealthInfo
	healthErr      error
	flip           hw.FlipToBootInfo
	flipErr        error
	disp           hw.DisplayRefreshInfo
	dispErr        error
	power          hw.SystemPowerInfo
}

func collectTraySnapshot() trayHardwareSnapshot {
	var snap trayHardwareSnapshot
	var wg sync.WaitGroup

	// 组 1：EnergyDrv IOCTL（组内顺序防驱动冲突）
	wg.Add(1)
	go func() {
		defer wg.Done()
		snap.state, snap.lastErr = hw.GetBatteryMode()
		snap.nightCharge, snap.nightChargeErr = hw.GetNightCharge()
		snap.perf, snap.perfErr = hw.GetPerformanceMode()
		snap.usb, snap.usbErr = hw.GetUSBCharging()
		snap.backlight, snap.backlightErr = hw.GetKeyboardBacklight()
		snap.power = hw.GetSystemPowerInfo()
	}()

	// 组 2：Dolby RPC + 电池健康 IOCTL
	wg.Add(1)
	go func() {
		defer wg.Done()
		snap.dolby, snap.dolbyErr = hw.GetDolbyStatus()
		snap.health, snap.healthErr = hw.GetBatteryHealth()
	}()

	// 组 3：UEFI FlipToBoot + 显示刷新率
	wg.Add(1)
	go func() {
		defer wg.Done()
		snap.flip, snap.flipErr = hw.GetFlipToBoot()
		snap.disp, snap.dispErr = hw.GetInternalDisplayRefresh()
	}()

	wg.Wait()
	return snap
}

func (a *trayApp) applyTraySnapshot(snap trayHardwareSnapshot) {
	a.state = snap.state
	a.lastErr = snap.lastErr
	if a.lastErr != nil {
		applog.Throttledf("hw-battery-mode", 5*time.Minute, applog.LevelWarn, "hw", "GetBatteryMode failed: %v", a.lastErr)
	}
	a.syncTaskbarChargeTarget()
	a.nightCharge, a.nightChargeErr = snap.nightCharge, snap.nightChargeErr
	a.perf, a.perfErr = snap.perf, snap.perfErr
	if a.perfErr != nil {
		applog.Throttledf("hw-perf-mode", 5*time.Minute, applog.LevelWarn, "hw", "GetPerformanceMode failed: %v", a.perfErr)
	}
	a.usb, a.usbErr = snap.usb, snap.usbErr
	a.backlight, a.backlightErr = snap.backlight, snap.backlightErr
	a.dolby, a.dolbyErr = snap.dolby, snap.dolbyErr
	a.health, a.healthErr = snap.health, snap.healthErr
	a.flip, a.flipErr = snap.flip, snap.flipErr
	a.disp, a.dispErr = snap.disp, snap.dispErr
	a.power = snap.power
}

func (a *trayApp) refreshState() {
	a.applyTraySnapshot(collectTraySnapshot())
}

// refreshStateAsync 在后台并发采集托盘硬件状态（单飞去重），完成后回到主线程刷新图标与电源切换检测，
// 避免 Dolby RPC 或电池 IOCTL 阻塞托盘 Win32 消息循环导致点击卡顿。
func (a *trayApp) refreshStateAsync(notifySettings bool) {
	if notifySettings {
		a.refreshPendingNotify.Store(true)
	}
	if !a.refreshInFlight.CompareAndSwap(false, true) {
		a.refreshPending.Store(true)
		return
	}
	go func() {
		defer recoverAndLogPanic("tray-refresh-state")
		snap := collectTraySnapshot()
		shouldNotify := a.refreshPendingNotify.Swap(false)
		a.postMainUI(func() {
			a.applyTraySnapshot(snap)
			a.checkPowerTransition()
			a.updateTrayIcon("", "", 0)
			if shouldNotify {
				notifySettingsWindowReload(reloadMaskHardware)
			}
			a.refreshInFlight.Store(false)
			if a.refreshPending.Swap(false) {
				a.refreshStateAsync(a.refreshPendingNotify.Swap(false))
			}
		})
	}()
}

func (a *trayApp) tooltipText() string {
	powerText := ""
	if a.power.Percent >= 0 {
		plug := "电池"
		if a.power.PluggedIn {
			plug = "已插电"
		}
		powerText = fmt.Sprintf(" | %d%%(%s)", a.power.Percent, plug)
	}
	perfText := ""
	if a.perfErr == nil && a.perf.Mode != hw.PerfUnknown {
		perfText = " / " + a.perf.Mode.Label()
	}
	healthText := ""
	if a.healthErr == nil {
		if a.health.HealthPercent > 0 && a.health.HasTemp {
			healthText = fmt.Sprintf(" | 健康%.0f%% %.1f°C", a.health.HealthPercent, a.health.TempC)
		} else if a.health.HealthPercent > 0 {
			healthText = fmt.Sprintf(" | 健康%.0f%%", a.health.HealthPercent)
		}
	}
	if a.lastErr != nil {
		return "ThinkBook 控制 - 充电异常" + perfText + powerText + healthText
	}
	return fmt.Sprintf("ThinkBook - %s%s%s%s", a.state.Mode.Label(), perfText, powerText, healthText)
}

func (a *trayApp) currentIcon() uintptr {
	return a.appIcon
}

// ensureAppIconTheme 在任务栏深浅色变化时重绘托盘图标（浅色底换深色描边）。
func (a *trayApp) ensureAppIconTheme() {
	light := isTaskbarLightTheme()
	if light == a.appIconLight {
		return
	}
	hIcon := CreateAppIconForTheme(a.appIconSize, light)
	if hIcon == 0 {
		return
	}
	old := a.appIcon
	a.appIcon = hIcon
	a.appIconLight = light
	if old != 0 {
		DestroyIconHandle(old)
	}
	applog.Infof("tray", "taskbar theme changed (light=%v), tray icon re-rendered", light)
}

func (a *trayApp) addTrayIcon() error {
	var nid notifyIconData
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = a.hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmTrayCallback
	nid.HIcon = a.currentIcon()
	copyUTF16(nid.SzTip[:], a.tooltipText())

	ret, _, err := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	if ret == 0 {
		return fmt.Errorf("添加托盘图标失败: %w", err)
	}
	return nil
}

func (a *trayApp) updateTrayIcon(balloonTitle, balloonText string, balloonFlags uint32) {
	a.ensureAppIconTheme()
	var nid notifyIconData
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = a.hwnd
	nid.UID = 1
	nid.UFlags = nifIcon | nifTip
	nid.HIcon = a.currentIcon()
	copyUTF16(nid.SzTip[:], a.tooltipText())

	if balloonText != "" {
		nid.UFlags |= nifInfo
		copyUTF16(nid.SzInfoTitle[:], balloonTitle)
		copyUTF16(nid.SzInfo[:], balloonText)
		nid.DwInfoFlags = balloonFlags
	}

	procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (a *trayApp) removeTrayIcon() {
	var nid notifyIconData
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = a.hwnd
	nid.UID = 1
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func appendMenuItem(menu uintptr, flags uint32, id uintptr, text string) {
	if flags&mfSeparator != 0 {
		procAppendMenuW.Call(menu, uintptr(mfSeparator), 0, 0)
		return
	}
	p, _ := syscall.UTF16PtrFromString(text)
	procAppendMenuW.Call(menu, uintptr(flags), id, uintptr(unsafe.Pointer(p)))
}

func appendMenuItemWithBitmap(menu uintptr, id uint32, text string, state uint32, hSubMenu uintptr, hBmp uintptr) bool {
	p, _ := syscall.UTF16PtrFromString(text)
	mii := menuItemInfo{
		CbSize:     uint32(unsafe.Sizeof(menuItemInfo{})),
		FMask:      miimString,
		DwTypeData: p,
	}
	if id != 0 {
		mii.FMask |= miimID
		mii.WID = id
	}
	if state != 0 {
		mii.FMask |= miimState
		mii.FState = state
	}
	if hSubMenu != 0 {
		mii.FMask |= miimSubMenu
		mii.HSubMenu = hSubMenu
	}
	if hBmp != 0 {
		mii.FMask |= miimBitmap
		mii.HbmpItem = hBmp
	}
	ret, _, _ := procInsertMenuItemW.Call(menu, uintptr(^uint32(0)), 1, uintptr(unsafe.Pointer(&mii)))
	return ret != 0
}

func setMenuCheckOrBmpStyle(menu uintptr) {
	mi := menuInfo{
		CbSize:  uint32(unsafe.Sizeof(menuInfo{})),
		FMask:   mimStyle,
		DwStyle: mnsCheckOrBmp,
	}
	procSetMenuInfo.Call(menu, uintptr(unsafe.Pointer(&mi)))
}

func (a *trayApp) showContextMenu() {
	if a.menuOpen {
		return
	}
	a.menuOpen = true
	defer func() { a.menuOpen = false }()

	// 打开菜单前实时读取一次硬件状态，确保勾选与图标状态准确
	a.refreshState()
	a.updateTrayIcon("", "", 0)

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	// 先将隐藏宿主窗口同步到光标所在屏幕，确保菜单及图标均按目标屏幕 DPI 渲染
	procSetWindowPos.Call(
		a.hwnd,
		0,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		0,
		uintptr(swpNoSize|swpNoZOrder|swpNoActivate),
	)

	iconSize := getSmallIconSizeForWindow(a.hwnd)
	appBmp := CreateAppMenuBitmapForTheme(iconSize, !isWindowsAppsDarkTheme())
	healthBmp := CreateBatteryHealthMenuBitmap(a.health.HealthPercent, a.healthErr == nil, iconSize)
	chargeBmp := CreateChargeMenuBitmap(a.state.Mode, iconSize)
	perfBmp := CreatePerfMenuBitmap(a.perf.Mode, iconSize)
	// 先注册位图销毁，后注册菜单销毁（LIFO 顺序确保先 DestroyMenu 再 DeleteObject）
	defer DestroyBitmapHandle(appBmp)
	defer DestroyBitmapHandle(healthBmp)
	defer DestroyBitmapHandle(chargeBmp)
	defer DestroyBitmapHandle(perfBmp)

	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)
	setMenuCheckOrBmpStyle(hMenu)

	chargeShort := shortChargeLabel(a.state.Mode, a.lastErr != nil)
	perfShort := "未知"
	if a.perfErr == nil {
		perfShort = a.perf.Mode.ShortLabel()
	}

	statusLine := "ThinkBook Tools"
	if a.power.Percent >= 0 {
		plug := "电池"
		if a.power.PluggedIn {
			plug = "已插电"
		}
		statusLine = fmt.Sprintf("电量 %d%% · %s", a.power.Percent, plug)
	}

	appendMenuItemWithBitmap(hMenu, menuIDStatus, statusLine, mfsGrayed|mfsDisabled, 0, appBmp)
	appendMenuItem(hMenu, mfString, menuIDOpenUI, "打开主界面...")
	appendMenuItem(hMenu, mfSeparator, 0, "")

	if a.healthErr == nil {
		healthTitle := "电池健康 · 详情"
		if a.health.HealthPercent > 0 {
			healthTitle = fmt.Sprintf("电池健康 · %.1f%%", a.health.HealthPercent)
		}
		hHealthMenu, _, _ := procCreatePopupMenu.Call()
		if hHealthMenu != 0 {
			hasSummary := false
			if a.health.HealthPercent > 0 {
				appendMenuItem(hHealthMenu, mfString|mfGrayed|mfDisabled, 0, fmt.Sprintf("健康度：%.1f%%", a.health.HealthPercent))
				hasSummary = true
			}
			if a.health.HasCycleCount {
				appendMenuItem(hHealthMenu, mfString|mfGrayed|mfDisabled, 0, fmt.Sprintf("循环次数：%d 次", a.health.CycleCount))
				hasSummary = true
			}
			if a.health.HasTemp {
				appendMenuItem(hHealthMenu, mfString|mfGrayed|mfDisabled, 0, fmt.Sprintf("电池温度：%.1f °C", a.health.TempC))
				hasSummary = true
			}
			if hasSummary {
				appendMenuItem(hHealthMenu, mfSeparator, 0, "")
			}
			appendMenuItem(hHealthMenu, mfString, menuIDBatteryHealth, "查看完整详情...")
			if !appendMenuItemWithBitmap(hMenu, 0, healthTitle, 0, hHealthMenu, healthBmp) {
				procDestroyMenu.Call(hHealthMenu)
			}
		}
	} else {
		appendMenuItemWithBitmap(hMenu, menuIDBatteryHealth, "电池健康 · 读取失败", mfsGrayed|mfsDisabled, 0, healthBmp)
	}
	appendMenuItem(hMenu, mfSeparator, 0, "")

	// 二级菜单：充电模式（使用电池状态图标）
	hChargeMenu, _, _ := procCreatePopupMenu.Call()
	if hChargeMenu != 0 {
		consFlags := uint32(mfString)
		if a.state.Mode == hw.ModeConservation {
			consFlags |= mfChecked
		}
		appendMenuItem(hChargeMenu, consFlags, menuIDConservation, "养护模式（限充）")

		normFlags := uint32(mfString)
		if a.state.Mode == hw.ModeNormal {
			normFlags |= mfChecked
		}
		appendMenuItem(hChargeMenu, normFlags, menuIDNormal, "常规模式（满充）")

		rapidFlags := uint32(mfString)
		if a.state.Mode == hw.ModeRapid {
			rapidFlags |= mfChecked
		}
		if a.lastErr == nil && !a.state.RapidSupported {
			rapidFlags |= mfGrayed | mfDisabled
		}
		appendMenuItem(hChargeMenu, rapidFlags, menuIDRapid, "智能快充")

		chargeTitle := fmt.Sprintf("充电模式 · %s", chargeShort)
		if !appendMenuItemWithBitmap(hMenu, 0, chargeTitle, 0, hChargeMenu, chargeBmp) {
			procDestroyMenu.Call(hChargeMenu)
		}
	}

	// 二级菜单：性能模式（使用动态仪表盘图标）
	hPerfMenu, _, _ := procCreatePopupMenu.Call()
	if hPerfMenu != 0 {
		quietFlags := uint32(mfString)
		if a.perfErr == nil && a.perf.Mode == hw.PerfQuiet {
			quietFlags |= mfChecked
		}
		appendMenuItem(hPerfMenu, quietFlags, menuIDPerfQuiet, "节能模式（省电）")

		balancedFlags := uint32(mfString)
		if a.perfErr == nil && a.perf.Mode == hw.PerfBalanced {
			balancedFlags |= mfChecked
		}
		appendMenuItem(hPerfMenu, balancedFlags, menuIDPerfBalanced, "智能模式（平衡）")

		perfFlags := uint32(mfString)
		if a.perfErr == nil && a.perf.Mode == hw.PerfPerformance {
			perfFlags |= mfChecked
		}
		appendMenuItem(hPerfMenu, perfFlags, menuIDPerfPerformance, "性能模式（高性能）")

		perfTitle := fmt.Sprintf("性能模式 · %s", perfShort)
		if !appendMenuItemWithBitmap(hMenu, 0, perfTitle, 0, hPerfMenu, perfBmp) {
			procDestroyMenu.Call(hPerfMenu)
		}
	}

	appendMenuItem(hMenu, mfSeparator, 0, "")

	if a.nightChargeErr == nil && a.nightCharge.Supported {
		ncFlags := uint32(mfString)
		if a.nightCharge.Enabled {
			ncFlags |= mfChecked
		}
		appendMenuItem(hMenu, ncFlags, menuIDNightCharge, "夜间充电模式")
	}

	if a.dolbyErr == nil && a.dolby.Available {
		dolbyFlags := uint32(mfString)
		dolbyLabel := "杜比音效"
		if a.dolby.Enabled {
			dolbyFlags |= mfChecked
			if a.dolby.ProfileLabel != "" {
				dolbyLabel = fmt.Sprintf("杜比音效 · %s", a.dolby.ProfileLabel)
			}
		}
		appendMenuItem(hMenu, dolbyFlags, menuIDDolbyToggle, dolbyLabel)
	}

	// 二级菜单：键盘背光（仅在支持时显示）
	if a.backlightErr == nil && a.backlight.Supported {
		hKblMenu, _, _ := procCreatePopupMenu.Call()
		if hKblMenu != 0 {
			addKbl := func(mode hw.BacklightMode, id uintptr, title string) {
				flags := uint32(mfString)
				if a.backlight.Mode == mode {
					flags |= mfChecked
				}
				appendMenuItem(hKblMenu, flags, id, title)
			}
			addKbl(hw.BacklightOff, menuIDKblOff, "关闭")
			if a.backlight.MaxLevel <= 1 {
				addKbl(hw.BacklightLow, menuIDKblLow, "开启")
			} else {
				addKbl(hw.BacklightLow, menuIDKblLow, "低亮")
				addKbl(hw.BacklightHigh, menuIDKblHigh, "高亮")
			}
			if a.backlight.AutoSupport {
				addKbl(hw.BacklightAuto, menuIDKblAuto, "自动（感应环境光）")
			}
			kblTitle := fmt.Sprintf("键盘背光 · %s", a.backlight.Mode.Label())
			if !appendMenuItemWithBitmap(hMenu, 0, kblTitle, 0, hKblMenu, 0) {
				procDestroyMenu.Call(hKblMenu)
			}
		}
	}

	usbFlags := uint32(mfString)
	usbLabel := "关机 USB 供电"
	if a.usbErr != nil {
		usbFlags |= mfGrayed | mfDisabled
		usbLabel = "关机 USB 供电（异常）"
	} else if !a.usb.Supported {
		usbFlags |= mfGrayed | mfDisabled
		usbLabel = "关机 USB 供电（不支持）"
	} else if a.usb.Enabled {
		usbFlags |= mfChecked
	}
	appendMenuItem(hMenu, usbFlags, menuIDUSBCharging, usbLabel)

	appendMenuItem(hMenu, mfSeparator, 0, "")
	autoFlags := uint32(mfString)
	if autostart.IsEnabled() {
		autoFlags |= mfChecked
	}
	appendMenuItem(hMenu, autoFlags, menuIDAutoStart, "开机自启")

	appendMenuItem(hMenu, mfSeparator, 0, "")
	appendMenuItem(hMenu, mfString, menuIDExit, "退出")

	procSetForegroundWindow.Call(a.hwnd)

	cmd, _, _ := procTrackPopupMenuEx.Call(
		hMenu,
		uintptr(tpmRightButton|tpmReturnCmd|tpmNoNotify|tpmBottomAlign),
		uintptr(pt.X),
		uintptr(pt.Y),
		a.hwnd,
		0,
	)
	procPostMessageW.Call(a.hwnd, wmNull, 0, 0)

	switch uint32(cmd) {
	case menuIDOpenUI:
		openSettingsWindow("")
	case menuIDBatteryHealth:
		publishUINotice(uiNoticePayload{Action: "openBatteryModal"})
		openSettingsWindow("power")
	case menuIDConservation:
		a.switchMode(hw.ModeConservation)
	case menuIDNormal:
		a.switchMode(hw.ModeNormal)
	case menuIDRapid:
		a.switchMode(hw.ModeRapid)
	case menuIDPerfQuiet:
		a.switchPerfMode(hw.PerfQuiet)
	case menuIDPerfBalanced:
		a.switchPerfMode(hw.PerfBalanced)
	case menuIDPerfPerformance:
		a.switchPerfMode(hw.PerfPerformance)
	case menuIDUSBCharging:
		a.toggleUSBCharging()
	case menuIDNightCharge:
		a.toggleNightCharge()
	case menuIDDolbyToggle:
		a.toggleDolby()
	case menuIDKblOff:
		a.switchBacklight(hw.BacklightOff)
	case menuIDKblLow:
		a.switchBacklight(hw.BacklightLow)
	case menuIDKblHigh:
		a.switchBacklight(hw.BacklightHigh)
	case menuIDKblAuto:
		a.switchBacklight(hw.BacklightAuto)
	case menuIDAutoStart:
		next := !autostart.IsEnabled()
		if err := autostart.SetEnabled(next); err != nil {
			a.updateTrayIcon("开机自启设置失败", err.Error(), niifError|niifNoSound)
		} else if next {
			a.updateTrayIcon("ThinkBook Tools", "已开启开机自动启动", niifInfo|niifNoSound)
		} else {
			a.updateTrayIcon("ThinkBook Tools", "已取消开机自动启动", niifInfo|niifNoSound)
		}
	case menuIDExit:
		applog.Infof("tray", "exit requested from context menu")
		procDestroyWindow.Call(a.hwnd)
	}
}

func openLogDir() {
	dir := applog.DefaultDir()
	_ = os.MkdirAll(dir, 0o755)
	if procShellExecuteW.Find() != nil {
		return
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	path, _ := syscall.UTF16PtrFromString(dir)
	procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(path)), 0, 0, swShowNormal)
}

func shortChargeLabel(m hw.ChargeMode, hasErr bool) string {
	if hasErr {
		return "异常"
	}
	switch m {
	case hw.ModeConservation:
		return "养护"
	case hw.ModeNormal:
		return "常规"
	case hw.ModeRapid:
		return "快充"
	default:
		return "未知"
	}
}

func (a *trayApp) switchMode(target hw.ChargeMode) {
	info, err := hw.SetBatteryMode(target)
	a.power = hw.GetSystemPowerInfo()
	if err != nil {
		a.lastErr = err
		a.updateTrayIcon("切换失败", err.Error(), niifError|niifNoSound)
		return
	}
	a.state = info
	a.lastErr = nil
	a.syncTaskbarChargeTarget()
	if info.Mode != target {
		a.updateTrayIcon(
			"模式未变更",
			fmt.Sprintf("已发送切换指令，但当前仍为：%s", info.Mode.Label()),
			niifError|niifNoSound,
		)
		return
	}
	a.updateTrayIcon("ThinkBook Tools", "已切换至："+info.Mode.Description(), niifInfo|niifNoSound)
	notifySettingsWindowReload(reloadMaskHardware)
}

func (a *trayApp) handleExternalReload(mask uintptr) {
	if mask == 0 {
		mask = reloadMaskAll
	}
	if mask&reloadMaskHardware != 0 {
		a.refreshStateAsync(false)
	}
	if mask&reloadMaskAutoScene != 0 {
		a.autoScene = hw.LoadAutoSceneConfig(a.disp)
	}
	if mask&reloadMaskTaskbar != 0 {
		a.taskbarCfg = sysmon.LoadConfig()
		a.syncTaskbarChargeTarget()
		if a.taskbarMon != nil {
			a.taskbarMon.ApplyConfig(a.taskbarCfg)
		}
	}
	if mask&reloadMaskReminders != 0 {
		a.loadReminders()
		a.checkReminders()
	}
	if mask&reloadMaskLogLevel != 0 {
		if lg := applog.Default(); lg != nil {
			lg.SetLevel(applog.LoadConfiguredLevel())
		}
	}
}

func (a *trayApp) switchPerfMode(target hw.PerfMode) {
	info, err := hw.SetPerformanceMode(target)
	a.power = hw.GetSystemPowerInfo()
	if err != nil {
		a.perfErr = err
		a.updateTrayIcon("性能模式切换失败", err.Error(), niifError|niifNoSound)
		return
	}
	a.perf = info
	a.perfErr = nil
	if info.Mode != target {
		a.updateTrayIcon(
			"性能模式未变更",
			fmt.Sprintf("已发送切换指令，但当前仍为：%s", info.Mode.Label()),
			niifError|niifNoSound,
		)
		return
	}
	a.updateTrayIcon("ThinkBook Tools", "已切换至："+info.Mode.Description(), niifInfo|niifNoSound)
	notifySettingsWindowReload(reloadMaskHardware)
}

func (a *trayApp) toggleUSBCharging() {
	if a.usbErr != nil || !a.usb.Supported {
		return
	}
	target := !a.usb.Enabled
	next, err := hw.SetUSBCharging(target)
	if err != nil {
		a.usbErr = err
		a.updateTrayIcon("关机 USB 供电切换失败", err.Error(), niifError|niifNoSound)
		return
	}
	a.usb = next
	a.usbErr = nil
	if next.Enabled != target {
		a.updateTrayIcon("关机 USB 供电未变更", "状态未发生变化，请稍后重试", niifError|niifNoSound)
		return
	}
	if next.Enabled {
		a.updateTrayIcon("ThinkBook Tools", "已开启：关机 USB 供电", niifInfo|niifNoSound)
	} else {
		a.updateTrayIcon("ThinkBook Tools", "已关闭：关机 USB 供电", niifInfo|niifNoSound)
	}
	notifySettingsWindowReload(reloadMaskHardware)
}

func (a *trayApp) toggleFlipToBoot() {
	if errors.Is(a.flipErr, hw.ErrNeedAdminPrivilege) {
		if err := hw.LaunchElevatedFlipSet("toggle"); err != nil {
			a.updateTrayIcon("无法请求管理员权限", err.Error(), niifError|niifNoSound)
		}
		return
	}
	if a.flipErr != nil {
		return
	}
	target := !a.flip.Enabled
	next, err := hw.SetFlipToBoot(target)
	if err != nil {
		a.flipErr = err
		a.updateTrayIcon("开盖开机切换失败", err.Error(), niifError|niifNoSound)
		return
	}
	a.flip = next
	a.flipErr = nil
	if next.Enabled {
		a.updateTrayIcon("ThinkBook Tools", "已开启：开盖开机", niifInfo|niifNoSound)
	} else {
		a.updateTrayIcon("ThinkBook Tools", "已关闭：开盖开机", niifInfo|niifNoSound)
	}
	notifySettingsWindowReload(reloadMaskHardware)
}

func (a *trayApp) startVPCEventWatcher() {
	w, err := hw.StartVPCEventWatcher(func(ev hw.VPCEvent) {
		applog.Debugf("vpc", "hardware event mask=0x%08X kbl=%v adapter=%v mic=%v overTemp=%v",
			ev.Mask, ev.KeyboardLED, ev.Adapter, ev.Mic, ev.BatteryOverTemp)
		time.AfterFunc(120*time.Millisecond, func() {
			a.postMainUI(func() {
				a.refreshState()
				a.checkPowerTransition()
				if ev.BatteryOverTemp && time.Since(a.lastOverTempNotify) >= 10*time.Minute {
					a.lastOverTempNotify = time.Now()
					a.updateTrayIcon("电池过温告警", "检测到电池温度过高，请检查散热或暂停高负载充电。", niifError)
				} else {
					a.updateTrayIcon("", "", 0)
				}
				notifySettingsWindowReload(reloadMaskHardware)
			})
		})
	})
	if err != nil {
		applog.Debugf("vpc", "StartVPCEventWatcher unavailable, fallback to timer polling: %v", err)
		return
	}
	a.vpcWatcher = w
	applog.Infof("vpc", "hardware event watcher started")
}

func (a *trayApp) stopVPCEventWatcher() {
	if a.vpcWatcher != nil {
		a.vpcWatcher.Stop()
		a.vpcWatcher = nil
	}
}

func (a *trayApp) switchBacklight(target hw.BacklightMode) {
	next, err := hw.SetKeyboardBacklight(target)
	if err != nil {
		a.backlightErr = err
		a.updateTrayIcon("键盘背光切换失败", err.Error(), niifError|niifNoSound)
		return
	}
	a.backlight = next
	a.backlightErr = nil
	a.updateTrayIcon("ThinkBook Tools", "键盘背光已切换至："+next.Mode.Label(), niifInfo|niifNoSound)
	notifySettingsWindowReload(reloadMaskHardware)
}

func (a *trayApp) toggleNightCharge() {
	if a.nightChargeErr != nil || !a.nightCharge.Supported {
		return
	}
	target := !a.nightCharge.Enabled
	next, err := hw.SetNightCharge(target)
	if err != nil {
		a.nightChargeErr = err
		a.updateTrayIcon("夜间充电模式切换失败", err.Error(), niifError|niifNoSound)
		return
	}
	a.nightCharge = next
	a.nightChargeErr = nil
	if next.Enabled != target {
		a.updateTrayIcon("夜间充电模式未变更", "状态未发生变化，请稍后重试", niifError|niifNoSound)
		return
	}
	if next.Enabled {
		a.updateTrayIcon("ThinkBook Tools", "已开启：夜间充电模式", niifInfo|niifNoSound)
	} else {
		a.updateTrayIcon("ThinkBook Tools", "已关闭：夜间充电模式", niifInfo|niifNoSound)
	}
	notifySettingsWindowReload(reloadMaskHardware)
}

func (a *trayApp) toggleDolby() {
	if a.dolbyErr != nil || !a.dolby.Available {
		return
	}
	target := !a.dolby.Enabled
	next, err := hw.SetDolbyEnabled(target)
	if err != nil {
		a.dolbyErr = err
		a.updateTrayIcon("杜比音效切换失败", err.Error(), niifError|niifNoSound)
		return
	}
	a.dolby = next
	a.dolbyErr = nil
	if next.Enabled {
		a.updateTrayIcon("ThinkBook Tools", fmt.Sprintf("已开启杜比音效（%s）", next.ProfileLabel), niifInfo|niifNoSound)
	} else {
		a.updateTrayIcon("ThinkBook Tools", "已关闭杜比音效", niifInfo|niifNoSound)
	}
	notifySettingsWindowReload(reloadMaskHardware)
}
