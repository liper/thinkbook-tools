//go:build windows

package sysmon

import (
	"math"
	"testing"
	"time"
	"unsafe"
)

func TestMibIfRow2LayoutAMD64(t *testing.T) {
	var row mibIfRow2
	if got := unsafe.Sizeof(row); got != 1352 {
		t.Fatalf("sizeof(mibIfRow2) = %d, want 1352", got)
	}
	if got := unsafe.Offsetof(row.InterfaceAndOperStatusFlags); got != 1152 {
		t.Fatalf("offsetof(InterfaceAndOperStatusFlags) = %d, want 1152", got)
	}
	if got := unsafe.Offsetof(row.OperStatus); got != 1156 {
		t.Fatalf("offsetof(OperStatus) = %d, want 1156", got)
	}
	if got := unsafe.Offsetof(row.InOctets); got != 1208 {
		t.Fatalf("offsetof(InOctets) = %d, want 1208", got)
	}
	if got := unsafe.Offsetof(row.OutOctets); got != 1280 {
		t.Fatalf("offsetof(OutOctets) = %d, want 1280", got)
	}
	var tbl mibIfTable2
	if got := unsafe.Offsetof(tbl.Table); got != 8 {
		t.Fatalf("offsetof(mibIfTable2.Table) = %d, want 8", got)
	}
	var pdhVal pdhFmtCounterValue
	if got := unsafe.Sizeof(pdhVal); got != 16 {
		t.Fatalf("sizeof(pdhFmtCounterValue) = %d, want 16", got)
	}
	if got := unsafe.Offsetof(pdhVal.DoubleValue); got != 8 {
		t.Fatalf("offsetof(pdhFmtCounterValue.DoubleValue) = %d, want 8", got)
	}
}

func TestFormatSpeed(t *testing.T) {
	tests := []struct {
		bps  float64
		want string
	}{
		{-10, "0B"},
		{math.NaN(), "0B"},
		{0, "0B"},
		{512, "512B"},
		{1023, "1023B"},
		{1024, "1K"},
		{1600, "2K"},
		{10 * 1024, "10K"},
		{12.4 * 1024, "12K"},
		{100 * 1024, "100K"},
		{512 * 1024, "512K"},
		{1000 * 1024, "1M"},
		{1024 * 1024, "1M"},
		{1.25 * 1024 * 1024, "1M"},
		{128.4 * 1024 * 1024, "128M"},
		{1.05 * 1024 * 1024 * 1024, "1G"},
		{1.6 * 1024 * 1024 * 1024, "2G"},
	}
	for _, tc := range tests {
		if got := FormatSpeed(tc.bps); got != tc.want {
			t.Errorf("FormatSpeed(%v) = %q, want %q", tc.bps, got, tc.want)
		}
	}
}

func TestFormatPercent(t *testing.T) {
	if got := FormatPercent(-5); got != "0%" {
		t.Errorf("FormatPercent(-5) = %q", got)
	}
	if got := FormatPercent(37); got != "37%" {
		t.Errorf("FormatPercent(37) = %q", got)
	}
	if got := FormatPercent(150); got != "100%" {
		t.Errorf("FormatPercent(150) = %q", got)
	}
}

func TestPDHCPUCounterUsesProcessorTime(t *testing.T) {
	if pdhCPUCounterEng != `\Processor(_Total)\% Processor Time` {
		t.Fatalf("CPU 主计数器应使用与任务管理器一致的 %% Processor Time，got %q", pdhCPUCounterEng)
	}
}

func TestComputeCPUPercent(t *testing.T) {
	if got := computeCPUPercent(100, 200, 100, 150, 250, 150); got != 50 {
		t.Fatalf("computeCPUPercent = %d, want 50", got)
	}
	// 回绕保护
	if got := computeCPUPercent(200, 300, 200, 100, 250, 150); got != 0 {
		t.Fatalf("wraparound should return 0, got %d", got)
	}
	// 全空闲
	if got := computeCPUPercent(100, 200, 100, 200, 300, 100); got != 0 {
		t.Fatalf("all idle should return 0, got %d", got)
	}
}

