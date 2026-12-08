//go:build windows

package main

import (
	"runtime"
	"testing"
	"unsafe"
)

func TestFlyoutWin32StructSizes(t *testing.T) {
	if got := unsafe.Sizeof(monitorInfo{}); got != 40 {
		t.Fatalf("sizeof(monitorInfo) = %d, want 40", got)
	}
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(trackMouseEventStruct{}); got != 24 {
			t.Fatalf("sizeof(trackMouseEventStruct) = %d, want 24 on amd64", got)
		}
		if got := unsafe.Sizeof(paintStruct{}); got != 72 {
			t.Fatalf("sizeof(paintStruct) = %d, want 72 on amd64", got)
		}
	}
}

func TestFlyoutLayoutAndHitTest(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		L := computeFlyoutLayout(dpi)
		if L.width <= 0 || L.height <= 0 {
			t.Fatalf("invalid layout size at dpi=%d: %dx%d", dpi, L.width, L.height)
		}
		app := &trayApp{
			state: BatteryModeInfo{Mode: ModeConservation, RapidSupported: true},
			perf:  PerfModeInfo{Mode: PerfBalanced},
			usb:   USBChargingInfo{Supported: true, Enabled: true},
			health: BatteryHealthInfo{
				HealthPercent: 100.0,
				CycleCount:    51,
				HasCycleCount: true,
				TempC:         26.7,
				HasTemp:       true,
			},
			flipErr: ErrNeedAdminPrivilege,
			disp:    DisplayRefreshInfo{DeviceName: `\\.\DISPLAY1`, IsInternal: true, CurrentHz: 60, LowHz: 60, HighHz: 120},
			power:   SystemPowerInfo{Percent: 80, PluggedIn: true},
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
		checkCenter(L.sceneApplyBtn, actApplyAutoSceneNow)
	}
}

func TestBuildBatteryDetailRows(t *testing.T) {
	rows := buildBatteryDetailRows(BatteryHealthInfo{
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

func TestFlyoutWindowCreateAndRenderCanvas(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	enableDPIAwareness()
	app := &trayApp{
		state:  BatteryModeInfo{Mode: ModeConservation, RapidSupported: true},
		perf:   PerfModeInfo{Mode: PerfBalanced},
		usb:    USBChargingInfo{Supported: true, Enabled: false},
		health: BatteryHealthInfo{HealthPercent: 99.5, CycleCount: 42, HasCycleCount: true, TempC: 27.1, HasTemp: true},
		power:  SystemPowerInfo{Percent: 80, PluggedIn: true},
	}

	fw, err := newFlyoutWindow(app)
	if err != nil {
		t.Fatalf("newFlyoutWindow failed: %v", err)
	}
	defer fw.destroy()

	L := computeFlyoutLayout(192)
	hBmp, cv := newDIBCanvas(int(L.width), int(L.height))
	if hBmp == 0 || cv == nil {
		t.Fatalf("newDIBCanvas(%d, %d) failed", L.width, L.height)
	}
	defer procDeleteObject.Call(hBmp)

	th := getFlyoutTheme(false)
	cv.clear(th.windowBg)
	cv.fillRoundedRect(L.batteryCard, 16, th.cardBg, th.cardBorder, 2)
	cv.fillCircle(100, 100, 20, th.toggleOnBg)
}
