//go:build windows

package app

import (
	"runtime"
	"testing"
	"unsafe"

	"thinkbook-tools/internal/hw"
)

func TestFlyoutWin32StructSizes(t *testing.T) {
	if got := unsafe.Sizeof(monitorInfo{}); got != 40 {
		t.Fatalf("sizeof(monitorInfo) = %d, want 40", got)
	}
	if got := unsafe.Sizeof(dwmMargins{}); got != 16 {
		t.Fatalf("sizeof(dwmMargins) = %d, want 16", got)
	}
	if got := unsafe.Sizeof(accentPolicy{}); got != 16 {
		t.Fatalf("sizeof(accentPolicy) = %d, want 16", got)
	}
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(trackMouseEventStruct{}); got != 24 {
			t.Fatalf("sizeof(trackMouseEventStruct) = %d, want 24 on amd64", got)
		}
		if got := unsafe.Sizeof(paintStruct{}); got != 72 {
			t.Fatalf("sizeof(paintStruct) = %d, want 72 on amd64", got)
		}
		if got := unsafe.Sizeof(windowCompositionAttribData{}); got != 24 {
			t.Fatalf("sizeof(windowCompositionAttribData) = %d, want 24 on amd64", got)
		}
	}
}

func TestRescaleDragPositionOnDpiChange(t *testing.T) {
	cur192 := rect{Left: 100, Top: 100, Right: 724, Bottom: 1136}
	cursor := point{X: 500, Y: 140}
	x, y := rescaleDragPosition(cur192, cursor, 192, 120)
	if x != 250 || y != 115 {
		t.Fatalf("192->120 rescale = (%d,%d), want (250,115)", x, y)
	}
	cur120 := rect{Left: x, Top: y, Right: x + 390, Bottom: y + 648}
	x, y = rescaleDragPosition(cur120, cursor, 120, 192)
	if x != 100 || y != 100 {
		t.Fatalf("120->192 rescale = (%d,%d), want (100,100)", x, y)
	}
}

