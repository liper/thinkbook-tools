//go:build windows

package app

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"thinkbook-tools/internal/applog"
	"thinkbook-tools/internal/hw"
	"thinkbook-tools/internal/webview2"
	"thinkbook-tools/internal/winreg"
)

const (
	devUIEnvVar       = "THINKBOOK_DEV_UI"
	devDefaultUIFile  = "internal/app/webui/index.html"
	devWatchInterval  = 200 * time.Millisecond
	devReloadDebounce = 80 * time.Millisecond
)

// resolveDevUIPath 解析开发模式热重载 HTML 路径。
// 设置 THINKBOOK_DEV_UI=1/true 自动指向工作区 internal/app/webui/index.html，
// 或直接指定任意本地 index.html 路径；未设置时返回空字符串（使用内置 embed 资源）。
func resolveDevUIPath() string {
	raw := strings.TrimSpace(os.Getenv(devUIEnvVar))
	if raw == "" || raw == "0" || strings.EqualFold(raw, "false") {
		return ""
	}
	if raw == "1" || strings.EqualFold(raw, "true") {
		if abs, err := filepath.Abs(filepath.FromSlash(devDefaultUIFile)); err == nil {
			return abs
		}
		return filepath.FromSlash(devDefaultUIFile)
	}
	if abs, err := filepath.Abs(raw); err == nil {
		return abs
	}
	return raw
}

func readSettingsHTML(devUIPath string) (string, error) {
	if devUIPath != "" {
		b, err := os.ReadFile(devUIPath)
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	b, err := webuiFS.ReadFile("webui/index.html")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func prepareSettingsHTML(raw, theme, backdrop string, sidebarCollapsed bool) string {
	return prepareSettingsHTMLWithBootstrap(raw, theme, backdrop, sidebarCollapsed, nil, nil)
}

func escapeInlineScriptJSON(b []byte) string {
	s := string(b)
	s = strings.ReplaceAll(s, "</", `<\/`)
	s = strings.ReplaceAll(s, "\u2028", `\u2028`)
	s = strings.ReplaceAll(s, "\u2029", `\u2029`)
	return s
}

func prepareSettingsHTMLWithBootstrap(raw, theme, backdrop string, sidebarCollapsed bool, initialState *uiStateSnapshot, initialNotice *uiNoticePayload) string {
	sidebar := "expanded"
	if sidebarCollapsed {
		sidebar = "collapsed"
	}
	if backdrop == "" {
		backdrop = "solid"
	}
	attrs := fmt.Sprintf(`<html lang="zh-CN" data-theme="%s" data-backdrop="%s" data-sidebar="%s">`, theme, backdrop, sidebar)
	out := strings.Replace(raw, `<html lang="zh-CN">`, attrs, 1)
	if initialState != nil || initialNotice != nil {
		var sb strings.Builder
		sb.WriteString("<script>")
		if initialState != nil {
			if b, err := json.Marshal(initialState); err == nil {
				sb.WriteString("window.__INITIAL_STATE__=")
				sb.WriteString(escapeInlineScriptJSON(b))
				sb.WriteString(";")
			}
		}
		if initialNotice != nil {
			if b, err := json.Marshal(initialNotice); err == nil {
				sb.WriteString("window.__INITIAL_NOTICE__=")
				sb.WriteString(escapeInlineScriptJSON(b))
				sb.WriteString(";")
			}
		}
		sb.WriteString("</script></head>")
		out = strings.Replace(out, "</head>", sb.String(), 1)
	}
	return out
}

//go:embed webui/index.html
var webuiFS embed.FS

const (
	wsCaption      = 0x00C00000
	wsThickFrame   = 0x00040000
	wsMinimizeBox  = 0x00020000
	wsMaximizeBox  = 0x00010000
	wsClipChildren = 0x02000000
	wsExAppWindow  = 0x00040000

	// 保留 WS_CAPTION 以避免无标题栏厚边框在 Win11 下出现顶部白条，
	// 仅去掉 WS_SYSMENU 以阻止 DWM 在透明亚克力/云母底层透出原生三键重影；
	// 保留 WS_THICKFRAME / WS_MINIMIZEBOX / WS_MAXIMIZEBOX 支持缩放、Aero Snap 与窗口动画。
	settingsWindowStyle = wsCaption | wsThickFrame | wsMinimizeBox | wsMaximizeBox | wsClipChildren

	wmSize          = 0x0005
	wmMove          = 0x0003
	wmGetMinMaxInfo = 0x0024
	wmSetIcon       = 0x0080
	wmNcCalcSize    = 0x0083
	wmNcHitTest     = 0x0084
	wmNcLButtonDown = 0x00A1
	wmSysKeyDown    = 0x0104
	vkF4            = 0x73
	wmLButtonUpMsg  = 0x0202
	wmRButtonUpMsg  = 0x0205
	wmRButtonDblClk = 0x0206
	wmMButtonDown   = 0x0207
	wmMButtonUp     = 0x0208
	wmMButtonDblClk = 0x0209
	wmMouseHWheel   = 0x020E

	iconSmall = 0
	iconBig   = 1

	swMaximize = 3
	swMinimize = 6

	sizeMaximized = 2

	swpFrameChanged = 0x0020

	smCxSizeFrame    = 32
	smCySizeFrame    = 33
	smCxPaddedBorder = 92

	htCaption  = 2
	htTop      = 12
	htTopLeft  = 13
	htTopRight = 14

	dwmwaWindowCornerPreference = 33
	dwmwcpRound                 = 2
	dwmsbtMainWindow            = 2 // Windows 11 Mica

	blackBrushIndex = 4 // BLACK_BRUSH

	uiRegPath = `Software\ThinkBookTools\UI`

	wmSettingsUICallback = wmApp + 10

	timerSettingsShowFallbackID = 101
	timerSettingsPollID         = 102
	timerSettingsIdleExitID     = 103
	settingsShowFallbackMs      = 2500
	settingsIdleKeepaliveMs     = 5 * 60 * 1000 // 关闭后隐藏保活 5 分钟，超时自动退出释放 WebView2 内存

	settingsDefaultWidthDIP      = 1000
	settingsDefaultHeightDIP     = 680
	settingsMinWidthDIP          = 700
	settingsMinHeightDIP         = 520
	settingsMaxSavedWidthDIP     = 3840
	settingsMaxSavedHeightDIP    = 2160
	settingsTitlebarHeightDIP    = 40
	settingsTitlebarLeftSafeDIP  = 54
	settingsTitlebarRightSafeDIP = 138
	settingsTopResizeDIP         = 5
	settingsTopCornerResizeDIP   = 8
)

var (
	procGetClientRect            = modUser32.NewProc("GetClientRect")
	procGetWindowPlacement       = modUser32.NewProc("GetWindowPlacement")
	procIsZoomed                 = modUser32.NewProc("IsZoomed")
	procGetStockObject           = modGdi32.NewProc("GetStockObject")
	procSetProcessWorkingSetSize = modKernel32.NewProc("SetProcessWorkingSetSize")
)

type ncCalcSizeParams struct {
	Rgrc  [3]rect
	Lppos uintptr
}

func settingsFrameThickness(dpi int) (int32, int32) {
	if dpi <= 0 {
		dpi = 96
	}
	var cx, cy, pad int32
	if procGetSystemMetricsForDpi.Find() == nil {
		v, _, _ := procGetSystemMetricsForDpi.Call(smCxSizeFrame, uintptr(dpi))
		cx = int32(v)
		v, _, _ = procGetSystemMetricsForDpi.Call(smCySizeFrame, uintptr(dpi))
		cy = int32(v)
		v, _, _ = procGetSystemMetricsForDpi.Call(smCxPaddedBorder, uintptr(dpi))
		pad = int32(v)
	} else {
		v, _, _ := procGetSystemMetrics.Call(smCxSizeFrame)
		cx = int32(v)
		v, _, _ = procGetSystemMetrics.Call(smCySizeFrame)
		cy = int32(v)
		v, _, _ = procGetSystemMetrics.Call(smCxPaddedBorder)
		pad = int32(v)
	}
	return cx + pad, cy + pad
}

func isWindowZoomed(hwnd uintptr) bool {
	if hwnd == 0 || procIsZoomed.Find() != nil {
		return false
	}
	ret, _, _ := procIsZoomed.Call(hwnd)
	return ret != 0
}

func hitTestSettingsTitlebar(clientX, clientY, clientW int32, dpi int, maximized bool) uintptr {
	if !maximized && clientY >= 0 && clientY < scaleDIP(settingsTopResizeDIP, dpi) {
		cornerW := scaleDIP(settingsTopCornerResizeDIP, dpi)
		if clientX < cornerW {
			return htTopLeft
		}
		if clientX >= clientW-cornerW {
			return htTopRight
		}
		return htTop
	}
	if clientY >= 0 && clientY < scaleDIP(settingsTitlebarHeightDIP, dpi) {
		leftSafe := scaleDIP(settingsTitlebarLeftSafeDIP, dpi)
		rightSafe := scaleDIP(settingsTitlebarRightSafeDIP, dpi)
		if clientX < leftSafe || clientX >= clientW-rightSafe {
			return htClient
		}
		return htCaption
	}
	return htClient
}

type windowPlacement struct {
	Length           uint32
	Flags            uint32
	ShowCmd          uint32
	PtMinPosition    point
	PtMaxPosition    point
	RcNormalPosition rect
}

func pixelsToDIP(px int32, dpi int) int {
	if dpi <= 0 {
		dpi = 96
	}
	if px <= 0 {
		return 0
	}
	return int((int64(px)*96 + int64(dpi)/2) / int64(dpi))
}

func sanitizeWindowSizeDIP(w, h int) (int, int) {
	if w <= 0 {
		w = settingsDefaultWidthDIP
	}
	if h <= 0 {
		h = settingsDefaultHeightDIP
	}
	if w < settingsMinWidthDIP {
		w = settingsMinWidthDIP
	}
	if h < settingsMinHeightDIP {
		h = settingsMinHeightDIP
	}
	if w > settingsMaxSavedWidthDIP {
		w = settingsMaxSavedWidthDIP
	}
	if h > settingsMaxSavedHeightDIP {
		h = settingsMaxSavedHeightDIP
	}
	return w, h
}

func loadSavedWindowSizeDIP() (int, int) {
	key, err := winreg.Open(winreg.CurrentUser, uiRegPath, false)
	if err != nil {
		return settingsDefaultWidthDIP, settingsDefaultHeightDIP
	}
	defer key.Close()
	w, okW := key.GetDWORD("WindowWidthDIP")
	h, okH := key.GetDWORD("WindowHeightDIP")
	if !okW || !okH {
		return settingsDefaultWidthDIP, settingsDefaultHeightDIP
	}
	return sanitizeWindowSizeDIP(int(w), int(h))
}

func saveWindowSizeDIP(w, h int) error {
	w, h = sanitizeWindowSizeDIP(w, h)
	key, err := winreg.Create(winreg.CurrentUser, uiRegPath, true)
	if err != nil {
		return err
	}
	defer key.Close()
	if err := key.SetDWORD("WindowWidthDIP", uint32(w)); err != nil {
		return err
	}
	return key.SetDWORD("WindowHeightDIP", uint32(h))
}

func normalizeBackdropMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "mica":
		return "mica"
	case "solid":
		return "solid"
	default:
		return "acrylic"
	}
}

func normalizeThemeMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "light":
		return "light"
	case "dark":
		return "dark"
	default:
		return "system"
	}
}

func resolveEffectiveTheme(themeMode string) string {
	switch normalizeThemeMode(themeMode) {
	case "light":
		return "light"
	case "dark":
		return "dark"
	default:
		if isWindowsAppsDarkTheme() {
			return "dark"
		}
		return "light"
	}
}

func loadWindowThemeMode() string {
	key, err := winreg.Open(winreg.CurrentUser, uiRegPath, false)
	if err != nil {
		return "system"
	}
	defer key.Close()
	if v, ok := key.GetStringValue("ThemeMode"); ok {
		return normalizeThemeMode(v)
	}
	return "system"
}

func saveWindowThemeMode(mode string) error {
	mode = normalizeThemeMode(mode)
	key, err := winreg.Create(winreg.CurrentUser, uiRegPath, true)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue("ThemeMode", mode)
}

func loadWindowBackdrop() string {
	key, err := winreg.Open(winreg.CurrentUser, uiRegPath, false)
	if err != nil {
		return "acrylic"
	}
	defer key.Close()
	if v, ok := key.GetStringValue("Backdrop"); ok {
		return normalizeBackdropMode(v)
	}
	return "acrylic"
}

func saveWindowBackdrop(mode string) error {
	mode = normalizeBackdropMode(mode)
	key, err := winreg.Create(winreg.CurrentUser, uiRegPath, true)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue("Backdrop", mode)
}

func loadSidebarCollapsed() bool {
	key, err := winreg.Open(winreg.CurrentUser, uiRegPath, false)
	if err != nil {
		return false
	}
	defer key.Close()
	if v, ok := key.GetDWORD("SidebarCollapsed"); ok {
		return v != 0
	}
	return false
}

func saveSidebarCollapsed(collapsed bool) error {
	key, err := winreg.Create(winreg.CurrentUser, uiRegPath, true)
	if err != nil {
		return err
	}
	defer key.Close()
	var v uint32
	if collapsed {
		v = 1
	}
	return key.SetDWORD("SidebarCollapsed", v)
}

type minMaxInfo struct {
	Reserved     point
	MaxSize      point
	MaxPosition  point
	MinTrackSize point
	MaxTrackSize point
}

type settingsTrackMouseEvent struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