func TestUpdateNetSpeedAutoSelectAndSleepGuard(t *testing.T) {
	s := NewSampler()
	t0 := time.Unix(1000, 0)

	// 首次采样只建立基准
	up, down := s.updateNetSpeed(t0, []NetCounter{
		{LUID: 1, InOctets: 1000, OutOctets: 500, Hardware: true, Score: 7},
		{LUID: 2, InOctets: 100, OutOctets: 50, Hardware: true, Score: 7},
	})
	if up != 0 || down != 0 {
		t.Fatalf("first sample should be 0, got up=%v down=%v", up, down)
	}

	// 正常 0.5 秒后 LUID 1 产生流量
	t1 := t0.Add(500 * time.Millisecond)
	up, down = s.updateNetSpeed(t1, []NetCounter{
		{LUID: 1, InOctets: 6000, OutOctets: 1500, Hardware: true, Score: 7},
		{LUID: 2, InOctets: 100, OutOctets: 50, Hardware: true, Score: 7},
	})
	if math.Abs(down-10000) > 1 || math.Abs(up-2000) > 1 {
		t.Fatalf("normal delta got up=%v down=%v, want 2000/10000", up, down)
	}

	// 休眠 30 秒后应丢弃跳变返回 0
	t2 := t1.Add(30 * time.Second)
	up, down = s.updateNetSpeed(t2, []NetCounter{
		{LUID: 1, InOctets: 9999999, OutOctets: 9999999, Hardware: true, Score: 7},
		{LUID: 2, InOctets: 100, OutOctets: 50, Hardware: true, Score: 7},
	})
	if up != 0 || down != 0 {
		t.Fatalf("after long sleep should reset to 0, got up=%v down=%v", up, down)
	}

	// 网卡 1 连续空转 2 次且网卡 2 活跃，应自动切换到网卡 2
	t3 := t2.Add(500 * time.Millisecond)
	s.updateNetSpeed(t3, []NetCounter{
		{LUID: 1, InOctets: 9999999, OutOctets: 9999999, Hardware: true, Score: 7},
		{LUID: 2, InOctets: 2100, OutOctets: 550, Hardware: true, Score: 7},
	})
	t4 := t3.Add(500 * time.Millisecond)
	up, down = s.updateNetSpeed(t4, []NetCounter{
		{LUID: 1, InOctets: 9999999, OutOctets: 9999999, Hardware: true, Score: 7},
		{LUID: 2, InOctets: 7100, OutOctets: 1550, Hardware: true, Score: 7},
	})
	if s.activeLUID != 2 || math.Abs(down-10000) > 1 || math.Abs(up-2000) > 1 {
		t.Fatalf("should auto-switch to LUID 2, active=%d up=%v down=%v", s.activeLUID, up, down)
	}
}

func TestConfigNormalizeAndSummary(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Enabled {
		t.Fatalf("default config should be disabled")
	}
	if cfg.DisplayMode != DisplayPrimary {
		t.Fatalf("default display mode should be DisplayPrimary")
	}
	bad := Config{Enabled: true, DisplayMode: DisplayMode(99), SecondaryIndex: -3}.Normalize()
	if bad.DisplayMode != DisplayPrimary || bad.SecondaryIndex != 0 {
		t.Fatalf("Normalize failed: %+v", bad)
	}
	if got := (Config{Enabled: true, DisplayMode: DisplaySecondary, SecondaryIndex: 1}).SummaryText(); got != "副屏 2" {
		t.Fatalf("SummaryText = %q, want 副屏 2", got)
	}
}