func TestFlyoutLayoutAndHitTest(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		L := computeFlyoutLayout(dpi)
		if L.width <= 0 || L.height <= 0 {
			t.Fatalf("invalid layout size at dpi=%d: %dx%d", dpi, L.width, L.height)
		}
		s := func(dip int) int32 { return scaleDIP(dip, dpi) }
		for name, icon := range map[string]rect{"充电": L.chargeIcon, "性能": L.perfIcon} {
			if icon.Left != L.batteryIcon.Left || icon.Right-icon.Left != s(24) || icon.Bottom-icon.Top != s(24) {
				t.Fatalf("dpi=%d %s图标未与电量图标左侧对齐或尺寸不符: icon=%+v batteryIcon=%+v", dpi, name, icon, L.batteryIcon)
			}
		}
		if L.chargeIcon.Top < L.chargeCard.Top || L.chargeIcon.Bottom > L.chargeCard.Bottom || L.perfIcon.Top < L.perfCard.Top || L.perfIcon.Bottom > L.perfCard.Bottom {
			t.Fatalf("dpi=%d 充电/性能图标超出卡片范围", dpi)
		}
		for name, r := range map[string]rect{"充电标题": L.chargeTitle, "性能标题": L.perfTitle} {
			if r.Left != L.batteryLine1.Left {
				t.Fatalf("dpi=%d %s未与电量内容列对齐: %+v batteryLine1=%+v", dpi, name, r, L.batteryLine1)
			}
		}
		for name, track := range map[string]rect{"充电": L.chargeTrack, "性能": L.perfTrack} {
			if track.Left != L.batteryLine1.Left || track.Right != L.batteryCard.Right-s(12) {
				t.Fatalf("dpi=%d %s分段条未落在图标右侧内容列: %+v batteryLine1=%+v card=%+v", dpi, name, track, L.batteryLine1, L.batteryCard)
			}
		}
		if L.chargeCons.Left < L.chargeTrack.Left || L.chargeRapid.Right > L.chargeTrack.Right || L.perfQuiet.Left < L.perfTrack.Left || L.perfHigh.Right > L.perfTrack.Right {
			t.Fatalf("dpi=%d 分段按钮超出轨道范围", dpi)
		}
		app := &trayApp{
			state: hw.BatteryModeInfo{Mode: hw.ModeConservation, RapidSupported: true},
			perf:  hw.PerfModeInfo{Mode: hw.PerfBalanced},
			usb:   hw.USBChargingInfo{Supported: true, Enabled: true},
			health: hw.BatteryHealthInfo{
				HealthPercent: 100.0,
				CycleCount:    51,
				HasCycleCount: true,
				TempC:         26.7,
				HasTemp:       true,
			},
			flipErr: hw.ErrNeedAdminPrivilege,
			disp:    hw.DisplayRefreshInfo{DeviceName: `\\.\DISPLAY1`, IsInternal: true, CurrentHz: 60, LowHz: 60, HighHz: 120},
			power:   hw.SystemPowerInfo{Percent: 80, PluggedIn: true},
		}
		fw := &flyoutWindow{
			app:    app,
			dpi:    dpi,
			layout: L,
		}
		fw.rebuildHitRegions()

		checkCenter := func(r rect, want flyoutAction) {
			if r.Left < 0 || r.Top < 0 || r.Right > L.width || r.Bottom > L.height {
				t.Fatalf("dpi=%d rect %+v exceeds canvas %dx%d", dpi, r, L.width, L.height)
			}
			cx := (r.Left + r.Right) / 2
			cy := (r.Top + r.Bottom) / 2
			if got := fw.hitTest(cx, cy); got != want {
				t.Fatalf("dpi=%d hitTest(%d,%d) = %v, want %v", dpi, cx, cy, got, want)
			}
		}

		checkCenter(L.btnRefresh, actRefresh)
		checkCenter(L.btnExit, actExit)
		checkCenter(L.batteryCard, actBatteryDetail)
		checkCenter(L.chargeCons, actChargeConservation)
		checkCenter(L.chargeNorm, actChargeNormal)
		checkCenter(L.chargeRapid, actChargeRapid)
		checkCenter(L.perfQuiet, actPerfQuiet)
		checkCenter(L.perfBal, actPerfBalanced)
		checkCenter(L.perfHigh, actPerfPerformance)
		checkCenter(L.autoSceneRow, actAutoSceneConfig)
		checkCenter(L.autoSceneControl, actToggleAutoScene)
		checkCenter(L.taskbarMonRow, actTaskbarConfig)
		checkCenter(L.taskbarMonControl, actToggleTaskbarMon)
		checkCenter(L.reminderRow, actReminderConfig)
		checkCenter(L.usbRow, actToggleUSB)
		checkCenter(L.flipRow, actToggleFlip)
		checkCenter(L.autoRow, actToggleAutoStart)

		// 切换到电池详情视图验证返回与刷新按钮命中
		fw.view = flyoutViewBatteryDetail
		fw.rebuildHitRegions()
		checkCenter(L.detailBackBtn, actBack)
		checkCenter(L.detailRefreshBtn, actRefresh)

		// 切换到插拔电自动联动配置视图验证所有按钮命中
		fw.view = flyoutViewAutoScene
		fw.rebuildHitRegions()
		checkCenter(L.detailBackBtn, actBack)
		checkCenter(L.sceneToggleHeader, actToggleAutoScene)
		checkCenter(L.sceneACPerfBtns[0], actACPerfNone)
		checkCenter(L.sceneACPerfBtns[1], actACPerfQuiet)
		checkCenter(L.sceneACPerfBtns[2], actACPerfBalanced)
		checkCenter(L.sceneACPerfBtns[3], actACPerfHigh)
		checkCenter(L.sceneACHZBtns[0], actACHZNone)
		checkCenter(L.sceneACHZBtns[1], actACHZLow)
		checkCenter(L.sceneACHZBtns[2], actACHZHigh)
		checkCenter(L.sceneDCPerfBtns[0], actDCPerfNone)
		checkCenter(L.sceneDCPerfBtns[1], actDCPerfQuiet)
		checkCenter(L.sceneDCPerfBtns[2], actDCPerfBalanced)
		checkCenter(L.sceneDCPerfBtns[3], actDCPerfHigh)
		checkCenter(L.sceneDCHZBtns[0], actDCHZNone)
		checkCenter(L.sceneDCHZBtns[1], actDCHZLow)
		checkCenter(L.sceneDCHZBtns[2], actDCHZHigh)
		checkCenter(L.sceneDynamicCard, actToggleAutoDynamicHz)
		checkCenter(L.sceneDynamicToggle, actToggleAutoDynamicHz)
		checkCenter(L.sceneApplyBtn, actApplyAutoSceneNow)
	}
}

