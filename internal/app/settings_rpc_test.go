//go:build windows

package app

import (
	"encoding/json"
	"strings"
	"testing"

	"thinkbook-tools/internal/hw"
	"thinkbook-tools/internal/sysmon"
)

func TestWebUIEmbedAvailable(t *testing.T) {
	data, err := webuiFS.ReadFile("webui/index.html")
	if err != nil {
		t.Fatalf("read embedded webui/index.html failed: %v", err)
	}
	html := string(data)
	for _, marker := range []string{
		"page-power",
		"page-scene",
		"page-taskbar",
		"page-reminder",
		"page-system",
		"btnSidebarToggle",
		"data-sidebar",
		"window.chrome.webview",
	} {
		if !strings.Contains(html, marker) {
			t.Fatalf("embedded index.html missing expected marker %q", marker)
		}
	}
	// 确保完全离线，不包含外部 CDN 脚本引用。
	if strings.Contains(html, "https://") || strings.Contains(html, "http://") {
		t.Fatalf("embedded index.html should be 100%% offline without external URLs")
	}
}

func TestPageMappingRoundTrip(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", "power"},
		{"power", "power"},
		{"scene", "scene"},
		{"autoscene", "scene"},
		{"taskbar", "taskbar"},
		{"monitor", "taskbar"},
		{"reminder", "reminder"},
		{"reminders", "reminder"},
		{"system", "system"},
		{"about", "system"},
		{"unknown", "power"},
	}
	for _, tc := range cases {
		got := pageIDToName(pageNameToID(tc.in))
		if got != tc.want {
			t.Fatalf("page(%q): got %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEnumKeyMappings(t *testing.T) {
	for _, m := range []hw.ChargeMode{hw.ModeConservation, hw.ModeNormal, hw.ModeRapid} {
		k := chargeModeToKey(m)
		got, ok := keyToChargeMode(k)
		if !ok || got != m {
			t.Fatalf("chargeMode round-trip failed for %v -> %q -> %v", m, k, got)
		}
	}
	for _, m := range []hw.PerfMode{hw.PerfQuiet, hw.PerfBalanced, hw.PerfPerformance} {
		k := perfModeToKey(m)
		if got := keyToPerfMode(k); got != m {
			t.Fatalf("perfMode round-trip failed for %v -> %q -> %v", m, k, got)
		}
	}
	for _, m := range []sysmon.DisplayMode{sysmon.DisplayPrimary, sysmon.DisplaySecondary, sysmon.DisplayAll} {
		k := displayModeToKey(m)
		if got := keyToDisplayMode(k); got != m {
			t.Fatalf("displayMode round-trip failed for %v -> %q -> %v", m, k, got)
		}
	}
	for _, k := range []sysmon.ItemKind{sysmon.ItemNetSpeed, sysmon.ItemPerf, sysmon.ItemBattery} {
		s := itemKindToKey(k)
		got, ok := keyToItemKind(s)
		if !ok || got != k {
			t.Fatalf("itemKind round-trip failed for %v -> %q -> %v", k, s, got)
		}
	}
}

func TestSettingsRPCGetStateAndValidation(t *testing.T) {
	sw := &settingsWindow{
		initialPage:    "taskbar",
		themePref:      "dark",
		micaSupported:  true,
		backdropPref:   "acrylic",
		activeBackdrop: "acrylic",
	}
	sw.sidebarCollapsed.Store(true)

	data, err := sw.handleRPC(rpcRequest{ID: 1, Method: "getState"})
	if err != nil {
		t.Fatalf("getState failed: %v", err)
	}
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal getState failed: %v", err)
	}
	var parsed uiStateSnapshot
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatalf("unmarshal getState failed: %v", err)
	}
	if parsed.InitialPage != "taskbar" || !parsed.MicaSupported || parsed.ThemeMode != "dark" || parsed.Theme != "dark" || !parsed.SidebarCollapsed {
		t.Fatalf("unexpected state header: page=%q mica=%v themeMode=%q theme=%q collapsed=%v", parsed.InitialPage, parsed.MicaSupported, parsed.ThemeMode, parsed.Theme, parsed.SidebarCollapsed)
	}
	if len(parsed.Taskbar.Order) != 3 {
		t.Fatalf("expected 3 taskbar order items, got %v", parsed.Taskbar.Order)
	}

	// 验证非 GitHub 更新链接被安全拒绝。
	if _, err := sw.handleRPC(rpcRequest{
		ID:     2,
		Method: "openUpdateURL",
		Params: json.RawMessage(`{"url":"https://evil.example.com/download"}`),
	}); err == nil {
		t.Fatalf("expected non-github URL to be rejected")
	}

	// 验证未知 RPC 方法返回错误。
	if _, err := sw.handleRPC(rpcRequest{ID: 3, Method: "noSuchMethod"}); err == nil {
		t.Fatalf("expected unknown RPC method error")
	}
}

