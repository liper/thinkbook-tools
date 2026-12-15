//go:build windows

package main

import (
	"testing"

	"thinkbook-tools/internal/sysmon"
)

func TestResolveTaskbarTargets(t *testing.T) {
	primary := taskbarDisplay{Hwnd: 100, IsPrimary: true, SecondaryIdx: -1, DPI: 192}
	sec0 := taskbarDisplay{Hwnd: 200, IsPrimary: false, SecondaryIdx: 0, DPI: 96}
	sec1 := taskbarDisplay{Hwnd: 300, IsPrimary: false, SecondaryIdx: 1, DPI: 120}

	// 关闭时返回空
	targets, fb := resolveTaskbarTargets(sysmon.Config{Enabled: false, DisplayMode: sysmon.DisplayPrimary}, []taskbarDisplay{primary, sec0})
	if len(targets) != 0 || fb {
		t.Fatalf("disabled should return empty, got %v fb=%v", targets, fb)
	}

	// 仅主屏
	targets, fb = resolveTaskbarTargets(sysmon.Config{Enabled: true, DisplayMode: sysmon.DisplayPrimary}, []taskbarDisplay{primary, sec0, sec1})
	if len(targets) != 1 || targets[0].Hwnd != primary.Hwnd || fb {
		t.Fatalf("primary mode got %+v fb=%v", targets, fb)
	}

	// 指定副屏（命中第 2 块副屏）
	targets, fb = resolveTaskbarTargets(sysmon.Config{Enabled: true, DisplayMode: sysmon.DisplaySecondary, SecondaryIndex: 1}, []taskbarDisplay{primary, sec0, sec1})
	if len(targets) != 1 || targets[0].Hwnd != sec1.Hwnd || fb {
		t.Fatalf("secondary mode hit got %+v fb=%v", targets, fb)
	}

	// 指定副屏但外接屏已断开 -> 临时回退到主显示器
	targets, fb = resolveTaskbarTargets(sysmon.Config{Enabled: true, DisplayMode: sysmon.DisplaySecondary, SecondaryIndex: 0}, []taskbarDisplay{primary})
	if len(targets) != 1 || targets[0].Hwnd != primary.Hwnd || !fb {
		t.Fatalf("disconnected secondary should fallback to primary, got %+v fb=%v", targets, fb)
	}

	// 指定副屏索引越界 -> 临时回退到主显示器
	targets, fb = resolveTaskbarTargets(sysmon.Config{Enabled: true, DisplayMode: sysmon.DisplaySecondary, SecondaryIndex: 2}, []taskbarDisplay{primary, sec0})
	if len(targets) != 1 || targets[0].Hwnd != primary.Hwnd || !fb {
		t.Fatalf("out-of-range secondary should fallback to primary, got %+v fb=%v", targets, fb)
	}

	// 全部屏幕
	targets, fb = resolveTaskbarTargets(sysmon.Config{Enabled: true, DisplayMode: sysmon.DisplayAll}, []taskbarDisplay{primary, sec0, sec1})
	if len(targets) != 3 || fb {
		t.Fatalf("all mode should return 3 displays, got %d fb=%v", len(targets), fb)
	}
}

func TestFlyoutTaskbarViewLayoutAndHits(t *testing.T) {
	for _, dpi := range []int{96, 144, 192} {
		L := computeFlyoutLayout(dpi)
		TL := computeTaskbarViewLayout(dpi)

		mgr := newTaskbarMonitorManager(0)
		mgr.displays = []taskbarDisplay{
			{Hwnd: 100, IsPrimary: true, SecondaryIdx: -1, MonRect: rect{0, 0, 3072, 1920}, DPI: 192},
			{Hwnd: 200, IsPrimary: false, SecondaryIdx: 0, MonRect: rect{3072, 0, 5632, 1440}, DPI: 96},
			{Hwnd: 300, IsPrimary: false, SecondaryIdx: 1, MonRect: rect{-1920, 0, 0, 1080}, DPI: 96},
		}
		app := &trayApp{
			taskbarCfg: sysmon.Config{Enabled: true, DisplayMode: sysmon.DisplaySecondary, SecondaryIndex: 0},
			taskbarMon: mgr,
		}
		fw := &flyoutWindow{
			app:    app,
			dpi:    dpi,
			layout: L,
			view:   flyoutViewTaskbarMonitor,
		}
		fw.rebuildHitRegions()

		check := func(r rect, want flyoutAction) {
			if r.Left < 0 || r.Top < 0 || r.Right > L.width || r.Bottom > L.height {
				t.Fatalf("dpi=%d rect %+v exceeds %dx%d", dpi, r, L.width, L.height)
			}
			cx := (r.Left + r.Right) / 2
			cy := (r.Top + r.Bottom) / 2
			if got := fw.hitTest(cx, cy); got != want {
				t.Fatalf("dpi=%d hitTest(%d,%d) = %v, want %v", dpi, cx, cy, got, want)
			}
		}

		check(L.detailBackBtn, actBack)
		check(L.sceneToggleHeader, actToggleTaskbarMon)
		check(TL.modeBtns[0], actTaskbarModePrimary)
		check(TL.modeBtns[1], actTaskbarModeSecondary)
		check(TL.modeBtns[2], actTaskbarModeAll)
		check(TL.secRefreshBtn, actTaskbarRefreshDisplays)
		check(TL.secRows[0], actTaskbarSecondaryBase)
		check(TL.secRows[1], actTaskbarSecondaryBase+1)
	}
}