func TestBuildBatteryDetailRows(t *testing.T) {
	rows := buildBatteryDetailRows(hw.BatteryHealthInfo{
		DesignCapacityMWh:      99900,
		FullChargedCapacityMWh: 99900,
		CurrentCapacityMWh:     79910,
		VoltageMV:              16900,
		RateMW:                 0,
		HasRate:                true,
		Manufacturer:           "Sunwoda",
		Chemistry:              "LiP",
		Serial:                 "1222",
		ManufactureDate:        "2026-01-12",
		FirstUseDate:           "2026-03-06",
	})
	if len(rows) != 10 {
		t.Fatalf("expected 10 detail rows, got %d", len(rows))
	}
}

func TestFlyoutPositionClamping(t *testing.T) {
	// 200% 缩放屏幕 3072x1920（底部任务栏高度 96px）
	work := rect{Left: 0, Top: 0, Right: 3072, Bottom: 1824}
	L := computeFlyoutLayout(192)

	// 右下角托盘点击
	x, y := computeFlyoutPosition(point{X: 2980, Y: 1870}, work, L.width, L.height, 192)
	if x < work.Left || x+L.width > work.Right || y < work.Top || y+L.height > work.Bottom {
		t.Fatalf("bottom-right position (%d,%d) out of work area %+v", x, y, work)
	}

	// 顶部任务栏点击（上方空间不足，应自动弹到光标下方）
	topWork := rect{Left: 0, Top: 96, Right: 3072, Bottom: 1920}
	x2, y2 := computeFlyoutPosition(point{X: 2980, Y: 40}, topWork, L.width, L.height, 192)
	if x2 < topWork.Left || x2+L.width > topWork.Right || y2 < topWork.Top || y2+L.height > topWork.Bottom {
		t.Fatalf("top taskbar position (%d,%d) out of work area %+v", x2, y2, topWork)
	}

	// 左侧副屏负坐标
	leftWork := rect{Left: -1920, Top: 0, Right: 0, Bottom: 1040}
	L96 := computeFlyoutLayout(96)
	x3, y3 := computeFlyoutPosition(point{X: -40, Y: 1060}, leftWork, L96.width, L96.height, 96)
	if x3 < leftWork.Left || x3+L96.width > leftWork.Right || y3 < leftWork.Top || y3+L96.height > leftWork.Bottom {
		t.Fatalf("negative monitor position (%d,%d) out of work area %+v", x3, y3, leftWork)
	}
}

