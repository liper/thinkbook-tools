//go:build windows

package main

import (
	"errors"
	"fmt"
	"image"
	"math"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	wmPaint       = 0x000F
	wmEraseBkgnd  = 0x0014
	wmActivate    = 0x0006
	wmKeyDown     = 0x0100
	wmMouseMove   = 0x0200
	wmLButtonDown = 0x0201
	wmMouseLeave  = 0x02A3
	wmSetCursor   = 0x0020
	wmDpiChanged  = 0x02E0

	wmFlyoutCallback = wmApp + 2

	waInactive = 0
	vkEscape   = 0x1B

	wsPopup        = 0x80000000
	wsExTopmost    = 0x00000008
	wsExToolWindow = 0x00000080

	hwndTopmost   = ^uintptr(0) // (HWND)-1
	swpShowWindow = 0x0040
	swHide        = 0

	monitorDefaultToNearest = 2
	mdtEffectiveDPI         = 0

	tmeLeave = 0x00000002

	idcArrow = 32512
	idcHand  = 32649

	transparentBkMode = 1
	cleartypeQuality  = 5
	fwNormal          = 400
	fwSemiBold        = 600
	srcCopy           = 0x00CC0020

	dtLeft        = 0x00000000
	dtCenter      = 0x00000001
	dtRight       = 0x00000002
	dtVCenter     = 0x00000004
	dtSingleLine  = 0x00000020
	dtEndEllipsis = 0x00008000
	dtNoPrefix    = 0x00000800

	dwmwaUseImmersiveDarkMode    = 20
	dwmwaWindowCornerPreference  = 33
	dwmwcpRound                  = 2
	regDword                     = 4
	htClient                     = 1
	flyoutWidthDIP               = 312
	flyoutHeightDIP              = 428
	flyoutEdgeMarginDIP          = 10
	flyoutDismissDebounceTimeout = 260 * time.Millisecond
)

var (
	modDwmapi = syscall.NewLazyDLL("dwmapi.dll")

	procShowWindow            = modUser32.NewProc("ShowWindow")
	procInvalidateRect        = modUser32.NewProc("InvalidateRect")
	procUpdateWindow          = modUser32.NewProc("UpdateWindow")
	procBeginPaint            = modUser32.NewProc("BeginPaint")
	procEndPaint              = modUser32.NewProc("EndPaint")
	procDrawTextW             = modUser32.NewProc("DrawTextW")
	procLoadCursorW           = modUser32.NewProc("LoadCursorW")
	procSetCursor             = modUser32.NewProc("SetCursor")
	procTrackMouseEvent       = modUser32.NewProc("TrackMouseEvent")
	procMonitorFromRect       = modUser32.NewProc("MonitorFromRect")
	procGetMonitorInfoW       = modUser32.NewProc("GetMonitorInfoW")
	procGetDpiForMonitor      = modShcore.NewProc("GetDpiForMonitor")
	procDwmSetWindowAttribute = modDwmapi.NewProc("DwmSetWindowAttribute")
	procCreateCompatibleDC    = modGdi32.NewProc("CreateCompatibleDC")
	procDeleteDC              = modGdi32.NewProc("DeleteDC")
	procSelectObject          = modGdi32.NewProc("SelectObject")
	procBitBlt                = modGdi32.NewProc("BitBlt")
	procCreateFontW           = modGdi32.NewProc("CreateFontW")
	procSetBkMode             = modGdi32.NewProc("SetBkMode")
	procSetTextColor          = modGdi32.NewProc("SetTextColor")
	procGetTextExtentPoint32W = modGdi32.NewProc("GetTextExtentPoint32W")
)

type size2D struct {
	CX, CY int32
}

type rect struct {
	Left, Top, Right, Bottom int32
}

func (r rect) contains(x, y int32) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

type paintStruct struct {
	Hdc         uintptr
	FErase      int32
	RcPaint     rect
	FRestore    int32
	FIncUpdate  int32
	RgbReserved [32]byte
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect
	RcWork    rect
	DwFlags   uint32
}

type trackMouseEventStruct struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

type flyoutView int

const (
	flyoutViewMain flyoutView = iota
	flyoutViewBatteryDetail
	flyoutViewAutoScene
)

type flyoutAction int

const (
	actNone flyoutAction = iota
	actRefresh
	actExit
	actBack
	actBatteryDetail
	actAutoSceneConfig
	actToggleAutoScene
	actApplyAutoSceneNow
	actACPerfNone
	actACPerfQuiet
	actACPerfBalanced
	actACPerfHigh
	actACHZNone
	actACHZLow
	actACHZHigh
	actDCPerfNone
	actDCPerfQuiet
	actDCPerfBalanced
	actDCPerfHigh
	actDCHZNone
	actDCHZLow
	actDCHZHigh
	actChargeConservation
	actChargeNormal
	actChargeRapid
	actPerfQuiet
	actPerfBalanced
	actPerfPerformance
	actToggleUSB
	actToggleFlip
	actToggleAutoStart
)

type hitRegion struct {
	action   flyoutAction
	bounds   rect
	disabled bool
}

type flyoutTheme struct {
	dark          bool
	windowBg      rgba
	windowBorder  rgba
	cardBg        rgba
	cardHoverBg   rgba
	cardBorder    rgba
	divider       rgba
	trackBg       rgba
	pillHoverBg   rgba
	btnBg         rgba
	btnHoverBg    rgba
	btnDangerBg   rgba
	btnDangerText rgba
	textPrimary   rgba
	textSecondary rgba
	textMuted     rgba
	toggleOffBg   rgba
	toggleOnBg    rgba
	toggleThumb   rgba
	accentBlue    rgba
	statusOk      rgba
	statusErr     rgba
}

func getFlyoutTheme(dark bool) flyoutTheme {
	if dark {
		return flyoutTheme{
			dark:          true,
			windowBg:      rgba{28, 31, 38, 255},
			windowBorder:  rgba{58, 65, 78, 255},
			cardBg:        rgba{38, 42, 52, 255},
			cardHoverBg:   rgba{46, 51, 63, 255},
			cardBorder:    rgba{54, 60, 74, 255},
			divider:       rgba{52, 58, 72, 255},
			trackBg:       rgba{24, 27, 34, 255},
			pillHoverBg:   rgba{48, 54, 68, 255},
			btnBg:         rgba{44, 49, 60, 255},
			btnHoverBg:    rgba{58, 65, 79, 255},
			btnDangerBg:   rgba{127, 29, 29, 255},
			btnDangerText: rgba{254, 202, 202, 255},
			textPrimary:   rgba{248, 250, 252, 255},
			textSecondary: rgba{160, 174, 192, 255},
			textMuted:     rgba{113, 128, 150, 255},
			toggleOffBg:   rgba{71, 85, 105, 255},
			toggleOnBg:    rgba{59, 130, 246, 255},
			toggleThumb:   rgba{248, 250, 252, 255},
			accentBlue:    rgba{96, 165, 250, 255},
			statusOk:      rgba{52, 211, 153, 255},
			statusErr:     rgba{248, 113, 113, 255},
		}
	}
	return flyoutTheme{
		dark:          false,
		windowBg:      rgba{245, 247, 250, 255},
		windowBorder:  rgba{216, 222, 232, 255},
		cardBg:        rgba{255, 255, 255, 255},
		cardHoverBg:   rgba{248, 250, 252, 255},
		cardBorder:    rgba{226, 232, 240, 255},
		divider:       rgba{236, 240, 246, 255},
		trackBg:       rgba{241, 245, 249, 255},
		pillHoverBg:   rgba{226, 232, 240, 255},
		btnBg:         rgba{255, 255, 255, 255},
		btnHoverBg:    rgba{226, 232, 240, 255},
		btnDangerBg:   rgba{254, 226, 226, 255},
		btnDangerText: rgba{185, 28, 28, 255},
		textPrimary:   rgba{15, 23, 42, 255},
		textSecondary: rgba{71, 85, 105, 255},
		textMuted:     rgba{148, 163, 184, 255},
		toggleOffBg:   rgba{203, 213, 225, 255},
		toggleOnBg:    rgba{37, 99, 235, 255},
		toggleThumb:   rgba{255, 255, 255, 255},
		accentBlue:    rgba{37, 99, 235, 255},
		statusOk:      rgba{22, 163, 74, 255},
		statusErr:     rgba{220, 38, 38, 255},
	}
}

func isSystemDarkTheme() bool {
	subKey, _ := syscall.UTF16PtrFromString(`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`)
	valName, _ := syscall.UTF16PtrFromString(`AppsUseLightTheme`)
	var hKey uintptr
	ret, _, _ := procRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(subKey)), 0, keyQueryValue, uintptr(unsafe.Pointer(&hKey)))
	if ret != 0 {
		return false
	}
	defer procRegCloseKey.Call(hKey)

	var typ uint32
	var val uint32
	size := uint32(unsafe.Sizeof(val))
	ret, _, _ = procRegQueryValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(valName)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&val)),
		uintptr(unsafe.Pointer(&size)),
	)
	if ret != 0 || typ != regDword {
		return false
	}
	return val == 0
}

type flyoutLayout struct {
	width  int32
	height int32
	dpi    int

	headerAppIcon rect
	headerTitle   rect
	btnRefresh    rect
	btnExit       rect

	batteryCard   rect
	batteryIcon   rect
	batteryLine1  rect
	batteryDetail rect
	batteryLine2  rect

	chargeCard  rect
	chargeIcon  rect
	chargeTitle rect
	chargeState rect
	chargeTrack rect
	chargeCons  rect
	chargeNorm  rect
	chargeRapid rect

	perfCard  rect
	perfIcon  rect
	perfTitle rect
	perfState rect
	perfTrack rect
	perfQuiet rect
	perfBal   rect
	perfHigh  rect

	switchCard       rect
	autoSceneRow     rect
	autoSceneLabel   rect
	autoSceneCfgLink rect
	autoSceneControl rect
	usbRow           rect
	usbLabel         rect
	usbControl       rect
	flipRow          rect
	flipLabel        rect
	flipControl      rect
	autoRow          rect
	autoLabel        rect
	autoControl      rect

	// 电池健康详情视图布局
	detailBackBtn    rect
	detailTitle      rect
	detailRefreshBtn rect
	detailHeroCard   rect
	detailHeroIcon   rect
	detailHeroTitle  rect
	detailHeroBadge  rect
	detailHeroSub    rect
	detailListCard   rect

	// 插拔电自动联动配置视图布局
	sceneToggleHeader rect
	sceneACCard       rect
	sceneACTitle      rect
	sceneACBadge      rect
	sceneACPerfLabel  rect
	sceneACPerfTrack  rect
	sceneACPerfBtns   [4]rect
	sceneACHZLabel    rect
	sceneACHZHint     rect
	sceneACHZTrack    rect
	sceneACHZBtns     [3]rect

	sceneDCCard      rect
	sceneDCTitle     rect
	sceneDCBadge     rect
	sceneDCPerfLabel rect
	sceneDCPerfTrack rect
	sceneDCPerfBtns  [4]rect
	sceneDCHZLabel   rect
	sceneDCHZHint    rect
	sceneDCHZTrack   rect
	sceneDCHZBtns    [3]rect

	sceneApplyBtn rect
}

