//go:build windows

package webview2

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	modDcomp                     = syscall.NewLazyDLL("dcomp.dll")
	procDCompositionCreateDevice = modDcomp.NewProc("DCompositionCreateDevice")
)

var (
	// IDCompositionDevice: {C37EA93A-E7AA-450D-B16F-9746CB0407F3}
	iidIDCompositionDevice = guid{0xC37EA93A, 0xE7AA, 0x450D, [8]byte{0xB1, 0x6F, 0x97, 0x46, 0xCB, 0x04, 0x07, 0xF3}}
	// ICoreWebView2Environment3: {80A22AE3-BE7C-4CE2-AFE1-5A50056CDEEB}
	iidICoreWebView2Environment3 = guid{0x80A22AE3, 0xBE7C, 0x4CE2, [8]byte{0xAF, 0xE1, 0x5A, 0x50, 0x05, 0x6C, 0xDE, 0xEB}}
	// ICoreWebView2Controller: {4D00C0D1-9434-4EB6-8078-8697A560334F}
	iidICoreWebView2Controller = guid{0x4D00C0D1, 0x9434, 0x4EB6, [8]byte{0x80, 0x78, 0x86, 0x97, 0xA5, 0x60, 0x33, 0x4F}}
	// ICoreWebView2CreateCoreWebView2CompositionControllerCompletedHandler: {02FAB84B-1428-4FB7-AD45-1B2E64736184}
	iidCompCtrlCompletedHandler = guid{0x02FAB84B, 0x1428, 0x4FB7, [8]byte{0xAD, 0x45, 0x1B, 0x2E, 0x64, 0x73, 0x61, 0x84}}
	// ICoreWebView2CursorChangedEventHandler: {9DA43CCC-26E1-4DAD-B56C-D8961C94C571}
	iidCursorChangedHandler = guid{0x9DA43CCC, 0x26E1, 0x4DAD, [8]byte{0xB5, 0x6C, 0xD8, 0x96, 0x1C, 0x94, 0xC5, 0x71}}
)

type iDCompositionDeviceVtbl struct {
	iUnknownVtbl
	Commit                  uintptr // 3
	WaitForCommitCompletion uintptr // 4
	GetFrameStatistics      uintptr // 5
	CreateTargetForHwnd     uintptr // 6
	CreateVisual            uintptr // 7
}

type iDCompositionDevice struct {
	Vtbl *iDCompositionDeviceVtbl
}

type iDCompositionTargetVtbl struct {
	iUnknownVtbl
	SetRoot uintptr // 3
}

type iDCompositionTarget struct {
	Vtbl *iDCompositionTargetVtbl
}

type iDCompositionVisualVtbl struct {
	iUnknownVtbl
}

type iDCompositionVisual struct {
	Vtbl *iDCompositionVisualVtbl
}

type iCoreWebView2Environment3Vtbl struct {
	iCoreWebView2EnvironmentVtbl
	CreateWebResourceRequest                uintptr // 8 (Environment2)
	CreateCoreWebView2CompositionController uintptr // 9 (Environment3)
	CreateCoreWebView2PointerInfo           uintptr // 10 (Environment3)
}

type iCoreWebView2Environment3 struct {
	Vtbl *iCoreWebView2Environment3Vtbl
}

type iCoreWebView2CompositionControllerVtbl struct {
	iUnknownVtbl
	GetRootVisualTarget uintptr // 3
	PutRootVisualTarget uintptr // 4
	SendMouseInput      uintptr // 5
	SendPointerInput    uintptr // 6
	GetCursor           uintptr // 7
	GetSystemCursorId   uintptr // 8
	AddCursorChanged    uintptr // 9
	RemoveCursorChanged uintptr // 10
}

type iCoreWebView2CompositionController struct {
	Vtbl *iCoreWebView2CompositionControllerVtbl
}

type dcompSurface struct {
	device *iDCompositionDevice
	target *iDCompositionTarget
	visual *iDCompositionVisual
}