type settingsWindow struct {
	hwnd                uintptr
	dpi                 int
	themePref           string // 用户偏好：system / light / dark
	backdropPref        string // 用户偏好：acrylic / mica / solid
	activeBackdrop      string // 实际生效：acrylic / mica / solid
	micaSupported       bool   // 系统是否支持 Win11 DWM SystemBackdrop
	shown               bool
	sizeSaved           bool
	initialPage         string
	sidebarCollapsed    atomic.Bool
	dragDropEnabled     atomic.Bool
	hiddenIdle          atomic.Bool
	telemetryInFlight   atomic.Bool
	statePushSeq        atomic.Uint64
	wasMaximized        bool
	lastAppliedTheme    string
	lastAppliedBackdrop string
	lastAppliedComp     bool
	trackingMouse       bool
	curCursor           uintptr

	preloadMu       sync.Mutex
	preloadDone     chan struct{}
	preloadSnap     *uiStateSnapshot
	preloadNotice   *uiNoticePayload
	preloadConsumed bool

	titleBigIcon   uintptr // 标题栏图标（随窗口深浅主题重绘）
	titleSmallIcon uintptr
	titleIconLight bool

	devUIPath   string
	devStopCh   chan struct{}
	devStopOnce sync.Once

	wv *webview2.WebView

	dropTarget *fileDropTarget

	uiMu    sync.Mutex
	uiCalls []func()

	updMu sync.RWMutex
	updSt uiUpdateState
}

var activeSettingsWin *settingsWindow

func (w *settingsWindow) getUpdateState() uiUpdateState {
	w.updMu.RLock()
	defer w.updMu.RUnlock()
	return w.updSt
}

func (w *settingsWindow) setUpdateState(st uiUpdateState) {
	w.updMu.Lock()
	w.updSt = st
	w.updMu.Unlock()
}

func (w *settingsWindow) currentTheme() string {
	return resolveEffectiveTheme(w.themePref)
}

func isWindowsAppsDarkTheme() bool {
	return queryPersonalizeDWORD("AppsUseLightTheme", 1) == 0
}

func (w *settingsWindow) postUI(fn func()) {
	w.uiMu.Lock()
	w.uiCalls = append(w.uiCalls, fn)
	w.uiMu.Unlock()
	if w.hwnd != 0 {
		procPostMessageW.Call(w.hwnd, wmSettingsUICallback, 0, 0)
	}
}

func (w *settingsWindow) drainUI() {
	w.uiMu.Lock()
	calls := w.uiCalls
	w.uiCalls = nil
	w.uiMu.Unlock()
	for _, fn := range calls {
		fn()
	}
}

func (w *settingsWindow) sendJSON(v any) {
	if w.wv == nil || !w.wv.IsReady() {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	_ = w.wv.PostWebMessageAsJson(string(b))
}

func (w *settingsWindow) applyWindowBackdropAndTheme() {
	if w.hwnd == 0 {
		return
	}
	darkTheme := w.currentTheme() == "dark"
	var dark uint32
	if darkTheme {
		dark = 1
	}

	// 主题切换时同步重绘标题栏图标描边颜色
	if wantLight := !darkTheme; w.titleBigIcon != 0 && w.titleIconLight != wantLight {
		nb := CreateAppIconForTheme(int(scaleDIP(32, w.dpi)), wantLight)
		ns := CreateAppIconForTheme(int(scaleDIP(16, w.dpi)), wantLight)
		if nb != 0 && ns != 0 {
			DestroyIconHandle(w.titleBigIcon)
			DestroyIconHandle(w.titleSmallIcon)
			w.titleBigIcon, w.titleSmallIcon, w.titleIconLight = nb, ns, wantLight
			procSendMessageW.Call(w.hwnd, wmSetIcon, iconBig, nb)
			procSendMessageW.Call(w.hwnd, wmSetIcon, iconSmall, ns)
		} else {
			DestroyIconHandle(nb)
			DestroyIconHandle(ns)
		}
	}

	pref := normalizeBackdropMode(w.backdropPref)
	w.backdropPref = pref
	compReady := w.wv != nil && w.wv.IsComposition()

	active := "solid"
	if procDwmSetWindowAttribute.Find() == nil {
		procDwmSetWindowAttribute.Call(w.hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), 4)
		cornerPref := uint32(dwmwcpRound)
		procDwmSetWindowAttribute.Call(w.hwnd, dwmwaWindowCornerPreference, uintptr(unsafe.Pointer(&cornerPref)), 4)

		if pref != "solid" && (compReady || w.wv == nil) {
			var dwmType uint32 = dwmsbtTransientWindow // Acrylic (3)
			if pref == "mica" {
				dwmType = dwmsbtMainWindow // Mica (2)
			}
			if procDwmExtendFrameIntoClientArea.Find() == nil {
				margins := dwmMargins{Left: -1, Right: -1, Top: -1, Bottom: -1}
				procDwmExtendFrameIntoClientArea.Call(w.hwnd, uintptr(unsafe.Pointer(&margins)))
			}
			hr, _, _ := procDwmSetWindowAttribute.Call(w.hwnd, dwmwaSystemBackdropType, uintptr(unsafe.Pointer(&dwmType)), 4)
			if int32(hr) >= 0 {
				w.micaSupported = true
				if compReady {
					active = pref
				}
			} else {
				w.micaSupported = false
			}
		} else {
			none := uint32(dwmsbtNone)
			procDwmSetWindowAttribute.Call(w.hwnd, dwmwaSystemBackdropType, uintptr(unsafe.Pointer(&none)), 4)
			if procDwmExtendFrameIntoClientArea.Find() == nil {
				// 保留 1px 顶部 DWM 帧扩展，使纯色无边框模式下仍具备原生圆角与窗口阴影。
				margins := dwmMargins{Top: 1}
				procDwmExtendFrameIntoClientArea.Call(w.hwnd, uintptr(unsafe.Pointer(&margins)))
			}
		}
	}

	w.activeBackdrop = active
	w.lastAppliedTheme = w.currentTheme()
	w.lastAppliedBackdrop = pref
	w.lastAppliedComp = compReady
	if w.wv != nil && w.wv.IsReady() {
		w.applyWebViewBgColor(darkTheme)
	}
}

func (w *settingsWindow) applyWebViewBgColor(dark bool) {
	if w.wv == nil {
		return
	}
	if (w.activeBackdrop == "acrylic" || w.activeBackdrop == "mica") && w.wv.IsComposition() {
		w.wv.SetBackgroundColor(0, 0, 0, 0) // 全透明：原生透出 DWM 亚克力 / Mica
		return
	}
	if dark {
		w.wv.SetBackgroundColor(255, 32, 32, 32) // #202020 Win11 Dark base
	} else {
		w.wv.SetBackgroundColor(255, 243, 243, 243) // #F3F3F3 Win11 Light base
	}
}

func (w *settingsWindow) setThemeMode(mode string) (string, error) {
	mode = normalizeThemeMode(mode)
	if err := saveWindowThemeMode(mode); err != nil {
		return w.currentTheme(), err
	}
	done := make(chan string, 1)
	w.postUI(func() {
		w.themePref = mode
		w.applyWindowBackdropAndTheme()
		eff := w.currentTheme()
		w.sendJSON(rpcEvent{Event: "themeChanged", Data: map[string]any{
			"themeMode":      w.themePref,
			"theme":          eff,
			"micaSupported":  w.micaSupported,
			"backdrop":       w.backdropPref,
			"activeBackdrop": w.activeBackdrop,
			"isComposition":  w.wv != nil && w.wv.IsComposition(),
		}})
		done <- eff
	})
	return <-done, nil
}

