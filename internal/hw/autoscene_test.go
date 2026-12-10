//go:build windows

package hw

import (
	"encoding/binary"
	"testing"
	"unsafe"
)

func TestDisplayWin32StructSizes(t *testing.T) {
	if got := unsafe.Sizeof(displayConfigPathInfo{}); got != 72 {
		t.Fatalf("sizeof(displayConfigPathInfo) = %d, want 72", got)
	}
	if got := unsafe.Sizeof(displayConfigModeInfo{}); got != 64 {
		t.Fatalf("sizeof(displayConfigModeInfo) = %d, want 64", got)
	}
	if got := unsafe.Sizeof(displayConfigSourceDeviceName{}); got != 84 {
		t.Fatalf("sizeof(displayConfigSourceDeviceName) = %d, want 84", got)
	}
	if got := unsafe.Sizeof(displayDeviceW{}); got != 840 {
		t.Fatalf("sizeof(displayDeviceW) = %d, want 840", got)
	}
	if got := unsafe.Sizeof(devModeW{}); got != 220 {
		t.Fatalf("sizeof(devModeW) = %d, want 220", got)
	}
}

func TestPickLowHighHz(t *testing.T) {
	cases := []struct {
		freqs    []uint32
		wantLow  uint32
		wantHigh uint32
	}{
		{[]uint32{30, 48, 60, 75, 100, 120}, 60, 120},
		{[]uint32{59, 60, 144}, 60, 144},
		{[]uint32{48, 120}, 48, 120},
		{[]uint32{60}, 60, 60},
		{nil, 0, 0},
	}
	for _, tc := range cases {
		low, high := pickLowHighHz(tc.freqs)
		if low != tc.wantLow || high != tc.wantHigh {
			t.Fatalf("pickLowHighHz(%v) = (%d, %d), want (%d, %d)", tc.freqs, low, high, tc.wantLow, tc.wantHigh)
		}
	}
}

func TestDefaultAutoSceneConfigAndSummary(t *testing.T) {
	disp := DisplayRefreshInfo{
		DeviceName: `\\.\DISPLAY1`,
		IsInternal: true,
		CurrentHz:  60,
		LowHz:      60,
		HighHz:     120,
	}
	cfg := DefaultAutoSceneConfig(disp)
	if cfg.Enabled {
		t.Fatalf("expected default Enabled=false")
	}
	if cfg.ACPerf != PerfBalanced || cfg.DCPerf != PerfQuiet || cfg.ACHz != 120 || cfg.DCHz != 60 {
		t.Fatalf("unexpected default config: %+v", cfg)
	}
	if got := cfg.SummaryText(true); got != "智能 + 120Hz" {
		t.Fatalf("AC summary = %q, want %q", got, "智能 + 120Hz")
	}
	if got := cfg.SummaryText(false); got != "节能 + 60Hz" {
		t.Fatalf("DC summary = %q, want %q", got, "节能 + 60Hz")
	}

	// 验证仅开关动态刷新率模式（AC/DC 均不修改基础刷新率）
	dynCfg := AutoSceneConfig{
		Enabled:       true,
		ACPerf:        PerfBalanced,
		DCPerf:        PerfQuiet,
		ACHz:          0,
		DCHz:          0,
		AutoDynamicHz: true,
	}
	if got := dynCfg.SummaryText(true); got != "智能 + 关闭动态刷新率" {
		t.Fatalf("AC dynamic summary = %q, want %q", got, "智能 + 关闭动态刷新率")
	}
	if got := dynCfg.SummaryText(false); got != "节能 + 开启动态刷新率" {
		t.Fatalf("DC dynamic summary = %q, want %q", got, "节能 + 开启动态刷新率")
	}
}

func TestDisplayDynamicRefreshHelpers(t *testing.T) {
	if got := roundRationalHz(39192000, 653187); got != 60 {
		t.Fatalf("roundRationalHz(60Hz) = %d, want 60", got)
	}
	if got := roundRationalHz(78384000, 653187); got != 120 {
		t.Fatalf("roundRationalHz(120Hz) = %d, want 120", got)
	}

	hn, hd := halveRational(78384000, 653187)
	if hn != 39192000 || hd != 653187 || roundRationalHz(hn, hd) != 60 {
		t.Fatalf("halveRational(even) = %d/%d (%dHz), want 39192000/653187 (60Hz)", hn, hd, roundRationalHz(hn, hd))
	}
	hn2, hd2 := halveRational(120001, 1000)
	if hn2 != 120001 || hd2 != 2000 || roundRationalHz(hn2, hd2) != 60 {
		t.Fatalf("halveRational(odd) = %d/%d (%dHz), want 120001/2000 (60Hz)", hn2, hd2, roundRationalHz(hn2, hd2))
	}

	var mode displayConfigModeInfo
	mode.InfoType = displayConfigModeInfoTypeTarget
	binary.LittleEndian.PutUint32(mode.Payload[16:20], 78384000)
	binary.LittleEndian.PutUint32(mode.Payload[20:24], 653187)
	n, d, ok := targetModeVSyncFreq(mode)
	if !ok || n != 78384000 || d != 653187 {
		t.Fatalf("targetModeVSyncFreq = (%d,%d,%v), want (78384000,653187,true)", n, d, ok)
	}

	drrDisp := DisplayRefreshInfo{CurrentHz: 60, PhysicalHz: 120, DynamicRefreshEnabled: true}
	if got := drrDisp.EffectiveHz(); got != 120 {
		t.Fatalf("EffectiveHz() = %d, want 120", got)
	}
	if got := drrDisp.StatusHint(); got != "当前 120Hz · 动态" {
		t.Fatalf("StatusHint() = %q, want %q", got, "当前 120Hz · 动态")
	}
}
