//go:build windows

package app

import (
	"errors"
	"fmt"
	"image"
	"math"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"thinkbook-tools/internal/applog"
	"thinkbook-tools/internal/autostart"
	"thinkbook-tools/internal/hw"
	"thinkbook-tools/internal/sysmon"
	"thinkbook-tools/internal/winreg"
)

const (
	wmPaint                       = 0x000F
	wmEraseBkgnd                  = 0x0014
	wmSettingChange               = 0x001A
	wmActivate                    = 0x0006
	wmNcCalcSize                  = 0x0083
	wmNcHitTest                   = 0x0084
	wmNcActivate                  = 0x0086
	wmKeyDown                     = 0x0100
	wmMouseMove                   = 0x0200
	wmLButtonDown                 = 0x0201
	wmCaptureChanged              = 0x0215
	wmMouseWheel                  = 0x020A
	wmMouseLeave                  = 0x02A3
	wmSetCursor                   = 0x0020
	wmDpiChanged                  = 0x02E0
	wmDwmColorizationColorChanged = 0x0320

	wmFlyoutCallback = wmApp + 2

	waInactive = 0
	vkEscape   = 0x1B

	wsPopup        = 0x80000000
	wsThickFrame   = 0x00040000
	wsExTopmost    = 0x00000008
	wsExToolWindow = 0x00000080

	hwndTopmost     = ^uintptr(0) // (HWND)-1
	swpNoMove       = 0x0002
	swpFrameChanged = 0x0020
	swpShowWindow   = 0x0040
	swHide          = 0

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

	dwmwaTransitionsForceDisabled = 3
	dwmwaCloak                    = 13
	dwmwaUseImmersiveDarkMode     = 20
	dwmwaWindowCornerPreference   = 33
	dwmwaSystemBackdropType       = 38
	dwmwcpRound                   = 2
	dwmsbtNone                    = 1
	dwmsbtTransientWindow         = 3
	wcaAccentPolicy               = 19
	accentDisabled                = 0
	accentEnableAcrylicBlurBehind = 4
	htClient                      = 1
	flyoutWidthDIP                = 312
	flyoutHeightDIP               = 518
	flyoutEdgeMarginDIP           = 10
	flyoutDragHeaderDIP           = 44
	flyoutDismissDebounceTimeout  = 260 * time.Millisecond
)

var (
	modDwmapi = syscall.NewLazyDLL("dwmapi.dll")

	procShowWindow                    = modUser32.NewProc("ShowWindow")
	procInvalidateRect                = modUser32.NewProc("InvalidateRect")
	procUpdateWindow                  = modUser32.NewProc("UpdateWindow")
	procBeginPaint                    = modUser32.NewProc("BeginPaint")
	procEndPaint                      = modUser32.NewProc("EndPaint")
	procDrawTextW                     = modUser32.NewProc("DrawTextW")
	procLoadCursorW                   = modUser32.NewProc("LoadCursorW")
	procSetCursor                     = modUser32.NewProc("SetCursor")
	procTrackMouseEvent               = modUser32.NewProc("TrackMouseEvent")
	procSetCapture                    = modUser32.NewProc("SetCapture")
	procReleaseCapture                = modUser32.NewProc("ReleaseCapture")
	procScreenToClient                = modUser32.NewProc("ScreenToClient")
	procMonitorFromRect               = modUser32.NewProc("MonitorFromRect")
	procGetMonitorInfoW               = modUser32.NewProc("GetMonitorInfoW")
	procCopyRect                      = modUser32.NewProc("CopyRect")
	procSetWindowCompositionAttribute = modUser32.NewProc("SetWindowCompositionAttribute")
	procGetDpiForMonitor              = modShcore.NewProc("GetDpiForMonitor")
	procDwmSetWindowAttribute         = modDwmapi.NewProc("DwmSetWindowAttribute")
	procDwmExtendFrameIntoClientArea  = modDwmapi.NewProc("DwmExtendFrameIntoClientArea")
	procDwmGetColorizationColor       = modDwmapi.NewProc("DwmGetColorizationColor")
	procDwmFlush                      = modDwmapi.NewProc("DwmFlush")
	procCreateCompatibleDC            = modGdi32.NewProc("CreateCompatibleDC")
	procDeleteDC                      = modGdi32.NewProc("DeleteDC")
	procSelectObject                  = modGdi32.NewProc("SelectObject")
	procBitBlt                        = modGdi32.NewProc("BitBlt")
	procCreateFontW                   = modGdi32.NewProc("CreateFontW")
	procSetBkMode                     = modGdi32.NewProc("SetBkMode")
	procSetTextColor                  = modGdi32.NewProc("SetTextColor")
	procGetTextExtentPoint32W         = modGdi32.NewProc("GetTextExtentPoint32W")
	procGdiFlush                      = modGdi32.NewProc("GdiFlush")
)

type dwmMargins struct {
	Left, Right, Top, Bottom int32
}

type accentPolicy struct {
	AccentState   uint32
	AccentFlags   uint32
	GradientColor uint32
	AnimationId   uint32
}

type windowCompositionAttribData struct {
	Attrib uint32
	Data   uintptr
	Size   uintptr
}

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
	flyoutViewReminder
	flyoutViewTaskbarMonitor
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
	actToggleAutoDynamicHz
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
	actVersionUpdate
)

type hitRegion struct {
	action   flyoutAction
	bounds   rect
	disabled bool
}

type flyoutTheme struct {
	dark             bool
	acrylic          bool
	windowBg         rgba
	windowBorder     rgba
	windowInnerRim   rgba
	cardBg           rgba
	cardHoverBg      rgba
	cardPressedBg    rgba
	cardBorderTop    rgba
	cardBorderBottom rgba
	divider          rgba
	trackBg          rgba
	trackBorder      rgba
	pillHoverBg      rgba
	pillPressedBg    rgba
	pillNeutralFill  rgba
	btnBg            rgba
	btnHoverBg       rgba
	btnPressedBg     rgba
	btnBorderTop     rgba
	btnBorderBottom  rgba
	btnDangerBg      rgba
	btnDangerHoverBg rgba
	btnDangerText    rgba
	textPrimary      rgba
	textSecondary    rgba
	textMuted        rgba
	toggleOffBg      rgba
	toggleOffHoverBg rgba
	toggleOffBorder  rgba
	toggleOffThumb   rgba
	toggleOnBg       rgba
	toggleOnHoverBg  rgba
	toggleOnPressBg  rgba
	toggleThumb      rgba
	accentFill       rgba
	accentFillHover  rgba
	accentFillPress  rgba
	accentBlue       rgba
	textOnAccent     rgba
	modeGreenFill    rgba
	modeAmberFill    rgba
	modeOrangeFill   rgba
	statusOk         rgba
	statusWarn       rgba
	statusErr        rgba
}

var defaultFluentAccent = rgba{0, 120, 212, 255}

func getFlyoutTheme(dark bool) flyoutTheme {
	return buildFlyoutTheme(dark, false, defaultFluentAccent)
}

func buildFlyoutTheme(dark bool, acrylic bool, baseAccent rgba) flyoutTheme {
	if baseAccent.A == 0 {
		baseAccent = defaultFluentAccent
	}
	accFill, accHover, accPress, accText := deriveWinUIAccent(baseAccent, dark)
	onAcc := contrastTextColor(accFill)

	if dark {
		winBg := rgba{22, 24, 28, 255}
		if acrylic {
			// 在原生 DWM 亚克力模糊层之上叠加深炭色半透明底罩，保留背后色彩柔光透出同时压住浅色背景防泛白
			winBg = rgba{16, 18, 22, 76}
		}
		return flyoutTheme{
			dark:             true,
			acrylic:          acrylic,
			windowBg:         winBg,
			windowBorder:     rgba{117, 117, 117, 92},
			windowInnerRim:   rgba{255, 255, 255, 14},
			cardBg:           rgba{255, 255, 255, 11},
			cardHoverBg:      rgba{255, 255, 255, 20},
			cardPressedBg:    rgba{255, 255, 255, 8},
			cardBorderTop:    rgba{255, 255, 255, 20},
			cardBorderBottom: rgba{0, 0, 0, 80},
			divider:          rgba{255, 255, 255, 16},
			trackBg:          rgba{0, 0, 0, 84},
			trackBorder:      rgba{255, 255, 255, 14},
			pillHoverBg:      rgba{255, 255, 255, 18},
			pillPressedBg:    rgba{255, 255, 255, 10},
			pillNeutralFill:  rgba{255, 255, 255, 42},
			btnBg:            rgba{255, 255, 255, 14},
			btnHoverBg:       rgba{255, 255, 255, 24},
			btnPressedBg:     rgba{255, 255, 255, 9},
			btnBorderTop:     rgba{255, 255, 255, 26},
			btnBorderBottom:  rgba{255, 255, 255, 12},
			btnDangerBg:      rgba{196, 43, 28, 170},
			btnDangerHoverBg: rgba{196, 43, 28, 220},
			btnDangerText:    rgba{255, 255, 255, 255},
			textPrimary:      rgba{255, 255, 255, 255},
			textSecondary:    rgba{255, 255, 255, 198},
			textMuted:        rgba{255, 255, 255, 138},
			toggleOffBg:      rgba{0, 0, 0, 26},
			toggleOffHoverBg: rgba{255, 255, 255, 16},
			toggleOffBorder:  rgba{255, 255, 255, 154},
			toggleOffThumb:   rgba{255, 255, 255, 204},
			toggleOnBg:       accFill,
			toggleOnHoverBg:  accHover,
			toggleOnPressBg:  accPress,
			toggleThumb:      onAcc,
			accentFill:       accFill,
			accentFillHover:  accHover,
			accentFillPress:  accPress,
			accentBlue:       accText,
			textOnAccent:     onAcc,
			modeGreenFill:    rgba{52, 199, 122, 235},
			modeAmberFill:    rgba{245, 165, 36, 235},
			modeOrangeFill:   rgba{242, 118, 52, 235},
			statusOk:         rgba{108, 203, 95, 255},
			statusWarn:       rgba{252, 225, 0, 255},
			statusErr:        rgba{255, 153, 164, 255},
		}
	}

	winBg := rgba{243, 243, 243, 255}
	if acrylic {
		winBg = rgba{0, 0, 0, 0}
	}
	return flyoutTheme{
		dark:             false,
		acrylic:          acrylic,
		windowBg:         winBg,
		windowBorder:     rgba{0, 0, 0, 32},
		windowInnerRim:   rgba{255, 255, 255, 140},
		cardBg:           rgba{255, 255, 255, 178},
		cardHoverBg:      rgba{255, 255, 255, 214},
		cardPressedBg:    rgba{249, 249, 249, 135},
		cardBorderTop:    rgba{0, 0, 0, 15},
		cardBorderBottom: rgba{0, 0, 0, 28},
		divider:          rgba{0, 0, 0, 15},
		trackBg:          rgba{0, 0, 0, 13},
		trackBorder:      rgba{0, 0, 0, 14},
		pillHoverBg:      rgba{0, 0, 0, 14},
		pillPressedBg:    rgba{0, 0, 0, 22},
		pillNeutralFill:  rgba{96, 108, 124, 220},
		btnBg:            rgba{255, 255, 255, 184},
		btnHoverBg:       rgba{249, 249, 249, 135},
		btnPressedBg:     rgba{249, 249, 249, 90},
		btnBorderTop:     rgba{0, 0, 0, 16},
		btnBorderBottom:  rgba{0, 0, 0, 42},
		btnDangerBg:      rgba{196, 43, 28, 220},
		btnDangerHoverBg: rgba{196, 43, 28, 240},
		btnDangerText:    rgba{255, 255, 255, 255},
		textPrimary:      rgba{0, 0, 0, 228},
		textSecondary:    rgba{0, 0, 0, 155},
		textMuted:        rgba{0, 0, 0, 114},
		toggleOffBg:      rgba{0, 0, 0, 6},
		toggleOffHoverBg: rgba{0, 0, 0, 14},
		toggleOffBorder:  rgba{0, 0, 0, 154},
		toggleOffThumb:   rgba{0, 0, 0, 158},
		toggleOnBg:       accFill,
		toggleOnHoverBg:  accHover,
		toggleOnPressBg:  accPress,
		toggleThumb:      onAcc,
		accentFill:       accFill,
		accentFillHover:  accHover,
		accentFillPress:  accPress,
		accentBlue:       accText,
		textOnAccent:     onAcc,
		modeGreenFill:    rgba{15, 123, 15, 235},
		modeAmberFill:    rgba{180, 96, 8, 235},
		modeOrangeFill:   rgba{198, 66, 18, 235},
		statusOk:         rgba{15, 123, 15, 255},
		statusWarn:       rgba{157, 93, 0, 255},
		statusErr:        rgba{196, 43, 28, 255},
	}
}