func TestConfigItemsOrderAndVisibility(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.ShowNet || !cfg.ShowPerf {
		t.Fatalf("默认应开启网速和性能: %+v", cfg)
	}
	if cfg.ShowBattery {
		t.Fatalf("电量信息默认应关闭: %+v", cfg)
	}
	if cfg.Order != [3]ItemKind{ItemNetSpeed, ItemPerf, ItemBattery} {
		t.Fatalf("默认顺序应为 网速→性能→电量, got %v", cfg.Order)
	}
	items := cfg.VisibleItems()
	if len(items) != 2 || items[0] != ItemNetSpeed || items[1] != ItemPerf {
		t.Fatalf("默认可见项应为 网速→性能, got %v", items)
	}

	cfg.ShowBattery = true
	items = cfg.VisibleItems()
	if len(items) != 3 || items[0] != ItemNetSpeed || items[1] != ItemPerf || items[2] != ItemBattery {
		t.Fatalf("打开电量后应显示三项, got %v", items)
	}

	cfg = cfg.MoveItemTo(ItemBattery, 0)
	if cfg.Order != [3]ItemKind{ItemBattery, ItemNetSpeed, ItemPerf} {
		t.Fatalf("MoveItemTo(Battery, 0) order = %v", cfg.Order)
	}
	items = cfg.VisibleItems()
	if len(items) != 3 || items[0] != ItemBattery || items[1] != ItemNetSpeed || items[2] != ItemPerf {
		t.Fatalf("电量拖到最左后顺序应为 电量→网速→性能, got %v", items)
	}

	cfg = cfg.MoveItemTo(ItemNetSpeed, 2)
	if cfg.Order != [3]ItemKind{ItemBattery, ItemPerf, ItemNetSpeed} {
		t.Fatalf("MoveItemTo(Net, 2) order = %v", cfg.Order)
	}

	cfg.ShowPerf = false
	items = cfg.VisibleItems()
	if len(items) != 2 || items[0] != ItemBattery || items[1] != ItemNetSpeed {
		t.Fatalf("关闭性能后应显示 电量→网速, got %v", items)
	}

	cfg.ShowNet = false
	cfg.ShowBattery = false
	if len(cfg.VisibleItems()) != 0 {
		t.Fatalf("三项都关闭时不应显示任何项目")
	}

	// 目标位置越界时钳制到末位
	cfg = DefaultConfig().MoveItemTo(ItemNetSpeed, 9)
	if cfg.Order != [3]ItemKind{ItemPerf, ItemBattery, ItemNetSpeed} {
		t.Fatalf("MoveItemTo 越界应钳制到末位, got %v", cfg.Order)
	}
	bad := Config{ShowNet: true, ShowPerf: true, ShowBattery: true, Order: [3]ItemKind{ItemPerf, ItemPerf, ItemNetSpeed}}.Normalize()
	if bad.Order != defaultItemOrder() {
		t.Fatalf("非法顺序应恢复默认, got %v", bad.Order)
	}

	encoded := encodeItemOrder([3]ItemKind{ItemPerf, ItemBattery, ItemNetSpeed})
	decoded, ok := decodeItemOrder(encoded)
	if !ok || decoded != [3]ItemKind{ItemPerf, ItemBattery, ItemNetSpeed} {
		t.Fatalf("encode/decode order 损失: %v -> %v ok=%v", encoded, decoded, ok)
	}
	// 旧版两项目顺序值（无版本标记）应兼容并补上电量项
	if legacy, ok := decodeItemOrder(0x0001); !ok || legacy != [3]ItemKind{ItemPerf, ItemNetSpeed, ItemBattery} {
		t.Fatalf("旧版顺序解码失败: %v ok=%v", legacy, ok)
	}
	if legacy, ok := decodeItemOrder(0x0100); !ok || legacy != [3]ItemKind{ItemNetSpeed, ItemPerf, ItemBattery} {
		t.Fatalf("旧版默认顺序解码失败: %v ok=%v", legacy, ok)
	}
	if _, ok := decodeItemOrder(itemOrderVersionMark | 0x030201); ok {
		t.Fatalf("非法编码不应被接受")
	}
}

func TestFormatBatteryPowerAndRemainingTime(t *testing.T) {
	cases := []struct {
		rate int32
		has  bool
		want string
	}{
		{0, false, "--"},
		{0, true, "0.0W"},
		{12300, true, "+12.3W"},
		{-8450, true, "-8.4W"},
		{99900, true, "+99.9W"},
		{100000, true, "+100W"},
		{-120000, true, "-120W"},
	}
	for _, tc := range cases {
		if got := FormatBatteryPower(tc.rate, tc.has); got != tc.want {
			t.Errorf("FormatBatteryPower(%d,%v) = %q, want %q", tc.rate, tc.has, got, tc.want)
		}
	}
	timeCases := []struct {
		minutes int
		want    string
	}{
		{-1, "--"},
		{0, "<1m"},
		{45, "45m"},
		{60, "1h00m"},
		{205, "3h25m"},
		{6000, "99h+"},
	}
	for _, tc := range timeCases {
		if got := FormatBatteryRemainingTime(tc.minutes); got != tc.want {
			t.Errorf("FormatBatteryRemainingTime(%d) = %q, want %q", tc.minutes, got, tc.want)
		}
	}
}

