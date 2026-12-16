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
		TL := computeTaskbarViewLayout(dpi, fw.taskbarSecondaryRowCount())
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

func TestFlyoutTaskbarItemsCardAndReorderHits(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		L := computeFlyoutLayout(dpi)
		panelH := int32(scaleDIP(flyoutHeightDIP, dpi))

		// 不同副屏数量下卡片与行都应完整落在面板内且互不重叠
		for secCount := 0; secCount <= taskbarMaxSecondaryRows; secCount++ {
			TL := computeTaskbarViewLayout(dpi, secCount)
			if TL.secCard.Bottom > TL.itemsCard.Top || TL.itemsCard.Bottom > TL.infoCard.Top {
				t.Fatalf("dpi=%d sec=%d 卡片纵向重叠: sec.Bottom=%d items.Top=%d items.Bottom=%d info.Top=%d", dpi, secCount, TL.secCard.Bottom, TL.itemsCard.Top, TL.itemsCard.Bottom, TL.infoCard.Top)
			}
			if TL.infoCard.Bottom > panelH {
				t.Fatalf("dpi=%d sec=%d 快捷说明卡片超出面板: %d > %d", dpi, secCount, TL.infoCard.Bottom, panelH)
			}
			if got, want := TL.infoCard.Bottom-TL.infoCard.Top, scaleDIP(74, dpi); got < want-1 || got > want+1 {
				t.Fatalf("dpi=%d sec=%d 快捷说明卡片应保持默认高度: got=%d want=%d", dpi, secCount, got, want)
			}
			for i := 0; i < secCount; i++ {
				row := TL.secRows[i]
				if row.Top < TL.secCard.Top || row.Bottom > TL.secCard.Bottom {
					t.Fatalf("dpi=%d sec=%d 第 %d 个副屏行超出卡片: %+v card=%+v", dpi, secCount, i, row, TL.secCard)
				}
				if i > 0 && row.Top < TL.secRows[i-1].Bottom {
					t.Fatalf("dpi=%d sec=%d 副屏行重叠", dpi, secCount)
				}
			}
			if TL.infoRows[1].Bottom > TL.infoCard.Bottom || TL.infoRows[0].Top < TL.infoCard.Top {
				t.Fatalf("dpi=%d sec=%d 快捷说明行超出卡片: rows=%v card=%+v", dpi, secCount, TL.infoRows, TL.infoCard)
			}
			for i := 0; i < 3; i++ {
				row := TL.itemRows[i]
				if row.Top < TL.itemsCard.Top || row.Bottom > TL.itemsCard.Bottom {
					t.Fatalf("dpi=%d sec=%d 第 %d 个显示项目行超出卡片: %+v card=%+v", dpi, secCount, i, row, TL.itemsCard)
				}
				if i > 0 && row.Top < TL.itemRows[i-1].Bottom {
					t.Fatalf("dpi=%d sec=%d 显示项目行重叠", dpi, secCount)
				}
			}
			// 单个副屏时副显示器卡片应明显比 4 行时矮，为下方信息留出空间
			if secCount == 1 && TL.secCard.Bottom-TL.secCard.Top >= scaleDIP(188, dpi) {
				t.Fatalf("dpi=%d 单副屏时副显示器卡片未收缩: h=%d", dpi, TL.secCard.Bottom-TL.secCard.Top)
			}
		}

		TL := computeTaskbarViewLayout(dpi, 0)
		for i := 0; i < 3; i++ {
			row := TL.itemRows[i]
			tg := taskbarItemToggleRect(row, dpi)
			if tg.Left < row.Left || tg.Right > row.Right || tg.Top < row.Top || tg.Bottom > row.Bottom {
				t.Fatalf("dpi=%d 第 %d 行开关超出该行: toggle=%+v row=%+v", dpi, i, tg, row)
			}
		}

		app := &trayApp{taskbarCfg: sysmon.DefaultConfig(), taskbarMon: newTaskbarMonitorManager(0)}
		fw := &flyoutWindow{app: app, dpi: dpi, layout: L, view: flyoutViewTaskbarMonitor}
		fw.rebuildHitRegions()

		toggleCenter := func(i int) (int32, int32) {
			r := taskbarItemToggleRect(TL.itemRows[i], dpi)
			return (r.Left + r.Right) / 2, (r.Top + r.Bottom) / 2
		}
		tx0, ty0 := toggleCenter(0)
		tx1, ty1 := toggleCenter(1)
		tx2, ty2 := toggleCenter(2)
		if got := fw.hitTest(tx0, ty0); got != actTaskbarToggleNet {
			t.Fatalf("dpi=%d 第 0 行开关应命中网速, got %v", dpi, got)
		}
		if got := fw.hitTest(tx1, ty1); got != actTaskbarTogglePerf {
			t.Fatalf("dpi=%d 第 1 行开关应命中性能, got %v", dpi, got)
		}
		if got := fw.hitTest(tx2, ty2); got != actTaskbarToggleBattery {
			t.Fatalf("dpi=%d 第 2 行开关应命中电量, got %v", dpi, got)
		}

		rowX := TL.itemRows[0].Left + scaleDIP(40, dpi)
		rowY := (TL.itemRows[0].Top + TL.itemRows[0].Bottom) / 2
		if got := fw.hitTest(rowX, rowY); got != actNone {
			t.Fatalf("dpi=%d 行体不应有点击动作, got %v", dpi, got)
		}
		if kind, _, ok := fw.taskbarItemRowAt(rowX, rowY); !ok || kind != sysmon.ItemNetSpeed {
			t.Fatalf("dpi=%d 行体拖拽应映射到网速, got %v ok=%v", dpi, kind, ok)
		}

		// 顺序变更后，任务栏行的开关命中与拖拽映射同步交换
		app.taskbarCfg = app.taskbarCfg.MoveItemTo(sysmon.ItemPerf, 0)
		fw.rebuildHitRegions()
		if got := fw.hitTest(tx0, ty0); got != actTaskbarTogglePerf {
			t.Fatalf("dpi=%d 交换顺序后第 0 行开关应命中性能, got %v", dpi, got)
		}
		if kind, _, ok := fw.taskbarItemRowAt(rowX, rowY); !ok || kind != sysmon.ItemPerf {
			t.Fatalf("dpi=%d 交换顺序后行体拖拽应映射到性能, got %v ok=%v", dpi, kind, ok)
		}
		app.taskbarCfg = app.taskbarCfg.MoveItemTo(sysmon.ItemBattery, 0)
		fw.rebuildHitRegions()
		if got := fw.hitTest(tx0, ty0); got != actTaskbarToggleBattery {
			t.Fatalf("dpi=%d 电量拖到首位后第 0 行开关应命中电量, got %v", dpi, got)
		}
		if kind, _, ok := fw.taskbarItemRowAt(rowX, rowY); !ok || kind != sysmon.ItemBattery {
			t.Fatalf("dpi=%d 电量拖到首位后行体拖拽应映射到电量, got %v ok=%v", dpi, kind, ok)
		}
	}
}

