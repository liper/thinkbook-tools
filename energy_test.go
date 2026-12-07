//go:build windows

package main

import "testing"

func TestParseThinkBookMeasuredRaw(t *testing.T) {
	// 本机 ThinkBook 14 G8+ IPH 实测返回值
	info := parseRawBatteryMode(0x00860022)
	if info.Mode != ModeConservation {
		t.Fatalf("expected ModeConservation, got %v", info.Mode)
	}
	if !info.Conservation || info.RapidCharge || !info.RapidSupported {
		t.Fatalf("unexpected flags: %+v", info)
	}

	rapid := parseRawBatteryMode(0x00860006)
	if rapid.Mode != ModeRapid || !rapid.RapidCharge || rapid.Conservation {
		t.Fatalf("expected ModeRapid, got %+v", rapid)
	}

	normal := parseRawBatteryMode(0x00860002)
	if normal.Mode != ModeNormal || normal.RapidCharge || normal.Conservation {
		t.Fatalf("expected ModeNormal, got %+v", normal)
	}
}