func rgbToHSL(c rgba) (h, s, l float64) {
	r := float64(c.R) / 255.0
	g := float64(c.G) / 255.0
	b := float64(c.B) / 255.0
	mx := math.Max(r, math.Max(g, b))
	mn := math.Min(r, math.Min(g, b))
	l = (mx + mn) * 0.5
	d := mx - mn
	if d < 1e-6 {
		return 0, 0, l
	}
	if l > 0.5 {
		s = d / (2.0 - mx - mn)
	} else {
		s = d / (mx + mn)
	}
	switch mx {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h /= 6.0
	return h, s, l
}

func hslToRGB(h, s, l float64, a uint8) rgba {
	clamp01 := func(v float64) float64 {
		if v < 0 {
			return 0
		}
		if v > 1 {
			return 1
		}
		return v
	}
	s = clamp01(s)
	l = clamp01(l)
	if s < 1e-6 {
		v := uint8(clamp255(l * 255.0))
		return rgba{v, v, v, a}
	}
	var q float64
	if l < 0.5 {
		q = l * (1 + s)
	} else {
		q = l + s - l*s
	}
	p := 2*l - q
	hue2rgb := func(t float64) float64 {
		for t < 0 {
			t += 1
		}
		for t > 1 {
			t -= 1
		}
		switch {
		case t < 1.0/6.0:
			return p + (q-p)*6*t
		case t < 0.5:
			return q
		case t < 2.0/3.0:
			return p + (q-p)*(2.0/3.0-t)*6
		default:
			return p
		}
	}
	return rgba{
		R: uint8(clamp255(hue2rgb(h+1.0/3.0) * 255.0)),
		G: uint8(clamp255(hue2rgb(h) * 255.0)),
		B: uint8(clamp255(hue2rgb(h-1.0/3.0) * 255.0)),
		A: a,
	}
}

// deriveWinUIAccent 按 WinUI 3 Fluent 2 规范从系统主题色推算深/浅色模式下的填充、悬停、按压和文字强调色。
func deriveWinUIAccent(base rgba, dark bool) (fill, hover, press, text rgba) {
	h, s, l := rgbToHSL(base)
	if s < 0.12 {
		// 极低饱和度的灰色系统主题色时回退到 WinUI 3 默认蓝，保证控件选中状态清晰可辨
		h, s, l = rgbToHSL(defaultFluentAccent)
	}
	if dark {
		fillL := math.Max(0.64, math.Min(0.74, l+0.22))
		fillS := math.Min(0.95, s*1.02)
		fill = hslToRGB(h, fillS, fillL, 255)
		hover = hslToRGB(h, fillS, math.Min(0.78, fillL+0.03), 232)
		press = hslToRGB(h, fillS, math.Max(0.56, fillL-0.05), 205)
		text = hslToRGB(h, math.Min(0.98, fillS+0.04), math.Min(0.82, fillL+0.09), 255)
		return fill, hover, press, text
	}
	fillL := math.Max(0.34, math.Min(0.44, l-0.05))
	fillS := math.Min(0.95, s)
	fill = hslToRGB(h, fillS, fillL, 255)
	hover = hslToRGB(h, fillS, math.Min(0.49, fillL+0.04), 232)
	press = hslToRGB(h, fillS, math.Max(0.28, fillL-0.04), 208)
	text = hslToRGB(h, fillS, math.Max(0.28, fillL-0.04), 255)
	return fill, hover, press, text
}

func relativeLuminance(c rgba) float64 {
	return (0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)) / 255.0
}

func contrastTextColor(bg rgba) rgba {
	if relativeLuminance(bg) > 0.54 {
		return rgba{14, 18, 24, 255}
	}
	return rgba{255, 255, 255, 255}
}

func queryPersonalizeDWORD(name string, defaultVal uint32) uint32 {
	return winreg.GetDWORD(winreg.CurrentUser, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, name, defaultVal)
}

func isSystemDarkTheme() bool {
	return queryPersonalizeDWORD("AppsUseLightTheme", 1) == 0
}

func isSystemTransparencyEnabled() bool {
	return queryPersonalizeDWORD("EnableTransparency", 1) != 0
}

func getSystemAccentColor() rgba {
	// 1. 优先读取 HKCU\Software\Microsoft\Windows\DWM\AccentColor (0xAABBGGRR)
	if val := winreg.GetDWORD(winreg.CurrentUser, `Software\Microsoft\Windows\DWM`, `AccentColor`, 0); (val & 0x00FFFFFF) != 0 {
		return rgba{
			R: uint8(val & 0xFF),
			G: uint8((val >> 8) & 0xFF),
			B: uint8((val >> 16) & 0xFF),
			A: 255,
		}
	}

	// 2. 回退到 DwmGetColorizationColor (0xAARRGGBB)
	if procDwmGetColorizationColor.Find() == nil {
		var color uint32
		var opaqueBlend int32
		hr, _, _ := procDwmGetColorizationColor.Call(uintptr(unsafe.Pointer(&color)), uintptr(unsafe.Pointer(&opaqueBlend)))
		if hr == 0 && (color&0x00FFFFFF) != 0 {
			return rgba{
				R: uint8((color >> 16) & 0xFF),
				G: uint8((color >> 8) & 0xFF),
				B: uint8(color & 0xFF),
				A: 255,
			}
		}
	}
	return defaultFluentAccent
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

	switchCard        rect
	autoSceneRow      rect
	autoSceneLabel    rect
	autoSceneCfgLink  rect
	autoSceneControl  rect
	taskbarMonRow     rect
	taskbarMonLabel   rect
	taskbarMonHint    rect
	taskbarMonCfgLink rect
	taskbarMonControl rect
	reminderRow       rect
	reminderLabel     rect
	reminderCfgLink   rect
	usbRow            rect
	usbLabel          rect
	usbControl        rect
	flipRow           rect
	flipLabel         rect
	flipControl       rect
	autoRow           rect
	autoLabel         rect
	autoControl       rect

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

	sceneDynamicCard   rect
	sceneDynamicTitle  rect
	sceneDynamicSub    rect
	sceneDynamicToggle rect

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

	// 3 等分分段按钮（插拔电自动联动配置页整行宽度）
	const segPad = 4
	const segGap = 4
	const trackW = cw - 24                           // 264
	const pillW = (trackW - segPad*2 - segGap*2) / 3 // 82
	const segX0 = pad + 12 + segPad
	const segX1 = segX0 + pillW + segGap
	const segX2 = segX1 + pillW + segGap

	// 充电模式 / 性能模式卡片：图标独占左侧一列，标题与分段条与电量卡片内容列对齐
	const modeContentX = pad + 44                            // 12 内边距 + 24 图标 + 8 间隔
	const modeTrackW = cw - 44 - 12                          // 232
	const modePillW = (modeTrackW - segPad*2 - segGap*2) / 3 // 72
	const modeSegX0 = modeContentX + segPad
	const modeSegX1 = modeSegX0 + modePillW + segGap
	const modeSegX2 = modeSegX1 + modePillW + segGap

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
		chargeIcon:  mkRect(pad+12, 137, 24, 24),
		chargeTitle: mkRect(pad+44, 121, 120, 20),
		chargeState: mkRect(pad+cw-112, 121, 100, 20),
		chargeTrack: mkRect(modeContentX, 145, modeTrackW, 32),
		chargeCons:  mkRect(modeSegX0, 149, modePillW, 24),
		chargeNorm:  mkRect(modeSegX1, 149, modePillW, 24),
		chargeRapid: mkRect(modeSegX2, 149, modePillW, 24),

		perfCard:  mkRect(pad, 194, cw, 74),
		perfIcon:  mkRect(pad+12, 219, 24, 24),
		perfTitle: mkRect(pad+44, 203, 120, 20),
		perfState: mkRect(pad+cw-112, 203, 100, 20),
		perfTrack: mkRect(modeContentX, 227, modeTrackW, 32),
		perfQuiet: mkRect(modeSegX0, 231, modePillW, 24),
		perfBal:   mkRect(modeSegX1, 231, modePillW, 24),
		perfHigh:  mkRect(modeSegX2, 231, modePillW, 24),

		switchCard:        mkRect(pad, 276, cw, 230),
		autoSceneRow:      mkRect(pad, 277, cw-60, 38),
		autoSceneLabel:    mkRect(pad+12, 277, 128, 38),
		autoSceneCfgLink:  mkRect(pad+142, 277, cw-204, 38),
		autoSceneControl:  mkRect(pad+cw-52, 285, 40, 21),
		taskbarMonRow:     mkRect(pad, 315, cw-60, 38),
		taskbarMonLabel:   mkRect(pad+12, 315, 128, 38),
		taskbarMonHint:    mkRect(pad+92, 315, 94, 38),
		taskbarMonCfgLink: mkRect(pad+142, 315, cw-204, 38),
		taskbarMonControl: mkRect(pad+cw-52, 323, 40, 21),
		reminderRow:       mkRect(pad, 353, cw, 38),
		reminderLabel:     mkRect(pad+12, 353, cw-110, 38),
		reminderCfgLink:   mkRect(pad+cw-100, 353, 88, 38),
		usbRow:            mkRect(pad, 391, cw, 38),
		usbLabel:          mkRect(pad+12, 391, cw-80, 38),
		usbControl:        mkRect(pad+cw-52, 399, 40, 21),
		flipRow:           mkRect(pad, 429, cw, 38),
		flipLabel:         mkRect(pad+12, 429, cw-70, 38),
		flipControl:       mkRect(pad+cw-54, 437, 42, 21),
		autoRow:           mkRect(pad, 467, cw, 38),
		autoLabel:         mkRect(pad+12, 467, cw-80, 38),
		autoControl:       mkRect(pad+cw-52, 475, 40, 21),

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

		sceneACCard:      mkRect(pad, 48, cw, 148),
		sceneACTitle:     mkRect(pad+12, 55, 150, 20),
		sceneACBadge:     mkRect(pad+cw-56, 56, 44, 18),
		sceneACPerfLabel: mkRect(pad+12, 78, 100, 16),
		sceneACPerfTrack: mkRect(pad+12, 96, trackW, 32),
		sceneACPerfBtns:  mk4Pills(100),
		sceneACHZLabel:   mkRect(pad+12, 134, 120, 16),
		sceneACHZHint:    mkRect(pad+cw-124, 134, 112, 16),
		sceneACHZTrack:   mkRect(pad+12, 152, trackW, 32),
		sceneACHZBtns:    mk3Pills(156),

		sceneDCCard:      mkRect(pad, 206, cw, 148),
		sceneDCTitle:     mkRect(pad+12, 213, 150, 20),
		sceneDCBadge:     mkRect(pad+cw-56, 214, 44, 18),
		sceneDCPerfLabel: mkRect(pad+12, 236, 100, 16),
		sceneDCPerfTrack: mkRect(pad+12, 254, trackW, 32),
		sceneDCPerfBtns:  mk4Pills(258),
		sceneDCHZLabel:   mkRect(pad+12, 292, 120, 16),
		sceneDCHZHint:    mkRect(pad+cw-124, 292, 112, 16),
		sceneDCHZTrack:   mkRect(pad+12, 310, trackW, 32),
		sceneDCHZBtns:    mk3Pills(314),

		sceneDynamicCard:   mkRect(pad, 364, cw, 52),
		sceneDynamicTitle:  mkRect(pad+12, 371, cw-72, 18),
		sceneDynamicSub:    mkRect(pad+12, 391, cw-72, 16),
		sceneDynamicToggle: mkRect(pad+cw-52, 379, 40, 21),

		sceneApplyBtn: mkRect(pad, 426, cw, 38),
	}
}