func scaleDIP(dip int, dpi int) int32 {
	if dpi <= 0 {
		dpi = 96
	}
	return int32(math.Round(float64(dip) * float64(dpi) / 96.0))
}

func computeFlyoutLayout(dpi int) flyoutLayout {
	s := func(dip int) int32 { return scaleDIP(dip, dpi) }
	mkRect := func(x, y, w, h int) rect {
		return rect{Left: s(x), Top: s(y), Right: s(x + w), Bottom: s(y + h)}
	}

	const pad = 12
	const cw = flyoutWidthDIP - pad*2 // 288

	// 3 等分分段按钮
	const segPad = 4
	const segGap = 4
	const trackW = cw - 24                           // 264
	const pillW = (trackW - segPad*2 - segGap*2) / 3 // 82
	const segX0 = pad + 12 + segPad
	const segX1 = segX0 + pillW + segGap
	const segX2 = segX1 + pillW + segGap

	// 4 等分分段按钮（用于插拔电性能模式：不变 / 节能 / 智能 / 性能）
	const pill4W = (trackW - segPad*2 - segGap*3) / 4 // 61
	mk4Pills := func(y int) [4]rect {
		var r [4]rect
		for i := 0; i < 4; i++ {
			r[i] = mkRect(segX0+i*(pill4W+segGap), y, pill4W, 24)
		}
		return r
	}
	mk3Pills := func(y int) [3]rect {
		return [3]rect{
			mkRect(segX0, y, pillW, 24),
			mkRect(segX1, y, pillW, 24),
			mkRect(segX2, y, pillW, 24),
		}
	}

	return flyoutLayout{
		width:  s(flyoutWidthDIP),
		height: s(flyoutHeightDIP),
		dpi:    dpi,

		headerAppIcon: mkRect(pad, 14, 22, 22),
		headerTitle:   mkRect(pad+28, 12, 160, 26),
		btnRefresh:    mkRect(flyoutWidthDIP-pad-96, 13, 44, 24),
		btnExit:       mkRect(flyoutWidthDIP-pad-46, 13, 46, 24),

		batteryCard:   mkRect(pad, 48, cw, 56),
		batteryIcon:   mkRect(pad+12, 64, 24, 24),
		batteryLine1:  mkRect(pad+44, 55, cw-102, 20),
		batteryDetail: mkRect(pad+cw-56, 55, 44, 20),
		batteryLine2:  mkRect(pad+44, 77, cw-56, 18),

		chargeCard:  mkRect(pad, 112, cw, 74),
		chargeIcon:  mkRect(pad+12, 122, 18, 18),
		chargeTitle: mkRect(pad+36, 121, 100, 20),
		chargeState: mkRect(pad+cw-112, 121, 100, 20),
		chargeTrack: mkRect(pad+12, 145, trackW, 32),
		chargeCons:  mkRect(segX0, 149, pillW, 24),
		chargeNorm:  mkRect(segX1, 149, pillW, 24),
		chargeRapid: mkRect(segX2, 149, pillW, 24),

		perfCard:  mkRect(pad, 194, cw, 74),
		perfIcon:  mkRect(pad+12, 204, 18, 18),
		perfTitle: mkRect(pad+36, 203, 100, 20),
		perfState: mkRect(pad+cw-112, 203, 100, 20),
		perfTrack: mkRect(pad+12, 227, trackW, 32),
		perfQuiet: mkRect(segX0, 231, pillW, 24),
		perfBal:   mkRect(segX1, 231, pillW, 24),
		perfHigh:  mkRect(segX2, 231, pillW, 24),

		switchCard:       mkRect(pad, 276, cw, 140),
		autoSceneRow:     mkRect(pad, 276, cw-60, 35),
		autoSceneLabel:   mkRect(pad+12, 276, 128, 35),
		autoSceneCfgLink: mkRect(pad+142, 276, cw-204, 35),
		autoSceneControl: mkRect(pad+cw-52, 283, 40, 21),
		usbRow:           mkRect(pad, 311, cw, 35),
		usbLabel:         mkRect(pad+12, 311, cw-80, 35),
		usbControl:       mkRect(pad+cw-52, 318, 40, 21),
		flipRow:          mkRect(pad, 346, cw, 35),
		flipLabel:        mkRect(pad+12, 346, cw-70, 35),
		flipControl:      mkRect(pad+cw-54, 353, 42, 21),
		autoRow:          mkRect(pad, 381, cw, 35),
		autoLabel:        mkRect(pad+12, 381, cw-80, 35),
		autoControl:      mkRect(pad+cw-52, 388, 40, 21),

		detailBackBtn:    mkRect(pad, 13, 56, 24),
		detailTitle:      mkRect(pad+64, 12, cw-116, 26),
		detailRefreshBtn: mkRect(flyoutWidthDIP-pad-46, 13, 46, 24),
		detailHeroCard:   mkRect(pad, 48, cw, 62),
		detailHeroIcon:   mkRect(pad+12, 64, 30, 30),
		detailHeroTitle:  mkRect(pad+50, 56, cw-122, 22),
		detailHeroBadge:  mkRect(pad+cw-68, 57, 56, 20),
		detailHeroSub:    mkRect(pad+50, 81, cw-62, 18),
		detailListCard:   mkRect(pad, 118, cw, flyoutHeightDIP-118-pad),

		sceneToggleHeader: mkRect(flyoutWidthDIP-pad-40, 15, 40, 21),

		sceneACCard:      mkRect(pad, 48, cw, 156),
		sceneACTitle:     mkRect(pad+12, 54, 150, 20),
		sceneACBadge:     mkRect(pad+cw-56, 55, 44, 18),
		sceneACPerfLabel: mkRect(pad+12, 77, 100, 16),
		sceneACPerfTrack: mkRect(pad+12, 95, trackW, 32),
		sceneACPerfBtns:  mk4Pills(99),
		sceneACHZLabel:   mkRect(pad+12, 133, 120, 16),
		sceneACHZHint:    mkRect(pad+cw-112, 133, 100, 16),
		sceneACHZTrack:   mkRect(pad+12, 151, trackW, 32),
		sceneACHZBtns:    mk3Pills(155),

		sceneDCCard:      mkRect(pad, 212, cw, 156),
		sceneDCTitle:     mkRect(pad+12, 218, 150, 20),
		sceneDCBadge:     mkRect(pad+cw-56, 219, 44, 18),
		sceneDCPerfLabel: mkRect(pad+12, 241, 100, 16),
		sceneDCPerfTrack: mkRect(pad+12, 259, trackW, 32),
		sceneDCPerfBtns:  mk4Pills(263),
		sceneDCHZLabel:   mkRect(pad+12, 297, 120, 16),
		sceneDCHZHint:    mkRect(pad+cw-112, 297, 100, 16),
		sceneDCHZTrack:   mkRect(pad+12, 315, trackW, 32),
		sceneDCHZBtns:    mk3Pills(319),

		sceneApplyBtn: mkRect(pad, 378, cw, 38),
	}
}

type detailKV struct {
	label string
	value string
}

func buildBatteryDetailRows(h BatteryHealthInfo) []detailKV {
	var rows []detailKV
	if h.DesignCapacityMWh > 0 {
		rows = append(rows, detailKV{"设计容量", fmt.Sprintf("%.2f Wh", float64(h.DesignCapacityMWh)/1000.0)})
	}
	if h.FullChargedCapacityMWh > 0 {
		rows = append(rows, detailKV{"满充容量", fmt.Sprintf("%.2f Wh", float64(h.FullChargedCapacityMWh)/1000.0)})
	}
	if h.CurrentCapacityMWh > 0 {
		rows = append(rows, detailKV{"剩余容量", fmt.Sprintf("%.2f Wh", float64(h.CurrentCapacityMWh)/1000.0)})
	}
	if h.VoltageMV > 0 {
		rows = append(rows, detailKV{"实时电压", fmt.Sprintf("%.2f V", float64(h.VoltageMV)/1000.0)})
	}
	if h.HasRate {
		state := "静置"
		if h.RateMW > 0 {
			state = "充电中"
		} else if h.RateMW < 0 {
			state = "放电中"
		}
		rows = append(rows, detailKV{"充放电功率", fmt.Sprintf("%.2f W (%s)", float64(h.RateMW)/1000.0, state)})
	}
	if h.Manufacturer != "" {
		rows = append(rows, detailKV{"电芯厂商", h.Manufacturer})
	}
	if h.Chemistry != "" {
		rows = append(rows, detailKV{"电芯类型", h.Chemistry})
	}
	if h.Serial != "" {
		rows = append(rows, detailKV{"电池序列号", h.Serial})
	}
	if h.ManufactureDate != "" {
		rows = append(rows, detailKV{"出厂日期", h.ManufactureDate})
	}
	if h.FirstUseDate != "" {
		rows = append(rows, detailKV{"首次使用", h.FirstUseDate})
	}
	return rows
}

func computeFlyoutPosition(cursor point, work rect, w, h int32, dpi int) (x, y int32) {
	margin := scaleDIP(flyoutEdgeMarginDIP, dpi)
	// 水平尽量居中对齐光标（靠任务栏右侧时会自动被钳制到右边界内）
	x = cursor.X - w/2
	// 优先弹在光标上方（典型底部任务栏）；若上方空间不足则弹在光标下方
	if cursor.Y-h-margin >= work.Top {
		y = cursor.Y - h - margin
	} else {
		y = cursor.Y + margin
	}

	if x+w > work.Right-margin {
		x = work.Right - margin - w
	}
	if x < work.Left+margin {
		x = work.Left + margin
	}
	if y+h > work.Bottom-margin {
		y = work.Bottom - margin - h
	}
	if y < work.Top+margin {
		y = work.Top + margin
	}
	return x, y
}