func TestBatteryRateEMA(t *testing.T) {
	base := time.Unix(2000, 0)
	e := rateEMA{}

	// 第 1 帧仅记录冷启动，尚未就绪（跳过插拔电握手首帧毛刺）
	e.add(-10000, base)
	if _, ok := e.readyAverage(); ok {
		t.Fatalf("第 1 帧毛刺期不应立即就绪")
	}

	// 第 2 帧冷启动使用自适应步长 1/2 快速收敛
	e.add(-20000, base.Add(1*time.Second))
	avg, ok := e.readyAverage()
	if !ok || math.Abs(avg-(-15000)) > 0.01 {
		t.Fatalf("EMA 第 2 帧应快速收敛到 -15000, got %v ok=%v", avg, ok)
	}

	// 长期稳定后收敛到目标功率
	cur := base.Add(2 * time.Second)
	for i := 0; i < 300; i++ {
		e.add(-20000, cur)
		cur = cur.Add(1 * time.Second)
	}
	avg, ok = e.readyAverage()
	if !ok || math.Abs(avg-(-20000)) > 1 {
		t.Fatalf("EMA 长期应收敛到 -20000, got %v ok=%v", avg, ok)
	}

	// 休眠唤醒（间隔 > 10 秒）后应放弃历史均值并重新冷启动
	e.add(-6000, cur.Add(30*time.Second))
	if e.samples != 1 || math.Abs(e.valueMW-(-6000)) > 0.01 {
		t.Fatalf("休眠唤醒后应重置 EMA 到新样本 -6000, got samples=%d val=%v", e.samples, e.valueMW)
	}
	if _, ok := e.readyAverage(); ok {
		t.Fatalf("休眠重置后第 1 帧不应立即就绪")
	}

	// 连续无同方向样本超过 60 秒后应过期丢弃
	stale := rateEMA{}
	stale.add(5000, base)
	stale.add(5000, base.Add(1*time.Second))
	stale.expireIfStale(base.Add(60 * time.Second))
	if !stale.active {
		t.Fatalf("未满 60 秒不应过期")
	}
	stale.expireIfStale(base.Add(61 * time.Second))
	if stale.active {
		t.Fatalf("超过 60 秒未收到同方向样本应丢弃 EMA")
	}
}

func TestBatteryTimeModeClassification(t *testing.T) {
	// 插电满电/养护停充（rateMW == 0）绝不能误判为放电剩余模式
	if got := classifyBatteryTimeMode(batteryPowerOnLine, 0, true, true); got != BatteryTimeNone {
		t.Fatalf("插电 0W 停充应为 BatteryTimeNone, got %v", got)
	}
	if got := classifyBatteryTimeMode(0, 0, true, true); got != BatteryTimeNone {
		t.Fatalf("插电且 PowerState=0 的 0W 应为 BatteryTimeNone, got %v", got)
	}
	if got := classifyBatteryTimeMode(batteryPowerOnLine|batteryCharging, 15000, true, true); got != BatteryTimeToFull {
		t.Fatalf("正功率充电应为 BatteryTimeToFull, got %v", got)
	}
	if got := classifyBatteryTimeMode(batteryDischarging, -12000, true, false); got != BatteryTimeRemaining {
		t.Fatalf("负功率放电应为 BatteryTimeRemaining, got %v", got)
	}
	if got := classifyBatteryTimeMode(batteryDischarging, 0, true, false); got != BatteryTimeRemaining {
		t.Fatalf("离电标记放电且瞬时 0W 应维持 BatteryTimeRemaining, got %v", got)
	}
	if got := classifyBatteryTimeMode(0, -10000, false, false); got != BatteryTimeNone {
		t.Fatalf("无有效功率读数应为 BatteryTimeNone, got %v", got)
	}
}

