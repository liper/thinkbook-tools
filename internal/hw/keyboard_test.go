//go:build windows

package hw

import "testing"

func TestParseKBLCCapability(t *testing.T) {
	tests := []struct {
		raw     uint32
		wantCap BacklightCapability
		wantOK  bool
	}{
		{0x00000000, BacklightCapNone, false},
		{0x00000003, BacklightCapOneLevel, true},
		{0x00000005, BacklightCapTwoLevels, true},
		{0x00000007, BacklightCapTwoLevelsAuto, true},
	}
	for _, tc := range tests {
		capType, ok := parseKBLCCapability(tc.raw)
		if capType != tc.wantCap || ok != tc.wantOK {
			t.Fatalf("parseKBLCCapability(0x%X) = (%v, %v), want (%v, %v)", tc.raw, capType, ok, tc.wantCap, tc.wantOK)
		}
	}
}

func TestParseKBLCStatus(t *testing.T) {
	// ThinkBook 14 G8+ IPH 实测返回值：0x00010001/03/05/07 -> Off/Low/High/Auto
	tests := []struct {
		cap      BacklightCapability
		raw      uint32
		wantMode BacklightMode
		wantOK   bool
	}{
		{BacklightCapTwoLevelsAuto, 0x00010001, BacklightOff, true},
		{BacklightCapTwoLevelsAuto, 0x00010003, BacklightLow, true},
		{BacklightCapTwoLevelsAuto, 0x00010005, BacklightHigh, true},
		{BacklightCapTwoLevelsAuto, 0x00010007, BacklightAuto, true},
		{BacklightCapTwoLevelsAuto, 0x00000003, BacklightLow, true},
		{BacklightCapTwoLevels, 0x00000001, BacklightOff, true},
		{BacklightCapTwoLevels, 0x00000003, BacklightLow, true},
		{BacklightCapTwoLevels, 0x00000005, BacklightHigh, true},
		{BacklightCapTwoLevelsAuto, 0x00000000, BacklightUnknown, false},
	}
	for _, tc := range tests {
		mode, dis, ok := parseKBLCStatus(tc.cap, tc.raw)
		if mode != tc.wantMode || ok != tc.wantOK || dis {
			t.Fatalf("parseKBLCStatus(%v, 0x%08X) = (%v, %v, %v), want (%v, false, %v)", tc.cap, tc.raw, mode, dis, ok, tc.wantMode, tc.wantOK)
		}
	}
}

func TestParseVPCEventMask(t *testing.T) {
	ev := parseVPCEventMask(VPCEventKeyboardLED | VPCEventBatteryOverTemp)
	if !ev.KeyboardLED || !ev.BatteryOverTemp || ev.Adapter {
		t.Fatalf("unexpected VPCEvent: %+v", ev)
	}
}

func TestFriendlyColorProfileLabel(t *testing.T) {
	lbl, tag, _ := friendlyColorProfileLabel("TPLCD_8AD7_DisplayP3.icm")
	if tag != "Display P3" || lbl == "" {
		t.Fatalf("unexpected label=%q tag=%q", lbl, tag)
	}
	lbl2, tag2, _ := friendlyColorProfileLabel("TPLCD_8AD7_DICOM_Office.icm")
	if tag2 != "办公护眼" || lbl2 == "" {
		t.Fatalf("unexpected label=%q tag=%q", lbl2, tag2)
	}
}
