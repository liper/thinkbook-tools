//go:build windows

package main

import "testing"

func TestParseThinkBookMeasuredDYTC(t *testing.T) {
	// 本机 ThinkBook 14 G8+ IPH 实测返回值
	tests := []struct {
		name     string
		raw      uint32
		wantMode PerfMode
		wantFunc uint8
		wantCode uint8
	}{
		{"Balanced_ITS", 0x0021F501, PerfBalanced, 0x5, 0xF},
		{"Quiet_OverlaySync", 0x08013B01, PerfQuiet, 0xB, 0x3},
		{"Quiet_DirectSet", 0x08213B01, PerfQuiet, 0xB, 0x3},
		{"Perf_OverlaySync", 0x08012B01, PerfPerformance, 0xB, 0x2},
		{"Perf_DirectSet", 0x08212B01, PerfPerformance, 0xB, 0x2},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mode, fn, code := parseRawDYTC(tc.raw)
			if mode != tc.wantMode || fn != tc.wantFunc || code != tc.wantCode {
				t.Fatalf("parseRawDYTC(0x%08X) = (%v, 0x%X, 0x%X), want (%v, 0x%X, 0x%X)",
					tc.raw, mode, fn, code, tc.wantMode, tc.wantFunc, tc.wantCode)
			}
		})
	}
}

func TestOverlayGUIDMapping(t *testing.T) {
	cases := []struct {
		mode PerfMode
		want string
	}{
		{PerfQuiet, "961cc777-2547-4f9d-8174-7d86181b8a7a"},
		{PerfBalanced, "00000000-0000-0000-0000-000000000000"},
		{PerfPerformance, "ded574b5-45a0-4f42-8737-46345c09c238"},
	}
	for _, tc := range cases {
		g, ok := overlayGUIDForPerfMode(tc.mode)
		if !ok {
			t.Fatalf("overlayGUIDForPerfMode(%v) returned ok=false", tc.mode)
		}
		if g.String() != tc.want {
			t.Fatalf("GUID(%v) = %s, want %s", tc.mode, g.String(), tc.want)
		}
		if back := perfModeFromOverlayGUID(g); back != tc.mode {
			t.Fatalf("perfModeFromOverlayGUID(%s) = %v, want %v", g.String(), back, tc.mode)
		}
	}
}