func TestWindowSizeDIPHelpers(t *testing.T) {
	if got := pixelsToDIP(1500, 144); got != 1000 {
		t.Fatalf("pixelsToDIP(1500, 144) = %d, want 1000", got)
	}
	if got := pixelsToDIP(1020, 144); got != 680 {
		t.Fatalf("pixelsToDIP(1020, 144) = %d, want 680", got)
	}

	w, h := sanitizeWindowSizeDIP(0, 0)
	if w != 1000 || h != 680 {
		t.Fatalf("default size = %dx%d, want 1000x680", w, h)
	}
	w, h = sanitizeWindowSizeDIP(300, 200)
	if w != settingsMinWidthDIP || h != settingsMinHeightDIP {
		t.Fatalf("min clamp = %dx%d, want %dx%d", w, h, settingsMinWidthDIP, settingsMinHeightDIP)
	}
	w, h = sanitizeWindowSizeDIP(1180, 740)
	if w != 1180 || h != 740 {
		t.Fatalf("valid size = %dx%d, want 1180x740", w, h)
	}
	if normalizeThemeMode("LIGHT") != "light" || normalizeThemeMode("dark") != "dark" || normalizeThemeMode("other") != "system" {
		t.Fatalf("normalizeThemeMode unexpected result")
	}
	if resolveEffectiveTheme("light") != "light" || resolveEffectiveTheme("dark") != "dark" {
		t.Fatalf("resolveEffectiveTheme explicit mode failed")
	}
}

func TestDevUIHelpers(t *testing.T) {
	t.Setenv(devUIEnvVar, "")
	if got := resolveDevUIPath(); got != "" {
		t.Fatalf("resolveDevUIPath empty = %q, want empty", got)
	}
	if got := currentSettingsWindowClassName(); got != settingsWindowClassName {
		t.Fatalf("release class name = %q, want %q", got, settingsWindowClassName)
	}

	t.Setenv(devUIEnvVar, "1")
	if got := resolveDevUIPath(); !strings.HasSuffix(strings.ReplaceAll(got, "\\", "/"), devDefaultUIFile) {
		t.Fatalf("resolveDevUIPath(1) = %q, want suffix %q", got, devDefaultUIFile)
	}
	if got := currentSettingsWindowClassName(); got != settingsWindowClassName+"Dev" {
		t.Fatalf("dev class name = %q, want %q", got, settingsWindowClassName+"Dev")
	}

	rendered := prepareSettingsHTML(`<!DOCTYPE html><html lang="zh-CN"><body></body></html>`, "dark", "acrylic", true)
	want := `<html lang="zh-CN" data-theme="dark" data-backdrop="acrylic" data-sidebar="collapsed">`
	if !strings.Contains(rendered, want) {
		t.Fatalf("prepareSettingsHTML = %q, missing %q", rendered, want)
	}

	sw := &settingsWindow{initialPage: "power"}
	sw.onWebMessage(`{"type":"pageChanged","page":"taskbar"}`)
	if sw.initialPage != "taskbar" {
		t.Fatalf("pageChanged did not update initialPage: got %q, want taskbar", sw.initialPage)
	}
	if webviewUserDataDir(true) == webviewUserDataDir(false) {
		t.Fatalf("dev WebView2 user data dir should be isolated from release dir")
	}

	// 验证自定义标题栏命中区域（96 DPI）：最左侧按钮与右侧三键为 HTCLIENT，中间为 HTCAPTION，顶边为缩放边。
	if got := hitTestSettingsTitlebar(30, 20, 1000, 96, false); got != htClient {
		t.Fatalf("left toggle hit = %d, want htClient(%d)", got, htClient)
	}
	if got := hitTestSettingsTitlebar(300, 20, 1000, 96, false); got != htCaption {
		t.Fatalf("middle titlebar hit = %d, want htCaption(%d)", got, htCaption)
	}
	if got := hitTestSettingsTitlebar(980, 20, 1000, 96, false); got != htClient {
		t.Fatalf("right close hit = %d, want htClient(%d)", got, htClient)
	}
	if got := hitTestSettingsTitlebar(300, 2, 1000, 96, false); got != htTop {
		t.Fatalf("top resize hit = %d, want htTop(%d)", got, htTop)
	}
	if got := hitTestSettingsTitlebar(300, 2, 1000, 96, true); got != htCaption {
		t.Fatalf("maximized top hit = %d, want htCaption(%d)", got, htCaption)
	}
}