func TestFlyoutHeaderDragRegion(t *testing.T) {
	mid := func(r rect) (int32, int32) {
		return (r.Left + r.Right) / 2, (r.Top + r.Bottom) / 2
	}
	for _, dpi := range []int{96, 120, 144, 192} {
		fw := &flyoutWindow{app: &trayApp{}, dpi: dpi, layout: computeFlyoutLayout(dpi)}
		fw.rebuildHitRegions()
		L := fw.layout

		titleX, titleY := mid(L.headerTitle)
		if !fw.canDragFrom(titleX, titleY) {
			t.Fatalf("dpi=%d 主视图标题区应可拖拽", dpi)
		}
		for name, btn := range map[string]rect{"刷新": L.btnRefresh, "退出": L.btnExit, "电池卡片": L.batteryCard} {
			bx, by := mid(btn)
			if fw.canDragFrom(bx, by) {
				t.Fatalf("dpi=%d %s 不应触发拖拽", dpi, name)
			}
		}
		headerY := scaleDIP(flyoutDragHeaderDIP, dpi)
		if fw.canDragFrom(-1, titleY) || fw.canDragFrom(titleX, -1) || fw.canDragFrom(L.width, titleY) || fw.canDragFrom(titleX, headerY) {
			t.Fatalf("dpi=%d 越界坐标不应触发拖拽", dpi)
		}

		for _, view := range []flyoutView{flyoutViewBatteryDetail, flyoutViewAutoScene, flyoutViewReminder, flyoutViewTaskbarMonitor} {
			fw.view = view
			fw.rebuildHitRegions()
			dx, dy := mid(L.detailTitle)
			if !fw.canDragFrom(dx, dy) {
				t.Fatalf("dpi=%d view=%v 子页标题区应可拖拽", dpi, view)
			}
			bx, by := mid(L.detailBackBtn)
			if fw.canDragFrom(bx, by) {
				t.Fatalf("dpi=%d view=%v 返回按钮不应触发拖拽", dpi, view)
			}
		}
	}
}

func TestFlyoutDragTargetOffset(t *testing.T) {
	fw := &flyoutWindow{dragWinX: -1920, dragWinY: 100, dragCursor: point{X: -1800, Y: 150}}
	x, y := fw.dragTarget(point{X: -1750, Y: 180})
	if x != -1870 || y != 130 {
		t.Fatalf("dragTarget = (%d,%d), want (-1870,130)", x, y)
	}
}