func createDCompSurface(hwnd uintptr) (*dcompSurface, error) {
	if procDCompositionCreateDevice.Find() != nil {
		return nil, fmt.Errorf("dcomp.dll 不可用")
	}
	var dev *iDCompositionDevice
	hr, _, _ := procDCompositionCreateDevice.Call(
		0,
		uintptr(unsafe.Pointer(&iidIDCompositionDevice)),
		uintptr(unsafe.Pointer(&dev)),
	)
	if int32(hr) < 0 || dev == nil {
		return nil, fmt.Errorf("DCompositionCreateDevice 失败: HRESULT=0x%08X", uint32(hr))
	}

	var target *iDCompositionTarget
	hr, _, _ = syscall.SyscallN(
		dev.Vtbl.CreateTargetForHwnd,
		uintptr(unsafe.Pointer(dev)),
		hwnd,
		1, // topmost = TRUE
		uintptr(unsafe.Pointer(&target)),
	)
	if int32(hr) < 0 || target == nil {
		syscall.SyscallN(dev.Vtbl.Release, uintptr(unsafe.Pointer(dev)))
		return nil, fmt.Errorf("CreateTargetForHwnd 失败: HRESULT=0x%08X", uint32(hr))
	}

	var visual *iDCompositionVisual
	hr, _, _ = syscall.SyscallN(
		dev.Vtbl.CreateVisual,
		uintptr(unsafe.Pointer(dev)),
		uintptr(unsafe.Pointer(&visual)),
	)
	if int32(hr) < 0 || visual == nil {
		syscall.SyscallN(target.Vtbl.Release, uintptr(unsafe.Pointer(target)))
		syscall.SyscallN(dev.Vtbl.Release, uintptr(unsafe.Pointer(dev)))
		return nil, fmt.Errorf("CreateVisual 失败: HRESULT=0x%08X", uint32(hr))
	}

	hr, _, _ = syscall.SyscallN(
		target.Vtbl.SetRoot,
		uintptr(unsafe.Pointer(target)),
		uintptr(unsafe.Pointer(visual)),
	)
	if int32(hr) < 0 {
		syscall.SyscallN(visual.Vtbl.Release, uintptr(unsafe.Pointer(visual)))
		syscall.SyscallN(target.Vtbl.Release, uintptr(unsafe.Pointer(target)))
		syscall.SyscallN(dev.Vtbl.Release, uintptr(unsafe.Pointer(dev)))
		return nil, fmt.Errorf("IDCompositionTarget.SetRoot 失败: HRESULT=0x%08X", uint32(hr))
	}

	d := &dcompSurface{
		device: dev,
		target: target,
		visual: visual,
	}
	d.commit()
	return d, nil
}

func (d *dcompSurface) commit() {
	if d == nil || d.device == nil {
		return
	}
	syscall.SyscallN(d.device.Vtbl.Commit, uintptr(unsafe.Pointer(d.device)))
}

func (d *dcompSurface) close() {
	if d == nil {
		return
	}
	if d.visual != nil {
		syscall.SyscallN(d.visual.Vtbl.Release, uintptr(unsafe.Pointer(d.visual)))
		d.visual = nil
	}
	if d.target != nil {
		syscall.SyscallN(d.target.Vtbl.Release, uintptr(unsafe.Pointer(d.target)))
		d.target = nil
	}
	if d.device != nil {
		syscall.SyscallN(d.device.Vtbl.Release, uintptr(unsafe.Pointer(d.device)))
		d.device = nil
	}
}

// CompositionError 返回启用 DirectComposition 失败并回退到 HWND 模式时的诊断错误。
func (w *WebView) CompositionError() error {
	if w == nil {
		return nil
	}
	return w.compErr
}

// IsComposition 返回当前 WebView2 是否运行在 DirectComposition 视觉托管模式。
func (w *WebView) IsComposition() bool {
	return w != nil && w.compCtrl != nil && !w.closed
}

// Cursor 返回 Composition 模式下 WebView2 当前请求的 Win32 HCURSOR 句柄。
func (w *WebView) Cursor() uintptr {
	if w == nil || w.compCtrl == nil || w.closed {
		return 0
	}
	var hCursor uintptr
	hr, _, _ := syscall.SyscallN(
		w.compCtrl.Vtbl.GetCursor,
		uintptr(unsafe.Pointer(w.compCtrl)),
		uintptr(unsafe.Pointer(&hCursor)),
	)
	if int32(hr) < 0 {
		return 0
	}
	return hCursor
}

// SendMouseInput 在 DirectComposition 模式下将 Win32 鼠标消息转发给 WebView2。
// eventKind 直接对应 Win32 WM_MOUSE* 常量（0x0200..0x020E, 0x02A3），virtualKeys 对应 MK_* 位掩码。
func (w *WebView) SendMouseInput(eventKind uint32, virtualKeys uint32, mouseData uint32, x, y int32) {
	if w == nil || w.compCtrl == nil || w.closed {
		return
	}
	// POINT 为 8 字节结构体 {X, Y int32}，在 Windows x64 ABI 中打包为单个 64 位寄存器传入。
	packedPt := uintptr(uint32(x)) | (uintptr(uint32(y)) << 32)
	syscall.SyscallN(
		w.compCtrl.Vtbl.SendMouseInput,
		uintptr(unsafe.Pointer(w.compCtrl)),
		uintptr(eventKind),
		uintptr(virtualKeys),
		uintptr(mouseData),
		packedPt,
	)
}

func compCtrlCompletedInvoke(thisPtr, result, compCtrlPtr uintptr) uintptr {
	obj := (*comHandlerObject)(rawPtr(thisPtr))
	handlerMu.RLock()
	w := compCtrlHandlers[obj.id]
	handlerMu.RUnlock()
	if w != nil {
		w.onCompositionControllerCreated(int32(result), (*iCoreWebView2CompositionController)(rawPtr(compCtrlPtr)))
	}
	return sOK
}

func cursorChangedInvoke(thisPtr, senderPtr, argsPtr uintptr) uintptr {
	obj := (*comHandlerObject)(rawPtr(thisPtr))
	handlerMu.RLock()
	w := cursorHandlers[obj.id]
	handlerMu.RUnlock()
	if w != nil && w.opts.OnCursorChanged != nil {
		w.opts.OnCursorChanged(w.Cursor())
	}
	return sOK
}