func TestBatteryTimeModesWithEMA(t *testing.T) {
	base := time.Unix(3000, 0)

	// 1. 放电：只受负功率影响，且扣除临界保留电量（优先 DefaultAlert2，否则默认 5%）
	s := NewSampler()
	cur := base
	for i := 0; i < 30; i++ {
		s.observeBatterySample(cur, -10000, true)
		cur = cur.Add(1 * time.Second)
	}
	for i := 0; i < 30; i++ {
		s.observeBatterySample(cur, 20000, true) // 30 秒正功率不应污染也不应使放电 EMA 过期
		cur = cur.Add(1 * time.Second)
	}
	// 容量 55Wh，满充 100Wh，固件临界告警 5Wh -> 可用 50Wh / 10W = 300m
	mins, ok := s.batteryRemainMinutes(55000, 100000, 5000, true)
	if !ok || mins != 300 {
		t.Fatalf("batteryRemainMinutes(alert2) = %d ok=%v, want 300 true", mins, ok)
	}
	// 固件未提供 DefaultAlert2 时默认扣 5%（5Wh）-> 可用 50Wh / 10W = 300m
	mins, ok = s.batteryRemainMinutes(55000, 100000, 0, true)
	if !ok || mins != 300 {
		t.Fatalf("batteryRemainMinutes(default 5%%) = %d ok=%v, want 300 true", mins, ok)
	}
	// 电量已低于临界保留容量时返回 0 (<1m)
	mins, ok = s.batteryRemainMinutes(4000, 100000, 5000, true)
	if !ok || mins != 0 {
		t.Fatalf("低于临界电量应返回 0 分钟, got %d ok=%v", mins, ok)
	}
	// 休眠 20 秒唤醒后，旧放电 EMA 应被清空
	s.observeBatterySample(cur.Add(20*time.Second), 0, true)
	if _, ok := s.batteryRemainMinutes(55000, 100000, 5000, true); ok {
		t.Fatalf("休眠唤醒后旧放电 EMA 应清空")
	}

	// 2. 充电（常规 100% CC-CV 模型 vs 养护模式 80% 上限）
	charge := NewSampler()
	cur = base
	for i := 0; i < 30; i++ {
		charge.observeBatterySample(cur, 20000, true) // +20W
		cur = cur.Add(1 * time.Second)
	}
	// 常规 100%：满充 100Wh，当前 60Wh
	// CC 段 60->80Wh = 20Wh/20W = 60m；CV 段 80->100Wh = 20Wh/20W * 1.85 = 111m -> 总 171m
	mins100, ok := charge.batteryChargeToFullMinutes(60000, 100000, true, true)
	if !ok || mins100 != 171 {
		t.Fatalf("常规模式 CC-CV 充满估算 = %d ok=%v, want 171 true", mins100, ok)
	}
	// 检验 80% 拐点连续性（79.99% 与 80.00% 差值应 <= 1 分钟，无跳变）
	mLeft, okL := estimateChargeMinutesWithCCCV(79990, 100000, 100000, 20000)
	mRight, okR := estimateChargeMinutesWithCCCV(80000, 100000, 100000, 20000)
	if !okL || !okR || math.Abs(float64(mLeft-mRight)) > 1 {
		t.Fatalf("80%% CV 拐点应连续无跳变: left=%d right=%d", mLeft, mRight)
	}
	// 养护模式 80% 上限：满充 100Wh，当前 60Wh -> 只需充 20Wh 恒流 = 60m
	charge.SetChargeTargetPercent(80)
	mins80, ok := charge.batteryChargeToFullMinutes(60000, 100000, true, true)
	if !ok || mins80 != 60 {
		t.Fatalf("养护模式 80%% 上限估算 = %d ok=%v, want 60 true", mins80, ok)
	}
	// 养护模式下若已达 80% 仍继续充，自动回退 100% 避免误报 0m
	minsOver80, ok := charge.batteryChargeToFullMinutes(85000, 100000, true, true)
	if !ok || minsOver80 <= 0 {
		t.Fatalf("超过 80%% 仍在充电时应回退 100%% 目标, got %d ok=%v", minsOver80, ok)
	}

	// 3. 低于 500 mW（0.5W）的浮充/微弱漂移不应计入有效估算
	tiny := NewSampler()
	cur = base
	for i := 0; i < 15; i++ {
		tiny.observeBatterySample(cur, 300, true) // +0.3W 浮充
		cur = cur.Add(1 * time.Second)
	}
	if _, ok := tiny.batteryChargeToFullMinutes(90000, 100000, true, true); ok {
		t.Fatalf("低于 0.5W 浮充不应估算充满时间")
	}
	idle := NewSampler()
	cur = base
	for i := 0; i < 15; i++ {
		idle.observeBatterySample(cur, -300, true) // -0.3W 微漂移
		cur = cur.Add(1 * time.Second)
	}
	if _, ok := idle.batteryRemainMinutes(50000, 100000, 5000, true); ok {
		t.Fatalf("低于 0.5W 微漂移不应估算剩余时长")
	}
}

