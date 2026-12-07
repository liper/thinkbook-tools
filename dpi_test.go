//go:build windows

package main

import (
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

func TestEnableDPIAwarenessPerMonitorV2(t *testing.T) {
	if procSetProcessDpiAwarenessContext.Find() != nil ||
		procGetWindowDpiAwarenessContext.Find() != nil ||
		procAreDpiAwarenessContextsEqual.Find() != nil {
		t.Skip("当前系统不支持 Per-Monitor V2 DPI Context API")
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	enableDPIAwareness()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("ThinkBookChargeTrayDPITestClass")
	winTitle, _ := syscall.UTF16PtrFromString("ThinkBookChargeTrayDPITest")

	wc := wndClassEx{
		CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
		LpfnWndProc:   syscall.NewCallback(testDefWndProc),
		HInstance:     hInst,
		LpszClassName: className,
	}
	atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		t.Fatalf("RegisterClassExW failed: %v", err)
	}

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(winTitle)),
		0,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		t.Fatalf("CreateWindowExW failed: %v", err)
	}
	defer procDestroyWindow.Call(hwnd)

	ctx, _, _ := procGetWindowDpiAwarenessContext.Call(hwnd)
	eq, _, _ := procAreDpiAwarenessContextsEqual.Call(ctx, dpiAwarenessContextPerMonitorAwareV2)
	if eq == 0 {
		t.Fatalf("expected window DPI awareness context to be PerMonitorAwareV2, got ctx=0x%x", ctx)
	}

	if procGetDpiForWindow.Find() == nil {
		dpi, _, _ := procGetDpiForWindow.Call(hwnd)
		if dpi < 96 {
			t.Fatalf("expected valid window DPI >= 96, got %d", dpi)
		}
		t.Logf("hidden tray host window DPI = %d (PerMonitorV2 enabled)", dpi)
	}
}

func testDefWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}