func (w *settingsWindow) setBackdropMode(mode string) (string, error) {
	mode = normalizeBackdropMode(mode)
	if err := saveWindowBackdrop(mode); err != nil {
		return w.activeBackdrop, err
	}
	done := make(chan string, 1)
	w.postUI(func() {
		w.backdropPref = mode
		w.applyWindowBackdropAndTheme()
		w.sendJSON(rpcEvent{Event: "themeChanged", Data: map[string]any{
			"themeMode":      w.themePref,
			"theme":          w.currentTheme(),
			"micaSupported":  w.micaSupported,
			"backdrop":       w.backdropPref,
			"activeBackdrop": w.activeBackdrop,
			"isComposition":  w.wv != nil && w.wv.IsComposition(),
		}})
		done <- w.activeBackdrop
	})
	return <-done, nil
}

func (w *settingsWindow) setSidebarCollapsed(collapsed bool) error {
	if err := saveSidebarCollapsed(collapsed); err != nil {
		return err
	}
	w.sidebarCollapsed.Store(collapsed)
	return nil
}

func (w *settingsWindow) stopDevWatcher() {
	w.devStopOnce.Do(func() {
		if w.devStopCh != nil {
			close(w.devStopCh)
		}
	})
}

func (w *settingsWindow) startDevUIWatcher() {
	if w.devUIPath == "" {
		return
	}
	w.devStopCh = make(chan struct{})
	path := w.devUIPath
	stopCh := w.devStopCh

	go func() {
		defer recoverAndLogPanic("settings-dev-watcher")
		var lastMod time.Time
		var lastSize int64 = -1
		if st, err := os.Stat(path); err == nil {
			lastMod = st.ModTime()
			lastSize = st.Size()
		}

		ticker := time.NewTicker(devWatchInterval)
		defer ticker.Stop()

		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				st, err := os.Stat(path)
				if err != nil {
					continue
				}
				if st.ModTime().Equal(lastMod) && st.Size() == lastSize {
					continue
				}
				// 防抖：等待编辑器完成写入/原子替换
				select {
				case <-stopCh:
					return
				case <-time.After(devReloadDebounce):
				}
				if st2, err2 := os.Stat(path); err2 == nil {
					st = st2
				}
				rawBytes, err := os.ReadFile(path)
				if err != nil || len(rawBytes) == 0 {
					continue
				}
				lastMod = st.ModTime()
				lastSize = st.Size()
				rawHTML := string(rawBytes)
				applog.Infof("ui", "dev hot-reload: %s (%d bytes)", path, len(rawBytes))
				fmt.Printf("[dev %s] WebUI 热重载 (%d bytes)\n", time.Now().Format("15:04:05"), len(rawBytes))
				w.postUI(func() {
					if w.wv == nil || !w.wv.IsReady() {
						return
					}
					rendered := prepareSettingsHTML(rawHTML, w.currentTheme(), w.activeBackdrop, w.sidebarCollapsed.Load())
					if err := w.wv.NavigateToString(rendered); err != nil {
						applog.Warnf("ui", "dev hot-reload failed: %v", err)
						fmt.Fprintf(os.Stderr, "[dev] WebUI 热重载失败: %v\n", err)
					}
				})
			}
		}
	}()
}

func (w *settingsWindow) forwardMouseMessage(hwnd uintptr, message uint32, wParam, lParam uintptr) bool {
	if w.wv == nil || !w.wv.IsComposition() {
		return false
	}
	x := int32(int16(lParam & 0xFFFF))
	y := int32(int16((lParam >> 16) & 0xFFFF))
	virtualKeys := uint32(wParam & 0xFFFF)
	var mouseData uint32

	switch message {
	case wmMouseMove:
		if !w.trackingMouse {
			w.trackingMouse = true
			tme := settingsTrackMouseEvent{
				CbSize:    uint32(unsafe.Sizeof(settingsTrackMouseEvent{})),
				DwFlags:   tmeLeave,
				HwndTrack: hwnd,
			}
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
		}
	case wmMouseLeave:
		w.trackingMouse = false
		w.wv.SendMouseInput(message, 0, 0, 0, 0)
		return true
	case wmLButtonDown:
		procSetCapture.Call(hwnd)
	case wmLButtonUpMsg:
		procReleaseCapture.Call()
	case wmMouseWheel, wmMouseHWheel:
		pt := point{X: x, Y: y}
		procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		x, y = pt.X, pt.Y
		mouseData = uint32(uint16(wParam >> 16))
	case wmLButtonDblClk, wmRButtonDown, wmRButtonUpMsg, wmRButtonDblClk, wmMButtonDown, wmMButtonUp, wmMButtonDblClk:
		// 直接使用客户区坐标与 virtualKeys 转发
	default:
		return false
	}

	w.wv.SendMouseInput(message, virtualKeys, mouseData, x, y)
	return true
}

func (w *settingsWindow) syncWebViewBounds() {
	if w.hwnd == 0 || w.wv == nil || !w.wv.IsReady() {
		return
	}
	var rc rect
	if ret, _, _ := procGetClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&rc))); ret != 0 {
		w.wv.SetBounds(webview2.Rect{
			Left:   rc.Left,
			Top:    rc.Top,
			Right:  rc.Right,
			Bottom: rc.Bottom,
		})
	}
}

func (w *settingsWindow) persistCurrentWindowSize() {
	if w.sizeSaved || w.hwnd == 0 {
		return
	}
	w.sizeSaved = true

	dpi := w.dpi
	if procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(w.hwnd); d >= 96 {
			dpi = int(d)
		}
	}

	var rc rect
	var gotRect bool
	if procGetWindowPlacement.Find() == nil {
		var wp windowPlacement
		wp.Length = uint32(unsafe.Sizeof(wp))
		if ret, _, _ := procGetWindowPlacement.Call(w.hwnd, uintptr(unsafe.Pointer(&wp))); ret != 0 {
			rc = wp.RcNormalPosition
			gotRect = rc.Right > rc.Left && rc.Bottom > rc.Top
		}
	}
	if !gotRect {
		if ret, _, _ := procGetWindowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&rc))); ret != 0 {
			gotRect = rc.Right > rc.Left && rc.Bottom > rc.Top
		}
	}
	if !gotRect {
		return
	}
	wDIP := pixelsToDIP(rc.Right-rc.Left, dpi)
	hDIP := pixelsToDIP(rc.Bottom-rc.Top, dpi)
	if wDIP < settingsMinWidthDIP || hDIP < settingsMinHeightDIP {
		return
	}
	if err := saveWindowSizeDIP(wDIP, hDIP); err != nil {
		applog.Warnf("ui", "save window size failed: %v", err)
	}
}

