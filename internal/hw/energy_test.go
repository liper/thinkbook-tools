//go:build windows

package hw

import (
	"encoding/hex"
	"math"
	"testing"
)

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

	normal := parseRawBatteryMode(0x00860000)
	if normal.Mode != ModeNormal || normal.RapidCharge || normal.Conservation {
		t.Fatalf("expected ModeNormal, got %+v", normal)
	}
}

func TestParseHalsUSBCharging(t *testing.T) {
	// 本机实测 HALS=0x0000CE40 (bit6=1 支持, bit7=0 关闭)
	off := parseHalsUSBCharging(0x0000CE40)
	if !off.Supported || off.Enabled {
		t.Fatalf("expected supported=true enabled=false, got %+v", off)
	}

	on := parseHalsUSBCharging(0x0000CEC0)
	if !on.Supported || !on.Enabled {
		t.Fatalf("expected supported=true enabled=true, got %+v", on)
	}
}

func TestParseSmartBatteryGSBI(t *testing.T) {
	// 本机 ThinkBook 14 G8+ IPH 实测 83 字节 GSBI (0x83102138) 返回数据
	const rawHex = "062706270627FFFFFFFF18460000B40B2E5C685CF03C4C696F6E000000000000000000000000000053756E776F6461003230000057314C58363145303443360000000000000000000000000700480C00010900"
	data, err := hex.DecodeString(rawHex)
	if err != nil {
		t.Fatalf("decode hex failed: %v", err)
	}

	var h BatteryHealthInfo
	parseSmartBatteryGSBI(data, &h)

	if h.DesignCapacityMWh != 99900 || h.FullChargedCapacityMWh != 99900 {
		t.Fatalf("unexpected capacity: design=%d full=%d", h.DesignCapacityMWh, h.FullChargedCapacityMWh)
	}
	if !h.HasTemp || math.Abs(h.TempC-26.45) > 0.05 {
		t.Fatalf("unexpected temp: has=%v temp=%.2f", h.HasTemp, h.TempC)
	}
	if h.Manufacturer != "Sunwoda" {
		t.Fatalf("expected Sunwoda, got %q", h.Manufacturer)
	}
	if h.Serial != "W1LX61E04C6" {
		t.Fatalf("expected W1LX61E04C6, got %q", h.Serial)
	}
	if h.ManufactureDate != "2026-01-14" || h.FirstUseDate != "2026-03-08" {
		t.Fatalf("unexpected dates: mfg=%q first=%q", h.ManufactureDate, h.FirstUseDate)
	}
}

func TestACDCPowerSourceGUID(t *testing.T) {
	const want = "5d3e9a59-e9d5-4b00-a6bd-ff34ff516548"
	if got := ACDCPowerSourceGUID.String(); got != want {
		t.Fatalf("ACDCPowerSourceGUID = %s, want %s", got, want)
	}
}

func TestParseNightCharge(t *testing.T) {
	// ThinkBook 14 G8+ IPH 实测值
	if !parseNightChargeSupport(0x00000011) {
		t.Fatalf("expected 0x11 to indicate night charge supported")
	}
	if parseNightChargeSupport(0x00000001) {
		t.Fatalf("expected 0x01 to indicate night charge unsupported")
	}
	if en, ok := parseNightChargeState(0x00000001); !ok || en {
		t.Fatalf("expected (false, true) for 0x01, got (%v, %v)", en, ok)
	}
	if en, ok := parseNightChargeState(0x00000011); !ok || !en {
		t.Fatalf("expected (true, true) for 0x11, got (%v, %v)", en, ok)
	}
	if parseNightChargeEffective(0x00000001) {
		t.Fatalf("expected 0x01 not effective")
	}
	if !parseNightChargeEffective(0xC3C30003) {
		t.Fatalf("expected 0xC3C30003 effective")
	}
	if parseConservationNightExclusive(0x00000001) {
		t.Fatalf("expected 0x01 not exclusive")
	}
	if !parseConservationNightExclusive(0x00000011) {
		t.Fatalf("expected 0x11 exclusive")
	}
}
