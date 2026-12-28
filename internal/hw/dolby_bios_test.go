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
	if p, ok := ParseDolbyProfile("dynamic"); !ok || p != DolbyProfileDynamic {
		t.Fatalf("expected dynamic(0), got (%v, %v)", p, ok)
	}
	if p, ok := ParseDolbyProfile("5"); !ok || p != DolbyProfileCustom {
		t.Fatalf("expected custom(5), got (%v, %v)", p, ok)
	}
	if _, ok := ParseDolbyProfile("invalid"); ok {
		t.Fatalf("expected invalid to fail")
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