func (w *settingsWindow) startPreloadState(themeMode, theme, backdrop, activeBackdrop, page string, sidebarCollapsed, devMode bool) {
	w.preloadDone = make(chan struct{})
	upd := w.getUpdateState()
	go func() {
		defer recoverAndLogPanic("settings-preload-state")
		defer close(w.preloadDone)
		snap := collectUIState(themeMode, theme, w.micaSupported, backdrop, activeBackdrop, true, page, sidebarCollapsed, devMode, false, upd)
		notice := consumePendingUINotice()
		w.preloadMu.Lock()
		w.preloadSnap = &snap
		w.preloadNotice = notice
		w.preloadMu.Unlock()
	}()
}

// takePreloadedState 获取与 WebView2 启动并行采集的首屏快照；wait=false 时非阻塞（用于 OnReady 直接内联注入 HTML）。
func (w *settingsWindow) takePreloadedState(wait bool) (*uiStateSnapshot, *uiNoticePayload) {
	if w.preloadDone == nil {
		return nil, nil
	}
	if wait {
		<-w.preloadDone
	} else {
		select {
		case <-w.preloadDone:
		default:
			return nil, nil
		}
	}
	w.preloadMu.Lock()
	defer w.preloadMu.Unlock()
	if w.preloadConsumed || w.preloadSnap == nil {
		return nil, nil
	}
	w.preloadConsumed = true
	snap := *w.preloadSnap
	snap.ThemeMode = normalizeThemeMode(w.themePref)
	snap.Theme = w.currentTheme()
	snap.MicaSupported = w.micaSupported
	snap.Backdrop = normalizeBackdropMode(w.backdropPref)
	snap.ActiveBackdrop = w.activeBackdrop
	if w.wv != nil {
		snap.IsComposition = w.wv.IsComposition()
	}
	snap.InitialPage = w.initialPage
	snap.SidebarCollapsed = w.sidebarCollapsed.Load()
	snap.Maximized = isWindowZoomed(w.hwnd)
	notice := w.preloadNotice
	w.preloadSnap = nil
	w.preloadNotice = nil
	return &snap, notice
}

func (w *settingsWindow) revealWindow() {
	if w.shown || w.hwnd == 0 {
		return
	}
	w.shown = true
	w.hiddenIdle.Store(false)
	procKillTimer.Call(w.hwnd, timerSettingsShowFallbackID)
	w.syncWebViewBounds()
	// 使用 SW_SHOW 而非 SW_SHOWNORMAL，避免受父进程 STARTUPINFO.wShowWindow 影响。
	procShowWindow.Call(w.hwnd, swShow)
	procSetForegroundWindow.Call(w.hwnd)
	if w.wv != nil && w.wv.IsComposition() {
		w.wv.MoveFocus()
	}
}

func (w *settingsWindow) hideToKeepalive() {
	if w.hwnd == 0 || w.hiddenIdle.Load() {
		return
	}
	w.persistCurrentWindowSize()
	w.wasMaximized = isWindowZoomed(w.hwnd)
	w.hiddenIdle.Store(true)
	procKillTimer.Call(w.hwnd, timerSettingsShowFallbackID)
	procKillTimer.Call(w.hwnd, timerSettingsPollID)
	if w.wv != nil {
		w.wv.SetVisible(false)
	}
	procShowWindow.Call(w.hwnd, swHide)
	procSetTimer.Call(w.hwnd, timerSettingsIdleExitID, settingsIdleKeepaliveMs, 0)
	if procSetProcessWorkingSetSize.Find() == nil {
		procSetProcessWorkingSetSize.Call(^uintptr(0), ^uintptr(0), ^uintptr(0))
	}
	applog.Infof("ui", "settings window hidden for keepalive (5m)")
}

func (w *settingsWindow) reopenFromKeepalive(pageParam uintptr) {
	if w.hwnd == 0 {
		return
	}
	wasHidden := w.hiddenIdle.Swap(false)
	procKillTimer.Call(w.hwnd, timerSettingsIdleExitID)
	procKillTimer.Call(w.hwnd, timerSettingsShowFallbackID)
	procSetTimer.Call(w.hwnd, timerSettingsPollID, 5000, 0)

	curTheme := w.currentTheme()
	curBackdrop := normalizeBackdropMode(w.backdropPref)
	curComp := w.wv != nil && w.wv.IsComposition()
	if curTheme != w.lastAppliedTheme || curBackdrop != w.lastAppliedBackdrop || curComp != w.lastAppliedComp {
		w.applyWindowBackdropAndTheme()
	}
	if w.wv != nil {
		w.wv.SetVisible(true)
	}
	if wasHidden {
		if w.wasMaximized {
			procShowWindow.Call(w.hwnd, swMaximize)
		} else {
			procShowWindow.Call(w.hwnd, swShow)
		}
	} else if ret, _, _ := procIsIconic.Call(w.hwnd); ret != 0 {
		procShowWindow.Call(w.hwnd, swRestore)
	} else {
		procShowWindow.Call(w.hwnd, swShow)
	}
	w.shown = true
	w.syncWebViewBounds()
	procSetForegroundWindow.Call(w.hwnd)
	if w.wv != nil && w.wv.IsComposition() {
		w.wv.MoveFocus()
	}
	if pageParam > 0 {
		page := pageIDToName(pageParam - 1)
		w.initialPage = page
		w.sendJSON(rpcEvent{Event: "navigate", Data: map[string]string{"page": page}})
	}
	w.pushStateAsync()
}

func (w *settingsWindow) pushTelemetryPollAsync() {
	if !w.telemetryInFlight.CompareAndSwap(false, true) {
		return
	}
	seq := w.statePushSeq.Load()
	go func() {
		defer recoverAndLogPanic("settings-telemetry-poll")
		defer w.telemetryInFlight.Store(false)
		patch := collectLiveTelemetryPatch()
		w.postUI(func() {
			if w.hiddenIdle.Load() || w.statePushSeq.Load() != seq {
				return
			}
			w.sendJSON(rpcEvent{Event: "statePatch", Data: patch})
		})
	}()
}

func (w *settingsWindow) pushReloadAsync(mask uintptr) {
	// 若仅为单模块提权刷新（BIOS / HPD / OSD / Flip），跳过全量硬件轮询，毫秒级局部推送与弹窗
	if mask != 0 && (mask&reloadMaskTargeted) != 0 && (mask&^reloadMaskTargeted) == 0 {
		go func() {
			defer recoverAndLogPanic("settings-push-patch")
			patch := collectTargetedPatch(mask)
			notice := consumePendingUINotice()
			w.postUI(func() {
				w.sendJSON(rpcEvent{Event: "statePatch", Data: patch})
				if notice != nil {
					w.sendJSON(rpcEvent{Event: "notice", Data: notice})
				}
			})
		}()
		return
	}
	w.pushStateAsync()
}