func TestPublishAndConsumeUINotice(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())

	if got := consumePendingUINotice(); got != nil {
		t.Fatalf("expected nil initially, got %+v", got)
	}

	publishUINotice(uiNoticePayload{
		Title:       "BIOS 设置",
		PillText:    "需重启生效",
		PillTone:    "accent",
		Message:     "已将「Fn 与 Ctrl 键互换」设为开启。",
		Detail:      "请重启电脑使设置生效。",
		Action:      "biosReboot",
		ActionLabel: "立即重启",
	})

	got := consumePendingUINotice()
	if got == nil || got.Title != "BIOS 设置" || got.Action != "biosReboot" {
		t.Fatalf("unexpected consumed notice: %+v", got)
	}
	if second := consumePendingUINotice(); second != nil {
		t.Fatalf("notice should be consumed once, got %+v", second)
	}

	// 超过 30 秒的陈旧消息应自动丢弃
	publishUINotice(uiNoticePayload{
		Title:       "stale",
		Message:     "old",
		CreatedUnix: 1,
	})
	if stale := consumePendingUINotice(); stale != nil {
		t.Fatalf("expected stale notice dropped, got %+v", stale)
	}
}

func TestPrepareSettingsHTMLWithBootstrapAndKeepalive(t *testing.T) {
	if settingsIdleKeepaliveMs != 5*60*1000 {
		t.Fatalf("settingsIdleKeepaliveMs = %d, want 300000 (5m)", settingsIdleKeepaliveMs)
	}
	raw := `<html lang="zh-CN"><head><title>t</title></head><body></body></html>`
	snap := &uiStateSnapshot{
		Version: "v2.3.3",
		System:  uiSystemState{LogPath: `C:\tmp\</script><script>alert(1)</script>`},
	}
	notice := &uiNoticePayload{Title: "BIOS 设置", Message: "已保存"}
	out := prepareSettingsHTMLWithBootstrap(raw, "dark", "acrylic", true, snap, notice)
	if !strings.Contains(out, `data-theme="dark" data-backdrop="acrylic" data-sidebar="collapsed"`) {
		t.Fatalf("missing initial html attrs in output")
	}
	if !strings.Contains(out, `window.__INITIAL_STATE__=`) || !strings.Contains(out, `window.__INITIAL_NOTICE__=`) {
		t.Fatalf("missing bootstrap scripts in output")
	}
	if strings.Contains(out, `</script><script>alert(1)`) {
		t.Fatalf("inline script tag was not escaped")
	}
}