func TestLiveWindowsSampling(t *testing.T) {
	s := NewSampler()
	defer s.Close()
	first := s.Sample()
	if !first.Valid {
		t.Fatalf("first sample should be valid")
	}
	if first.MemPercent <= 0 || first.MemPercent > 100 {
		t.Fatalf("unexpected live MemPercent = %d", first.MemPercent)
	}
	time.Sleep(150 * time.Millisecond)
	second := s.Sample()
	if second.CPUPercent < 0 || second.CPUPercent > 100 {
		t.Fatalf("unexpected live CPUPercent = %d", second.CPUPercent)
	}
	if s.pdhQuery == 0 || s.pdhCounter == 0 {
		t.Fatalf("expected PDH counter query to initialize on Windows")
	}
}

func TestVisibleItemsForSnapshotBatteryAutoHide(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.BatteryAutoHide {
		t.Fatalf("DefaultConfig().BatteryAutoHide 应默认开启")
	}
	cfg.ShowBattery = true
	cfg.Order = [3]ItemKind{ItemBattery, ItemNetSpeed, ItemPerf}

	// 显式关闭自动展示：功率为 0 也照常显示电量
	cfg.BatteryAutoHide = false
	zeroSnap := Snapshot{HasBatteryRate: true, BatteryRateMW: 0}
	if got := cfg.VisibleItemsForSnapshot(zeroSnap); len(got) != 3 || got[0] != ItemBattery {
		t.Fatalf("关闭自动展示时 0W 应仍显示电量, got %v", got)
	}

	// 开启自动展示：功率未知、为 0 或低于 0.5W 浮充死区时隐藏电量，保持其余项顺序不变
	cfg.BatteryAutoHide = true
	if got := cfg.VisibleItemsForSnapshot(Snapshot{HasBatteryRate: false, BatteryRateMW: -8000}); len(got) != 2 || got[0] != ItemNetSpeed || got[1] != ItemPerf {
		t.Fatalf("无有效功率读数时应隐藏电量, got %v", got)
	}
	if got := cfg.VisibleItemsForSnapshot(zeroSnap); len(got) != 2 || got[0] != ItemNetSpeed || got[1] != ItemPerf {
		t.Fatalf("功率为 0 时应隐藏电量, got %v", got)
	}
	if got := cfg.VisibleItemsForSnapshot(Snapshot{HasBatteryRate: true, BatteryRateMW: 300}); len(got) != 2 {
		t.Fatalf("低于 0.5W 的浮充微漂移应被死区过滤, got %v", got)
	}
	if got := cfg.VisibleItemsForSnapshot(Snapshot{HasBatteryRate: true, BatteryRateMW: -499}); len(got) != 2 {
		t.Fatalf("高于 -0.5W 的微漂移应被死区过滤, got %v", got)
	}
	// 放电（<= -0.5W）或充电（>= +0.5W）时按配置顺序恢复显示电量
	if got := cfg.VisibleItemsForSnapshot(Snapshot{HasBatteryRate: true, BatteryRateMW: -500}); len(got) != 3 || got[0] != ItemBattery || got[1] != ItemNetSpeed {
		t.Fatalf("达到 -0.5W 放电门槛时应显示电量, got %v", got)
	}
	if got := cfg.VisibleItemsForSnapshot(Snapshot{HasBatteryRate: true, BatteryRateMW: 45000}); len(got) != 3 || got[0] != ItemBattery {
		t.Fatalf("充电非 0W 时应显示电量, got %v", got)
	}

	// 仅开启电量且开启自动展示时：0W 返回空列表（隐藏监控窗格），非 0W 返回电量项
	onlyBatt := Config{ShowBattery: true, BatteryAutoHide: true, Order: defaultItemOrder()}
	if got := onlyBatt.VisibleItemsForSnapshot(zeroSnap); len(got) != 0 {
		t.Fatalf("仅开启电量且 0W 时应返回空, got %v", got)
	}
	if got := onlyBatt.VisibleItemsForSnapshot(Snapshot{HasBatteryRate: true, BatteryRateMW: -5000}); len(got) != 1 || got[0] != ItemBattery {
		t.Fatalf("仅开启电量且非 0W 时应显示电量, got %v", got)
	}
}