func (w *settingsWindow) pushStateAsync() {
	seq := w.statePushSeq.Add(1)
	themeMode := normalizeThemeMode(w.themePref)
	theme := w.currentTheme()
	mica := w.micaSupported
	backdrop := w.backdropPref
	activeBackdrop := w.activeBackdrop
	isComp := w.wv != nil && w.wv.IsComposition()
	page := w.initialPage
	sidebarCollapsed := w.sidebarCollapsed.Load()
	devMode := w.devUIPath != ""
	maximized := isWindowZoomed(w.hwnd)
	upd := w.getUpdateState()
	go func() {
		defer recoverAndLogPanic("settings-push-state")
		snap := collectUIState(themeMode, theme, mica, backdrop, activeBackdrop, isComp, page, sidebarCollapsed, devMode, maximized, upd)
		notice := consumePendingUINotice()
		w.postUI(func() {
			if notice != nil {
				w.sendJSON(rpcEvent{Event: "notice", Data: notice})
			}
			// 若采集期间已有更新一轮推送或发生了前端写操作，丢弃陈旧快照，避免界面出现 b -> a -> b 闪回
			if w.statePushSeq.Load() != seq {
				return
			}
			w.sendJSON(rpcEvent{Event: "stateChanged", Data: snap})
		})
	}()
}

func isStateMutatingRPC(method string) bool {
	return strings.HasPrefix(method, "set") ||
		strings.HasPrefix(method, "toggle") ||
		strings.HasPrefix(method, "save") ||
		strings.HasPrefix(method, "delete")
}

func (w *settingsWindow) onWebMessage(raw string) {
	var req rpcRequest
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		applog.Warnf("ui", "invalid webview message: %v", err)
		return
	}
	if req.Type == "ready" {
		w.revealWindow()
		return
	}
	if req.Type == "pageChanged" && req.Page != "" {
		w.initialPage = pageIDToName(pageNameToID(req.Page))
		return
	}
	if req.Method == "" {
		return
	}
	go func(r rpcRequest) {
		defer recoverAndLogPanic("settings-rpc")
		mut := isStateMutatingRPC(r.Method)
		if mut {
			w.statePushSeq.Add(1)
		}
		data, err := w.handleRPC(r)
		if mut {
			w.statePushSeq.Add(1)
		}
		resp := rpcResponse{ID: r.ID, OK: err == nil, Data: data}
		if err != nil {
			resp.Error = err.Error()
		}
		w.postUI(func() {
			w.sendJSON(resp)
		})
	}(req)
}

func webviewUserDataDir(devMode bool) string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	sub := "WebView2"
	if devMode {
		sub = "WebView2Dev"
	}
	dir := filepath.Join(base, "ThinkBookTools", sub)
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func settingsWorkAreaAndDPI() (rect, int) {
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	rcPt := rect{Left: pt.X, Top: pt.Y, Right: pt.X + 1, Bottom: pt.Y + 1}
	hMon, _, _ := procMonitorFromRect.Call(uintptr(unsafe.Pointer(&rcPt)), monitorDefaultToNearest)
	dpi := 96
	work := rect{Left: 0, Top: 0, Right: 1280, Bottom: 800}
	if hMon != 0 {
		var mi monitorInfo
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if ret, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); ret != 0 {
			work = mi.RcWork
		}
		if procGetDpiForMonitor.Find() == nil {
			var dx, dy uint32
			if hr, _, _ := procGetDpiForMonitor.Call(hMon, mdtEffectiveDPI, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); hr == 0 && dx >= 96 {
				dpi = int(dx)
			}
		}
	}
	return work, dpi
}

func settingsWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	w := activeSettingsWin
	if w != nil {
		if ipcForceCloseMsg != 0 && message == ipcForceCloseMsg {
			procDestroyWindow.Call(hwnd)
			return 0
		}
		if ipcRevealMsg != 0 && message == ipcRevealMsg {
			w.reopenFromKeepalive(wParam)
			return 0
		}
		if ipcReloadMsg != 0 && message == ipcReloadMsg {
			if !w.hiddenIdle.Load() {
				w.pushReloadAsync(wParam)
			}
			return 0
		}
		if ipcNavigateMsg != 0 && message == ipcNavigateMsg {
			page := pageIDToName(wParam)
			w.initialPage = page
			w.sendJSON(rpcEvent{Event: "navigate", Data: map[string]string{"page": page}})
			return 0
		}

		switch message {
		case wmSettingsUICallback:
			w.drainUI()
			return 0

		case wmNcCalcSize:
			if wParam != 0 && lParam != 0 {
				params := (*ncCalcSizeParams)(*(*unsafe.Pointer)(unsafe.Pointer(&lParam)))
				if isWindowZoomed(hwnd) {
					if procMonitorFromWindow.Find() == nil {
						if hMon, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultToNearest); hMon != 0 {
							var mi monitorInfo
							mi.CbSize = uint32(unsafe.Sizeof(mi))
							if ret, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); ret != 0 {
								params.Rgrc[0] = mi.RcWork
								return 0
							}
						}
					}
					padX, padY := settingsFrameThickness(w.dpi)
					params.Rgrc[0].Left += padX
					params.Rgrc[0].Right -= padX
					params.Rgrc[0].Top += padY
					params.Rgrc[0].Bottom -= padY
					return 0
				}
				padX, padY := settingsFrameThickness(w.dpi)
				params.Rgrc[0].Left += padX
				params.Rgrc[0].Right -= padX
				params.Rgrc[0].Bottom -= padY
				return 0
			}

		case wmNcHitTest:
			defHit, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
			if defHit != htClient {
				return defHit
			}
			pt := point{
				X: int32(int16(lParam & 0xFFFF)),
				Y: int32(int16((lParam >> 16) & 0xFFFF)),
			}
			procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
			var rc rect
			procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			return hitTestSettingsTitlebar(pt.X, pt.Y, rc.Right-rc.Left, w.dpi, isWindowZoomed(hwnd))

		case wmSize:
			w.syncWebViewBounds()
			w.sendJSON(rpcEvent{Event: "windowStateChanged", Data: map[string]any{
				"maximized": wParam == sizeMaximized || isWindowZoomed(hwnd),
			}})
			return 0

		case wmMove:
			if w.wv != nil {
				w.wv.NotifyParentWindowPositionChanged()
			}
			return 0

		case wmGetMinMaxInfo:
			if lParam != 0 {
				mmi := (*minMaxInfo)(*(*unsafe.Pointer)(unsafe.Pointer(&lParam)))
				mmi.MinTrackSize.X = scaleDIP(settingsMinWidthDIP, w.dpi)
				mmi.MinTrackSize.Y = scaleDIP(settingsMinHeightDIP, w.dpi)
				if procMonitorFromWindow.Find() == nil {
					if hMon, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultToNearest); hMon != 0 {
						var mi monitorInfo
						mi.CbSize = uint32(unsafe.Sizeof(mi))
						if ret, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); ret != 0 {
							mmi.MaxPosition.X = mi.RcWork.Left - mi.RcMonitor.Left
							mmi.MaxPosition.Y = mi.RcWork.Top - mi.RcMonitor.Top
							mmi.MaxSize.X = mi.RcWork.Right - mi.RcWork.Left
							mmi.MaxSize.Y = mi.RcWork.Bottom - mi.RcWork.Top
						}
					}
				}
				return 0
			}

		case wmDpiChanged:
			newDPI := int(uint16(wParam & 0xFFFF))
			if newDPI >= 96 {
				w.dpi = newDPI
			}
			if lParam != 0 {
				var sug rect
				if ret, _, _ := procCopyRect.Call(uintptr(unsafe.Pointer(&sug)), lParam); ret != 0 {
					procSetWindowPos.Call(
						hwnd, 0,
						uintptr(sug.Left), uintptr(sug.Top),
						uintptr(sug.Right-sug.Left), uintptr(sug.Bottom-sug.Top),
						uintptr(swpNoZOrder|swpNoActivate),
					)
				}
			}
			w.syncWebViewBounds()
			return 0

		case wmSettingChange:
			w.applyWindowBackdropAndTheme()
			w.sendJSON(rpcEvent{Event: "themeChanged", Data: map[string]any{
				"themeMode":      w.themePref,
				"theme":          w.currentTheme(),
				"micaSupported":  w.micaSupported,
				"backdrop":       w.backdropPref,
				"activeBackdrop": w.activeBackdrop,
				"isComposition":  w.wv != nil && w.wv.IsComposition(),
			}})
			return 0

		case wmSetFocus:
			if w.wv != nil && w.wv.IsComposition() {
				w.wv.MoveFocus()
				return 0
			}

		case wmActivate:
			active := uint16(wParam&0xFFFF) != waInactive
			if active && w.wv != nil && w.wv.IsComposition() {
				w.wv.MoveFocus()
			}
			w.sendJSON(rpcEvent{Event: "windowStateChanged", Data: map[string]any{
				"active": active,
			}})

		case wmSetCursor:
			if w.wv != nil && w.wv.IsComposition() && uint16(lParam&0xFFFF) == htClient {
				cur := w.curCursor
				if cur == 0 {
					cur = w.wv.Cursor()
				}
				if cur != 0 {
					procSetCursor.Call(cur)
					return 1
				}
			}

		case wmMouseMove, wmMouseLeave, wmLButtonDown, wmLButtonUpMsg, wmLButtonDblClk,
			wmRButtonDown, wmRButtonUpMsg, wmRButtonDblClk, wmMButtonDown, wmMButtonUp, wmMButtonDblClk,
			wmMouseWheel, wmMouseHWheel:
			if w.forwardMouseMessage(hwnd, message, wParam, lParam) {
				return 0
			}

		case wmDisplayChange:
			if !w.hiddenIdle.Load() {
				w.pushStateAsync()
			}
			return 0

		case wmPowerBroadcast:
			if !w.hiddenIdle.Load() {
				w.pushStateAsync()
			}
			return 1

		case wmTimer:
			if wParam == timerSettingsShowFallbackID {
				w.revealWindow()
				return 0
			}
			if wParam == timerSettingsIdleExitID {
				procKillTimer.Call(hwnd, timerSettingsIdleExitID)
				if w.hiddenIdle.Load() {
					applog.Infof("ui", "settings window idle keepalive expired (5m), exiting to release memory")
					procDestroyWindow.Call(hwnd)
				}
				return 0
			}
			if wParam == timerSettingsPollID {
				if !w.hiddenIdle.Load() && w.shown {
					if ret, _, _ := procIsIconic.Call(hwnd); ret == 0 {
						w.pushTelemetryPollAsync()
					}
				}
				return 0
			}

		case wmSysKeyDown:
			if wParam == vkF4 {
				procPostMessageW.Call(hwnd, wmClose, 0, 0)
				return 0
			}

		case wmEndSession:
			if wParam != 0 {
				procDestroyWindow.Call(hwnd)
			}
			return 0

		case wmClose:
			// 点击关闭按钮改为隐藏保活 5 分钟，期间再次点击托盘秒开；超时或托盘退出时自动销毁进程。
			w.hideToKeepalive()
			return 0

		case wmDestroy:
			if !w.hiddenIdle.Load() {
				w.persistCurrentWindowSize()
			}
			w.stopDevWatcher()
			procKillTimer.Call(hwnd, timerSettingsShowFallbackID)
			procKillTimer.Call(hwnd, timerSettingsPollID)
			procKillTimer.Call(hwnd, timerSettingsIdleExitID)
			if w.wv != nil {
				w.wv.Close()
				w.wv = nil
			}
			procPostQuitMessage.Call(0)
			return 0
		}
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

