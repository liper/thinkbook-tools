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

func TestSaveAndLoadBiosCacheTimestamp(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	if ts := SaveBiosCache(nil); ts != "" {
		t.Fatalf("expected empty timestamp for empty items, got %q", ts)
	}
	items := []BiosSettingItem{{Name: "FnAndCtrlKeySwap", Value: "Disable", Editable: true}}
	ts := SaveBiosCache(items)
	if len(ts) != len("2006-01-02 15:04:05") {
		t.Fatalf("unexpected timestamp format: %q", ts)
	}
	snap, err := LoadBiosCache()
	if err != nil {
		t.Fatalf("LoadBiosCache failed: %v", err)
	}
	if snap.Timestamp != ts || len(snap.Items) != 1 || snap.Items[0].Name != "FnAndCtrlKeySwap" {
		t.Fatalf("unexpected cache round-trip: %+v (want ts=%q)", snap, ts)
	}
	// 内容未变化时 SaveBiosCacheIfChanged 应跳过落盘并沿用原时间戳
	if ts2 := SaveBiosCacheIfChanged(items); ts2 != ts {
		t.Fatalf("SaveBiosCacheIfChanged should reuse timestamp %q when unchanged, got %q", ts, ts2)
	}
}

func TestBiosPendingRebootTracking(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())

	if changes := PendingBiosRebootChanges(nil); len(changes) != 0 {
		t.Fatalf("expected no pending changes initially, got %v", changes)
	}

	// 模拟 ThinkBook 固件重启前 WMI 仍回读旧值（Disable）的场景：
	// 提交 PowerOnWithACAttach: Disable -> Enable 后，即使底层列表仍返回 Disable，
	// 叠加层必须正确反映已开启 + 待重启生效，并触发立即重启提示。
	recordBiosPendingChange("PowerOnWithACAttach", "Disable", "Enable")
	rawItems := []BiosSettingItem{{Name: "PowerOnWithACAttach", Value: "Disable", Enabled: false}}
	overlaid, changes := ApplyBiosPendingOverlay(rawItems)
	if len(changes) != 1 || changes[0] != "通电自动开机" {
		t.Fatalf("expected 1 pending change for PowerOnWithACAttach, got %v", changes)
	}
	if !overlaid[0].Enabled || overlaid[0].Value != "Enable" || !overlaid[0].PendingReboot {
		t.Fatalf("expected overlaid item enabled+pending, got %+v", overlaid[0])
	}
	if rawItems[0].Enabled || rawItems[0].Value != "Disable" {
		t.Fatalf("ApplyBiosPendingOverlay should not mutate input slice")
	}

	// 重启前再次改回原值 Disable：待重启提示与叠加状态自动消失
	recordBiosPendingChange("PowerOnWithACAttach", "Disable", "Disable")
	overlaid, changes = ApplyBiosPendingOverlay(rawItems)
	if len(changes) != 0 || overlaid[0].Enabled || overlaid[0].PendingReboot {
		t.Fatalf("expected pending change cleared after revert, got overlaid=%+v changes=%v", overlaid[0], changes)
	}

	// 重启判定：uptime 回退或开机时间戳漂移 >60s 均视为新一次开机
	if isSameBootSession(biosPendingState{BootUnix: 1000, UptimeSec: 500}, 1000, 100) {
		t.Fatalf("uptime rollback should be treated as reboot")
	}
	if isSameBootSession(biosPendingState{BootUnix: 1000, UptimeSec: 500}, 1200, 600) {
		t.Fatalf("boot timestamp shift >60s should be treated as reboot")
	}
	if !isSameBootSession(biosPendingState{BootUnix: 1000, UptimeSec: 500}, 1003, 520) {
		t.Fatalf("small NTP drift within same boot should stay valid")
	}

	// 固件错误码中文翻译检查
	if err := formatBiosWMIError("SetBiosSetting", "FnAndCtrlKeySwap", "Enable", "Not Supported"); err == nil || !containsAll(err.Error(), "Fn 与 Ctrl 键互换", "Not Supported", "F2") {
		t.Fatalf("unexpected Not Supported error: %v", err)
	}
	if err := formatBiosWMIError("SetBiosSetting", "PowerOnWithACAttach", "Enable", "System Busy"); err == nil || !containsAll(err.Error(), "重启", "System Busy") {
		t.Fatalf("unexpected System Busy error: %v", err)
	}
}

func TestBiosCapabilitiesFilterAndSelections(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())

	// 1. Selections 精确匹配（如 ACOnly -> "AC Only"）
	onVal, offVal := resolveBiosOnOffValues(knownBiosMeta["WakeOnLan"], parseBiosSelections("Disabled,AC Only,AC and Battery"))
	if onVal != "AC Only" || offVal != "Disabled" {
		t.Fatalf("resolveBiosOnOffValues(WakeOnLan) = (%q, %q), want (AC Only, Disabled)", onVal, offVal)
	}
	if _, err := ValidateBiosEdit("WakeOnLan", "AC Only"); err != nil {
		t.Fatalf("expected WakeOnLan=AC Only valid, got %v", err)
	}

	// 2. 缓存保存、过滤不可写项与版本校验
	curVer := CurrentBiosVersion()
	if err := SaveBiosCapabilities(BiosCapabilityCache{
		BiosVersion: curVer,
		ProbedAt:    "2026-12-31 10:55:00",
		Items: map[string]BiosItemCapability{
			"PowerOnWithACAttach": {Writable: true, OnValue: "Enable", OffValue: "Disable"},
			"FnAndCtrlKeySwap":    {Writable: false, Reason: "Not Supported"},
			"WakeOnLan":           {Writable: true, OnValue: "AC Only", OffValue: "Disabled"},
		},
	}); err != nil {
		t.Fatalf("SaveBiosCapabilities failed: %v", err)
	}

	raw := []BiosSettingItem{
		{Name: "PowerOnWithACAttach", Value: "Disable", Editable: true, OnValue: "Enable", OffValue: "Disable"},
		{Name: "FnAndCtrlKeySwap", Value: "Disable", Editable: true, OnValue: "Enable", OffValue: "Disable"},
		{Name: "WakeOnLan", Value: "Disabled", Editable: true, OnValue: "ACOnly", OffValue: "Disabled"},
	}
	filtered, summary := ApplyBiosCapabilities(raw)
	if !summary.Probed || summary.HiddenUnsupported != 1 {
		t.Fatalf("unexpected capability summary: %+v", summary)
	}
	if !filtered[0].Editable || filtered[1].Editable || !filtered[2].Editable {
		t.Fatalf("unexpected filtered editable flags: %+v", filtered)
	}
	if filtered[2].OnValue != "AC Only" {
		t.Fatalf("expected WakeOnLan OnValue updated to 'AC Only', got %q", filtered[2].OnValue)
	}

	// 3. BIOS 版本变更后旧缓存自动失效
	if curVer != "" {
		_ = SaveBiosCapabilities(BiosCapabilityCache{
			BiosVersion: curVer + "_OLD",
			ProbedAt:    "2026-01-01 00:00:00",
			Items:       map[string]BiosItemCapability{"FnAndCtrlKeySwap": {Writable: false}},
		})
		if _, ok := LoadBiosCapabilities(); ok {
			t.Fatalf("expected stale BIOS version capability cache to be ignored")
		}
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !stringsContains(s, sub) {
			return false
		}
	}
	return true
}

func stringsContains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexString(s, sub) >= 0)
}

func indexString(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
