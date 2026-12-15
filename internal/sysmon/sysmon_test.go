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