type flyoutWindow struct {
	app            *trayApp
	hwnd           uintptr
	visible        bool
	view           flyoutView
	dpi            int
	theme          flyoutTheme
	layout         flyoutLayout
	hits           []hitRegion
	hoverAction    flyoutAction
	pressedAction  flyoutAction
	trackingMouse  bool
	busy           bool
	busyKind       flyoutAction
	lastHiddenAt   time.Time
	autoStartOn    bool
	iconCache      map[string]*image.NRGBA
	cursorArrow    uintptr
	cursorHand     uintptr
	cbMu           sync.Mutex
	pendingUICalls []func()
}

var (
	globalFlyout      *flyoutWindow
	flyoutClassOnce   sync.Once
	flyoutClassRegErr error
)

func newFlyoutWindow(app *trayApp) (*flyoutWindow, error) {
	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("ThinkBookToolsFlyoutClass")
	winTitle, _ := syscall.UTF16PtrFromString("ThinkBook Tools Panel")

	arrow, _, _ := procLoadCursorW.Call(0, idcArrow)
	hand, _, _ := procLoadCursorW.Call(0, idcHand)

	flyoutClassOnce.Do(func() {
		wc := wndClassEx{
			CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
			LpfnWndProc:   syscall.NewCallback(flyoutWndProc),
			HInstance:     hInst,
			HCursor:       arrow,
			LpszClassName: className,
		}
		atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 {
			flyoutClassRegErr = fmt.Errorf("注册浮层窗口类失败: %w", err)
		}
	})
	if flyoutClassRegErr != nil {
		return nil, flyoutClassRegErr
	}

	hwnd, _, err := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolWindow),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(winTitle)),
		uintptr(wsPopup),
		0, 0, 1, 1,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return nil, fmt.Errorf("创建浮层窗口失败: %w", err)
	}

	fw := &flyoutWindow{
		app:         app,
		hwnd:        hwnd,
		dpi:         96,
		theme:       getFlyoutTheme(isSystemDarkTheme()),
		iconCache:   make(map[string]*image.NRGBA),
		cursorArrow: arrow,
		cursorHand:  hand,
	}
	fw.applyDWMStyle()
	globalFlyout = fw
	return fw, nil
}

func (f *flyoutWindow) destroy() {
	if f == nil || f.hwnd == 0 {
		return
	}
	procDestroyWindow.Call(f.hwnd)
	f.hwnd = 0
}

func (f *flyoutWindow) applyDWMStyle() {
	if f.hwnd == 0 || procDwmSetWindowAttribute.Find() != nil {
		return
	}
	corner := uint32(dwmwcpRound)
	procDwmSetWindowAttribute.Call(f.hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&corner)), 4)

	var dark uint32
	if f.theme.dark {
		dark = 1
	}
	procDwmSetWindowAttribute.Call(f.hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), 4)
}

func (f *flyoutWindow) queryMonitorAndDPI(pt point) (rect, int) {
	rcPt := rect{Left: pt.X, Top: pt.Y, Right: pt.X + 1, Bottom: pt.Y + 1}
	hMon, _, _ := procMonitorFromRect.Call(uintptr(unsafe.Pointer(&rcPt)), monitorDefaultToNearest)

	work := rect{Left: 0, Top: 0, Right: 1920, Bottom: 1040}
	if hMon != 0 {
		var mi monitorInfo
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if ret, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); ret != 0 {
			work = mi.RcWork
		}
		if procGetDpiForMonitor.Find() == nil {
			var dx, dy uint32
			if hr, _, _ := procGetDpiForMonitor.Call(hMon, mdtEffectiveDPI, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); hr == 0 && dx >= 96 {
				return work, int(dx)
			}
		}
	}
	if f.hwnd != 0 && procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(f.hwnd); d >= 96 {
			return work, int(d)
		}
	}
	return work, 96
}

func (f *flyoutWindow) toggle() {
	if f == nil || f.hwnd == 0 {
		return
	}
	if f.visible {
		f.hide()
		return
	}
	// 点击托盘图标关闭浮层时，系统会先触发 WA_INACTIVE 再发托盘点击事件，防抖避免误重开
	if time.Since(f.lastHiddenAt) < flyoutDismissDebounceTimeout {
		return
	}
	f.show()
}

func (f *flyoutWindow) show() {
	if f == nil || f.hwnd == 0 {
		return
	}
	f.app.refreshState()
	f.app.checkPowerTransition()
	f.app.updateTrayIcon("", "", 0)
	f.autoStartOn = IsAutoStartEnabled()
	f.theme = getFlyoutTheme(isSystemDarkTheme())
	f.applyDWMStyle()

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	work, dpi := f.queryMonitorAndDPI(pt)
	f.dpi = dpi
	f.view = flyoutViewMain
	f.layout = computeFlyoutLayout(dpi)
	f.rebuildHitRegions()
	f.hoverAction = actNone
	f.pressedAction = actNone

	x, y := computeFlyoutPosition(pt, work, f.layout.width, f.layout.height, dpi)
	f.visible = true

	procSetWindowPos.Call(
		f.hwnd,
		hwndTopmost,
		uintptr(x),
		uintptr(y),
		uintptr(f.layout.width),
		uintptr(f.layout.height),
		uintptr(swpShowWindow),
	)
	procSetForegroundWindow.Call(f.hwnd)
	f.repaint()
}

func (f *flyoutWindow) hide() {
	if f == nil || !f.visible {
		return
	}
	f.visible = false
	f.hoverAction = actNone
	f.pressedAction = actNone
	f.trackingMouse = false
	f.lastHiddenAt = time.Now()
	procShowWindow.Call(f.hwnd, swHide)
}

func (f *flyoutWindow) repaint() {
	if f == nil || f.hwnd == 0 || !f.visible {
		return
	}
	f.rebuildHitRegions()
	procInvalidateRect.Call(f.hwnd, 0, 0)
	procUpdateWindow.Call(f.hwnd)
}

func (f *flyoutWindow) postUI(fn func()) {
	f.cbMu.Lock()
	f.pendingUICalls = append(f.pendingUICalls, fn)
	f.cbMu.Unlock()
	if f.hwnd != 0 {
		procPostMessageW.Call(f.hwnd, wmFlyoutCallback, 0, 0)
	}
}

func (f *flyoutWindow) drainUI() {
	f.cbMu.Lock()
	calls := f.pendingUICalls
	f.pendingUICalls = nil
	f.cbMu.Unlock()
	for _, fn := range calls {
		fn()
	}
}

func (f *flyoutWindow) rebuildHitRegions() {
	L := f.layout
	if f.view == flyoutViewBatteryDetail {
		f.hits = []hitRegion{
			{action: actBack, bounds: L.detailBackBtn},
			{action: actRefresh, bounds: L.detailRefreshBtn},
		}
		return
	}
	if f.view == flyoutViewAutoScene {
		hzDisabled := f.app.dispErr != nil || !f.app.disp.SupportsMultiHz()
		f.hits = []hitRegion{
			{action: actBack, bounds: L.detailBackBtn},
			{action: actToggleAutoScene, bounds: L.sceneToggleHeader},
			{action: actACPerfNone, bounds: L.sceneACPerfBtns[0]},
			{action: actACPerfQuiet, bounds: L.sceneACPerfBtns[1]},
			{action: actACPerfBalanced, bounds: L.sceneACPerfBtns[2]},
			{action: actACPerfHigh, bounds: L.sceneACPerfBtns[3]},
			{action: actACHZNone, bounds: L.sceneACHZBtns[0], disabled: hzDisabled},
			{action: actACHZLow, bounds: L.sceneACHZBtns[1], disabled: hzDisabled},
			{action: actACHZHigh, bounds: L.sceneACHZBtns[2], disabled: hzDisabled},
			{action: actDCPerfNone, bounds: L.sceneDCPerfBtns[0]},
			{action: actDCPerfQuiet, bounds: L.sceneDCPerfBtns[1]},
			{action: actDCPerfBalanced, bounds: L.sceneDCPerfBtns[2]},
			{action: actDCPerfHigh, bounds: L.sceneDCPerfBtns[3]},
			{action: actDCHZNone, bounds: L.sceneDCHZBtns[0], disabled: hzDisabled},
			{action: actDCHZLow, bounds: L.sceneDCHZBtns[1], disabled: hzDisabled},
			{action: actDCHZHigh, bounds: L.sceneDCHZBtns[2], disabled: hzDisabled},
			{action: actApplyAutoSceneNow, bounds: L.sceneApplyBtn},
		}
		return
	}

	rapidDisabled := f.app.lastErr == nil && !f.app.state.RapidSupported
	usbDisabled := f.app.usbErr != nil || !f.app.usb.Supported
	flipDisabled := f.app.flipErr != nil && !errors.Is(f.app.flipErr, ErrNeedAdminPrivilege)
	healthDisabled := f.app.healthErr != nil

	// 开关命中区域适当扩大，方便单手点击；点击左侧文字/配置区域则进入插拔电联动配置页
	sceneToggleHit := rect{
		Left:   L.autoSceneControl.Left - scaleDIP(6, f.dpi),
		Top:    L.autoSceneRow.Top,
		Right:  L.switchCard.Right,
		Bottom: L.autoSceneRow.Bottom,
	}

	f.hits = []hitRegion{
		{action: actRefresh, bounds: L.btnRefresh},
		{action: actExit, bounds: L.btnExit},
		{action: actBatteryDetail, bounds: L.batteryCard, disabled: healthDisabled},
		{action: actChargeConservation, bounds: L.chargeCons},
		{action: actChargeNormal, bounds: L.chargeNorm},
		{action: actChargeRapid, bounds: L.chargeRapid, disabled: rapidDisabled},
		{action: actPerfQuiet, bounds: L.perfQuiet},
		{action: actPerfBalanced, bounds: L.perfBal},
		{action: actPerfPerformance, bounds: L.perfHigh},
		{action: actToggleAutoScene, bounds: sceneToggleHit},
		{action: actAutoSceneConfig, bounds: L.autoSceneRow},
		{action: actToggleUSB, bounds: L.usbRow, disabled: usbDisabled},
		{action: actToggleFlip, bounds: L.flipRow, disabled: flipDisabled},
		{action: actToggleAutoStart, bounds: L.autoRow},
	}
}

func (f *flyoutWindow) hitTest(x, y int32) flyoutAction {
	for _, h := range f.hits {
		if !h.disabled && h.bounds.contains(x, y) {
			return h.action
		}
	}
	return actNone
}