func TestFlyoutWindowCreateAndRenderCanvas(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	enableDPIAwareness()
	app := &trayApp{
		state:  hw.BatteryModeInfo{Mode: hw.ModeConservation, RapidSupported: true},
		perf:   hw.PerfModeInfo{Mode: hw.PerfBalanced},
		usb:    hw.USBChargingInfo{Supported: true, Enabled: false},
		health: hw.BatteryHealthInfo{HealthPercent: 99.5, CycleCount: 42, HasCycleCount: true, TempC: 27.1, HasTemp: true},
		power:  hw.SystemPowerInfo{Percent: 80, PluggedIn: true},
	}

	fw, err := newFlyoutWindow(app)
	if err != nil {
		t.Fatalf("newFlyoutWindow failed: %v", err)
	}
	defer fw.destroy()
	t.Logf("flyout backdrop: acrylicActive=%v nativeBackdrop=%v dark=%v accent=%+v", fw.acrylicActive, fw.nativeBackdrop, fw.theme.dark, fw.theme.accentFill)

	L := computeFlyoutLayout(192)
	fw.dpi = 192
	fw.layout = L
	hBmp, cv := newDIBCanvas(int(L.width), int(L.height))
	if hBmp == 0 || cv == nil {
		t.Fatalf("newDIBCanvas(%d, %d) failed", L.width, L.height)
	}
	defer procDeleteObject.Call(hBmp)

	th := buildFlyoutTheme(true, true, defaultFluentAccent)
	cv.clear(th.windowBg)
	bgA := (cv.pixels[0] >> 24) & 0xFF
	if bgA == 0 || bgA == 255 {
		t.Fatalf("dark acrylic clear expected translucent tint alpha in (0,255), got %d (pixel=0x%08x)", bgA, cv.pixels[0])
	}
	cv.fillElevatedRoundedRect(L.batteryCard, 16, th.cardBg, th.cardBorderTop, th.cardBorderBottom, 2)
	cv.fillCircle(100, 100, 20, th.toggleOnBg)

	// 验证卡片内部像素满足预乘 Alpha 不变式且呈半透明
	cx := int((L.batteryCard.Left + L.batteryCard.Right) / 2)
	cy := int((L.batteryCard.Top + L.batteryCard.Bottom) / 2)
	p := cv.pixels[cy*cv.w+cx]
	pa := (p >> 24) & 0xFF
	pr := (p >> 16) & 0xFF
	pg := (p >> 8) & 0xFF
	pb := p & 0xFF
	if pa == 0 || pa == 255 {
		t.Fatalf("expected translucent card alpha in (0,255), got %d (pixel=0x%08x)", pa, p)
	}
	if pr > pa || pg > pa || pb > pa {
		t.Fatalf("premultiplied alpha invariant violated: a=%d r=%d g=%d b=%d", pa, pr, pg, pb)
	}

	// 验证离屏灰度文字合成在全透明画布上正确写入非零预乘 Alpha（规避 GDI Alpha 清零 bug）
	dc, _, _ := procCreateCompatibleDC.Call(0)
	if dc == 0 {
		t.Fatalf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(dc)

	ts := newTextSurface(dc, int(L.width), int(L.height))
	if ts == nil {
		t.Fatalf("newTextSurface failed")
	}
	defer ts.close()

	cv.clear(rgba{0, 0, 0, 0})
	font := createUIFont(scaleDIP(14, 192), fwSemiBold)
	defer procDeleteObject.Call(font)
	textRect := rect{Left: 20, Top: 20, Right: 260, Bottom: 80}
	ts.drawTextLine(cv, font, textRect, "ThinkBook Tools", rgba{255, 255, 255, 255}, dtLeft)

	nonZeroAlpha := 0
	for y := int(textRect.Top); y < int(textRect.Bottom); y++ {
		for x := int(textRect.Left); x < int(textRect.Right); x++ {
			px := cv.pixels[y*cv.w+x]
			a := (px >> 24) & 0xFF
			r := (px >> 16) & 0xFF
			g := (px >> 8) & 0xFF
			b := px & 0xFF
			if a > 0 {
				nonZeroAlpha++
			}
			if r > a || g > a || b > a {
				t.Fatalf("text pixel premul invariant violated at (%d,%d): a=%d r=%d g=%d b=%d", x, y, a, r, g, b)
			}
		}
	}
	if nonZeroAlpha < 50 {
		t.Fatalf("expected rendered text pixels with non-zero alpha, got %d", nonZeroAlpha)
	}

	// 验证全部三个视图可完整走通 paint 渲染管线且无越界/崩溃
	oldBmp, _, _ := procSelectObject.Call(dc, hBmp)
	defer procSelectObject.Call(dc, oldBmp)
	for _, view := range []flyoutView{flyoutViewMain, flyoutViewBatteryDetail, flyoutViewAutoScene} {
		fw.view = view
		fw.paint(dc)
	}
}

func TestWinUIAccentDerivationAndContrast(t *testing.T) {
	// 深色模式下默认 Fluent 蓝应提亮到浅蓝色且文字对比色为深色
	darkFill, _, _, darkText := deriveWinUIAccent(defaultFluentAccent, true)
	if relativeLuminance(darkFill) < 0.50 {
		t.Fatalf("expected bright dark-mode accent fill, got %+v (lum=%.2f)", darkFill, relativeLuminance(darkFill))
	}
	if contrastTextColor(darkFill).R > 30 {
		t.Fatalf("expected dark text on bright dark-mode accent, got %+v", contrastTextColor(darkFill))
	}
	if relativeLuminance(darkText) < relativeLuminance(darkFill) {
		t.Fatalf("expected dark accent text brighter than fill: text=%+v fill=%+v", darkText, darkFill)
	}

	// 浅色模式下应保持饱和深色且文字对比色为白色
	lightFill, _, _, _ := deriveWinUIAccent(defaultFluentAccent, false)
	if contrastTextColor(lightFill).R < 250 {
		t.Fatalf("expected white text on light-mode accent, got %+v", contrastTextColor(lightFill))
	}

	// 低饱和灰色系统强调色应回退到有辨识度的 Fluent 蓝
	grayFill, _, _, _ := deriveWinUIAccent(rgba{128, 128, 128, 255}, true)
	_, sat, _ := rgbToHSL(grayFill)
	if sat < 0.4 {
		t.Fatalf("expected low-saturation accent fallback to vibrant blue, got %+v (sat=%.2f)", grayFill, sat)
	}
}