type detailKV struct {
	label string
	value string
}

func buildBatteryDetailRows(h hw.BatteryHealthInfo) []detailKV {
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
	app               *trayApp
	hwnd              uintptr
	visible           bool
	view              flyoutView
	dpi               int
	theme             flyoutTheme
	acrylicActive     bool
	nativeBackdrop    bool
	wcaActive         bool
	dwmReady          bool
	dwmDark           bool
	dwmTransparency   bool
	layout            flyoutLayout
	hits              []hitRegion
	headerVersionRect rect
	hoverAction       flyoutAction
	pressedAction     flyoutAction
	trackingMouse     bool
	dragging          bool
	dragCursor        point
	dragWinX          int32
	dragWinY          int32
	reordering        bool
	reorderKind       sysmon.ItemKind
	reorderY          int32
	reorderGrabDY     int32
	busy              bool
	busyKind          flyoutAction
	lastHiddenAt      time.Time
	autoStartOn       bool
	iconCache         map[string]*image.NRGBA
	cursorArrow       uintptr
	cursorHand        uintptr
	cbMu              sync.Mutex
	pendingUICalls    []func()
	rem               reminderEditor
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

	// WS_POPUP | WS_THICKFRAME 保留 DWM 帧元数据以支持 Win11 原生亚克力与投影，
	// 实际非客户区边框通过 WM_NCCALCSIZE 归零并通过 WM_NCHITTEST 禁止缩放。
	hwnd, _, err := procCreateWindowExW.Call(
		uintptr(wsExTopmost|wsExToolWindow),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(winTitle)),
		uintptr(wsPopup|wsThickFrame),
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
		iconCache:   make(map[string]*image.NRGBA),
		cursorArrow: arrow,
		cursorHand:  hand,
	}
	fw.refreshThemeAndBackdrop()
	globalFlyout = fw
	return fw, nil
}

func (f *flyoutWindow) destroy() {
	if f == nil || f.hwnd == 0 {
		return
	}
	f.destroyReminderEdits()
	f.releaseReminderResources()
	procDestroyWindow.Call(f.hwnd)
	f.hwnd = 0
}

func (f *flyoutWindow) setWindowCompositionAccent(state uint32, gradientColor uint32) bool {
	if f.hwnd == 0 || procSetWindowCompositionAttribute.Find() != nil {
		return false
	}
	policy := accentPolicy{
		AccentState:   state,
		GradientColor: gradientColor,
	}
	data := windowCompositionAttribData{
		Attrib: wcaAccentPolicy,
		Data:   uintptr(unsafe.Pointer(&policy)),
		Size:   unsafe.Sizeof(policy),
	}
	ret, _, _ := procSetWindowCompositionAttribute.Call(f.hwnd, uintptr(unsafe.Pointer(&data)))
	return ret != 0
}

func (f *flyoutWindow) refreshThemeAndBackdrop() {
	dark := isSystemDarkTheme()
	accent := getSystemAccentColor()
	f.applyDWMStyle(dark)
	f.theme = buildFlyoutTheme(dark, f.acrylicActive, accent)
}

func (f *flyoutWindow) setCloak(cloaked bool) {
	if f.hwnd == 0 || procDwmSetWindowAttribute.Find() != nil {
		return
	}
	var v uint32
	if cloaked {
		v = 1
	}
	procDwmSetWindowAttribute.Call(f.hwnd, dwmwaCloak, uintptr(unsafe.Pointer(&v)), 4)
}

func (f *flyoutWindow) applyDWMStyle(dark bool) {
	if f.hwnd == 0 {
		return
	}
	transparencyOn := isSystemTransparencyEnabled()
	// 状态未变化时直接跳过，避免每次打开重复重置 DWM 材质管线导致闪烁
	if f.dwmReady && f.dwmDark == dark && f.dwmTransparency == transparencyOn {
		return
	}
	f.dwmReady = true
	f.dwmDark = dark
	f.dwmTransparency = transparencyOn
	f.acrylicActive = false
	f.nativeBackdrop = false

	hasDWM := procDwmSetWindowAttribute.Find() == nil
	if hasDWM {
		// 禁用 WS_THICKFRAME 默认弹出/关闭过渡动画，避免显示首帧时闪现不透明快照
		disableAnim := uint32(1)
		procDwmSetWindowAttribute.Call(f.hwnd, dwmwaTransitionsForceDisabled, uintptr(unsafe.Pointer(&disableAnim)), 4)

		corner := uint32(dwmwcpRound)
		procDwmSetWindowAttribute.Call(f.hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&corner)), 4)

		var darkVal uint32
		if dark {
			darkVal = 1
		}
		procDwmSetWindowAttribute.Call(f.hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&darkVal)), 4)
	}

	if transparencyOn {
		// 1. 优先尝试 Windows 11 22H2+ 官方系统级亚克力材质 (DWMSBT_TRANSIENTWINDOW)
		if hasDWM && procDwmExtendFrameIntoClientArea.Find() == nil {
			if f.wcaActive {
				f.setWindowCompositionAccent(accentDisabled, 0)
				f.wcaActive = false
			}
			margins := dwmMargins{Left: -1, Right: -1, Top: -1, Bottom: -1}
			hrExt, _, _ := procDwmExtendFrameIntoClientArea.Call(f.hwnd, uintptr(unsafe.Pointer(&margins)))
			backdrop := uint32(dwmsbtTransientWindow)
			hrBg, _, _ := procDwmSetWindowAttribute.Call(f.hwnd, dwmwaSystemBackdropType, uintptr(unsafe.Pointer(&backdrop)), 4)
			if hrExt == 0 && hrBg == 0 {
				f.acrylicActive = true
				f.nativeBackdrop = true
				procSetWindowPos.Call(f.hwnd, 0, 0, 0, 0, 0, uintptr(swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged))
				return
			}
		}

		// 2. Win11 21H2 / Win10 1803+ 回退到 SetWindowCompositionAttribute 亚克力
		var tint uint32 = 0xCCF3F3F3 // AABBGGRR 浅色毛玻璃
		if dark {
			tint = 0x80161210 // AABBGGRR 深炭色毛玻璃
		}
		if f.setWindowCompositionAccent(accentEnableAcrylicBlurBehind, tint) {
			f.wcaActive = true
			f.acrylicActive = true
			f.nativeBackdrop = false
			procSetWindowPos.Call(f.hwnd, 0, 0, 0, 0, 0, uintptr(swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged))
			return
		}
	}

	// 3. 系统关闭透明效果或不支持亚克力时，干净回退到 WinUI 3 不透明纯色背景
	if hasDWM {
		none := uint32(dwmsbtNone)
		procDwmSetWindowAttribute.Call(f.hwnd, dwmwaSystemBackdropType, uintptr(unsafe.Pointer(&none)), 4)
	}
	if procDwmExtendFrameIntoClientArea.Find() == nil {
		zero := dwmMargins{}
		procDwmExtendFrameIntoClientArea.Call(f.hwnd, uintptr(unsafe.Pointer(&zero)))
	}
	if f.wcaActive {
		f.setWindowCompositionAccent(accentDisabled, 0)
		f.wcaActive = false
	}
	procSetWindowPos.Call(f.hwnd, 0, 0, 0, 0, 0, uintptr(swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate|swpFrameChanged))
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

func (f *flyoutWindow) taskbarPlacementUnsupported() bool {
	if f == nil || f.app == nil || f.app.taskbarMon == nil {
		return false
	}
	return f.app.taskbarMon.TaskbarPlacementUnsupported()
}

func (f *flyoutWindow) show() {
	f.showView(flyoutViewMain)
}

func (f *flyoutWindow) showView(target flyoutView) {
	if f == nil || f.hwnd == 0 {
		return
	}
	if target == flyoutViewTaskbarMonitor && f.app != nil && f.app.taskbarMon != nil {
		f.app.taskbarMon.RefreshDisplays()
	} else if target == flyoutViewMain && f.app != nil && f.app.taskbarMon != nil {
		f.app.taskbarMon.SyncPlacement()
	}
	if f.visible {
		if f.view == flyoutViewReminder && target != flyoutViewReminder {
			f.destroyReminderEdits()
		}
		f.view = target
		f.hoverAction = actNone
		f.pressedAction = actNone
		f.rebuildHitRegions()
		procSetForegroundWindow.Call(f.hwnd)
		f.repaint()
		return
	}

	f.app.refreshState()
	f.app.checkPowerTransition()
	f.app.updateTrayIcon("", "", 0)
	f.autoStartOn = autostart.IsEnabled()
	f.refreshThemeAndBackdrop()

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	work, dpi := f.queryMonitorAndDPI(pt)
	f.dpi = dpi
	f.view = target
	f.layout = computeFlyoutLayout(dpi)
	f.rebuildHitRegions()
	f.hoverAction = actNone
	f.pressedAction = actNone

	x, y := computeFlyoutPosition(pt, work, f.layout.width, f.layout.height, dpi)
	f.visible = true

	// 先通过 DWMWA_CLOAK 隐身完成定位、前景激活（让亚克力进入激活态）和首帧绘制，
	// 再等 DWM 提交后一次性显形，彻底消除“先闪不透明/空帧再切亚克力”的问题。
	f.setCloak(true)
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
	if procDwmFlush.Find() == nil {
		procDwmFlush.Call()
	}
	f.setCloak(false)
}

func (f *flyoutWindow) hide() {
	if f == nil || !f.visible {
		return
	}
	f.visible = false
	f.hoverAction = actNone
	f.pressedAction = actNone
	f.trackingMouse = false
	if f.dragging || f.reordering {
		f.dragging = false
		f.reordering = false
		procReleaseCapture.Call()
	}
	f.lastHiddenAt = time.Now()
	f.destroyReminderEdits()
	procShowWindow.Call(f.hwnd, swHide)
}