func (f *flyoutWindow) handleClick(act flyoutAction) {
	switch act {
	case actExit:
		f.hide()
		procDestroyWindow.Call(f.app.hwnd)
		return

	case actBack:
		f.view = flyoutViewMain
		f.hoverAction = actNone
		f.pressedAction = actNone
		f.repaint()
		return

	case actBatteryDetail:
		if f.app.healthErr == nil {
			f.view = flyoutViewBatteryDetail
			f.hoverAction = actNone
			f.pressedAction = actNone
			f.repaint()
		}
		return

	case actAutoSceneConfig:
		f.view = flyoutViewAutoScene
		f.hoverAction = actNone
		f.pressedAction = actNone
		f.repaint()
		return

	case actToggleAutoScene:
		next := f.app.autoScene
		next.Enabled = !next.Enabled
		if err := SaveAutoSceneConfig(next); err != nil {
			f.app.updateTrayIcon("保存配置失败", err.Error(), niifError|niifNoSound)
			return
		}
		f.app.autoScene = next
		f.repaint()
		if next.Enabled && f.app.power.Percent >= 0 {
			f.runApplyAutoScene(f.app.power.PluggedIn)
		}
		return

	case actApplyAutoSceneNow:
		if f.app.power.Percent >= 0 {
			f.runApplyAutoScene(f.app.power.PluggedIn)
		}
		return

	case actACPerfNone:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.ACPerf = PerfUnknown }, true)
		return
	case actACPerfQuiet:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.ACPerf = PerfQuiet }, true)
		return
	case actACPerfBalanced:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.ACPerf = PerfBalanced }, true)
		return
	case actACPerfHigh:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.ACPerf = PerfPerformance }, true)
		return
	case actACHZNone:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.ACHz = 0 }, true)
		return
	case actACHZLow:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.ACHz = f.app.disp.LowHz }, true)
		return
	case actACHZHigh:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.ACHz = f.app.disp.HighHz }, true)
		return
	case actDCPerfNone:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.DCPerf = PerfUnknown }, false)
		return
	case actDCPerfQuiet:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.DCPerf = PerfQuiet }, false)
		return
	case actDCPerfBalanced:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.DCPerf = PerfBalanced }, false)
		return
	case actDCPerfHigh:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.DCPerf = PerfPerformance }, false)
		return
	case actDCHZNone:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.DCHz = 0 }, false)
		return
	case actDCHZLow:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.DCHz = f.app.disp.LowHz }, false)
		return
	case actDCHZHigh:
		f.updateAutoSceneConfig(func(c *AutoSceneConfig) { c.DCHz = f.app.disp.HighHz }, false)
		return

	case actToggleFlip:
		if errors.Is(f.app.flipErr, ErrNeedAdminPrivilege) {
			f.hide()
			if err := LaunchElevatedFlipDialog(); err != nil {
				f.app.updateTrayIcon("无法请求管理员权限", err.Error(), niifError|niifNoSound)
			}
			return
		}
	}

	if f.busy {
		return
	}

	switch act {
	case actRefresh:
		f.runAsync(actRefresh, func() error {
			info, lastErr := GetBatteryMode()
			perf, perfErr := GetPerformanceMode()
			usb, usbErr := GetUSBCharging()
			health, healthErr := GetBatteryHealth()
			flip, flipErr := GetFlipToBoot()
			disp, dispErr := GetInternalDisplayRefresh()
			pwr := GetSystemPowerInfo()
			autoOn := IsAutoStartEnabled()
			f.postUI(func() {
				f.app.state = info
				f.app.lastErr = lastErr
				f.app.perf = perf
				f.app.perfErr = perfErr
				f.app.usb = usb
				f.app.usbErr = usbErr
				f.app.health = health
				f.app.healthErr = healthErr
				f.app.flip = flip
				f.app.flipErr = flipErr
				f.app.disp = disp
				f.app.dispErr = dispErr
				f.app.power = pwr
				f.autoStartOn = autoOn
			})
			return nil
		})

	case actChargeConservation:
		f.runChargeSwitch(ModeConservation, actChargeConservation)
	case actChargeNormal:
		f.runChargeSwitch(ModeNormal, actChargeNormal)
	case actChargeRapid:
		f.runChargeSwitch(ModeRapid, actChargeRapid)

	case actPerfQuiet:
		f.runPerfSwitch(PerfQuiet, actPerfQuiet)
	case actPerfBalanced:
		f.runPerfSwitch(PerfBalanced, actPerfBalanced)
	case actPerfPerformance:
		f.runPerfSwitch(PerfPerformance, actPerfPerformance)

	case actToggleUSB:
		if f.app.usbErr != nil || !f.app.usb.Supported {
			return
		}
		target := !f.app.usb.Enabled
		f.runAsync(actToggleUSB, func() error {
			next, err := SetUSBCharging(target)
			f.postUI(func() {
				if err != nil {
					f.app.usbErr = err
				} else {
					f.app.usb = next
					f.app.usbErr = nil
				}
			})
			if err != nil {
				return err
			}
			if next.Enabled != target {
				return fmt.Errorf("关机 USB 供电状态未变化（0x%08X）", next.Raw)
			}
			return nil
		})

	case actToggleFlip:
		if f.app.flipErr != nil {
			return
		}
		target := !f.app.flip.Enabled
		f.runAsync(actToggleFlip, func() error {
			next, err := SetFlipToBoot(target)
			f.postUI(func() {
				if err != nil {
					f.app.flipErr = err
				} else {
					f.app.flip = next
					f.app.flipErr = nil
				}
			})
			return err
		})

	case actToggleAutoStart:
		next := !f.autoStartOn
		if err := SetAutoStart(next); err != nil {
			f.app.updateTrayIcon("开机自启设置失败", err.Error(), niifError|niifNoSound)
		} else {
			f.autoStartOn = next
		}
		f.repaint()
	}
}

func (f *flyoutWindow) updateAutoSceneConfig(mutate func(*AutoSceneConfig), editedAC bool) {
	next := f.app.autoScene
	mutate(&next)
	if err := SaveAutoSceneConfig(next); err != nil {
		f.app.updateTrayIcon("保存配置失败", err.Error(), niifError|niifNoSound)
		return
	}
	f.app.autoScene = next
	f.repaint()
	if next.Enabled && f.app.power.Percent >= 0 && f.app.power.PluggedIn == editedAC {
		f.runApplyAutoScene(f.app.power.PluggedIn)
	}
}

func (f *flyoutWindow) runApplyAutoScene(pluggedIn bool) {
	if f.busy {
		return
	}
	cfg := f.app.autoScene
	f.runAsync(actApplyAutoSceneNow, func() error {
		res := ApplyAutoScene(cfg, pluggedIn)
		pwr := GetSystemPowerInfo()
		f.postUI(func() {
			f.app.power = pwr
			if res.PerfChanged && res.PerfErr == nil {
				f.app.perf = res.PerfInfo
				f.app.perfErr = nil
			}
			if res.HzChanged && res.HzErr == nil {
				f.app.disp = res.DispInfo
				f.app.dispErr = nil
			}
		})
		if res.PerfErr != nil {
			return res.PerfErr
		}
		if res.HzErr != nil {
			return res.HzErr
		}
		return nil
	})
}

func (f *flyoutWindow) runChargeSwitch(target ChargeMode, kind flyoutAction) {
	f.runAsync(kind, func() error {
		info, err := SetBatteryMode(target)
		pwr := GetSystemPowerInfo()
		f.postUI(func() {
			f.app.power = pwr
			if err != nil {
				f.app.lastErr = err
			} else {
				f.app.state = info
				f.app.lastErr = nil
			}
		})
		if err != nil {
			return err
		}
		if info.Mode != target {
			return fmt.Errorf("充电模式未变更，硬件仍报告 %s", info.Mode.Label())
		}
		return nil
	})
}

func (f *flyoutWindow) runPerfSwitch(target PerfMode, kind flyoutAction) {
	f.runAsync(kind, func() error {
		info, err := SetPerformanceMode(target)
		pwr := GetSystemPowerInfo()
		f.postUI(func() {
			f.app.power = pwr
			if err != nil {
				f.app.perfErr = err
			} else {
				f.app.perf = info
				f.app.perfErr = nil
			}
		})
		if err != nil {
			return err
		}
		if info.Mode != target {
			return fmt.Errorf("性能模式未变更，系统仍报告 %s", info.Mode.Label())
		}
		return nil
	})
}

func (f *flyoutWindow) runAsync(kind flyoutAction, work func() error) {
	f.busy = true
	f.busyKind = kind
	f.repaint()

	go func() {
		err := work()
		f.postUI(func() {
			f.busy = false
			f.busyKind = actNone
			if err != nil {
				f.app.updateTrayIcon("操作失败", err.Error(), niifError|niifNoSound)
			} else {
				f.app.updateTrayIcon("", "", 0)
			}
			f.repaint()
		})
	}()
}

// ---------- 窗口过程 ----------

func flyoutWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	f := globalFlyout
	if f != nil && f.hwnd == hwnd {
		switch message {
		case wmFlyoutCallback:
			f.drainUI()
			return 0

		case wmActivate:
			if (wParam & 0xFFFF) == waInactive {
				f.hide()
			}
			return 0

		case wmKeyDown:
			if wParam == vkEscape {
				if f.view != flyoutViewMain {
					f.view = flyoutViewMain
					f.hoverAction = actNone
					f.pressedAction = actNone
					f.repaint()
				} else {
					f.hide()
				}
				return 0
			}

		case wmEraseBkgnd:
			return 1

		case wmSetCursor:
			if (lParam & 0xFFFF) == htClient {
				if f.hoverAction != actNone {
					procSetCursor.Call(f.cursorHand)
				} else {
					procSetCursor.Call(f.cursorArrow)
				}
				return 1
			}

		case wmMouseMove:
			if !f.trackingMouse {
				tme := trackMouseEventStruct{
					CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
					DwFlags:   tmeLeave,
					HwndTrack: hwnd,
				}
				procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
				f.trackingMouse = true
			}
			x := int32(int16(lParam & 0xFFFF))
			y := int32(int16((lParam >> 16) & 0xFFFF))
			hit := f.hitTest(x, y)
			if hit != f.hoverAction {
				f.hoverAction = hit
				f.repaint()
			}
			return 0

		case wmMouseLeave:
			f.trackingMouse = false
			if f.hoverAction != actNone || f.pressedAction != actNone {
				f.hoverAction = actNone
				f.pressedAction = actNone
				f.repaint()
			}
			return 0

		case wmLButtonDown:
			x := int32(int16(lParam & 0xFFFF))
			y := int32(int16((lParam >> 16) & 0xFFFF))
			f.pressedAction = f.hitTest(x, y)
			if f.pressedAction != actNone {
				f.repaint()
			}
			return 0

		case wmLButtonUp:
			x := int32(int16(lParam & 0xFFFF))
			y := int32(int16((lParam >> 16) & 0xFFFF))
			released := f.hitTest(x, y)
			pressed := f.pressedAction
			f.pressedAction = actNone
			if pressed != actNone && released == pressed {
				f.handleClick(pressed)
			} else if pressed != actNone {
				f.repaint()
			}
			return 0

		case wmDpiChanged:
			newDPI := int(wParam & 0xFFFF)
			if newDPI >= 96 && newDPI != f.dpi {
				f.dpi = newDPI
				f.layout = computeFlyoutLayout(newDPI)
				f.repaint()
			}
			return 0

		case wmPaint:
			var ps paintStruct
			hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			if hdc != 0 {
				f.paint(hdc)
				procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
			}
			return 0
		}
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

// ---------- 双缓冲抗锯齿绘制 ----------

type dibCanvas struct {
	w, h   int
	pixels []uint32
}

func newDIBCanvas(w, h int) (uintptr, *dibCanvas) {
	if w <= 0 || h <= 0 {
		return 0, nil
	}
	var hdr bitmapInfoHeader
	hdr.Size = uint32(unsafe.Sizeof(hdr))
	hdr.Width = int32(w)
	hdr.Height = -int32(h)
	hdr.Planes = 1
	hdr.BitCount = 32
	hdr.Compression = biRGB

	var bits unsafe.Pointer
	hBmp, _, _ := procCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&hdr)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hBmp == 0 || bits == nil {
		return 0, nil
	}
	return hBmp, &dibCanvas{
		w:      w,
		h:      h,
		pixels: unsafe.Slice((*uint32)(bits), w*h),
	}
}

func packOpaqueBGRA(c rgba) uint32 {
	return (0xFF << 24) | (uint32(c.R) << 16) | (uint32(c.G) << 8) | uint32(c.B)
}

func (c *dibCanvas) clear(bg rgba) {
	p := packOpaqueBGRA(bg)
	for i := range c.pixels {
		c.pixels[i] = p
	}
}

func (c *dibCanvas) blendPixel(x, y int, src rgba, cov float64) {
	if x < 0 || x >= c.w || y < 0 || y >= c.h || cov <= 0 {
		return
	}
	alpha := (float64(src.A) / 255.0) * cov
	if alpha <= 0.001 {
		return
	}
	idx := y*c.w + x
	if alpha >= 0.999 {
		c.pixels[idx] = packOpaqueBGRA(src)
		return
	}
	dst := c.pixels[idx]
	dr := float64((dst >> 16) & 0xFF)
	dg := float64((dst >> 8) & 0xFF)
	db := float64(dst & 0xFF)
	inv := 1.0 - alpha
	r := uint32(clamp255(float64(src.R)*alpha + dr*inv))
	g := uint32(clamp255(float64(src.G)*alpha + dg*inv))
	b := uint32(clamp255(float64(src.B)*alpha + db*inv))
	c.pixels[idx] = (0xFF << 24) | (r << 16) | (g << 8) | b
}

// fillRoundedRect 使用解析 SDF 平滑抗锯齿绘制圆角矩形及可选描边。
func (c *dibCanvas) fillRoundedRect(r rect, radius float64, fill rgba, border rgba, borderW float64) {
	x0 := int(r.Left) - 1
	y0 := int(r.Top) - 1
	x1 := int(r.Right) + 1
	y1 := int(r.Bottom) + 1
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > c.w {
		x1 = c.w
	}
	if y1 > c.h {
		y1 = c.h
	}
	cx := float64(r.Left+r.Right) * 0.5
	cy := float64(r.Top+r.Bottom) * 0.5
	hx := float64(r.Right-r.Left) * 0.5
	hy := float64(r.Bottom-r.Top) * 0.5
	if radius > hx {
		radius = hx
	}
	if radius > hy {
		radius = hy
	}

	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		for x := x0; x < x1; x++ {
			px := float64(x) + 0.5
			d := sdRoundedBox(px, py, cx, cy, hx, hy, radius)
			if d > 0.75 {
				continue
			}
			outerCov := smoothstep(0.5, -0.5, d)
			if borderW > 0 && border.A > 0 {
				innerCov := smoothstep(0.5, -0.5, d+borderW)
				if fill.A > 0 && innerCov > 0 {
					c.blendPixel(x, y, fill, innerCov)
				}
				borderCov := outerCov - innerCov
				if borderCov > 0 {
					c.blendPixel(x, y, border, borderCov)
				}
			} else if fill.A > 0 {
				c.blendPixel(x, y, fill, outerCov)
			}
		}
	}
}

func (c *dibCanvas) fillCircle(cx, cy, radius float64, fill rgba) {
	x0 := int(math.Floor(cx - radius - 1))
	y0 := int(math.Floor(cy - radius - 1))
	x1 := int(math.Ceil(cx + radius + 1))
	y1 := int(math.Ceil(cy + radius + 1))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > c.w {
		x1 = c.w
	}
	if y1 > c.h {
		y1 = c.h
	}
	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		for x := x0; x < x1; x++ {
			px := float64(x) + 0.5
			d := math.Hypot(px-cx, py-cy) - radius
			if d > 0.75 {
				continue
			}
			cov := smoothstep(0.5, -0.5, d)
			c.blendPixel(x, y, fill, cov)
		}
	}
}

func (c *dibCanvas) drawHLine(x0, x1, y int32, col rgba) {
	if y < 0 || int(y) >= c.h {
		return
	}
	for x := x0; x < x1; x++ {
		c.blendPixel(int(x), int(y), col, 1.0)
	}
}

func (c *dibCanvas) blitNRGBA(dstX, dstY int, img *image.NRGBA) {
	if img == nil {
		return
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		row := y * img.Stride
		for x := 0; x < w; x++ {
			i := row + x*4
			a := img.Pix[i+3]
			if a == 0 {
				continue
			}
			c.blendPixel(dstX+x, dstY+y, rgba{
				R: img.Pix[i+0],
				G: img.Pix[i+1],
				B: img.Pix[i+2],
				A: a,
			}, 1.0)
		}
	}
}

func smoothstep(edge0, edge1, x float64) float64 {
	t := (x - edge0) / (edge1 - edge0)
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 1
	}
	return t * t * (3 - 2*t)
}

func (f *flyoutWindow) cachedIcon(key string, size int, draw func(img *image.NRGBA)) *image.NRGBA {
	fullKey := fmt.Sprintf("%s_%d", key, size)
	if img, ok := f.iconCache[fullKey]; ok {
		return img
	}
	if len(f.iconCache) > 32 {
		f.iconCache = make(map[string]*image.NRGBA)
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw(img)
	f.iconCache[fullKey] = img
	return img
}

func createUIFont(heightPx int32, weight int32) uintptr {
	face, _ := syscall.UTF16PtrFromString("Microsoft YaHei UI")
	h, _, _ := procCreateFontW.Call(
		uintptr(-heightPx),
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		1, // DEFAULT_CHARSET
		0, 0,
		cleartypeQuality,
		0,
		uintptr(unsafe.Pointer(face)),
	)
	return h
}

func colorRef(c rgba) uintptr {
	return uintptr(uint32(c.R) | (uint32(c.G) << 8) | (uint32(c.B) << 16))
}

func measureTextWidth(hdc uintptr, font uintptr, text string) int32 {
	if text == "" {
		return 0
	}
	u16, err := syscall.UTF16FromString(text)
	if err != nil || len(u16) <= 1 {
		return 0
	}
	oldFont, _, _ := procSelectObject.Call(hdc, font)
	var sz size2D
	procGetTextExtentPoint32W.Call(hdc, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&sz)))
	procSelectObject.Call(hdc, oldFont)
	return sz.CX
}

func drawTextLine(hdc uintptr, font uintptr, r rect, text string, col rgba, flags uint32) {
	if text == "" {
		return
	}
	oldFont, _, _ := procSelectObject.Call(hdc, font)
	procSetTextColor.Call(hdc, colorRef(col))
	p, _ := syscall.UTF16PtrFromString(text)
	rc := r
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(p)), ^uintptr(0), uintptr(unsafe.Pointer(&rc)), uintptr(flags|dtSingleLine|dtVCenter|dtEndEllipsis|dtNoPrefix))
	procSelectObject.Call(hdc, oldFont)
}

func (f *flyoutWindow) drawToggle(cv *dibCanvas, r rect, on bool, disabled bool, hovered bool) {
	th := f.theme
	h := float64(r.Bottom - r.Top)
	rad := h * 0.5
	trackCol := th.toggleOffBg
	if on {
		trackCol = th.toggleOnBg
	}
	if disabled {
		trackCol = th.trackBg
	} else if hovered {
		if on {
			trackCol = lerpColor(trackCol, rgba{255, 255, 255, 255}, 0.12)
		} else {
			trackCol = lerpColor(trackCol, th.textPrimary, 0.12)
		}
	}
	cv.fillRoundedRect(r, rad, trackCol, rgba{}, 0)

	pad := h * 0.16
	thumbR := (h - pad*2) * 0.5
	cx := float64(r.Left) + pad + thumbR
	if on {
		cx = float64(r.Right) - pad - thumbR
	}
	cy := float64(r.Top+r.Bottom) * 0.5
	thumbCol := th.toggleThumb
	if disabled {
		thumbCol = th.textMuted
	}
	cv.fillCircle(cx, cy, thumbR, thumbCol)
}

