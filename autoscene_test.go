//go:build windows

package main

import (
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
}

func TestACDCPowerSourceGUID(t *testing.T) {
	const want = "5d3e9a59-e9d5-4b00-a6bd-ff34ff516548"
	if got := guidACDCPowerSource.String(); got != want {
		t.Fatalf("guidACDCPowerSource = %s, want %s", got, want)
	}
}
