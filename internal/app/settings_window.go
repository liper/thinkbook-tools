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
	"syscall"
	"unsafe"

	"thinkbook-tools/internal/applog"
	"thinkbook-tools/internal/hw"
	"thinkbook-tools/internal/webview2"
	"thinkbook-tools/internal/winreg"
)

//go:embed webui/index.html
var webuiFS embed.FS

const (
	wsOverlappedWindow = 0x00CF0000
	wsClipChildren     = 0x02000000

	wmSize          = 0x0005
	wmMove          = 0x0003
	wmGetMinMaxInfo = 0x0024
	wmSetIcon       = 0x0080
	wmLButtonUpMsg  = 0x0202
	wmRButtonUpMsg  = 0x0205
	wmRButtonDblClk = 0x0206
	wmMButtonDown   = 0x0207
	wmMButtonUp     = 0x0208
	wmMButtonDblClk = 0x0209
	wmMouseHWheel   = 0x020E

	iconSmall = 0
	iconBig   = 1

	dwmsbtMainWindow = 2 // Windows 11 Mica

	blackBrushIndex = 4 // BLACK_BRUSH

	uiRegPath = `Software\ThinkBookTools\UI`

	wmSettingsUICallback = wmApp + 10

	timerSettingsShowFallbackID = 101
	timerSettingsPollID         = 102

	settingsDefaultWidthDIP   = 1000
	settingsDefaultHeightDIP  = 680
	settingsMinWidthDIP       = 700
	settingsMinHeightDIP      = 520
	settingsMaxSavedWidthDIP  = 3840
	settingsMaxSavedHeightDIP = 2160
)

var (
	procGetClientRect      = modUser32.NewProc("GetClientRect")
	procGetWindowPlacement = modUser32.NewProc("GetWindowPlacement")
	procGetStockObject     = modGdi32.NewProc("GetStockObject")
)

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
	hwnd           uintptr
	dpi            int
	themePref      string // 用户偏好：system / light / dark
	backdropPref   string // 用户偏好：acrylic / mica / solid
	activeBackdrop string // 实际生效：acrylic / mica / solid
	micaSupported  bool   // 系统是否支持 Win11 DWM SystemBackdrop
	shown          bool
	sizeSaved      bool
	initialPage    string
	trackingMouse  bool
	curCursor      uintptr

	wv *webview2.WebView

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

	pref := normalizeBackdropMode(w.backdropPref)
	w.backdropPref = pref
	compReady := w.wv != nil && w.wv.IsComposition()

	active := "solid"
	if procDwmSetWindowAttribute.Find() == nil {
		procDwmSetWindowAttribute.Call(w.hwnd, dwmwaUseImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), 4)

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
				zero := dwmMargins{}
				procDwmExtendFrameIntoClientArea.Call(w.hwnd, uintptr(unsafe.Pointer(&zero)))
			}
		}
	}

	w.activeBackdrop = active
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

func (w *settingsWindow) revealWindow() {
	if w.shown || w.hwnd == 0 {
		return
	}
	w.shown = true
	procKillTimer.Call(w.hwnd, timerSettingsShowFallbackID)
	w.syncWebViewBounds()
	// 使用 SW_SHOW 而非 SW_SHOWNORMAL，避免受父进程 STARTUPINFO.wShowWindow 影响。
	procShowWindow.Call(w.hwnd, swShow)
	procSetForegroundWindow.Call(w.hwnd)
}

func (w *settingsWindow) pushStateAsync() {
	themeMode := normalizeThemeMode(w.themePref)
	theme := w.currentTheme()
	mica := w.micaSupported
	backdrop := w.backdropPref
	activeBackdrop := w.activeBackdrop
	isComp := w.wv != nil && w.wv.IsComposition()
	page := w.initialPage
	upd := w.getUpdateState()
	go func() {
		defer recoverAndLogPanic("settings-push-state")
		snap := collectUIState(themeMode, theme, mica, backdrop, activeBackdrop, isComp, page, upd)
		w.postUI(func() {
			w.sendJSON(rpcEvent{Event: "stateChanged", Data: snap})
		})
	}()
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
	if req.Method == "" {
		return
	}
	go func(r rpcRequest) {
		defer recoverAndLogPanic("settings-rpc")
		data, err := w.handleRPC(r)
		resp := rpcResponse{ID: r.ID, OK: err == nil, Data: data}
		if err != nil {
			resp.Error = err.Error()
		}
		w.postUI(func() {
			w.sendJSON(resp)
		})
	}(req)
}

func webviewUserDataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "ThinkBookTools", "WebView2")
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
		if ipcReloadMsg != 0 && message == ipcReloadMsg {
			w.pushStateAsync()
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

		case wmSize:
			w.syncWebViewBounds()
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
			if uint16(wParam&0xFFFF) != waInactive && w.wv != nil && w.wv.IsComposition() {
				w.wv.MoveFocus()
			}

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
			w.pushStateAsync()
			return 0

		case wmPowerBroadcast:
			w.pushStateAsync()
			return 1

		case wmTimer:
			if wParam == timerSettingsShowFallbackID {
				w.revealWindow()
				return 0
			}
			if wParam == timerSettingsPollID {
				if ret, _, _ := procIsIconic.Call(hwnd); ret == 0 && w.shown {
					w.pushStateAsync()
				}
				return 0
			}

		case wmClose:
			w.persistCurrentWindowSize()

		case wmDestroy:
			w.persistCurrentWindowSize()
			procKillTimer.Call(hwnd, timerSettingsShowFallbackID)
			procKillTimer.Call(hwnd, timerSettingsPollID)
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

	htmlBytes, err := webuiFS.ReadFile("webui/index.html")
	if err != nil {
		showMessageBox("ThinkBook Tools", "加载内置界面资源失败：\n"+err.Error(), mbOK|mbIconError)
		return 1
	}
	htmlContent := string(htmlBytes)
	savedThemeMode := loadWindowThemeMode()
	initTheme := resolveEffectiveTheme(savedThemeMode)
	htmlContent = strings.Replace(htmlContent, `<html lang="zh-CN">`, `<html lang="zh-CN" data-theme="`+initTheme+`">`, 1)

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

	bigIcon := CreateAppIcon(int(scaleDIP(32, dpi)))
	smallIcon := CreateAppIcon(int(scaleDIP(16, dpi)))
	defer DestroyIconHandle(bigIcon)
	defer DestroyIconHandle(smallIcon)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString(settingsWindowClassName)
	title, _ := syscall.UTF16PtrFromString("ThinkBook Tools")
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
	}
	activeSettingsWin = sw
	defer func() { activeSettingsWin = nil }()

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsOverlappedWindow|wsClipChildren),
		uintptr(posX), uintptr(posY), uintptr(winW), uintptr(winH),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		showMessageBox("ThinkBook Tools", fmt.Sprintf("创建设置窗口失败：%v", err), mbOK|mbIconError)
		return 1
	}
	sw.hwnd = hwnd
	procSendMessageW.Call(hwnd, wmSetIcon, iconBig, bigIcon)
	procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, smallIcon)

	sw.applyWindowBackdropAndTheme()

	var clientRC rect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&clientRC)))

	devTools := os.Getenv("THINKBOOK_WEBVIEW2_DEVTOOLS") == "1"
	wv, err := webview2.CreateAsync(hwnd, webview2.Options{
		UserDataFolder:     webviewUserDataDir(),
		InitialBounds:      webview2.Rect{Left: clientRC.Left, Top: clientRC.Top, Right: clientRC.Right, Bottom: clientRC.Bottom},
		UseComposition:     true,
		TransparentBg:      false,
		DisableDevTools:    !devTools,
		DisableContextMenu: !devTools,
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
			renderedHTML := strings.Replace(htmlContent, `data-theme="`+initTheme+`"`, `data-theme="`+initTheme+`" data-backdrop="`+sw.activeBackdrop+`"`, 1)
			if navErr := w.NavigateToString(renderedHTML); navErr != nil {
				applog.Warnf("ui", "NavigateToString failed: %v", navErr)
				showMessageBox("ThinkBook Tools", "加载界面失败：\n"+navErr.Error(), mbOK|mbIconError)
				procDestroyWindow.Call(hwnd)
			}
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

	// 兜底显示定时器（600ms 内若前端未主动发 ready 也显示窗口）+ 5 秒静默状态轮询。
	procSetTimer.Call(hwnd, timerSettingsShowFallbackID, 600, 0)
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
	return 0
}