func (f *flyoutWindow) paint(hdc uintptr) {
	L := f.layout
	th := f.theme
	w, h := int(L.width), int(L.height)
	hBmp, cv := newDIBCanvas(w, h)
	if hBmp == 0 || cv == nil {
		return
	}
	defer procDeleteObject.Call(hBmp)

	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	if memDC == 0 {
		return
	}
	defer procDeleteDC.Call(memDC)
	oldBmp, _, _ := procSelectObject.Call(memDC, hBmp)
	defer procSelectObject.Call(memDC, oldBmp)

	s := func(dip int) float64 { return float64(scaleDIP(dip, f.dpi)) }
	px1 := math.Max(1.0, float64(f.dpi)/96.0)

	// 1. 窗口背景与 1px 外框（Win10 兜底，Win11 由 DWM 叠加圆角和投影）
	cv.clear(th.windowBg)
	cv.fillRoundedRect(rect{0, 0, L.width, L.height}, s(8), rgba{}, th.windowBorder, px1)

	if f.view == flyoutViewBatteryDetail {
		f.paintBatteryDetail(cv, memDC, px1)
		procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
		return
	}
	if f.view == flyoutViewAutoScene {
		f.paintAutoScene(cv, memDC, px1)
		procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
		return
	}

	// 2. 顶部 Header（应用图标 + 标题 + 刷新/退出按钮）
	appIconSz := int(L.headerAppIcon.Right - L.headerAppIcon.Left)
	cv.blitNRGBA(int(L.headerAppIcon.Left), int(L.headerAppIcon.Top), f.cachedIcon("app", appIconSz, drawAppIcon))

	refBg := th.btnBg
	if f.hoverAction == actRefresh {
		refBg = th.btnHoverBg
	}
	cv.fillRoundedRect(L.btnRefresh, s(6), refBg, th.cardBorder, px1)

	exitBg := th.btnBg
	exitTextCol := th.textSecondary
	if f.hoverAction == actExit {
		exitBg = th.btnDangerBg
		exitTextCol = th.btnDangerText
	}
	cv.fillRoundedRect(L.btnExit, s(6), exitBg, th.cardBorder, px1)

	// 3. 电池状态卡片（整体可点击查看完整详情）
	batCardBg := th.cardBg
	if f.hoverAction == actBatteryDetail && f.app.healthErr == nil {
		batCardBg = th.cardHoverBg
	}
	cv.fillRoundedRect(L.batteryCard, s(8), batCardBg, th.cardBorder, px1)

	healthIconSz := int(L.batteryIcon.Right - L.batteryIcon.Left)
	healthBucket := "na"
	if f.app.healthErr == nil && f.app.health.HealthPercent > 0 {
		switch {
		case f.app.health.HealthPercent >= 85:
			healthBucket = "good"
		case f.app.health.HealthPercent >= 70:
			healthBucket = "warn"
		default:
			healthBucket = "low"
		}
	}
	cv.blitNRGBA(int(L.batteryIcon.Left), int(L.batteryIcon.Top), f.cachedIcon("health_"+healthBucket, healthIconSz, func(img *image.NRGBA) {
		drawBatteryHealthIcon(img, f.app.health.HealthPercent, f.app.healthErr == nil)
	}))

	// 4. 充电模式卡片 + 三段式选择条
	cv.fillRoundedRect(L.chargeCard, s(8), th.cardBg, th.cardBorder, px1)
	chargeIconSz := int(L.chargeIcon.Right - L.chargeIcon.Left)
	cv.blitNRGBA(int(L.chargeIcon.Left), int(L.chargeIcon.Top), f.cachedIcon(fmt.Sprintf("chg_%d", f.app.state.Mode), chargeIconSz, func(img *image.NRGBA) {
		drawChargeModeIcon(img, f.app.state.Mode)
	}))
	cv.fillRoundedRect(L.chargeTrack, s(7), th.trackBg, rgba{}, 0)

	chargeSegments := []struct {
		r        rect
		mode     ChargeMode
		act      flyoutAction
		label    string
		accent   rgba
		disabled bool
	}{
		{L.chargeCons, ModeConservation, actChargeConservation, "养护", rgba{22, 163, 74, 255}, false},
		{L.chargeNorm, ModeNormal, actChargeNormal, "常规", rgba{37, 99, 235, 255}, false},
		{L.chargeRapid, ModeRapid, actChargeRapid, "快充", rgba{217, 119, 6, 255}, f.app.lastErr == nil && !f.app.state.RapidSupported},
	}
	for _, seg := range chargeSegments {
		active := f.app.lastErr == nil && f.app.state.Mode == seg.mode
		if active {
			cv.fillRoundedRect(seg.r, s(5), seg.accent, rgba{}, 0)
		} else if !seg.disabled && f.hoverAction == seg.act {
			cv.fillRoundedRect(seg.r, s(5), th.pillHoverBg, rgba{}, 0)
		}
	}

	// 5. 性能模式卡片 + 三段式选择条
	cv.fillRoundedRect(L.perfCard, s(8), th.cardBg, th.cardBorder, px1)
	perfIconSz := int(L.perfIcon.Right - L.perfIcon.Left)
	cv.blitNRGBA(int(L.perfIcon.Left), int(L.perfIcon.Top), f.cachedIcon(fmt.Sprintf("perf_%d", f.app.perf.Mode), perfIconSz, func(img *image.NRGBA) {
		drawPerfModeIcon(img, f.app.perf.Mode)
	}))
	cv.fillRoundedRect(L.perfTrack, s(7), th.trackBg, rgba{}, 0)

	perfSegments := []struct {
		r      rect
		mode   PerfMode
		act    flyoutAction
		label  string
		accent rgba
	}{
		{L.perfQuiet, PerfQuiet, actPerfQuiet, "节能", rgba{5, 150, 105, 255}},
		{L.perfBal, PerfBalanced, actPerfBalanced, "智能", rgba{37, 99, 235, 255}},
		{L.perfHigh, PerfPerformance, actPerfPerformance, "性能", rgba{234, 88, 12, 255}},
	}
	for _, seg := range perfSegments {
		active := f.app.perfErr == nil && f.app.perf.Mode == seg.mode
		if active {
			cv.fillRoundedRect(seg.r, s(5), seg.accent, rgba{}, 0)
		} else if f.hoverAction == seg.act {
			cv.fillRoundedRect(seg.r, s(5), th.pillHoverBg, rgba{}, 0)
		}
	}

	// 6. 快捷开关卡片（插拔电联动 / 关机 USB 供电 / 开盖开机 / 开机自启）
	cv.fillRoundedRect(L.switchCard, s(8), th.cardBg, th.cardBorder, px1)
	if f.hoverAction == actAutoSceneConfig || f.hoverAction == actToggleAutoScene {
		cv.fillRoundedRect(rect{L.switchCard.Left + 2, L.autoSceneRow.Top + 2, L.switchCard.Right - 2, L.autoSceneRow.Bottom - 1}, s(6), th.cardHoverBg, rgba{}, 0)
	}
	if f.hoverAction == actToggleUSB {
		cv.fillRoundedRect(rect{L.usbRow.Left + 2, L.usbRow.Top + 1, L.usbRow.Right - 2, L.usbRow.Bottom - 1}, s(6), th.cardHoverBg, rgba{}, 0)
	}
	if f.hoverAction == actToggleFlip {
		cv.fillRoundedRect(rect{L.flipRow.Left + 2, L.flipRow.Top + 1, L.flipRow.Right - 2, L.flipRow.Bottom - 1}, s(6), th.cardHoverBg, rgba{}, 0)
	}
	if f.hoverAction == actToggleAutoStart {
		cv.fillRoundedRect(rect{L.autoRow.Left + 2, L.autoRow.Top + 1, L.autoRow.Right - 2, L.autoRow.Bottom - 2}, s(6), th.cardHoverBg, rgba{}, 0)
	}
	cv.drawHLine(L.switchCard.Left+scaleDIP(12, f.dpi), L.switchCard.Right-scaleDIP(12, f.dpi), L.autoSceneRow.Bottom, th.divider)
	cv.drawHLine(L.switchCard.Left+scaleDIP(12, f.dpi), L.switchCard.Right-scaleDIP(12, f.dpi), L.usbRow.Bottom, th.divider)
	cv.drawHLine(L.switchCard.Left+scaleDIP(12, f.dpi), L.switchCard.Right-scaleDIP(12, f.dpi), L.flipRow.Bottom, th.divider)

	f.drawToggle(cv, L.autoSceneControl, f.app.autoScene.Enabled, false, f.hoverAction == actToggleAutoScene)

	usbSupported := f.app.usbErr == nil && f.app.usb.Supported
	if usbSupported {
		f.drawToggle(cv, L.usbControl, f.app.usb.Enabled, false, f.hoverAction == actToggleUSB)
	}

	flipNeedsAdmin := errors.Is(f.app.flipErr, ErrNeedAdminPrivilege)
	if f.app.flipErr == nil {
		f.drawToggle(cv, rect{L.flipControl.Right - scaleDIP(40, f.dpi), L.flipControl.Top, L.flipControl.Right, L.flipControl.Bottom}, f.app.flip.Enabled, false, f.hoverAction == actToggleFlip)
	} else if flipNeedsAdmin {
		btnBg := th.trackBg
		if f.hoverAction == actToggleFlip {
			btnBg = th.pillHoverBg
		}
		cv.fillRoundedRect(L.flipControl, s(5), btnBg, th.cardBorder, px1)
	}

	f.drawToggle(cv, L.autoControl, f.autoStartOn, false, f.hoverAction == actToggleAutoStart)

	// 7. 使用 ClearType 字体绘制全部文字
	procSetBkMode.Call(memDC, transparentBkMode)
	fTitle := createUIFont(scaleDIP(14, f.dpi), fwSemiBold)
	fSection := createUIFont(scaleDIP(13, f.dpi), fwSemiBold)
	fBody := createUIFont(scaleDIP(12, f.dpi), fwNormal)
	fBodyBold := createUIFont(scaleDIP(12, f.dpi), fwSemiBold)
	fSmall := createUIFont(scaleDIP(11, f.dpi), fwNormal)
	defer procDeleteObject.Call(fTitle)
	defer procDeleteObject.Call(fSection)
	defer procDeleteObject.Call(fBody)
	defer procDeleteObject.Call(fBodyBold)
	defer procDeleteObject.Call(fSmall)

	// Header texts
	const appTitleText = "ThinkBook Tools"
	drawTextLine(memDC, fTitle, L.headerTitle, appTitleText, th.textPrimary, dtLeft)
	if appVersion != "" {
		titleW := measureTextWidth(memDC, fTitle, appTitleText)
		verLeft := L.headerTitle.Left + titleW + scaleDIP(5, f.dpi)
		verRight := L.btnRefresh.Left - scaleDIP(4, f.dpi)
		if verRight > verLeft+scaleDIP(16, f.dpi) {
			verRect := rect{
				Left:   verLeft,
				Top:    L.headerTitle.Top + scaleDIP(2, f.dpi),
				Right:  verRight,
				Bottom: L.headerTitle.Bottom,
			}
			drawTextLine(memDC, fSmall, verRect, appVersion, th.textMuted, dtLeft)
		}
	}
	refText := "刷新"
	if f.busy && f.busyKind == actRefresh {
		refText = "..."
	}
	drawTextLine(memDC, fSmall, L.btnRefresh, refText, th.textSecondary, dtCenter)
	drawTextLine(memDC, fSmall, L.btnExit, "退出", exitTextCol, dtCenter)

	// Battery card texts
	batTop := "电量 读取中"
	if f.app.power.Percent >= 0 {
		plug := "电池供电"
		if f.app.power.PluggedIn {
			plug = "已插电"
		}
		batTop = fmt.Sprintf("电量 %d%% · %s", f.app.power.Percent, plug)
	}
	drawTextLine(memDC, fSection, L.batteryLine1, batTop, th.textPrimary, dtLeft)
	if f.app.healthErr == nil {
		drawTextLine(memDC, fSmall, L.batteryDetail, "详情 ›", th.accentBlue, dtRight)
		drawTextLine(memDC, fSmall, L.batteryLine2, formatBatterySubline(f.app.health), th.textSecondary, dtLeft)
	} else {
		drawTextLine(memDC, fSmall, L.batteryLine2, "电池健康信息读取失败", th.textMuted, dtLeft)
	}

	// Charge mode texts
	drawTextLine(memDC, fSection, L.chargeTitle, "充电模式", th.textPrimary, dtLeft)
	chargeHint := ""
	chargeHintCol := th.textSecondary
	if f.busy && (f.busyKind == actChargeConservation || f.busyKind == actChargeNormal || f.busyKind == actChargeRapid) {
		chargeHint = "切换中..."
		chargeHintCol = th.accentBlue
	} else if f.app.lastErr != nil {
		chargeHint = "驱动未连接"
	}
	if chargeHint != "" {
		drawTextLine(memDC, fSmall, L.chargeState, chargeHint, chargeHintCol, dtRight)
	}
	for _, seg := range chargeSegments {
		active := f.app.lastErr == nil && f.app.state.Mode == seg.mode
		col := th.textSecondary
		font := fBody
		if active {
			col = rgba{255, 255, 255, 255}
			font = fBodyBold
		} else if seg.disabled {
			col = th.textMuted
		}
		drawTextLine(memDC, font, seg.r, seg.label, col, dtCenter)
	}

	// Perf mode texts
	drawTextLine(memDC, fSection, L.perfTitle, "性能模式", th.textPrimary, dtLeft)
	perfHint := ""
	perfHintCol := th.textSecondary
	if f.busy && (f.busyKind == actPerfQuiet || f.busyKind == actPerfBalanced || f.busyKind == actPerfPerformance) {
		perfHint = "切换中..."
		perfHintCol = th.accentBlue
	} else if f.app.perfErr != nil {
		perfHint = "未知状态"
	}
	if perfHint != "" {
		drawTextLine(memDC, fSmall, L.perfState, perfHint, perfHintCol, dtRight)
	}
	for _, seg := range perfSegments {
		active := f.app.perfErr == nil && f.app.perf.Mode == seg.mode
		col := th.textSecondary
		font := fBody
		if active {
			col = rgba{255, 255, 255, 255}
			font = fBodyBold
		}
		drawTextLine(memDC, font, seg.r, seg.label, col, dtCenter)
	}

	// Quick switches texts
	drawTextLine(memDC, fBody, L.autoSceneLabel, "插拔电联动", th.textPrimary, dtLeft)
	cfgLinkCol := th.accentBlue
	if f.hoverAction == actAutoSceneConfig {
		cfgLinkCol = th.textPrimary
	}
	drawTextLine(memDC, fSmall, L.autoSceneCfgLink, "配置 ›", cfgLinkCol, dtRight)

	drawTextLine(memDC, fBody, L.usbLabel, "关机 USB 供电", th.textPrimary, dtLeft)
	if !usbSupported {
		usbNote := "不支持"
		if f.app.usbErr != nil {
			usbNote = "异常"
		}
		drawTextLine(memDC, fSmall, rect{L.usbControl.Left - scaleDIP(20, f.dpi), L.usbRow.Top, L.usbControl.Right, L.usbRow.Bottom}, usbNote, th.textMuted, dtRight)
	}

	flipTitle := "开盖开机"
	if flipNeedsAdmin {
		flipTitle = "开盖开机（需管理员权限）"
	}
	drawTextLine(memDC, fBody, L.flipLabel, flipTitle, th.textPrimary, dtLeft)
	if flipNeedsAdmin {
		drawTextLine(memDC, fSmall, L.flipControl, "切换", th.accentBlue, dtCenter)
	} else if f.app.flipErr != nil {
		drawTextLine(memDC, fSmall, rect{L.flipControl.Left - scaleDIP(20, f.dpi), L.flipRow.Top, L.flipControl.Right, L.flipRow.Bottom}, "不可用", th.textMuted, dtRight)
	}

	drawTextLine(memDC, fBody, L.autoLabel, "开机自启", th.textPrimary, dtLeft)

	// 8. 一次性 BitBlt 到窗口，零闪烁
	procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
}