func TestTaskbarPaneColumnsFollowConfig(t *testing.T) {
	cleanup := func(p *taskbarPane) {
		if p.font != 0 {
			procDeleteObject.Call(p.font)
			p.font = 0
		}
	}

	both := &taskbarPane{cfg: sysmon.DefaultConfig()}
	both.rebuildMetrics(96)
	defer cleanup(both)
	netOnly := &taskbarPane{cfg: sysmon.Config{ShowNet: true}}
	netOnly.rebuildMetrics(96)
	defer cleanup(netOnly)
	perfOnly := &taskbarPane{cfg: sysmon.Config{ShowPerf: true}}
	perfOnly.rebuildMetrics(96)
	defer cleanup(perfOnly)
	batteryOnly := &taskbarPane{cfg: sysmon.Config{ShowBattery: true}}
	batteryOnly.rebuildMetrics(96)
	defer cleanup(batteryOnly)
	threeCfg := sysmon.DefaultConfig()
	threeCfg.ShowBattery = true
	allThree := &taskbarPane{cfg: threeCfg}
	allThree.rebuildMetrics(96)
	defer cleanup(allThree)
	none := &taskbarPane{cfg: sysmon.Config{}}
	none.rebuildMetrics(96)
	defer cleanup(none)

	if netOnly.paneW <= 0 || perfOnly.paneW <= 0 || batteryOnly.paneW <= 0 || both.paneW <= 0 {
		t.Fatalf("有效配置的面板宽度应为正: both=%d net=%d perf=%d batt=%d", both.paneW, netOnly.paneW, perfOnly.paneW, batteryOnly.paneW)
	}
	if both.paneW <= netOnly.paneW || both.paneW <= perfOnly.paneW {
		t.Fatalf("双项目面板应宽于单项目: both=%d net=%d perf=%d", both.paneW, netOnly.paneW, perfOnly.paneW)
	}
	if got, want := netOnly.paneW+perfOnly.paneW-both.paneW, both.padX*2-both.colGap; got != want {
		t.Fatalf("列宽组合关系不符: got=%d want=%d", got, want)
	}
	if got, want := allThree.paneW, both.paneW+batteryOnly.paneW-2*both.padX+both.colGap; got != want {
		t.Fatalf("三项列宽组合关系不符: got=%d want=%d", got, want)
	}
	if none.paneW != 0 {
		t.Fatalf("三项都关闭时不应有可见宽度, got %d", none.paneW)
	}
}
