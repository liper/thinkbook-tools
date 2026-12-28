//go:build windows

package hw

import (
	"testing"
	"unsafe"
)

func TestDolbyRPCStructLayout(t *testing.T) {
	if sz := unsafe.Sizeof(rpcClientInterface{}); sz != 0x60 {
		t.Fatalf("rpcClientInterface size=%#x, want 0x60", sz)
	}
	if sz := unsafe.Sizeof(midlStubDesc{}); sz != 0x98 {
		t.Fatalf("midlStubDesc size=%#x, want 0x98", sz)
	}
}

func TestParseDolbyProfile(t *testing.T) {
	cases := []struct {
		in   string
		want DolbyProfileID
	}{
		{"movie", DolbyProfileMovie},
		{"0", DolbyProfileMovie},
		{"music", DolbyProfileMusic},
		{"1", DolbyProfileMusic},
		{"game", DolbyProfileGame},
		{"2", DolbyProfileGame},
		{"voice", DolbyProfileVoice},
		{"3", DolbyProfileVoice},
		{"custom", DolbyProfileCustom},
		{"custom1", DolbyProfileCustom},
		{"4", DolbyProfileCustom},
		{"dynamic", DolbyProfileDynamic},
		{"5", DolbyProfileDynamic},
	}
	for _, tc := range cases {
		if p, ok := ParseDolbyProfile(tc.in); !ok || p != tc.want {
			t.Fatalf("ParseDolbyProfile(%q) = (%v, %v), want (%v, true)", tc.in, p, ok, tc.want)
		}
	}
	for _, bad := range []string{"6", "7", "custom2", "invalid"} {
		if _, ok := ParseDolbyProfile(bad); ok {
			t.Fatalf("expected %q to fail", bad)
		}
	}
}

func TestParseBiosSettingLineAndValidation(t *testing.T) {
	it, ok := parseBiosSettingLine("FnAndCtrlKeySwap,Disable")
	if !ok || !it.Editable || it.Enabled || it.Category != "keyboard" {
		t.Fatalf("unexpected FnAndCtrlKeySwap: %+v", it)
	}
	sb, ok := parseBiosSettingLine("SecureBoot,Enable")
	if !ok || sb.Editable || !sb.Enabled || sb.Category != "security" {
		t.Fatalf("unexpected SecureBoot: %+v", sb)
	}
	if _, err := ValidateBiosEdit("SecureBoot", "Disable"); err == nil {
		t.Fatalf("expected SecureBoot edit to be rejected")
	}
	if _, err := ValidateBiosEdit("FnAndCtrlKeySwap", "Enable"); err != nil {
		t.Fatalf("expected FnAndCtrlKeySwap Enable valid, got %v", err)
	}
	if _, err := ValidateBiosEdit("FnAndCtrlKeySwap", "BadValue"); err == nil {
		t.Fatalf("expected invalid value rejected")
	}
}