func (f *flyoutWindow) paintBatteryDetail(cv *dibCanvas, memDC uintptr, px1 float64) {
	L := f.layout
	th := f.theme
	s := func(dip int) float64 { return float64(scaleDIP(dip, f.dpi)) }

	// 1. 顶部栏（返回 + 标题 + 刷新）
	backBg := th.btnBg
	if f.hoverAction == actBack {
		backBg = th.btnHoverBg
	}
	cv.fillRoundedRect(L.detailBackBtn, s(6), backBg, th.cardBorder, px1)

	refBg := th.btnBg
	if f.hoverAction == actRefresh {
		refBg = th.btnHoverBg
	}
	cv.fillRoundedRect(L.detailRefreshBtn, s(6), refBg, th.cardBorder, px1)

	// 2. 健康度总览卡片
	cv.fillRoundedRect(L.detailHeroCard, s(8), th.cardBg, th.cardBorder, px1)
	heroIconSz := int(L.detailHeroIcon.Right - L.detailHeroIcon.Left)
	healthBucket := "na"
	badgeText := "未知"
	badgeBg := th.trackBg
	badgeTextCol := th.textMuted
	if f.app.healthErr == nil && f.app.health.HealthPercent > 0 {
		switch {
		case f.app.health.HealthPercent >= 85:
			healthBucket = "good"
			badgeText = "状态良好"
			badgeBg = rgba{22, 163, 74, 40}
			badgeTextCol = th.statusOk
		case f.app.health.HealthPercent >= 70:
			healthBucket = "warn"
			badgeText = "轻度衰减"
			badgeBg = rgba{245, 158, 11, 45}
			badgeTextCol = rgba{217, 119, 6, 255}
			if th.dark {
				badgeTextCol = rgba{251, 191, 36, 255}
			}
		default:
			healthBucket = "low"
			badgeText = "建议维护"
			badgeBg = rgba{239, 68, 68, 45}
			badgeTextCol = th.statusErr
		}
	}
	cv.blitNRGBA(int(L.detailHeroIcon.Left), int(L.detailHeroIcon.Top), f.cachedIcon("detail_health_"+healthBucket, heroIconSz, func(img *image.NRGBA) {
		drawBatteryHealthIcon(img, f.app.health.HealthPercent, f.app.healthErr == nil)
	}))
	cv.fillRoundedRect(L.detailHeroBadge, s(5), badgeBg, rgba{}, 0)

	// 3. 详细参数键值卡片
	cv.fillRoundedRect(L.detailListCard, s(8), th.cardBg, th.cardBorder, px1)
	rows := buildBatteryDetailRows(f.app.health)
	listPad := scaleDIP(6, f.dpi)
	availH := (L.detailListCard.Bottom - L.detailListCard.Top) - listPad*2
	rowH := scaleDIP(25, f.dpi)
	if len(rows) > 0 && rowH*int32(len(rows)) > availH {
		rowH = availH / int32(len(rows))
		if rowH < scaleDIP(18, f.dpi) {
			rowH = scaleDIP(18, f.dpi)
		}
	}
	divX0 := L.detailListCard.Left + scaleDIP(12, f.dpi)
	divX1 := L.detailListCard.Right - scaleDIP(12, f.dpi)
	for i := 1; i < len(rows); i++ {
		y := L.detailListCard.Top + listPad + int32(i)*rowH
		if y >= L.detailListCard.Bottom-listPad {
			break
		}
		cv.drawHLine(divX0, divX1, y, th.divider)
	}

	// 4. 绘制文字
	procSetBkMode.Call(memDC, transparentBkMode)
	fTitle := createUIFont(scaleDIP(14, f.dpi), fwSemiBold)
	fHero := createUIFont(scaleDIP(15, f.dpi), fwSemiBold)
	fBody := createUIFont(scaleDIP(12, f.dpi), fwNormal)
	fBodyBold := createUIFont(scaleDIP(12, f.dpi), fwSemiBold)
	fSmall := createUIFont(scaleDIP(11, f.dpi), fwNormal)
	defer procDeleteObject.Call(fTitle)
	defer procDeleteObject.Call(fHero)
	defer procDeleteObject.Call(fBody)
	defer procDeleteObject.Call(fBodyBold)
	defer procDeleteObject.Call(fSmall)

	drawTextLine(memDC, fSmall, L.detailBackBtn, "‹ 返回", th.textPrimary, dtCenter)
	drawTextLine(memDC, fTitle, L.detailTitle, "电池健康详情", th.textPrimary, dtLeft)
	refText := "刷新"
	if f.busy && f.busyKind == actRefresh {
		refText = "..."
	}
	drawTextLine(memDC, fSmall, L.detailRefreshBtn, refText, th.textSecondary, dtCenter)

	heroTitle := "电池健康"
	if f.app.healthErr == nil && f.app.health.HealthPercent > 0 {
		heroTitle = fmt.Sprintf("健康度 %.1f%%", f.app.health.HealthPercent)
	}
	drawTextLine(memDC, fHero, L.detailHeroTitle, heroTitle, th.textPrimary, dtLeft)
	drawTextLine(memDC, fSmall, L.detailHeroBadge, badgeText, badgeTextCol, dtCenter)

	var subParts string
	addSub := func(part string) {
		if subParts != "" {
			subParts += " · "
		}
		subParts += part
	}
	if f.app.power.Percent >= 0 {
		plug := "电池"
		if f.app.power.PluggedIn {
			plug = "已插电"
		}
		addSub(fmt.Sprintf("%d%% (%s)", f.app.power.Percent, plug))
	}
	if f.app.health.HasCycleCount {
		addSub(fmt.Sprintf("%d次循环", f.app.health.CycleCount))
	}
	if f.app.health.HasTemp {
		addSub(fmt.Sprintf("%.1f°C", f.app.health.TempC))
	}
	if subParts == "" {
		subParts = "暂无实时传感器数据"
	}
	drawTextLine(memDC, fSmall, L.detailHeroSub, subParts, th.textSecondary, dtLeft)

	if len(rows) == 0 {
		drawTextLine(memDC, fBody, L.detailListCard, "暂无电池详细参数", th.textMuted, dtCenter)
		return
	}

	labelW := scaleDIP(88, f.dpi)
	for i, row := range rows {
		y := L.detailListCard.Top + listPad + int32(i)*rowH
		if y+rowH > L.detailListCard.Bottom-scaleDIP(2, f.dpi) {
			break
		}
		rcLabel := rect{Left: divX0, Top: y, Right: divX0 + labelW, Bottom: y + rowH}
		rcVal := rect{Left: divX0 + labelW, Top: y, Right: divX1, Bottom: y + rowH}
		drawTextLine(memDC, fSmall, rcLabel, row.label, th.textSecondary, dtLeft)
		drawTextLine(memDC, fBodyBold, rcVal, row.value, th.textPrimary, dtRight)
	}
}

