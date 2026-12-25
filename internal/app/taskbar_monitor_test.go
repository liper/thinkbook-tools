//go:build windows

package app

import (
	"testing"
	"time"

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

func TestBatteryDisplayHysteresisAndThrottle(t *testing.T) {
	d := batteryDisplayState{minutes: -1}
	base := time.Unix(1000, 0)
	at := func(sec int, mode sysmon.BatteryTimeMode, mins int) sysmon.Snapshot {
		return d.apply(sysmon.Snapshot{BatteryTimeMode: mode, BatteryTimeMinutes: mins}, base.Add(time.Duration(sec)*time.Second))
	}

	// 冷启动零值快照（Mode=None, Minutes=0）不得显示成 <1m
	if s := at(0, sysmon.BatteryTimeNone, 0); s.BatteryTimeMode != sysmon.BatteryTimeNone || s.BatteryTimeMinutes != -1 {
		t.Fatalf("零值快照应显示 --, got mode=%v minutes=%d", s.BatteryTimeMode, s.BatteryTimeMinutes)
	}

	// 首次有效估算立即显示
	if s := at(0, sysmon.BatteryTimeRemaining, 120); s.BatteryTimeMode != sysmon.BatteryTimeRemaining || s.BatteryTimeMinutes != 120 {
		t.Fatalf("首次估算应立即显示 120, got mode=%v minutes=%d", s.BatteryTimeMode, s.BatteryTimeMinutes)
	}
	// 相差 2 分钟但距上次刷新不足 10 秒：不更新
	if s := at(5, sysmon.BatteryTimeRemaining, 122); s.BatteryTimeMinutes != 120 {
		t.Fatalf("10 秒内不应刷新: got %d, want 120", s.BatteryTimeMinutes)
	}
	// 已过 10 秒但差值仅 1 分钟：不更新
	if s := at(10, sysmon.BatteryTimeRemaining, 121); s.BatteryTimeMinutes != 120 {
		t.Fatalf("差值不足 2 分钟不应刷新: got %d, want 120", s.BatteryTimeMinutes)
	}
	// 差值 ≥2 分钟且距上次刷新 ≥10 秒：更新
	if s := at(12, sysmon.BatteryTimeRemaining, 123); s.BatteryTimeMinutes != 123 {
		t.Fatalf("应更新到 123, got %d", s.BatteryTimeMinutes)
	}
	// 更新后 10 秒内即使差值很大也不更新
	if s := at(15, sysmon.BatteryTimeRemaining, 130); s.BatteryTimeMinutes != 123 {
		t.Fatalf("更新后 10 秒内不应再次刷新: got %d, want 123", s.BatteryTimeMinutes)
	}
	if s := at(22, sysmon.BatteryTimeRemaining, 130); s.BatteryTimeMinutes != 130 {
		t.Fatalf("满 10 秒且差值足够应更新到 130, got %d", s.BatteryTimeMinutes)
	}
	// 估算失效立即显示 --
	if s := at(25, sysmon.BatteryTimeRemaining, -1); s.BatteryTimeMinutes != -1 || s.BatteryTimeMode != sysmon.BatteryTimeRemaining {
		t.Fatalf("失效应立即显示 --, got mode=%v minutes=%d", s.BatteryTimeMode, s.BatteryTimeMinutes)
	}
	// 恢复有效后立即显示首个新值
	if s := at(26, sysmon.BatteryTimeRemaining, 60); s.BatteryTimeMinutes != 60 {
		t.Fatalf("恢复后应立即显示 60, got %d", s.BatteryTimeMinutes)
	}
	// 切换为充满模式：即使仍在 10 秒节流内且差值不足也立即切换
	if s := at(27, sysmon.BatteryTimeToFull, 45); s.BatteryTimeMode != sysmon.BatteryTimeToFull || s.BatteryTimeMinutes != 45 {
		t.Fatalf("模式切换应立即生效, got mode=%v minutes=%d", s.BatteryTimeMode, s.BatteryTimeMinutes)
	}
	if s := at(28, sysmon.BatteryTimeToFull, 43); s.BatteryTimeMinutes != 45 {
		t.Fatalf("充满模式 10 秒内不应刷新: got %d, want 45", s.BatteryTimeMinutes)
	}
	if s := at(38, sysmon.BatteryTimeToFull, 43); s.BatteryTimeMinutes != 43 {
		t.Fatalf("充满模式满 10 秒且差值足够应更新到 43, got %d", s.BatteryTimeMinutes)
	}

	d.reset()
	if s := at(0, sysmon.BatteryTimeRemaining, 90); s.BatteryTimeMinutes != 90 {
		t.Fatalf("reset 后首个估算应立即显示 90, got %d", s.BatteryTimeMinutes)
	}

	// 短时长区间（< 30 分钟）：1 分钟滞回 + 5 秒节流，临近耗尽/充满更新更灵敏
	d.reset()
	if s := at(0, sysmon.BatteryTimeRemaining, 20); s.BatteryTimeMinutes != 20 {
		t.Fatalf("短时长首帧应显示 20, got %d", s.BatteryTimeMinutes)
	}
	if s := at(3, sysmon.BatteryTimeRemaining, 19); s.BatteryTimeMinutes != 20 {
		t.Fatalf("短时长 5 秒内不应刷新: got %d, want 20", s.BatteryTimeMinutes)
	}
	if s := at(5, sysmon.BatteryTimeRemaining, 19); s.BatteryTimeMinutes != 19 {
		t.Fatalf("短时长满 5 秒且相差 1 分钟应刷新到 19, got %d", s.BatteryTimeMinutes)
	}
}

func TestBatteryPowerTextColor(t *testing.T) {
	white := rgba{255, 255, 255, 255}
	black := rgba{0, 0, 0, 255}
	cases := []struct {
		name   string
		rateMW int32
		has    bool
		normal rgba
		want   rgba
	}{
		{"深色任务栏充电显示绿色", 12000, true, white, rgba{74, 222, 128, 255}},
		{"浅色任务栏充电显示深绿", 12000, true, black, rgba{21, 128, 61, 255}},
		{"深色放电不足10W保持默认色", -9999, true, white, white},
		{"深色放电10W黄色", -10000, true, white, rgba{253, 224, 71, 255}},
		{"深色放电19.9W黄色", -19900, true, white, rgba{253, 224, 71, 255}},
		{"深色放电20W橙黄", -20000, true, white, rgba{245, 158, 11, 255}},
		{"深色放电30W橙红", -30000, true, white, rgba{247, 107, 71, 255}},
		{"深色放电39.9W橙红", -39900, true, white, rgba{247, 107, 71, 255}},
		{"深色放电40W软红", -40000, true, white, rgba{248, 113, 113, 255}},
		{"浅色放电10W深黄", -10000, true, black, rgba{161, 98, 7, 255}},
		{"浅色放电20W深橙黄", -20000, true, black, rgba{180, 83, 9, 255}},
		{"浅色放电30W深橙红", -30000, true, black, rgba{194, 65, 12, 255}},
		{"浅色放电40W深红", -40000, true, black, rgba{185, 28, 28, 255}},
		{"零功率保持默认字色", 0, true, white, white},
		{"无有效读数保持默认字色", 12000, false, white, white},
	}
	for _, tc := range cases {
		if got := batteryPowerTextColor(tc.rateMW, tc.has, tc.normal); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestBatteryRemainingTextColor(t *testing.T) {
	white := rgba{255, 255, 255, 255}
	black := rgba{0, 0, 0, 255}
	yellowDark := rgba{253, 224, 71, 255}
	orangeYellowDark := rgba{245, 158, 11, 255}
	orangeRedDark := rgba{247, 107, 71, 255}
	redDark := rgba{248, 113, 113, 255}
	cases := []struct {
		name    string
		mode    sysmon.BatteryTimeMode
		minutes int
		normal  rgba
		want    rgba
	}{
		{"剩余超过2h默认色", sysmon.BatteryTimeRemaining, 121, white, white},
		{"剩余2h黄色", sysmon.BatteryTimeRemaining, 120, white, yellowDark},
		{"剩余91m黄色", sysmon.BatteryTimeRemaining, 91, white, yellowDark},
		{"剩余90m橙黄", sysmon.BatteryTimeRemaining, 90, white, orangeYellowDark},
		{"剩余61m橙黄", sysmon.BatteryTimeRemaining, 61, white, orangeYellowDark},
		{"剩余60m橙红", sysmon.BatteryTimeRemaining, 60, white, orangeRedDark},
		{"剩余31m橙红", sysmon.BatteryTimeRemaining, 31, white, orangeRedDark},
		{"剩余30m软红", sysmon.BatteryTimeRemaining, 30, white, redDark},
		{"剩余0m软红", sysmon.BatteryTimeRemaining, 0, white, redDark},
		{"无有效估算保持默认色", sysmon.BatteryTimeRemaining, -1, white, white},
		{"充满模式不套用剩余时间配色", sysmon.BatteryTimeToFull, 20, white, white},
		{"无模式保持默认色", sysmon.BatteryTimeNone, 20, white, white},
		{"浅色剩余120m深黄", sysmon.BatteryTimeRemaining, 120, black, rgba{161, 98, 7, 255}},
		{"浅色剩余90m深橙黄", sysmon.BatteryTimeRemaining, 90, black, rgba{180, 83, 9, 255}},
		{"浅色剩余60m深橙红", sysmon.BatteryTimeRemaining, 60, black, rgba{194, 65, 12, 255}},
		{"浅色剩余30m深红", sysmon.BatteryTimeRemaining, 30, black, rgba{185, 28, 28, 255}},
	}
	for _, tc := range cases {
		if got := batteryRemainingTextColor(tc.mode, tc.minutes, tc.normal); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestMetricPercentTextColor(t *testing.T) {
	white := rgba{255, 255, 255, 255}
	black := rgba{0, 0, 0, 255}
	cases := []struct {
		name    string
		percent int
		normal  rgba
		want    rgba
	}{
		{"深色0默认色", 0, white, white},
		{"深色59默认色", 59, white, white},
		{"深色60琥珀色", 60, white, rgba{251, 191, 36, 255}},
		{"深色84琥珀色", 84, white, rgba{251, 191, 36, 255}},
		{"深色85红色", 85, white, rgba{248, 113, 113, 255}},
		{"深色100红色", 100, white, rgba{248, 113, 113, 255}},
		{"浅色59默认色", 59, black, black},
		{"浅色60深琥珀", 60, black, rgba{180, 83, 9, 255}},
		{"浅色85深红", 85, black, rgba{185, 28, 28, 255}},
	}
	for _, tc := range cases {
		if got := metricPercentTextColor(tc.percent, tc.normal); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestBatteryTimeDisplayText(t *testing.T) {
	cases := []struct {
		name      string
		snap      sysmon.Snapshot
		wantLabel string
		wantValue string
	}{
		{"放电显示剩余", sysmon.Snapshot{BatteryTimeMode: sysmon.BatteryTimeRemaining, BatteryTimeMinutes: 120}, "剩余", "2h00m"},
		{"充电显示充满", sysmon.Snapshot{BatteryTimeMode: sysmon.BatteryTimeToFull, BatteryTimeMinutes: 45}, "充满", "45m"},
		{"插电满电显示已充满", sysmon.Snapshot{BatteryPluggedIn: true, BatteryPercent: 100}, "状态", "已充满"},
		{"插电近满电显示已充满", sysmon.Snapshot{BatteryPluggedIn: true, BatteryPercent: 99}, "状态", "已充满"},
		{"插电养护停充显示已停充", sysmon.Snapshot{BatteryPluggedIn: true, BatteryPercent: 80}, "状态", "已停充"},
		{"插电但电量未知保持占位", sysmon.Snapshot{BatteryPluggedIn: true, BatteryPercent: -1}, "剩余", "--"},
		{"离电且无估算保持占位", sysmon.Snapshot{BatteryPluggedIn: false, BatteryPercent: 50}, "剩余", "--"},
		{"离电满电也不误报已充满", sysmon.Snapshot{BatteryPluggedIn: false, BatteryPercent: 100}, "剩余", "--"},
		{"充电估算未就绪", sysmon.Snapshot{BatteryTimeMode: sysmon.BatteryTimeToFull, BatteryTimeMinutes: -1}, "充满", "--"},
	}
	for _, tc := range cases {
		label, value := batteryTimeDisplay(tc.snap)
		if label != tc.wantLabel || value != tc.wantValue {
			t.Errorf("%s: got %q/%q, want %q/%q", tc.name, label, value, tc.wantLabel, tc.wantValue)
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

func TestTaskbarWindowVerticalDetection(t *testing.T) {
	if taskbarWindowVertical(rect{Left: 0, Top: 0, Right: 1920, Bottom: 48}) {
		t.Fatalf("底部任务栏不应判为垂直方向")
	}
	if taskbarWindowVertical(rect{Left: 0, Top: 0, Right: 1920, Bottom: 0}) {
		t.Fatalf("空矩形不应判为垂直方向")
	}
	if !taskbarWindowVertical(rect{Left: 0, Top: 0, Right: 60, Bottom: 1080}) {
		t.Fatalf("左侧任务栏应判为垂直方向")
	}
	if !taskbarWindowVertical(rect{Left: 1860, Top: 0, Right: 1920, Bottom: 1080}) {
		t.Fatalf("右侧任务栏应判为垂直方向")
	}
}

func TestResolveTaskbarTargetsSkipsVerticalTaskbar(t *testing.T) {
	primary := taskbarDisplay{Hwnd: 100, IsPrimary: true, SecondaryIdx: -1}
	primaryVertical := primary
	primaryVertical.IsVertical = true
	sec0 := taskbarDisplay{Hwnd: 200, SecondaryIdx: 0}
	secVertical := taskbarDisplay{Hwnd: 300, SecondaryIdx: 1, IsVertical: true}

	// 主屏任务栏在左/右侧时不挂载
	if targets, fb := resolveTaskbarTargets(sysmon.Config{Enabled: true, DisplayMode: sysmon.DisplayPrimary}, []taskbarDisplay{primaryVertical}); len(targets) != 0 || fb {
		t.Fatalf("主屏垂直任务栏应返回空目标, got %+v fb=%v", targets, fb)
	}
	// 指定副屏本身是垂直任务栏时不挂载，也不回退主屏
	if targets, fb := resolveTaskbarTargets(sysmon.Config{Enabled: true, DisplayMode: sysmon.DisplaySecondary, SecondaryIndex: 1}, []taskbarDisplay{primary, sec0, secVertical}); len(targets) != 0 || fb {
		t.Fatalf("垂直副屏任务栏应返回空目标, got %+v fb=%v", targets, fb)
	}
	// 指定副屏断开回退主屏，但主屏也是垂直任务栏时不挂载
	if targets, fb := resolveTaskbarTargets(sysmon.Config{Enabled: true, DisplayMode: sysmon.DisplaySecondary, SecondaryIndex: 2}, []taskbarDisplay{primaryVertical, sec0}); len(targets) != 0 || fb {
		t.Fatalf("回退目标为垂直任务栏时应返回空目标, got %+v fb=%v", targets, fb)
	}
	// 全部屏幕模式只保留顶部/底部任务栏
	targets, fb := resolveTaskbarTargets(sysmon.Config{Enabled: true, DisplayMode: sysmon.DisplayAll}, []taskbarDisplay{primary, secVertical})
	if len(targets) != 1 || targets[0].Hwnd != primary.Hwnd || fb {
		t.Fatalf("全部屏幕应跳过垂直任务栏, got %+v fb=%v", targets, fb)
	}
}

func TestTaskbarPlacementUnsupported(t *testing.T) {
	primary := taskbarDisplay{Hwnd: 100, IsPrimary: true, SecondaryIdx: -1}
	secHorizontal := taskbarDisplay{Hwnd: 200, SecondaryIdx: 0}
	secVertical := taskbarDisplay{Hwnd: 300, SecondaryIdx: 1, IsVertical: true}
	displays := []taskbarDisplay{primary, secHorizontal, secVertical}

	if taskbarPlacementUnsupported(sysmon.Config{DisplayMode: sysmon.DisplayPrimary}, displays) {
		t.Fatalf("横向主任务栏不应提示不支持")
	}
	if !taskbarPlacementUnsupported(sysmon.Config{DisplayMode: sysmon.DisplaySecondary, SecondaryIndex: 1}, displays) {
		t.Fatalf("选中的垂直副任务栏应提示不支持")
	}
	if taskbarPlacementUnsupported(sysmon.Config{DisplayMode: sysmon.DisplaySecondary, SecondaryIndex: 0}, displays) {
		t.Fatalf("选中的横向副任务栏不应提示不支持")
	}
	if !taskbarPlacementUnsupported(sysmon.Config{DisplayMode: sysmon.DisplayAll}, displays) {
		t.Fatalf("全部屏幕包含垂直任务栏时应提示不支持")
	}

	mgr := newTaskbarMonitorManager(0)
	mgr.cfg = sysmon.Config{Enabled: true, DisplayMode: sysmon.DisplaySecondary, SecondaryIndex: 1}
	mgr.displays = displays
	if !mgr.TaskbarPlacementUnsupported() {
		t.Fatalf("管理器应识别当前选中的副屏任务栏为垂直方向")
	}
	mgr.cfg.DisplayMode = sysmon.DisplayPrimary
	if mgr.TaskbarPlacementUnsupported() {
		t.Fatalf("管理器不应把横向主任务栏误判为不支持")
	}
}

func TestListTaskbarDisplaysNoCallbackExhaustion(t *testing.T) {
	// Go 在 Windows 上 syscall.NewCallback 硬上限为 2000 个且永不回收；
	// 连续调用 2500 次若未泄漏回调应稳定返回而不触发 "too many callback functions"。
	for i := 0; i < 2500; i++ {
		_ = listTaskbarDisplays()
	}
}

func TestTaskbarSamplerStartStopRace(t *testing.T) {
	mgr := newTaskbarMonitorManager(0)
	for i := 0; i < 5; i++ {
		mgr.startSampler()
		mgr.stopSampler()
	}
	mgr.Stop()
}

func TestTaskbarBatteryAutoDynamicWidth(t *testing.T) {
	// 验证动态列宽：开启自动展示后 0W 宽度等于不含电量的双列宽度，非 0W 等于三列宽度
	cfg3 := sysmon.DefaultConfig()
	cfg3.ShowBattery = true
	cfg3.BatteryAutoHide = true
	p := &taskbarPane{cfg: cfg3}
	p.rebuildMetrics(96)
	if p.font != 0 {
		defer procDeleteObject.Call(p.font)
	}
	wTwo := p.computeWidthForItems(cfg3.VisibleItemsForSnapshot(sysmon.Snapshot{HasBatteryRate: true, BatteryRateMW: 0}))
	wThree := p.computeWidthForItems(cfg3.VisibleItemsForSnapshot(sysmon.Snapshot{HasBatteryRate: true, BatteryRateMW: -9000}))
	if wTwo <= 0 || wThree <= wTwo {
		t.Fatalf("动态列宽异常: wTwo=%d wThree=%d", wTwo, wThree)
	}
}

func TestBatteryAutoVisibilityDebounce(t *testing.T) {
	var st batteryAutoVisibilityState
	base := time.Unix(5000, 0)
	eval := func(sec int, valid bool, hasRate bool, rateMW int32) bool {
		return st.evaluate(sysmon.Snapshot{Valid: valid, HasBatteryRate: hasRate, BatteryRateMW: rateMW}, base.Add(time.Duration(sec)*time.Second))
	}

	// 未就绪快照不锁定初始化
	if eval(0, false, false, 0) {
		t.Fatalf("未就绪快照不应显示")
	}
	// 首帧已处于明显放电：直接显示，不空等 2 秒
	if !eval(1, true, true, -8500) {
		t.Fatalf("首帧有效放电应立即显示")
	}

	// 降到 0W 或死区内（+0.3W），未满 5 秒保持显示
	if !eval(2, true, true, 0) {
		t.Fatalf("刚归零不应立即隐藏")
	}
	if !eval(6, true, true, 300) {
		t.Fatalf("归零/死区未满 5 秒不应隐藏")
	}
	// 持续满 5 秒（2 -> 7）后隐藏
	if eval(7, true, true, 0) {
		t.Fatalf("持续归零满 5 秒应隐藏")
	}

	// 隐藏状态下偶发 1 秒脉冲随后回落到 0W：被 2 秒显示防抖滤掉，不闪烁
	if eval(10, true, true, -2000) {
		t.Fatalf("非 0W 仅 0 秒不应立即显示")
	}
	if eval(11, true, true, -2000) {
		t.Fatalf("非 0W 仅 1 秒不应显示")
	}
	if eval(12, true, true, 0) {
		t.Fatalf("中途回落 0W 应取消显示计时")
	}

	// 持续非 0W 满 2 秒（13 -> 15）后显示
	if eval(13, true, true, 18000) {
		t.Fatalf("充电刚开始不应立即显示")
	}
	if !eval(15, true, true, 18000) {
		t.Fatalf("持续充电满 2 秒应展开显示")
	}

	// 显示状态下短暂 0W 抖动 3 秒又恢复充电：应取消隐藏计时，不闪烁
	if !eval(16, true, true, 0) || !eval(19, true, true, 0) {
		t.Fatalf("短暂 0W 3 秒内不应隐藏")
	}
	if !eval(20, true, true, 15000) {
		t.Fatalf("恢复充电应继续保持显示")
	}
	if !eval(22, true, true, 0) {
		t.Fatalf("新一次 0W 应重新计时 5 秒")
	}
}
