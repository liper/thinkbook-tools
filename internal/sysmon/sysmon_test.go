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
		{-10, "0 B"},
		{math.NaN(), "0 B"},
		{0, "0 B"},
		{512, "512 B"},
		{1023, "1023 B"},
		{1024, "1.00 K"},
		{1536, "1.50 K"},
		{10 * 1024, "10.0 K"},
		{12.4 * 1024, "12.4 K"},
		{100 * 1024, "100 K"},
		{512 * 1024, "512 K"},
		{1000 * 1024, "0.98 M"},
		{1024 * 1024, "1.00 M"},
		{1.25 * 1024 * 1024, "1.25 M"},
		{128.4 * 1024 * 1024, "128 M"},
		{1.05 * 1024 * 1024 * 1024, "1.05 G"},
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
		{0, true, "0.0 W"},
		{12300, true, "+12.3 W"},
		{-8450, true, "-8.4 W"},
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
	// 首样本直接作为初值，后续按平滑系数逼近新值
	e := rateEMA{}
	e.add(-10000)
	e.add(-20000)
	want := -10000.0 + batteryRateEMAAlpha*(-10000.0)
	if !e.active || math.Abs(e.valueMW-want) > 0.01 {
		t.Fatalf("EMA after 2 samples = %v active=%v, want %v", e.valueMW, e.active, want)
	}
	for i := 0; i < 600; i++ {
		e.add(-20000)
	}
	if math.Abs(e.valueMW-(-20000)) > 1 {
		t.Fatalf("EMA 长期应收敛到稳定值 -20000, got %v", e.valueMW)
	}

	// 连续非本方向样本达到过期阈值后丢弃旧均值
	stale := rateEMA{}
	stale.add(5000)
	for i := 0; i < batteryEMAExpireSamples-1; i++ {
		stale.tickOther()
	}
	if !stale.active {
		t.Fatalf("未达到过期阈值不应丢弃 EMA")
	}
	stale.tickOther()
	if stale.active {
		t.Fatalf("超过过期阈值应丢弃 EMA")
	}
}

func TestBatteryTimeModesWithEMA(t *testing.T) {
	// 放电：只有负功率样本影响剩余时间
	s := NewSampler()
	for i := 0; i < 50; i++ {
		s.observeBatteryRate(-10000)
	}
	for i := 0; i < 50; i++ {
		s.observeBatteryRate(20000) // 正功率不应改变放电 EMA
	}
	// 50Wh / 10W = 5h = 300min
	mins, ok := s.batteryRemainMinutes(50000, true)
	if !ok || mins != 300 {
		t.Fatalf("batteryRemainMinutes = %d ok=%v, want 300 true (放电 EMA 不应被正功率污染)", mins, ok)
	}
	if _, ok := s.batteryRemainMinutes(0, false); ok {
		t.Fatalf("容量未知时不应估算剩余时长")
	}
	// 正功率样本持续超过过期阈值后，旧的放电均值应失效
	for i := 0; i < batteryEMAExpireSamples; i++ {
		s.observeBatteryRate(20000)
	}
	if _, ok := s.batteryRemainMinutes(50000, true); ok {
		t.Fatalf("放电 EMA 过期后不应继续估算剩余时长")
	}

	// 充满：只有正功率样本影响充满时间
	charge := NewSampler()
	for i := 0; i < 100; i++ {
		charge.observeBatteryRate(-30000) // 负功率不应影响充电 EMA
	}
	for i := 0; i < 20; i++ {
		charge.observeBatteryRate(5000) // +5 W
	}
	// 待充 25Wh / 5W = 5h = 300min
	mins, ok = charge.batteryChargeToFullMinutes(25000, true)
	if !ok || mins != 300 {
		t.Fatalf("batteryChargeToFullMinutes = %d ok=%v, want 300 true (充电 EMA 不应被负功率污染)", mins, ok)
	}
	if _, ok := charge.batteryChargeToFullMinutes(25000, false); ok {
		t.Fatalf("待充容量未知时不应估算充满时间")
	}
	if _, ok := charge.batteryChargeToFullMinutes(0, true); !ok {
		t.Fatalf("已充满时应返回 0 分钟")
	}

	// 仅负功率时不应估算充满时间
	discharge := NewSampler()
	for i := 0; i < 20; i++ {
		discharge.observeBatteryRate(-10000)
	}
	if _, ok := discharge.batteryChargeToFullMinutes(25000, true); ok {
		t.Fatalf("仅负功率样本不应估算充满时间")
	}

	// 接近 0 的功率不估算
	idle := NewSampler()
	for i := 0; i < 10; i++ {
		idle.observeBatteryRate(-20)
	}
	if _, ok := idle.batteryRemainMinutes(50000, true); ok {
		t.Fatalf("接近 0 的平均功率不应估算剩余时长")
	}
	tiny := NewSampler()
	for i := 0; i < 10; i++ {
		tiny.observeBatteryRate(30)
	}
	if _, ok := tiny.batteryChargeToFullMinutes(25000, true); ok {
		t.Fatalf("接近 0 的充电功率不应估算充满时间")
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
