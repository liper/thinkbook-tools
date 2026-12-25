//go:build windows

package webview2

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func TestCompareDottedVersion(t *testing.T) {
	if compareDottedVersion("159.0.4402.78", "130.0.2849.80") <= 0 {
		t.Fatalf("expected 159.x > 130.x")
	}
	if compareDottedVersion("130.0.10.2", "130.0.10.10") >= 0 {
		t.Fatalf("expected 130.0.10.2 < 130.0.10.10")
	}
	if compareDottedVersion("1.2.3", "1.2.3.0") != 0 {
		t.Fatalf("expected 1.2.3 == 1.2.3.0")
	}
}

func TestFindRuntimeDLL(t *testing.T) {
	p, err := FindRuntimeDLL()
	if err != nil {
		t.Skipf("WebView2 Runtime not installed in this environment: %v", err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("FindRuntimeDLL returned non-existent path %q: %v", p, err)
	}
	t.Logf("found EmbeddedBrowserWebView.dll: %s", p)
}

func TestLiveWebView2RoundTrip(t *testing.T) {
	if os.Getenv("THINKBOOK_WEBVIEW2_LIVE_TEST") != "1" {
		t.Skip("set THINKBOOK_WEBVIEW2_LIVE_TEST=1 to run live WebView2 COM round-trip test")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	uninit, err := InitCOMSTA()
	if err != nil {
		t.Fatalf("InitCOMSTA failed: %v", err)
	}
	defer uninit()

	modUser32 := syscall.NewLazyDLL("user32.dll")
	modKernel32 := syscall.NewLazyDLL("kernel32.dll")
	procGetModuleHandleW := modKernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW := modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW := modUser32.NewProc("CreateWindowExW")
	procDestroyWindow := modUser32.NewProc("DestroyWindow")
	procDefWindowProcW := modUser32.NewProc("DefWindowProcW")
	procPeekMessageW := modUser32.NewProc("PeekMessageW")
	procTranslateMessage := modUser32.NewProc("TranslateMessage")
	procDispatchMessageW := modUser32.NewProc("DispatchMessageW")

	type wndClassEx struct {
		CbSize        uint32
		Style         uint32
		LpfnWndProc   uintptr
		CbClsExtra    int32
		CbWndExtra    int32
		HInstance     uintptr
		HIcon         uintptr
		HCursor       uintptr
		HbrBackground uintptr
		LpszMenuName  *uint16
		LpszClassName *uint16
		HIconSm       uintptr
	}
	type winMsg struct {
		HWnd    uintptr
		Message uint32
		WParam  uintptr
		LParam  uintptr
		Time    uint32
		PtX     int32
		PtY     int32
	}

	hInst, _, _ := procGetModuleHandleW.Call(0)
	cls, _ := syscall.UTF16PtrFromString("TBWebView2TestCls")
	title, _ := syscall.UTF16PtrFromString("TBWebView2Test")
	wc := wndClassEx{
		CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		LpfnWndProc:   syscall.NewCallback(func(h, m, w, l uintptr) uintptr { r, _, _ := procDefWindowProcW.Call(h, m, w, l); return r }),
		HInstance:     hInst,
		LpszClassName: cls,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)), 0x00CF0000, 0, 0, 400, 300, 0, 0, hInst, 0)
	if hwnd == 0 {
		t.Fatalf("CreateWindowExW failed: %v", err)
	}
	defer procDestroyWindow.Call(hwnd)

	udf := filepath.Join(os.TempDir(), "thinkbook-tools-wv2-test")
	_ = os.RemoveAll(udf)
	defer func() {
		time.Sleep(250 * time.Millisecond)
		_ = os.RemoveAll(udf)
	}()
	var gotEcho string
	var initErr error

	var wv *WebView
	wv, err = CreateAsync(hwnd, Options{
		UserDataFolder:     udf,
		InitialBounds:      Rect{0, 0, 400, 300},
		UseComposition:     true,
		TransparentBg:      true,
		DisableDevTools:    true,
		DisableContextMenu: true,
		OnReady: func(w *WebView) {
			if !w.IsComposition() {
				t.Logf("warning: fallback to HWND mode instead of DirectComposition: err=%v", w.CompositionError())
			} else {
				t.Logf("DirectComposition mode active!")
			}
			html := `<!doctype html><html><body><script>
				window.chrome.webview.addEventListener('message', e => {
					window.chrome.webview.postMessage({echo: e.data.ping});
				});
				window.chrome.webview.postMessage({ready: true});
			</script></body></html>`
			if navErr := w.NavigateToString(html); navErr != nil {
				initErr = navErr
			}
		},
		OnError: func(e error) {
			initErr = e
		},
		OnMessage: func(jsonMsg string) {
			t.Logf("received from webview2: %s", jsonMsg)
			if jsonMsg == `{"ready":true}` {
				_ = wv.PostWebMessageAsJson(`{"ping":"thinkbook-ok"}`)
			} else {
				gotEcho = jsonMsg
			}
		},
	})
	if err != nil {
		t.Fatalf("CreateAsync failed: %v", err)
	}
	defer wv.Close()

	deadline := time.Now().Add(12 * time.Second)
	var m winMsg
	for time.Now().Before(deadline) && gotEcho == "" && initErr == nil {
		for {
			ret, _, _ := procPeekMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1)
			if ret == 0 {
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
		time.Sleep(15 * time.Millisecond)
	}

	if initErr != nil {
		t.Fatalf("WebView2 error: %v", initErr)
	}
	if gotEcho != `{"echo":"thinkbook-ok"}` {
		t.Fatalf("unexpected echo message: got %q", gotEcho)
	}
}