func (f *flyoutWindow) paintAutoScene(cv *dibCanvas, memDC uintptr, px1 float64) {
	L := f.layout
	th := f.theme
	cfg := f.app.autoScene
	s := func(dip int) float64 { return float64(scaleDIP(dip, f.dpi)) }

	// 1. 顶部栏（返回 + 标题 + 总开关）
	backBg := th.btnBg
	if f.hoverAction == actBack {
		backBg = th.btnHoverBg
	}
	cv.fillRoundedRect(L.detailBackBtn, s(6), backBg, th.cardBorder, px1)
	f.drawToggle(cv, L.sceneToggleHeader, cfg.Enabled, false, f.hoverAction == actToggleAutoScene)

	hzSupported := f.app.dispErr == nil && f.app.disp.SupportsMultiHz()
	lowHzLabel := "60Hz"
	highHzLabel := "120Hz"
	if hzSupported {
		lowHzLabel = fmt.Sprintf("%dHz", f.app.disp.LowHz)
		highHzLabel = fmt.Sprintf("%dHz", f.app.disp.HighHz)
	}

	type sceneCardSpec struct {
		card       rect
		titleRect  rect
		badgeRect  rect
		title      string
		isCurrent  bool
		perfLabel  rect
		perfTrack  rect
		perfBtns   [4]rect
		perfActs   [4]flyoutAction
		curPerf    PerfMode
		hzLabel    rect
		hzHint     rect
		hzTrack    rect
		hzBtns     [3]rect
		hzActs     [3]flyoutAction
		curHz      uint32
		badgeColor rgba
	}

	cards := []sceneCardSpec{
		{
			card: L.sceneACCard, titleRect: L.sceneACTitle, badgeRect: L.sceneACBadge,
			title: "插电时（AC）", isCurrent: f.app.power.Percent >= 0 && f.app.power.PluggedIn,
			perfLabel: L.sceneACPerfLabel, perfTrack: L.sceneACPerfTrack, perfBtns: L.sceneACPerfBtns,
			perfActs: [4]flyoutAction{actACPerfNone, actACPerfQuiet, actACPerfBalanced, actACPerfHigh},
			curPerf:  cfg.ACPerf,
			hzLabel:  L.sceneACHZLabel, hzHint: L.sceneACHZHint, hzTrack: L.sceneACHZTrack, hzBtns: L.sceneACHZBtns,
			hzActs:     [3]flyoutAction{actACHZNone, actACHZLow, actACHZHigh},
			curHz:      cfg.ACHz,
			badgeColor: rgba{37, 99, 235, 255},
		},
		{
			card: L.sceneDCCard, titleRect: L.sceneDCTitle, badgeRect: L.sceneDCBadge,
			title: "离电时（DC）", isCurrent: f.app.power.Percent >= 0 && !f.app.power.PluggedIn,
			perfLabel: L.sceneDCPerfLabel, perfTrack: L.sceneDCPerfTrack, perfBtns: L.sceneDCPerfBtns,
			perfActs: [4]flyoutAction{actDCPerfNone, actDCPerfQuiet, actDCPerfBalanced, actDCPerfHigh},
			curPerf:  cfg.DCPerf,
			hzLabel:  L.sceneDCHZLabel, hzHint: L.sceneDCHZHint, hzTrack: L.sceneDCHZTrack, hzBtns: L.sceneDCHZBtns,
			hzActs:     [3]flyoutAction{actDCHZNone, actDCHZLow, actDCHZHigh},
			curHz:      cfg.DCHz,
			badgeColor: rgba{5, 150, 105, 255},
		},
	}

	perfModes := [4]PerfMode{PerfUnknown, PerfQuiet, PerfBalanced, PerfPerformance}
	perfLabels := [4]string{"不变", "节能", "智能", "性能"}
	perfAccents := [4]rgba{
		{100, 116, 139, 255},
		{5, 150, 105, 255},
		{37, 99, 235, 255},
		{234, 88, 12, 255},
	}
	hzVals := [3]uint32{0, f.app.disp.LowHz, f.app.disp.HighHz}
	hzLabels := [3]string{"不变", lowHzLabel, highHzLabel}

	// 绘制卡片与分段按钮背景
	for _, sc := range cards {
		cv.fillRoundedRect(sc.card, s(8), th.cardBg, th.cardBorder, px1)
		if sc.isCurrent {
			cv.fillRoundedRect(sc.badgeRect, s(5), rgba{sc.badgeColor.R, sc.badgeColor.G, sc.badgeColor.B, 42}, rgba{}, 0)
		}
		cv.fillRoundedRect(sc.perfTrack, s(7), th.trackBg, rgba{}, 0)
		for i := 0; i < 4; i++ {
			if sc.curPerf == perfModes[i] {
				cv.fillRoundedRect(sc.perfBtns[i], s(5), perfAccents[i], rgba{}, 0)
			} else if f.hoverAction == sc.perfActs[i] {
				cv.fillRoundedRect(sc.perfBtns[i], s(5), th.pillHoverBg, rgba{}, 0)
			}
		}
		cv.fillRoundedRect(sc.hzTrack, s(7), th.trackBg, rgba{}, 0)
		for i := 0; i < 3; i++ {
			active := hzSupported && sc.curHz == hzVals[i]
			if active {
				accent := rgba{37, 99, 235, 255}
				if i == 0 {
					accent = rgba{100, 116, 139, 255}
				}
				cv.fillRoundedRect(sc.hzBtns[i], s(5), accent, rgba{}, 0)
			} else if hzSupported && f.hoverAction == sc.hzActs[i] {
				cv.fillRoundedRect(sc.hzBtns[i], s(5), th.pillHoverBg, rgba{}, 0)
			}
		}
	}

	applyBg := th.cardBg
	if f.hoverAction == actApplyAutoSceneNow {
		applyBg = th.cardHoverBg
	}
	cv.fillRoundedRect(L.sceneApplyBtn, s(8), applyBg, th.cardBorder, px1)

	// 绘制全部文字
	procSetBkMode.Call(memDC, transparentBkMode)
	fTitle := createUIFont(scaleDIP(14, f.dpi), fwSemiBold)
	fSection := createUIFont(scaleDIP(13, f.dpi), fwSemiBold)
	fBody := createUIFont(scaleDIP(12, f.dpi), fwNormal)
	fBodyBold := createUIFont(scaleDIP(12, f.dpi), fwSemiBold)
	fSmall := createUIFont(scaleDIP(11, f.dpi), fwNormal)
	defer procDeleteObject.Call(fTitle)
	defer procDeleteObject.Call(fSection)
	defer procDeleteObject.Call(fBody)
	defer procDeleteObject.Call(fBodyBold)
	defer procDeleteObject.Call(fSmall)

	drawTextLine(memDC, fSmall, L.detailBackBtn, "‹ 返回", th.textPrimary, dtCenter)
	drawTextLine(memDC, fTitle, L.detailTitle, "插拔电自动联动", th.textPrimary, dtLeft)

	hzHintText := "不支持多刷新率"
	if hzSupported {
		hzHintText = fmt.Sprintf("当前 %dHz", f.app.disp.CurrentHz)
	}

	for _, sc := range cards {
		drawTextLine(memDC, fSection, sc.titleRect, sc.title, th.textPrimary, dtLeft)
		if sc.isCurrent {
			col := th.accentBlue
			if sc.badgeColor.G > sc.badgeColor.B {
				col = th.statusOk
			}
			drawTextLine(memDC, fSmall, sc.badgeRect, "当前", col, dtCenter)
		}
		drawTextLine(memDC, fSmall, sc.perfLabel, "性能模式", th.textSecondary, dtLeft)
		for i := 0; i < 4; i++ {
			col := th.textSecondary
			font := fSmall
			if sc.curPerf == perfModes[i] {
				col = rgba{255, 255, 255, 255}
				font = fBodyBold
			}
			drawTextLine(memDC, font, sc.perfBtns[i], perfLabels[i], col, dtCenter)
		}
		drawTextLine(memDC, fSmall, sc.hzLabel, "内置屏刷新率", th.textSecondary, dtLeft)
		if sc.isCurrent || !hzSupported {
			drawTextLine(memDC, fSmall, sc.hzHint, hzHintText, th.textMuted, dtRight)
		}
		for i := 0; i < 3; i++ {
			col := th.textSecondary
			font := fSmall
			if !hzSupported {
				col = th.textMuted
			} else if sc.curHz == hzVals[i] {
				col = rgba{255, 255, 255, 255}
				font = fBodyBold
			}
			drawTextLine(memDC, font, sc.hzBtns[i], hzLabels[i], col, dtCenter)
		}
	}

	applyText := "按当前电源状态立即应用"
	applyCol := th.accentBlue
	if f.busy && f.busyKind == actApplyAutoSceneNow {
		applyText = "正在应用联动策略..."
		applyCol = th.textSecondary
	}
	drawTextLine(memDC, fBody, L.sceneApplyBtn, applyText, applyCol, dtCenter)
}

func formatBatterySubline(h BatteryHealthInfo) string {
	var text string
	appendPart := func(s string) {
		if text != "" {
			text += " · "
		}
		text += s
	}
	if h.HealthPercent > 0 {
		appendPart(fmt.Sprintf("健康 %.1f%%", h.HealthPercent))
	}
	if h.HasCycleCount {
		appendPart(fmt.Sprintf("%d次循环", h.CycleCount))
	}
	if h.HasTemp {
		appendPart(fmt.Sprintf("%.1f°C", h.TempC))
	}
	if text == "" {
		return "点击查看电池健康报告"
	}
	return text
}