// runSettingsWindow 运行独立的 WinUI 3 风格设置窗口（按需子进程入口）。
func runSettingsWindow(initialPage string) (exitCode int) {
	_ = applog.Init()
	defer applog.Close()
	defer func() {
		if r := recover(); r != nil {
			writeCrashRecord("settings-window", r, debug.Stack())
			exitCode = 1
		}
	}()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	enableDPIAwareness()
	ensureIPCMessages()

	if focusExistingSettingsWindow(initialPage) {
		return 0
	}

	uninitCOM, err := webview2.InitCOMSTA()
	if err != nil {
		showMessageBox("ThinkBook Tools", "初始化窗口组件失败：\n"+err.Error(), mbOK|mbIconError)
		return 1
	}
	defer uninitCOM()

	devUIPath := resolveDevUIPath()
	htmlContent, err := readSettingsHTML(devUIPath)
	if err != nil {
		showMessageBox("ThinkBook Tools", "加载界面资源失败：\n"+err.Error(), mbOK|mbIconError)
		return 1
	}
	savedThemeMode := loadWindowThemeMode()
	initTheme := resolveEffectiveTheme(savedThemeMode)
	savedSidebarCollapsed := loadSidebarCollapsed()

	work, dpi := settingsWorkAreaAndDPI()
	initWDIP, initHDIP := loadSavedWindowSizeDIP()
	winW := scaleDIP(initWDIP, dpi)
	winH := scaleDIP(initHDIP, dpi)
	if maxW := (work.Right - work.Left) - scaleDIP(48, dpi); maxW > 400 && winW > maxW {
		winW = maxW
	}
	if maxH := (work.Bottom - work.Top) - scaleDIP(48, dpi); maxH > 360 && winH > maxH {
		winH = maxH
	}
	posX := work.Left + ((work.Right-work.Left)-winW)/2
	posY := work.Top + ((work.Bottom-work.Top)-winH)/2

	iconLight := initTheme != "dark"
	bigIcon := CreateAppIconForTheme(int(scaleDIP(32, dpi)), iconLight)
	smallIcon := CreateAppIconForTheme(int(scaleDIP(16, dpi)), iconLight)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString(currentSettingsWindowClassName())
	titleText := "ThinkBook Tools"
	if devUIPath != "" {
		titleText = "ThinkBook Tools [DEV]"
	}
	title, _ := syscall.UTF16PtrFromString(titleText)
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)

	blackBrush, _, _ := procGetStockObject.Call(blackBrushIndex)
	wc := wndClassEx{
		CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		Style:         csDblClks,
		LpfnWndProc:   syscall.NewCallback(settingsWndProc),
		HInstance:     hInst,
		HIcon:         bigIcon,
		HIconSm:       smallIcon,
		HCursor:       cursor,
		HbrBackground: blackBrush,
		LpszClassName: clsName,
	}
	atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		showMessageBox("ThinkBook Tools", fmt.Sprintf("注册设置窗口类失败：%v", err), mbOK|mbIconError)
		return 1
	}

	page := pageIDToName(pageNameToID(initialPage))
	sw := &settingsWindow{
		dpi:            dpi,
		themePref:      savedThemeMode,
		backdropPref:   loadWindowBackdrop(),
		activeBackdrop: "solid",
		initialPage:    page,
		devUIPath:      devUIPath,
	}
	sw.sidebarCollapsed.Store(savedSidebarCollapsed)
	sw.dragDropEnabled.Store(loadFileLockerDragDrop())
	sw.titleBigIcon = bigIcon
	sw.titleSmallIcon = smallIcon
	sw.titleIconLight = iconLight
	defer func() {
		DestroyIconHandle(sw.titleBigIcon)
		DestroyIconHandle(sw.titleSmallIcon)
	}()
	activeSettingsWin = sw
	defer func() {
		sw.stopDevWatcher()
		activeSettingsWin = nil
	}()

	hwnd, _, err := procCreateWindowExW.Call(
		uintptr(wsExAppWindow),
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(title)),
		uintptr(settingsWindowStyle),
		uintptr(posX), uintptr(posY), uintptr(winW), uintptr(winH),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		showMessageBox("ThinkBook Tools", fmt.Sprintf("创建设置窗口失败：%v", err), mbOK|mbIconError)
		return 1
	}
	sw.hwnd = hwnd
	if sw.dragDropEnabled.Load() {
		registerFileDropTarget(sw)
	}
	procSendMessageW.Call(hwnd, wmSetIcon, iconBig, bigIcon)
	procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, smallIcon)
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, uintptr(swpFrameChanged|swpNoMove|swpNoSize|swpNoZOrder|swpNoActivate))

	sw.applyWindowBackdropAndTheme()
	// 与 WebView2 冷启动完全并行预采集首屏硬件快照，减少首次打开等待时间。
	sw.startPreloadState(savedThemeMode, initTheme, sw.backdropPref, sw.activeBackdrop, page, savedSidebarCollapsed, devUIPath != "")

	var clientRC rect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&clientRC)))

	devTools := os.Getenv("THINKBOOK_WEBVIEW2_DEVTOOLS") == "1" || devUIPath != ""
	wv, err := webview2.CreateAsync(hwnd, webview2.Options{
		UserDataFolder:      webviewUserDataDir(devUIPath != ""),
		InitialBounds:       webview2.Rect{Left: clientRC.Left, Top: clientRC.Top, Right: clientRC.Right, Bottom: clientRC.Bottom},
		UseComposition:      true,
		TransparentBg:       false,
		DisableDevTools:     !devTools,
		DisableContextMenu:  !devTools,
		DisableExternalDrop: true,
		OnCursorChanged: func(hCursor uintptr) {
			sw.curCursor = hCursor
			if hCursor != 0 {
				procSetCursor.Call(hCursor)
			}
		},
		OnReady: func(w *webview2.WebView) {
			sw.wv = w
			if !w.IsComposition() && w.CompositionError() != nil {
				applog.Infof("ui", "WebView2 composition unavailable, fallback to HWND mode: %v", w.CompositionError())
			}
			sw.applyWindowBackdropAndTheme()
			sw.syncWebViewBounds()
			initSnap, initNotice := sw.takePreloadedState(false)
			renderedHTML := prepareSettingsHTMLWithBootstrap(htmlContent, initTheme, sw.activeBackdrop, savedSidebarCollapsed, initSnap, initNotice)
			if navErr := w.NavigateToString(renderedHTML); navErr != nil {
				applog.Warnf("ui", "NavigateToString failed: %v", navErr)
				showMessageBox("ThinkBook Tools", "加载界面失败：\n"+navErr.Error(), mbOK|mbIconError)
				procDestroyWindow.Call(hwnd)
				return
			}
			sw.startDevUIWatcher()
		},
		OnError: func(e error) {
			applog.Warnf("ui", "WebView2 init error: %v", e)
			showMessageBox("ThinkBook Tools", "初始化 WebView2 窗口失败：\n"+e.Error(), mbOK|mbIconError)
			procDestroyWindow.Call(hwnd)
		},
		OnMessage: sw.onWebMessage,
	})
	if err != nil {
		procDestroyWindow.Call(hwnd)
		if errors.Is(err, webview2.ErrRuntimeNotFound) {
			ans := showMessageBox(
				"ThinkBook Tools - 需要 WebView2 运行时",
				err.Error()+"\n\n右键托盘图标仍可正常使用所有快捷控制。\n是否前往微软官网下载 WebView2 Runtime？",
				mbYesNo|mbIconInformation,
			)
			if ans == idYes {
				openExternalURL("https://developer.microsoft.com/microsoft-edge/webview2/")
			}
		} else {
			showMessageBox("ThinkBook Tools", "启动设置窗口失败：\n"+err.Error(), mbOK|mbIconError)
		}
		return 1
	}
	sw.wv = wv

	// 注册电源广播通知，插拔电时设置窗口即时刷新。
	if procRegisterPowerSettingNotification.Find() == nil {
		hPowerNotif, _, _ := procRegisterPowerSettingNotification.Call(
			hwnd,
			uintptr(unsafe.Pointer(&hw.ACDCPowerSourceGUID)),
			deviceNotifyWindowHdl,
		)
		if hPowerNotif != 0 && procUnregisterPowerSettingNotif.Find() == nil {
			defer procUnregisterPowerSettingNotif.Call(hPowerNotif)
		}
	}

	// 订阅 \\.\EnergyDrv 硬件事件（Fn+Space / Fn+Esc / F4 等），按键变化时毫秒级刷新界面
	if vpcWatcher, vpcErr := hw.StartVPCEventWatcher(func(ev hw.VPCEvent) {
		applog.Debugf("ui", "vpc hardware event mask=0x%08X", ev.Mask)
		// 短暂等待 EC/系统完成状态写入后再推送最新快照
		time.AfterFunc(120*time.Millisecond, func() {
			if activeSettingsWin == sw && !sw.hiddenIdle.Load() {
				sw.pushStateAsync()
			}
		})
	}); vpcErr == nil {
		defer vpcWatcher.Stop()
	}

	// 兜底显示定时器（2500ms 仅防异常死等；正常由前端首帧绘制完成后双 rAF 精准触发 ready，避免先闪空框）+ 5 秒静默状态轮询。
	procSetTimer.Call(hwnd, timerSettingsShowFallbackID, settingsShowFallbackMs, 0)
	procSetTimer.Call(hwnd, timerSettingsPollID, 5000, 0)

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	revokeFileDropTarget(sw)
	return 0
}