func (f *flyoutWindow) repaint() {
	if f == nil || f.hwnd == 0 || !f.visible {
		return
	}
	f.rebuildHitRegions()
	procInvalidateRect.Call(f.hwnd, 0, 0)
	procUpdateWindow.Call(f.hwnd)
	// 头部版本号命中区在绘制时按实际文字宽度计算，绘制后再同步一次命中区域。
	f.rebuildHitRegions()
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
	if f.view == flyoutViewReminder {
		f.rebuildReminderHits()
		return
	}
	if f.view == flyoutViewTaskbarMonitor {
		f.rebuildTaskbarHits()
		return
	}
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
			{action: actToggleAutoDynamicHz, bounds: L.sceneDynamicCard, disabled: hzDisabled},
			{action: actApplyAutoSceneNow, bounds: L.sceneApplyBtn},
		}
		return
	}

	rapidDisabled := f.app.lastErr == nil && !f.app.state.RapidSupported
	usbDisabled := f.app.usbErr != nil || !f.app.usb.Supported
	flipDisabled := f.app.flipErr != nil && !errors.Is(f.app.flipErr, hw.ErrNeedAdminPrivilege)
	healthDisabled := f.app.healthErr != nil

	// 开关命中区域适当扩大，方便单手点击；点击左侧文字/配置区域则进入对应配置页
	sceneToggleHit := rect{
		Left:   L.autoSceneControl.Left - scaleDIP(6, f.dpi),
		Top:    L.autoSceneRow.Top,
		Right:  L.switchCard.Right,
		Bottom: L.autoSceneRow.Bottom,
	}
	taskbarToggleHit := rect{
		Left:   L.taskbarMonControl.Left - scaleDIP(6, f.dpi),
		Top:    L.taskbarMonRow.Top,
		Right:  L.switchCard.Right,
		Bottom: L.taskbarMonRow.Bottom,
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
		{action: actToggleTaskbarMon, bounds: taskbarToggleHit},
		{action: actTaskbarConfig, bounds: L.taskbarMonRow},
		{action: actReminderConfig, bounds: L.reminderRow},
		{action: actToggleUSB, bounds: L.usbRow, disabled: usbDisabled},
		{action: actToggleFlip, bounds: L.flipRow, disabled: flipDisabled},
		{action: actToggleAutoStart, bounds: L.autoRow},
	}
	if f.headerVersionRect.Right > f.headerVersionRect.Left && f.headerVersionRect.Bottom > f.headerVersionRect.Top {
		f.hits = append(f.hits, hitRegion{action: actVersionUpdate, bounds: f.headerVersionRect})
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
	if act >= actTaskbarConfig {
		f.handleTaskbarClick(act)
		return
	}
	if act >= actReminderConfig {
		f.handleReminderClick(act)
		return
	}

	switch act {
	case actExit:
		applog.Infof("tray", "exit requested from flyout button")
		f.hide()
		procDestroyWindow.Call(f.app.hwnd)
		return

	case actBack:
		f.leaveReminderView()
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
		if err := hw.SaveAutoSceneConfig(next); err != nil {
			f.app.updateTrayIcon("保存配置失败", err.Error(), niifError|niifNoSound)
			return
		}
		f.app.autoScene = next
		f.repaint()
		if next.Enabled && f.app.power.Percent >= 0 {
			f.runApplyAutoScene(f.app.power.PluggedIn)
		}
		return

	case actToggleAutoDynamicHz:
		next := f.app.autoScene
		next.AutoDynamicHz = !next.AutoDynamicHz
		if next.AutoDynamicHz {
			// 开启「动态刷新率」联动时自动将 AC/DC 刷新率设为「不变」，确保只开关动态刷新率而不修改基础刷新率
			next.ACHz = 0
			next.DCHz = 0
		}
		if err := hw.SaveAutoSceneConfig(next); err != nil {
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
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) { c.ACPerf = hw.PerfUnknown }, true)
		return
	case actACPerfQuiet:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) { c.ACPerf = hw.PerfQuiet }, true)
		return
	case actACPerfBalanced:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) { c.ACPerf = hw.PerfBalanced }, true)
		return
	case actACPerfHigh:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) { c.ACPerf = hw.PerfPerformance }, true)
		return
	case actACHZNone:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) { c.ACHz = 0 }, true)
		return
	case actACHZLow:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) {
			c.ACHz = f.app.disp.LowHz
			if c.DCHz > 0 {
				c.AutoDynamicHz = false
			}
		}, true)
		return
	case actACHZHigh:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) {
			c.ACHz = f.app.disp.HighHz
			if c.DCHz > 0 {
				c.AutoDynamicHz = false
			}
		}, true)
		return
	case actDCPerfNone:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) { c.DCPerf = hw.PerfUnknown }, false)
		return
	case actDCPerfQuiet:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) { c.DCPerf = hw.PerfQuiet }, false)
		return
	case actDCPerfBalanced:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) { c.DCPerf = hw.PerfBalanced }, false)
		return
	case actDCPerfHigh:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) { c.DCPerf = hw.PerfPerformance }, false)
		return
	case actDCHZNone:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) { c.DCHz = 0 }, false)
		return
	case actDCHZLow:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) {
			c.DCHz = f.app.disp.LowHz
			if c.ACHz > 0 {
				c.AutoDynamicHz = false
			}
		}, false)
		return
	case actDCHZHigh:
		f.updateAutoSceneConfig(func(c *hw.AutoSceneConfig) {
			c.DCHz = f.app.disp.HighHz
			if c.ACHz > 0 {
				c.AutoDynamicHz = false
			}
		}, false)
		return

	case actToggleFlip:
		if errors.Is(f.app.flipErr, hw.ErrNeedAdminPrivilege) {
			f.hide()
			if err := hw.LaunchElevatedFlipDialog(); err != nil {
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
			info, lastErr := hw.GetBatteryMode()
			perf, perfErr := hw.GetPerformanceMode()
			usb, usbErr := hw.GetUSBCharging()
			health, healthErr := hw.GetBatteryHealth()
			flip, flipErr := hw.GetFlipToBoot()
			disp, dispErr := hw.GetInternalDisplayRefresh()
			pwr := hw.GetSystemPowerInfo()
			autoOn := autostart.IsEnabled()
			f.postUI(func() {
				f.app.state = info
				f.app.lastErr = lastErr
				f.app.syncTaskbarChargeTarget()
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

	case actVersionUpdate:
		if f.app.updateRelease.URL != "" {
			f.app.openUpdateRelease()
			return
		}
		f.app.checkUpdateAsync(true)
		return

	case actChargeConservation:
		f.runChargeSwitch(hw.ModeConservation, actChargeConservation)
	case actChargeNormal:
		f.runChargeSwitch(hw.ModeNormal, actChargeNormal)
	case actChargeRapid:
		f.runChargeSwitch(hw.ModeRapid, actChargeRapid)

	case actPerfQuiet:
		f.runPerfSwitch(hw.PerfQuiet, actPerfQuiet)
	case actPerfBalanced:
		f.runPerfSwitch(hw.PerfBalanced, actPerfBalanced)
	case actPerfPerformance:
		f.runPerfSwitch(hw.PerfPerformance, actPerfPerformance)

	case actToggleUSB:
		if f.app.usbErr != nil || !f.app.usb.Supported {
			return
		}
		target := !f.app.usb.Enabled
		f.runAsync(actToggleUSB, func() error {
			next, err := hw.SetUSBCharging(target)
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
			next, err := hw.SetFlipToBoot(target)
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
		if err := autostart.SetEnabled(next); err != nil {
			f.app.updateTrayIcon("开机自启设置失败", err.Error(), niifError|niifNoSound)
		} else {
			f.autoStartOn = next
		}
		f.repaint()
	}
}

func (f *flyoutWindow) updateAutoSceneConfig(mutate func(*hw.AutoSceneConfig), editedAC bool) {
	next := f.app.autoScene
	mutate(&next)
	if err := hw.SaveAutoSceneConfig(next); err != nil {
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
		res := hw.ApplyAutoScene(cfg, pluggedIn)
		pwr := hw.GetSystemPowerInfo()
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

func (f *flyoutWindow) runChargeSwitch(target hw.ChargeMode, kind flyoutAction) {
	f.runAsync(kind, func() error {
		info, err := hw.SetBatteryMode(target)
		pwr := hw.GetSystemPowerInfo()
		f.postUI(func() {
			f.app.power = pwr
			if err != nil {
				f.app.lastErr = err
			} else {
				f.app.state = info
				f.app.lastErr = nil
				f.app.syncTaskbarChargeTarget()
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

func (f *flyoutWindow) runPerfSwitch(target hw.PerfMode, kind flyoutAction) {
	f.runAsync(kind, func() error {
		info, err := hw.SetPerformanceMode(target)
		pwr := hw.GetSystemPowerInfo()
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
		defer recoverAndLogPanic("flyout-async")
		err := work()
		if err != nil {
			applog.Warnf("flyout", "async action=%d failed: %v", kind, err)
		}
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

// canDragFrom 判定头部区域内、且不落在任何交互命中区上的位置可开始拖拽。
func (f *flyoutWindow) canDragFrom(x, y int32) bool {
	if x < 0 || y < 0 || x >= f.layout.width || y >= scaleDIP(flyoutDragHeaderDIP, f.dpi) {
		return false
	}
	return f.hitTest(x, y) == actNone
}

func (f *flyoutWindow) beginDrag() {
	var pt point
	if ret, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ret == 0 {
		return
	}
	var wr rect
	if ret, _, _ := procGetWindowRect.Call(f.hwnd, uintptr(unsafe.Pointer(&wr))); ret == 0 {
		return
	}
	f.dragging = true
	f.dragCursor = pt
	f.dragWinX = wr.Left
	f.dragWinY = wr.Top
	f.pressedAction = actNone
	f.hoverAction = actNone
	procSetCapture.Call(f.hwnd)
}

func (f *flyoutWindow) endDrag() {
	if !f.dragging {
		return
	}
	f.dragging = false
	procReleaseCapture.Call()
}

func (f *flyoutWindow) dragTarget(cursor point) (x, y int32) {
	return f.dragWinX + (cursor.X - f.dragCursor.X), f.dragWinY + (cursor.Y - f.dragCursor.Y)
}

// rescaleDragPosition 在拖拽跨屏导致 DPI 变化时，按比例缩放光标在窗口内的偏移并重新计算窗口位置，
// 避免窗口缩小后光标落到新窗口之外造成拖拽跳变。
func rescaleDragPosition(cur rect, cursor point, oldDPI, newDPI int) (x, y int32) {
	if oldDPI <= 0 || newDPI <= 0 {
		return cur.Left, cur.Top
	}
	ratio := float64(newDPI) / float64(oldDPI)
	offX := int32(math.Round(float64(cursor.X-cur.Left) * ratio))
	offY := int32(math.Round(float64(cursor.Y-cur.Top) * ratio))
	return cursor.X - offX, cursor.Y - offY
}

// applyDpiChange 响应 WM_DPICHANGED：更新布局并按新 DPI 的像素尺寸重设窗口大小，
// 否则跨屏后只重绘左上角，剩余区域会残留旧 DPI 的画面。
func (f *flyoutWindow) applyDpiChange(newDPI int, suggested rect, hasSuggested bool) {
	if f == nil || f.hwnd == 0 || newDPI < 96 || newDPI == f.dpi {
		return
	}
	oldDPI := f.dpi
	f.dpi = newDPI
	f.layout = computeFlyoutLayout(newDPI)
	f.applyReminderDPI()

	x, y := suggested.Left, suggested.Top
	var cur rect
	if ret, _, _ := procGetWindowRect.Call(f.hwnd, uintptr(unsafe.Pointer(&cur))); ret != 0 {
		if !hasSuggested {
			x, y = cur.Left, cur.Top
		}
		if f.dragging {
			var pt point
			if ret, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ret != 0 {
				x, y = rescaleDragPosition(cur, pt, oldDPI, newDPI)
				f.dragWinX, f.dragWinY = x, y
				f.dragCursor = pt
			}
		}
	}
	procSetWindowPos.Call(
		f.hwnd,
		0,
		uintptr(x),
		uintptr(y),
		uintptr(f.layout.width),
		uintptr(f.layout.height),
		uintptr(swpNoZOrder|swpNoActivate),
	)
	f.repaint()
}

func flyoutWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	// 无边框 DWM 帧处理必须在创建阶段即生效（早于 globalFlyout 赋值）
	switch message {
	case wmNcCalcSize:
		return 0
	case wmNcHitTest:
		return htClient
	case wmNcActivate:
		// 传 lParam = -1 给 DefWindowProcW：正常向 DWM 同步窗口激活态（确保亚克力激活），
		// 同时跳过传统非客户区边框重绘，避免激活瞬间闪烁。
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, ^uintptr(0))
		return ret
	}

	f := globalFlyout
	if f != nil && f.hwnd == hwnd {
		switch message {
		case wmFlyoutCallback:
			f.drainUI()
			return 0

		case wmSettingChange, wmDwmColorizationColorChanged:
			if f.app != nil && f.app.taskbarMon != nil {
				f.app.taskbarMon.SyncPlacement()
			}
			f.refreshThemeAndBackdrop()
			f.releaseReminderBrush()
			if f.visible {
				f.repaint()
			}
			return 0

		case wmActivate:
			if (wParam & 0xFFFF) == waInactive {
				f.hide()
			}
			return 0

		case wmKeyDown:
			if wParam == vkEscape {
				if f.view == flyoutViewReminder {
					f.leaveReminderView()
				} else if f.view != flyoutViewMain {
					f.view = flyoutViewMain
					f.hoverAction = actNone
					f.pressedAction = actNone
					f.repaint()
				} else {
					f.hide()
				}
				return 0
			}

		case wmCtlColorEdit:
			return f.handleCtlColorEdit(wParam)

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
			x := int32(int16(lParam & 0xFFFF))
			y := int32(int16((lParam >> 16) & 0xFFFF))
			if f.reordering {
				f.reorderY = y
				f.updateReorder(y)
				f.repaint()
				return 0
			}
			if f.dragging {
				var pt point
				if ret, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ret != 0 {
					nx, ny := f.dragTarget(pt)
					procSetWindowPos.Call(f.hwnd, 0, uintptr(nx), uintptr(ny), 0, 0, uintptr(swpNoSize|swpNoZOrder|swpNoActivate))
				}
				return 0
			}
			if !f.trackingMouse {
				tme := trackMouseEventStruct{
					CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
					DwFlags:   tmeLeave,
					HwndTrack: hwnd,
				}
				procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
				f.trackingMouse = true
			}
			hit := f.hitTest(x, y)
			if hit != f.hoverAction {
				f.hoverAction = hit
				f.repaint()
			}
			return 0

		case wmMouseLeave:
			f.trackingMouse = false
			if f.dragging || f.reordering {
				return 0
			}
			if f.hoverAction != actNone || f.pressedAction != actNone {
				f.hoverAction = actNone
				f.pressedAction = actNone
				f.repaint()
			}
			return 0

		case wmCaptureChanged:
			if f.dragging {
				f.dragging = false
			}
			if f.reordering {
				f.reordering = false
				f.repaint()
			}
			return 0

		case wmMouseWheel:
			if f.view == flyoutViewReminder {
				f.handleReminderWheel(wParam, lParam)
				return 0
			}

		case wmLButtonDown:
			x := int32(int16(lParam & 0xFFFF))
			y := int32(int16((lParam >> 16) & 0xFFFF))
			hit := f.hitTest(x, y)
			if hit == actNone {
				if kind, row, ok := f.taskbarItemRowAt(x, y); ok {
					f.beginReorder(kind, row, y)
					return 0
				}
			}
			if f.canDragFrom(x, y) {
				f.beginDrag()
				return 0
			}
			f.pressedAction = hit
			if f.pressedAction != actNone {
				f.repaint()
			}
			return 0

		case wmLButtonUp:
			if f.reordering {
				f.endReorder()
				return 0
			}
			if f.dragging {
				f.endDrag()
				return 0
			}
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
			var suggested rect
			hasSuggested := false
			if lParam != 0 && procCopyRect.Find() == nil {
				if ret, _, _ := procCopyRect.Call(uintptr(unsafe.Pointer(&suggested)), lParam); ret != 0 {
					hasSuggested = true
				}
			}
			f.applyDpiChange(newDPI, suggested, hasSuggested)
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

func packPremulBGRA(c rgba) uint32 {
	if c.A == 0 {
		return 0
	}
	if c.A == 255 {
		return (0xFF << 24) | (uint32(c.R) << 16) | (uint32(c.G) << 8) | uint32(c.B)
	}
	a := float64(c.A) / 255.0
	r := uint32(clamp255(float64(c.R) * a))
	g := uint32(clamp255(float64(c.G) * a))
	b := uint32(clamp255(float64(c.B) * a))
	return (uint32(c.A) << 24) | (r << 16) | (g << 8) | b
}

func (c *dibCanvas) clear(bg rgba) {
	p := packPremulBGRA(bg)
	for i := range c.pixels {
		c.pixels[i] = p
	}
}

// blendPixel 使用标准 Porter-Duff SrcOver 预乘 Alpha 混合写入像素，兼容 DWM 亚克力透明合成。
func (c *dibCanvas) blendPixel(x, y int, src rgba, cov float64) {
	if x < 0 || x >= c.w || y < 0 || y >= c.h || cov <= 0 {
		return
	}
	sa := (float64(src.A) / 255.0) * cov
	if sa <= 0.001 {
		return
	}
	idx := y*c.w + x
	if sa >= 0.999 {
		c.pixels[idx] = (0xFF << 24) | (uint32(src.R) << 16) | (uint32(src.G) << 8) | uint32(src.B)
		return
	}
	dst := c.pixels[idx]
	da := float64((dst>>24)&0xFF) / 255.0
	dr := float64((dst >> 16) & 0xFF)
	dg := float64((dst >> 8) & 0xFF)
	db := float64(dst & 0xFF)
	inv := 1.0 - sa

	outA := sa + da*inv
	outA8 := uint32(clamp255(outA * 255.0))
	if outA8 == 0 {
		c.pixels[idx] = 0
		return
	}
	r := uint32(clamp255(float64(src.R)*sa + dr*inv))
	g := uint32(clamp255(float64(src.G)*sa + dg*inv))
	b := uint32(clamp255(float64(src.B)*sa + db*inv))
	if r > outA8 {
		r = outA8
	}
	if g > outA8 {
		g = outA8
	}
	if b > outA8 {
		b = outA8
	}
	c.pixels[idx] = (outA8 << 24) | (r << 16) | (g << 8) | b
}

// fillRoundedRect 使用解析 SDF 平滑抗锯齿绘制圆角矩形及可选描边。
func (c *dibCanvas) fillRoundedRect(r rect, radius float64, fill rgba, border rgba, borderW float64) {
	c.fillElevatedRoundedRect(r, radius, fill, border, border, borderW)
}

// fillElevatedRoundedRect 绘制带 WinUI 3 顶部/底部渐变立体描边（ControlElevationBorder）的圆角矩形。
func (c *dibCanvas) fillElevatedRoundedRect(r rect, radius float64, fill, borderTop, borderBottom rgba, borderW float64) {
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
	hasBorder := borderW > 0 && (borderTop.A > 0 || borderBottom.A > 0)
	gradBorder := borderTop != borderBottom
	spanY := float64(r.Bottom - r.Top)
	if spanY < 1 {
		spanY = 1
	}

	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		bCol := borderTop
		if gradBorder {
			t := (py - float64(r.Top)) / spanY
			if t < 0 {
				t = 0
			} else if t > 1 {
				t = 1
			}
			bCol = rgba{
				R: uint8(clamp255(float64(borderTop.R)*(1-t) + float64(borderBottom.R)*t)),
				G: uint8(clamp255(float64(borderTop.G)*(1-t) + float64(borderBottom.G)*t)),
				B: uint8(clamp255(float64(borderTop.B)*(1-t) + float64(borderBottom.B)*t)),
				A: uint8(clamp255(float64(borderTop.A)*(1-t) + float64(borderBottom.A)*t)),
			}
		}
		for x := x0; x < x1; x++ {
			px := float64(x) + 0.5
			d := sdRoundedBox(px, py, cx, cy, hx, hy, radius)
			if d > 0.75 {
				continue
			}
			outerCov := smoothstep(0.5, -0.5, d)
			if hasBorder {
				innerCov := smoothstep(0.5, -0.5, d+borderW)
				if fill.A > 0 && innerCov > 0 {
					c.blendPixel(x, y, fill, innerCov)
				}
				borderCov := outerCov - innerCov
				if borderCov > 0 && bCol.A > 0 {
					c.blendPixel(x, y, bCol, borderCov)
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

// textSurface 使用离屏 32 位黑底白字 ClearType 字形缓冲区提取灰度覆盖率，
// 再以预乘 Alpha 合成到主 dibCanvas，彻底规避 GDI DrawTextW 在 DWM 亚克力窗口上清零 Alpha 的问题。
type textSurface struct {
	dc     uintptr
	bmp    uintptr
	oldBmp uintptr
	w, h   int
	pixels []uint32
}

func newTextSurface(refDC uintptr, w, h int) *textSurface {
	hBmp, cv := newDIBCanvas(w, h)
	if hBmp == 0 || cv == nil {
		return nil
	}
	dc, _, _ := procCreateCompatibleDC.Call(refDC)
	if dc == 0 {
		procDeleteObject.Call(hBmp)
		return nil
	}
	oldBmp, _, _ := procSelectObject.Call(dc, hBmp)
	procSetBkMode.Call(dc, transparentBkMode)
	procSetTextColor.Call(dc, 0x00FFFFFF)
	return &textSurface{
		dc:     dc,
		bmp:    hBmp,
		oldBmp: oldBmp,
		w:      w,
		h:      h,
		pixels: cv.pixels,
	}
}

func (ts *textSurface) close() {
	if ts == nil {
		return
	}
	if ts.dc != 0 {
		if ts.oldBmp != 0 {
			procSelectObject.Call(ts.dc, ts.oldBmp)
		}
		procDeleteDC.Call(ts.dc)
		ts.dc = 0
	}
	if ts.bmp != 0 {
		procDeleteObject.Call(ts.bmp)
		ts.bmp = 0
	}
}

func (ts *textSurface) measureWidth(font uintptr, text string) int32 {
	if ts == nil || ts.dc == 0 {
		return 0
	}
	return measureTextWidth(ts.dc, font, text)
}

func (ts *textSurface) drawTextLine(cv *dibCanvas, font uintptr, r rect, text string, col rgba, flags uint32) {
	if ts == nil || cv == nil || text == "" || col.A == 0 {
		return
	}
	x0 := int(r.Left) - 2
	y0 := int(r.Top) - 2
	x1 := int(r.Right) + 2
	y1 := int(r.Bottom) + 2
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > ts.w {
		x1 = ts.w
	}
	if y1 > ts.h {
		y1 = ts.h
	}
	if x0 >= x1 || y0 >= y1 {
		return
	}

	// 仅清空当前文字区域像素（全零黑底）
	for y := y0; y < y1; y++ {
		row := y * ts.w
		for x := x0; x < x1; x++ {
			ts.pixels[row+x] = 0
		}
	}

	oldFont, _, _ := procSelectObject.Call(ts.dc, font)
	p, _ := syscall.UTF16PtrFromString(text)
	rc := r
	procDrawTextW.Call(ts.dc, uintptr(unsafe.Pointer(p)), ^uintptr(0), uintptr(unsafe.Pointer(&rc)), uintptr(flags|dtSingleLine|dtVCenter|dtEndEllipsis|dtNoPrefix))
	procSelectObject.Call(ts.dc, oldFont)
	procGdiFlush.Call()

	// 深色文字（浅色模式）使用轻微感知伽马增强笔画清晰度，浅色文字保持原始灰度平滑度
	darkGlyph := relativeLuminance(col) < 0.45
	for y := y0; y < y1; y++ {
		row := y * ts.w
		for x := x0; x < x1; x++ {
			px := ts.pixels[row+x] & 0x00FFFFFF
			if px == 0 {
				continue
			}
			r8 := (px >> 16) & 0xFF
			g8 := (px >> 8) & 0xFF
			b8 := px & 0xFF
			cov := float64(r8+g8+b8) / (3.0 * 255.0)
			if darkGlyph && cov < 0.99 {
				cov = math.Pow(cov, 0.86)
			}
			cv.blendPixel(x, y, col, cov)
		}
	}
}

// drawToggle 按 WinUI 3 ToggleSwitch 规范绘制：关闭态空心描边 + 小圆点，开启态系统强调色填充 + 高对比圆点，并支持悬停/按压微反馈。
func (f *flyoutWindow) drawToggle(cv *dibCanvas, r rect, on bool, disabled bool, hovered bool, pressed bool) {
	th := f.theme
	h := float64(r.Bottom - r.Top)
	rad := h * 0.5
	px1 := math.Max(1.0, float64(f.dpi)/96.0)

	if on {
		trackCol := th.toggleOnBg
		if disabled {
			trackCol = th.trackBg
		} else if pressed {
			trackCol = th.toggleOnPressBg
		} else if hovered {
			trackCol = th.toggleOnHoverBg
		}
		cv.fillRoundedRect(r, rad, trackCol, rgba{}, 0)

		thumbR := h * 0.30
		if hovered && !disabled {
			thumbR = h * 0.33
		}
		thumbCol := th.toggleThumb
		if disabled {
			thumbCol = th.textMuted
		}
		cy := float64(r.Top+r.Bottom) * 0.5
		if pressed && !disabled {
			pillW := thumbR * 2.55
			right := float64(r.Right) - (h*0.5 - thumbR)
			pill := rect{
				Left:   int32(math.Round(right - pillW)),
				Top:    int32(math.Round(cy - thumbR)),
				Right:  int32(math.Round(right)),
				Bottom: int32(math.Round(cy + thumbR)),
			}
			cv.fillRoundedRect(pill, thumbR, thumbCol, rgba{}, 0)
		} else {
			cx := float64(r.Right) - h*0.5
			cv.fillCircle(cx, cy, thumbR, thumbCol)
		}
		return
	}

	// 关闭态：WinUI 3 标志性空心描边轨道
	trackCol := th.toggleOffBg
	borderCol := th.toggleOffBorder
	if disabled {
		trackCol = th.trackBg
		borderCol = th.divider
	} else if pressed {
		trackCol = th.pillPressedBg
	} else if hovered {
		trackCol = th.toggleOffHoverBg
	}
	cv.fillRoundedRect(r, rad, trackCol, borderCol, px1)

	thumbR := h * 0.27
	if hovered && !disabled {
		thumbR = h * 0.31
	}
	thumbCol := th.toggleOffThumb
	if disabled {
		thumbCol = th.textMuted
	}
	cy := float64(r.Top+r.Bottom) * 0.5
	if pressed && !disabled {
		pillW := thumbR * 2.55
		left := float64(r.Left) + (h*0.5 - thumbR)
		pill := rect{
			Left:   int32(math.Round(left)),
			Top:    int32(math.Round(cy - thumbR)),
			Right:  int32(math.Round(left + pillW)),
			Bottom: int32(math.Round(cy + thumbR)),
		}
		cv.fillRoundedRect(pill, thumbR, thumbCol, rgba{}, 0)
	} else {
		cx := float64(r.Left) + h*0.5
		cv.fillCircle(cx, cy, thumbR, thumbCol)
	}
}

func (f *flyoutWindow) actionFill(act flyoutAction, base, hover, press rgba) rgba {
	if f.pressedAction == act {
		return press
	}
	if f.hoverAction == act {
		return hover
	}
	return base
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

	ts := newTextSurface(hdc, w, h)
	if ts == nil {
		return
	}
	defer ts.close()

	s := func(dip int) float64 { return float64(scaleDIP(dip, f.dpi)) }
	px1 := math.Max(1.0, float64(f.dpi)/96.0)

	// 1. 窗口底层：亚克力模式保持全透明以透出 DWM 实时毛玻璃；非透明兜底则铺设 WinUI 3 纯色表面
	cv.clear(th.windowBg)
	if !f.nativeBackdrop {
		cv.fillRoundedRect(rect{0, 0, L.width, L.height}, s(8), rgba{}, th.windowBorder, px1)
	} else if th.windowInnerRim.A > 0 {
		cv.fillRoundedRect(rect{0, 0, L.width, L.height}, s(8), rgba{}, th.windowInnerRim, px1)
	}

	if f.view == flyoutViewBatteryDetail {
		f.paintBatteryDetail(cv, ts, px1)
		procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
		return
	}
	if f.view == flyoutViewAutoScene {
		f.paintAutoScene(cv, ts, px1)
		procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
		return
	}
	if f.view == flyoutViewReminder {
		f.paintReminders(cv, ts, px1)
		procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
		return
	}
	if f.view == flyoutViewTaskbarMonitor {
		f.paintTaskbarMonitor(cv, ts, px1)
		procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
		return
	}

	// 2. 顶部 Header（应用图标 + 标题 + 版本号 + WinUI 3 立体按钮）
	appIconSz := int(L.headerAppIcon.Right - L.headerAppIcon.Left)
	cv.blitNRGBA(int(L.headerAppIcon.Left), int(L.headerAppIcon.Top), f.cachedIcon("app", appIconSz, drawAppIcon))

	refBg := f.actionFill(actRefresh, th.btnBg, th.btnHoverBg, th.btnPressedBg)
	cv.fillElevatedRoundedRect(L.btnRefresh, s(5), refBg, th.btnBorderTop, th.btnBorderBottom, px1)

	exitBg := th.btnBg
	exitTextCol := th.textSecondary
	exitBTop, exitBBot := th.btnBorderTop, th.btnBorderBottom
	if f.pressedAction == actExit {
		exitBg = th.btnDangerBg
		exitTextCol = th.btnDangerText
		exitBTop, exitBBot = rgba{}, rgba{}
	} else if f.hoverAction == actExit {
		exitBg = th.btnDangerHoverBg
		exitTextCol = th.btnDangerText
		exitBTop, exitBBot = rgba{}, rgba{}
	}
	cv.fillElevatedRoundedRect(L.btnExit, s(5), exitBg, exitBTop, exitBBot, px1)

	// 3. 电池状态卡片（半透明 WinUI 3 SettingsCard 风格，整体可点击）
	batCardBg := th.cardBg
	if f.app.healthErr == nil {
		batCardBg = f.actionFill(actBatteryDetail, th.cardBg, th.cardHoverBg, th.cardPressedBg)
	}
	cv.fillElevatedRoundedRect(L.batteryCard, s(8), batCardBg, th.cardBorderTop, th.cardBorderBottom, px1)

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

	// 4. 充电模式卡片 + WinUI 3 分段选择条
	cv.fillElevatedRoundedRect(L.chargeCard, s(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)
	chargeIconSz := int(L.chargeIcon.Right - L.chargeIcon.Left)
	cv.blitNRGBA(int(L.chargeIcon.Left), int(L.chargeIcon.Top), f.cachedIcon(fmt.Sprintf("chg_%d", f.app.state.Mode), chargeIconSz, func(img *image.NRGBA) {
		drawChargeModeIcon(img, f.app.state.Mode)
	}))
	cv.fillRoundedRect(L.chargeTrack, s(6), th.trackBg, th.trackBorder, px1)

	chargeSegments := []struct {
		r        rect
		mode     hw.ChargeMode
		act      flyoutAction
		label    string
		accent   rgba
		disabled bool
	}{
		{L.chargeCons, hw.ModeConservation, actChargeConservation, "养护", th.modeGreenFill, false},
		{L.chargeNorm, hw.ModeNormal, actChargeNormal, "常规", th.accentFill, false},
		{L.chargeRapid, hw.ModeRapid, actChargeRapid, "快充", th.modeAmberFill, f.app.lastErr == nil && !f.app.state.RapidSupported},
	}
	for _, seg := range chargeSegments {
		active := f.app.lastErr == nil && f.app.state.Mode == seg.mode
		if active {
			fill := seg.accent
			if f.pressedAction == seg.act {
				fill.A = uint8(float64(fill.A) * 0.85)
			}
			cv.fillElevatedRoundedRect(seg.r, s(4), fill, rgba{255, 255, 255, 36}, rgba{0, 0, 0, 32}, px1)
		} else if !seg.disabled {
			if bg := f.actionFill(seg.act, rgba{}, th.pillHoverBg, th.pillPressedBg); bg.A > 0 {
				cv.fillRoundedRect(seg.r, s(4), bg, rgba{}, 0)
			}
		}
	}

	// 5. 性能模式卡片 + WinUI 3 分段选择条
	cv.fillElevatedRoundedRect(L.perfCard, s(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)
	perfIconSz := int(L.perfIcon.Right - L.perfIcon.Left)
	cv.blitNRGBA(int(L.perfIcon.Left), int(L.perfIcon.Top), f.cachedIcon(fmt.Sprintf("perf_%d", f.app.perf.Mode), perfIconSz, func(img *image.NRGBA) {
		drawPerfModeIcon(img, f.app.perf.Mode)
	}))
	cv.fillRoundedRect(L.perfTrack, s(6), th.trackBg, th.trackBorder, px1)

	perfSegments := []struct {
		r      rect
		mode   hw.PerfMode
		act    flyoutAction
		label  string
		accent rgba
	}{
		{L.perfQuiet, hw.PerfQuiet, actPerfQuiet, "节能", th.modeGreenFill},
		{L.perfBal, hw.PerfBalanced, actPerfBalanced, "智能", th.accentFill},
		{L.perfHigh, hw.PerfPerformance, actPerfPerformance, "性能", th.modeOrangeFill},
	}
	for _, seg := range perfSegments {
		active := f.app.perfErr == nil && f.app.perf.Mode == seg.mode
		if active {
			fill := seg.accent
			if f.pressedAction == seg.act {
				fill.A = uint8(float64(fill.A) * 0.85)
			}
			cv.fillElevatedRoundedRect(seg.r, s(4), fill, rgba{255, 255, 255, 36}, rgba{0, 0, 0, 32}, px1)
		} else if bg := f.actionFill(seg.act, rgba{}, th.pillHoverBg, th.pillPressedBg); bg.A > 0 {
			cv.fillRoundedRect(seg.r, s(4), bg, rgba{}, 0)
		}
	}

	// 6. 快捷开关卡片（WinUI 3 分组列表卡片）
	cv.fillElevatedRoundedRect(L.switchCard, s(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)
	if f.pressedAction == actAutoSceneConfig {
		cv.fillRoundedRect(rect{L.switchCard.Left + 2, L.autoSceneRow.Top + 2, L.switchCard.Right - 2, L.autoSceneRow.Bottom - 1}, s(5), th.cardPressedBg, rgba{}, 0)
	} else if f.hoverAction == actAutoSceneConfig || f.hoverAction == actToggleAutoScene {
		cv.fillRoundedRect(rect{L.switchCard.Left + 2, L.autoSceneRow.Top + 2, L.switchCard.Right - 2, L.autoSceneRow.Bottom - 1}, s(5), th.cardHoverBg, rgba{}, 0)
	}
	if f.pressedAction == actTaskbarConfig {
		cv.fillRoundedRect(rect{L.switchCard.Left + 2, L.taskbarMonRow.Top + 1, L.switchCard.Right - 2, L.taskbarMonRow.Bottom - 1}, s(5), th.cardPressedBg, rgba{}, 0)
	} else if f.hoverAction == actTaskbarConfig || f.hoverAction == actToggleTaskbarMon {
		cv.fillRoundedRect(rect{L.switchCard.Left + 2, L.taskbarMonRow.Top + 1, L.switchCard.Right - 2, L.taskbarMonRow.Bottom - 1}, s(5), th.cardHoverBg, rgba{}, 0)
	}
	if bg := f.actionFill(actToggleUSB, rgba{}, th.cardHoverBg, th.cardPressedBg); bg.A > 0 {
		cv.fillRoundedRect(rect{L.usbRow.Left + 2, L.usbRow.Top + 1, L.usbRow.Right - 2, L.usbRow.Bottom - 1}, s(5), bg, rgba{}, 0)
	}
	if bg := f.actionFill(actToggleFlip, rgba{}, th.cardHoverBg, th.cardPressedBg); bg.A > 0 {
		cv.fillRoundedRect(rect{L.flipRow.Left + 2, L.flipRow.Top + 1, L.flipRow.Right - 2, L.flipRow.Bottom - 1}, s(5), bg, rgba{}, 0)
	}
	if bg := f.actionFill(actToggleAutoStart, rgba{}, th.cardHoverBg, th.cardPressedBg); bg.A > 0 {
		cv.fillRoundedRect(rect{L.autoRow.Left + 2, L.autoRow.Top + 1, L.autoRow.Right - 2, L.autoRow.Bottom - 2}, s(5), bg, rgba{}, 0)
	}
	if bg := f.actionFill(actReminderConfig, rgba{}, th.cardHoverBg, th.cardPressedBg); bg.A > 0 {
		cv.fillRoundedRect(rect{L.reminderRow.Left + 2, L.reminderRow.Top + 1, L.reminderRow.Right - 2, L.reminderRow.Bottom - 1}, s(5), bg, rgba{}, 0)
	}
	cv.drawHLine(L.switchCard.Left+scaleDIP(12, f.dpi), L.switchCard.Right-scaleDIP(12, f.dpi), L.autoSceneRow.Bottom, th.divider)
	cv.drawHLine(L.switchCard.Left+scaleDIP(12, f.dpi), L.switchCard.Right-scaleDIP(12, f.dpi), L.taskbarMonRow.Bottom, th.divider)
	cv.drawHLine(L.switchCard.Left+scaleDIP(12, f.dpi), L.switchCard.Right-scaleDIP(12, f.dpi), L.reminderRow.Bottom, th.divider)
	cv.drawHLine(L.switchCard.Left+scaleDIP(12, f.dpi), L.switchCard.Right-scaleDIP(12, f.dpi), L.usbRow.Bottom, th.divider)
	cv.drawHLine(L.switchCard.Left+scaleDIP(12, f.dpi), L.switchCard.Right-scaleDIP(12, f.dpi), L.flipRow.Bottom, th.divider)

	f.drawToggle(cv, L.autoSceneControl, f.app.autoScene.Enabled, false, f.hoverAction == actToggleAutoScene, f.pressedAction == actToggleAutoScene)
	f.drawToggle(cv, L.taskbarMonControl, f.app.taskbarCfg.Enabled, false, f.hoverAction == actToggleTaskbarMon, f.pressedAction == actToggleTaskbarMon)

	usbSupported := f.app.usbErr == nil && f.app.usb.Supported
	if usbSupported {
		f.drawToggle(cv, L.usbControl, f.app.usb.Enabled, false, f.hoverAction == actToggleUSB, f.pressedAction == actToggleUSB)
	}

	flipNeedsAdmin := errors.Is(f.app.flipErr, hw.ErrNeedAdminPrivilege)
	if f.app.flipErr == nil {
		f.drawToggle(cv, rect{L.flipControl.Right - scaleDIP(40, f.dpi), L.flipControl.Top, L.flipControl.Right, L.flipControl.Bottom}, f.app.flip.Enabled, false, f.hoverAction == actToggleFlip, f.pressedAction == actToggleFlip)
	} else if flipNeedsAdmin {
		btnBg := f.actionFill(actToggleFlip, th.btnBg, th.btnHoverBg, th.btnPressedBg)
		cv.fillElevatedRoundedRect(L.flipControl, s(4), btnBg, th.btnBorderTop, th.btnBorderBottom, px1)
	}

	f.drawToggle(cv, L.autoControl, f.autoStartOn, false, f.hoverAction == actToggleAutoStart, f.pressedAction == actToggleAutoStart)

	// 7. 使用预乘 Alpha 灰度字形合成绘制全部文字（在 DWM 亚克力下零发黑、零镂空）
	fTitle := createUIFont(scaleDIP(14, f.dpi), fwSemiBold)
	fSection := createUIFont(scaleDIP(13, f.dpi), fwSemiBold)
	fBody := createUIFont(scaleDIP(12, f.dpi), fwNormal)
	fBodyBold := createUIFont(scaleDIP(12, f.dpi), fwSemiBold)
	fSmall := createUIFont(scaleDIP(11, f.dpi), fwNormal)
	fVer := createUIFont(scaleDIP(10, f.dpi), fwNormal)
	defer procDeleteObject.Call(fTitle)
	defer procDeleteObject.Call(fSection)
	defer procDeleteObject.Call(fBody)
	defer procDeleteObject.Call(fBodyBold)
	defer procDeleteObject.Call(fSmall)
	defer procDeleteObject.Call(fVer)

	// Header texts
	const appTitleText = "ThinkBook Tools"
	ts.drawTextLine(cv, fTitle, L.headerTitle, appTitleText, th.textPrimary, dtLeft)
	f.headerVersionRect = rect{}
	if appVersion != "" {
		titleW := ts.measureWidth(fTitle, appTitleText)
		verLeft := L.headerTitle.Left + titleW + scaleDIP(5, f.dpi)
		verRight := L.btnRefresh.Left - scaleDIP(4, f.dpi)
		if verRight > verLeft+scaleDIP(16, f.dpi) {
			verRect := rect{
				Left:   verLeft,
				Top:    L.headerTitle.Top + scaleDIP(2, f.dpi),
				Right:  verRight,
				Bottom: L.headerTitle.Bottom,
			}
			f.headerVersionRect = verRect
			verText := appVersion
			verCol := th.textMuted
			switch {
			case f.app.updateChecking:
				verText = "检查中"
				verCol = th.textSecondary
			case f.app.updateRelease.Tag != "":
				verText = "新版本"
				verCol = th.accentBlue
			}
			if f.hoverAction == actVersionUpdate && f.app.updateRelease.Tag != "" {
				verCol = th.textPrimary
			}
			ts.drawTextLine(cv, fVer, verRect, verText, verCol, dtLeft)
		}
	}
	refText := "刷新"
	if f.busy && f.busyKind == actRefresh {
		refText = "..."
	}
	ts.drawTextLine(cv, fSmall, L.btnRefresh, refText, th.textSecondary, dtCenter)
	ts.drawTextLine(cv, fSmall, L.btnExit, "退出", exitTextCol, dtCenter)

	// Battery card texts
	batTop := "电量 读取中"
	if f.app.power.Percent >= 0 {
		plug := "电池供电"
		if f.app.power.PluggedIn {
			plug = "已插电"
		}
		batTop = fmt.Sprintf("电量 %d%% · %s", f.app.power.Percent, plug)
	}
	ts.drawTextLine(cv, fSection, L.batteryLine1, batTop, th.textPrimary, dtLeft)
	if f.app.healthErr == nil {
		ts.drawTextLine(cv, fSmall, L.batteryDetail, "详情 ›", th.accentBlue, dtRight)
		ts.drawTextLine(cv, fSmall, L.batteryLine2, formatBatterySubline(f.app.health), th.textSecondary, dtLeft)
	} else {
		ts.drawTextLine(cv, fSmall, L.batteryLine2, "电池健康信息读取失败", th.textMuted, dtLeft)
	}

	// Charge mode texts
	ts.drawTextLine(cv, fSection, L.chargeTitle, "充电模式", th.textPrimary, dtLeft)
	chargeHint := ""
	chargeHintCol := th.textSecondary
	if f.busy && (f.busyKind == actChargeConservation || f.busyKind == actChargeNormal || f.busyKind == actChargeRapid) {
		chargeHint = "切换中..."
		chargeHintCol = th.accentBlue
	} else if f.app.lastErr != nil {
		chargeHint = "驱动未连接"
	}
	if chargeHint != "" {
		ts.drawTextLine(cv, fSmall, L.chargeState, chargeHint, chargeHintCol, dtRight)
	}
	for _, seg := range chargeSegments {
		active := f.app.lastErr == nil && f.app.state.Mode == seg.mode
		col := th.textSecondary
		font := fBody
		if active {
			col = contrastTextColor(seg.accent)
			font = fBodyBold
		} else if seg.disabled {
			col = th.textMuted
		}
		ts.drawTextLine(cv, font, seg.r, seg.label, col, dtCenter)
	}

	// Perf mode texts
	ts.drawTextLine(cv, fSection, L.perfTitle, "性能模式", th.textPrimary, dtLeft)
	perfHint := ""
	perfHintCol := th.textSecondary
	if f.busy && (f.busyKind == actPerfQuiet || f.busyKind == actPerfBalanced || f.busyKind == actPerfPerformance) {
		perfHint = "切换中..."
		perfHintCol = th.accentBlue
	} else if f.app.perfErr != nil {
		perfHint = "未知状态"
	}
	if perfHint != "" {
		ts.drawTextLine(cv, fSmall, L.perfState, perfHint, perfHintCol, dtRight)
	}
	for _, seg := range perfSegments {
		active := f.app.perfErr == nil && f.app.perf.Mode == seg.mode
		col := th.textSecondary
		font := fBody
		if active {
			col = contrastTextColor(seg.accent)
			font = fBodyBold
		}
		ts.drawTextLine(cv, font, seg.r, seg.label, col, dtCenter)
	}

	// Quick switches texts
	ts.drawTextLine(cv, fBody, L.autoSceneLabel, "插拔电联动", th.textPrimary, dtLeft)
	cfgLinkCol := th.accentBlue
	if f.hoverAction == actAutoSceneConfig {
		cfgLinkCol = th.textPrimary
	}
	ts.drawTextLine(cv, fSmall, L.autoSceneCfgLink, "配置 ›", cfgLinkCol, dtRight)

	ts.drawTextLine(cv, fBody, L.taskbarMonLabel, "任务栏监控", th.textPrimary, dtLeft)
	if f.taskbarPlacementUnsupported() {
		hintText := "仅支持上下"
		hintX := L.taskbarMonLabel.Left + ts.measureWidth(fBody, "任务栏监控") + ts.measureWidth(fSmall, " ")
		hintRect := rect{Left: hintX, Top: L.taskbarMonHint.Top, Right: hintX + ts.measureWidth(fSmall, hintText) + 2, Bottom: L.taskbarMonHint.Bottom}
		ts.drawTextLine(cv, fSmall, hintRect, hintText, th.statusWarn, dtLeft)
	}
	tbLinkCol := th.accentBlue
	if f.hoverAction == actTaskbarConfig {
		tbLinkCol = th.textPrimary
	}
	ts.drawTextLine(cv, fSmall, L.taskbarMonCfgLink, "配置 ›", tbLinkCol, dtRight)

	reminderLabel := "定时提醒"
	if n := len(f.app.listReminders()); n > 0 {
		reminderLabel = fmt.Sprintf("定时提醒 · %d 条", n)
	}
	ts.drawTextLine(cv, fBody, L.reminderLabel, reminderLabel, th.textPrimary, dtLeft)
	remLinkCol := th.accentBlue
	if f.hoverAction == actReminderConfig {
		remLinkCol = th.textPrimary
	}
	ts.drawTextLine(cv, fSmall, L.reminderCfgLink, "配置 ›", remLinkCol, dtRight)

	ts.drawTextLine(cv, fBody, L.usbLabel, "关机 USB 供电", th.textPrimary, dtLeft)
	if !usbSupported {
		usbNote := "不支持"
		if f.app.usbErr != nil {
			usbNote = "异常"
		}
		ts.drawTextLine(cv, fSmall, rect{L.usbControl.Left - scaleDIP(20, f.dpi), L.usbRow.Top, L.usbControl.Right, L.usbRow.Bottom}, usbNote, th.textMuted, dtRight)
	}

	flipTitle := "开盖开机"
	if flipNeedsAdmin {
		flipTitle = "开盖开机（需管理员权限）"
	}
	ts.drawTextLine(cv, fBody, L.flipLabel, flipTitle, th.textPrimary, dtLeft)
	if flipNeedsAdmin {
		ts.drawTextLine(cv, fSmall, L.flipControl, "切换", th.accentBlue, dtCenter)
	} else if f.app.flipErr != nil {
		ts.drawTextLine(cv, fSmall, rect{L.flipControl.Left - scaleDIP(20, f.dpi), L.flipRow.Top, L.flipControl.Right, L.flipRow.Bottom}, "不可用", th.textMuted, dtRight)
	}

	ts.drawTextLine(cv, fBody, L.autoLabel, "开机自启", th.textPrimary, dtLeft)

	// 8. 一次性 BitBlt 到窗口（保留 32 位预乘 Alpha 供 DWM 亚克力合成），零闪烁
	procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srcCopy)
}

func (f *flyoutWindow) paintBatteryDetail(cv *dibCanvas, ts *textSurface, px1 float64) {
	L := f.layout
	th := f.theme
	s := func(dip int) float64 { return float64(scaleDIP(dip, f.dpi)) }

	// 1. 顶部栏（返回 + 标题 + 刷新）
	backBg := f.actionFill(actBack, th.btnBg, th.btnHoverBg, th.btnPressedBg)
	cv.fillElevatedRoundedRect(L.detailBackBtn, s(5), backBg, th.btnBorderTop, th.btnBorderBottom, px1)

	refBg := f.actionFill(actRefresh, th.btnBg, th.btnHoverBg, th.btnPressedBg)
	cv.fillElevatedRoundedRect(L.detailRefreshBtn, s(5), refBg, th.btnBorderTop, th.btnBorderBottom, px1)

	// 2. 健康度总览卡片
	cv.fillElevatedRoundedRect(L.detailHeroCard, s(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)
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
			badgeBg = rgba{th.statusOk.R, th.statusOk.G, th.statusOk.B, 38}
			badgeTextCol = th.statusOk
		case f.app.health.HealthPercent >= 70:
			healthBucket = "warn"
			badgeText = "轻度衰减"
			badgeBg = rgba{th.statusWarn.R, th.statusWarn.G, th.statusWarn.B, 38}
			badgeTextCol = th.statusWarn
		default:
			healthBucket = "low"
			badgeText = "建议维护"
			badgeBg = rgba{th.statusErr.R, th.statusErr.G, th.statusErr.B, 40}
			badgeTextCol = th.statusErr
		}
	}
	cv.blitNRGBA(int(L.detailHeroIcon.Left), int(L.detailHeroIcon.Top), f.cachedIcon("detail_health_"+healthBucket, heroIconSz, func(img *image.NRGBA) {
		drawBatteryHealthIcon(img, f.app.health.HealthPercent, f.app.healthErr == nil)
	}))
	cv.fillRoundedRect(L.detailHeroBadge, s(4), badgeBg, rgba{}, 0)

	// 3. 详细参数键值卡片
	cv.fillElevatedRoundedRect(L.detailListCard, s(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)
	rows := buildBatteryDetailRows(f.app.health)
	listPad := scaleDIP(6, f.dpi)
	availH := (L.detailListCard.Bottom - L.detailListCard.Top) - listPad*2
	rowH := scaleDIP(31, f.dpi)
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

	ts.drawTextLine(cv, fSmall, L.detailBackBtn, "‹ 返回", th.textPrimary, dtCenter)
	ts.drawTextLine(cv, fTitle, L.detailTitle, "电池健康详情", th.textPrimary, dtLeft)
	refText := "刷新"
	if f.busy && f.busyKind == actRefresh {
		refText = "..."
	}
	ts.drawTextLine(cv, fSmall, L.detailRefreshBtn, refText, th.textSecondary, dtCenter)

	heroTitle := "电池健康"
	if f.app.healthErr == nil && f.app.health.HealthPercent > 0 {
		heroTitle = fmt.Sprintf("健康度 %.1f%%", f.app.health.HealthPercent)
	}
	ts.drawTextLine(cv, fHero, L.detailHeroTitle, heroTitle, th.textPrimary, dtLeft)
	ts.drawTextLine(cv, fSmall, L.detailHeroBadge, badgeText, badgeTextCol, dtCenter)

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
	ts.drawTextLine(cv, fSmall, L.detailHeroSub, subParts, th.textSecondary, dtLeft)

	if len(rows) == 0 {
		ts.drawTextLine(cv, fBody, L.detailListCard, "暂无电池详细参数", th.textMuted, dtCenter)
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
		ts.drawTextLine(cv, fSmall, rcLabel, row.label, th.textSecondary, dtLeft)
		ts.drawTextLine(cv, fBodyBold, rcVal, row.value, th.textPrimary, dtRight)
	}
}

func (f *flyoutWindow) paintAutoScene(cv *dibCanvas, ts *textSurface, px1 float64) {
	L := f.layout
	th := f.theme
	cfg := f.app.autoScene
	s := func(dip int) float64 { return float64(scaleDIP(dip, f.dpi)) }

	// 1. 顶部栏（返回 + 标题 + 总开关）
	backBg := f.actionFill(actBack, th.btnBg, th.btnHoverBg, th.btnPressedBg)
	cv.fillElevatedRoundedRect(L.detailBackBtn, s(5), backBg, th.btnBorderTop, th.btnBorderBottom, px1)
	f.drawToggle(cv, L.sceneToggleHeader, cfg.Enabled, false, f.hoverAction == actToggleAutoScene, f.pressedAction == actToggleAutoScene)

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
		curPerf    hw.PerfMode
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
			badgeColor: th.accentBlue,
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
			badgeColor: th.statusOk,
		},
	}

	perfModes := [4]hw.PerfMode{hw.PerfUnknown, hw.PerfQuiet, hw.PerfBalanced, hw.PerfPerformance}
	perfLabels := [4]string{"不变", "节能", "智能", "性能"}
	perfAccents := [4]rgba{
		th.pillNeutralFill,
		th.modeGreenFill,
		th.accentFill,
		th.modeOrangeFill,
	}
	hzVals := [3]uint32{0, f.app.disp.LowHz, f.app.disp.HighHz}
	hzLabels := [3]string{"不变", lowHzLabel, highHzLabel}
	hzAccents := [3]rgba{
		th.pillNeutralFill,
		th.accentFill,
		th.accentFill,
	}

	// 绘制卡片与分段按钮背景
	for _, sc := range cards {
		cv.fillElevatedRoundedRect(sc.card, s(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)
		if sc.isCurrent {
			cv.fillRoundedRect(sc.badgeRect, s(4), rgba{sc.badgeColor.R, sc.badgeColor.G, sc.badgeColor.B, 38}, rgba{}, 0)
		}
		cv.fillRoundedRect(sc.perfTrack, s(6), th.trackBg, th.trackBorder, px1)
		for i := 0; i < 4; i++ {
			if sc.curPerf == perfModes[i] {
				fill := perfAccents[i]
				if f.pressedAction == sc.perfActs[i] {
					fill.A = uint8(float64(fill.A) * 0.85)
				}
				cv.fillElevatedRoundedRect(sc.perfBtns[i], s(4), fill, rgba{255, 255, 255, 36}, rgba{0, 0, 0, 32}, px1)
			} else if bg := f.actionFill(sc.perfActs[i], rgba{}, th.pillHoverBg, th.pillPressedBg); bg.A > 0 {
				cv.fillRoundedRect(sc.perfBtns[i], s(4), bg, rgba{}, 0)
			}
		}
		cv.fillRoundedRect(sc.hzTrack, s(6), th.trackBg, th.trackBorder, px1)
		for i := 0; i < 3; i++ {
			active := hzSupported && sc.curHz == hzVals[i]
			if active {
				fill := hzAccents[i]
				if f.pressedAction == sc.hzActs[i] {
					fill.A = uint8(float64(fill.A) * 0.85)
				}
				cv.fillElevatedRoundedRect(sc.hzBtns[i], s(4), fill, rgba{255, 255, 255, 36}, rgba{0, 0, 0, 32}, px1)
			} else if hzSupported {
				if bg := f.actionFill(sc.hzActs[i], rgba{}, th.pillHoverBg, th.pillPressedBg); bg.A > 0 {
					cv.fillRoundedRect(sc.hzBtns[i], s(4), bg, rgba{}, 0)
				}
			}
		}
	}

	dynCardBg := th.cardBg
	if hzSupported {
		dynCardBg = f.actionFill(actToggleAutoDynamicHz, th.cardBg, th.cardHoverBg, th.cardPressedBg)
	}
	cv.fillElevatedRoundedRect(L.sceneDynamicCard, s(8), dynCardBg, th.cardBorderTop, th.cardBorderBottom, px1)
	f.drawToggle(cv, L.sceneDynamicToggle, cfg.AutoDynamicHz, !hzSupported, f.hoverAction == actToggleAutoDynamicHz, f.pressedAction == actToggleAutoDynamicHz)

	applyBg := f.actionFill(actApplyAutoSceneNow, th.btnBg, th.btnHoverBg, th.btnPressedBg)
	cv.fillElevatedRoundedRect(L.sceneApplyBtn, s(6), applyBg, th.btnBorderTop, th.btnBorderBottom, px1)

	// 绘制全部文字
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

	ts.drawTextLine(cv, fSmall, L.detailBackBtn, "‹ 返回", th.textPrimary, dtCenter)
	ts.drawTextLine(cv, fTitle, L.detailTitle, "插拔电自动联动", th.textPrimary, dtLeft)

	hzHintText := "不支持多刷新率"
	if hzSupported {
		hzHintText = f.app.disp.StatusHint()
	}

	for _, sc := range cards {
		ts.drawTextLine(cv, fSection, sc.titleRect, sc.title, th.textPrimary, dtLeft)
		if sc.isCurrent {
			ts.drawTextLine(cv, fSmall, sc.badgeRect, "当前", sc.badgeColor, dtCenter)
		}
		ts.drawTextLine(cv, fSmall, sc.perfLabel, "性能模式", th.textSecondary, dtLeft)
		for i := 0; i < 4; i++ {
			col := th.textSecondary
			font := fSmall
			if sc.curPerf == perfModes[i] {
				if i == 0 {
					col = th.textPrimary
					if !th.dark {
						col = rgba{255, 255, 255, 255}
					}
				} else {
					col = contrastTextColor(perfAccents[i])
				}
				font = fBodyBold
			}
			ts.drawTextLine(cv, font, sc.perfBtns[i], perfLabels[i], col, dtCenter)
		}
		ts.drawTextLine(cv, fSmall, sc.hzLabel, "内置屏刷新率", th.textSecondary, dtLeft)
		if sc.isCurrent || !hzSupported {
			ts.drawTextLine(cv, fSmall, sc.hzHint, hzHintText, th.textMuted, dtRight)
		}
		for i := 0; i < 3; i++ {
			col := th.textSecondary
			font := fSmall
			if !hzSupported {
				col = th.textMuted
			} else if sc.curHz == hzVals[i] {
				if i == 0 {
					col = th.textPrimary
					if !th.dark {
						col = rgba{255, 255, 255, 255}
					}
				} else {
					col = contrastTextColor(hzAccents[i])
				}
				font = fBodyBold
			}
			ts.drawTextLine(cv, font, sc.hzBtns[i], hzLabels[i], col, dtCenter)
		}
	}

	dynTitleCol := th.textPrimary
	if !hzSupported {
		dynTitleCol = th.textMuted
	}
	ts.drawTextLine(cv, fBody, L.sceneDynamicTitle, "动态刷新率（DRR）", dynTitleCol, dtLeft)
	ts.drawTextLine(cv, fSmall, L.sceneDynamicSub, "离电开启 · 插电关闭（不改刷新率）", th.textMuted, dtLeft)

	applyText := "按当前电源状态立即应用"
	applyCol := th.accentBlue
	if f.busy && f.busyKind == actApplyAutoSceneNow {
		applyText = "正在应用联动策略..."
		applyCol = th.textSecondary
	}
	ts.drawTextLine(cv, fBody, L.sceneApplyBtn, applyText, applyCol, dtCenter)
}

func formatBatterySubline(h hw.BatteryHealthInfo) string {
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
