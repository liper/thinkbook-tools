//go:build windows

package webview2

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	coinitApartmentThreaded = 0x2
	sOK                     = 0x00000000
	eNoInterface            = 0x80004002
)

var (
	modOle32           = syscall.NewLazyDLL("ole32.dll")
	modCombase         = syscall.NewLazyDLL("combase.dll")
	procCoInitializeEx = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize = modOle32.NewProc("CoUninitialize")
	procCoTaskMemFree  = modOle32.NewProc("CoTaskMemFree")
	procRoInitialize   = modCombase.NewProc("RoInitialize")
	procRoUninitialize = modCombase.NewProc("RoUninitialize")
)

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	iidIUnknown = guid{0x00000000, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	// ICoreWebView2Controller2: {C979903E-D4CA-4228-92EB-47EE3FA96EAB}
	iidICoreWebView2Controller2 = guid{0xC979903E, 0xD4CA, 0x4228, [8]byte{0x92, 0xEB, 0x47, 0xEE, 0x3F, 0xA9, 0x6E, 0xAB}}
	// ICoreWebView2Controller4: {97D418D5-A426-4E49-A151-E1A10F327D9E}
	iidICoreWebView2Controller4 = guid{0x97D418D5, 0xA426, 0x4E49, [8]byte{0xA1, 0x51, 0xE1, 0xA1, 0x0F, 0x32, 0x7D, 0x9E}}
	// ICoreWebView2CreateCoreWebView2EnvironmentCompletedHandler: {4E8A3389-C9D8-4BD2-B6B5-124FEE6CC14D}
	iidEnvCompletedHandler = guid{0x4E8A3389, 0xC9D8, 0x4BD2, [8]byte{0xB6, 0xB5, 0x12, 0x4F, 0xEE, 0x6C, 0xC1, 0x4D}}
	// ICoreWebView2CreateCoreWebView2ControllerCompletedHandler: {6C4819F3-C9B7-4260-8127-C9F5BDE7F68C}
	iidCtrlCompletedHandler = guid{0x6C4819F3, 0xC9B7, 0x4260, [8]byte{0x81, 0x27, 0xC9, 0xF5, 0xBD, 0xE7, 0xF6, 0x8C}}
	// ICoreWebView2WebMessageReceivedEventHandler: {57213F19-00E6-49FA-8E07-898EA01ECBD2}
	iidWebMessageReceivedHandler = guid{0x57213F19, 0x00E6, 0x49FA, [8]byte{0x8E, 0x07, 0x89, 0x8E, 0xA0, 0x1E, 0xCB, 0xD2}}
)

// Rect 对应 Win32 RECT（16 字节）。
type Rect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type iUnknownVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
}

type iCoreWebView2EnvironmentVtbl struct {
	iUnknownVtbl
	CreateCoreWebView2Controller     uintptr // 3
	CreateWebResourceResponse        uintptr // 4
	GetBrowserVersionString          uintptr // 5
	AddNewBrowserVersionAvailable    uintptr // 6
	RemoveNewBrowserVersionAvailable uintptr // 7
}

type iCoreWebView2Environment struct {
	Vtbl *iCoreWebView2EnvironmentVtbl
}

type iCoreWebView2ControllerVtbl struct {
	iUnknownVtbl
	GetIsVisible                      uintptr
	PutIsVisible                      uintptr
	GetBounds                         uintptr
	PutBounds                         uintptr
	GetZoomFactor                     uintptr
	PutZoomFactor                     uintptr
	AddZoomFactorChanged              uintptr
	RemoveZoomFactorChanged           uintptr
	SetBoundsAndZoomFactor            uintptr
	MoveFocus                         uintptr
	AddMoveFocusRequested             uintptr
	RemoveMoveFocusRequested          uintptr
	AddGotFocus                       uintptr
	RemoveGotFocus                    uintptr
	AddLostFocus                      uintptr
	RemoveLostFocus                   uintptr
	AddAcceleratorKeyPressed          uintptr
	RemoveAcceleratorKeyPressed       uintptr
	GetParentWindow                   uintptr
	PutParentWindow                   uintptr
	NotifyParentWindowPositionChanged uintptr
	Close                             uintptr
	GetCoreWebView2                   uintptr
}

type iCoreWebView2Controller struct {
	Vtbl *iCoreWebView2ControllerVtbl
}

type iCoreWebView2Controller2Vtbl struct {
	iCoreWebView2ControllerVtbl
	GetDefaultBackgroundColor uintptr
	PutDefaultBackgroundColor uintptr
}

type iCoreWebView2Controller2 struct {
	Vtbl *iCoreWebView2Controller2Vtbl
}

type iCoreWebView2Controller3Vtbl struct {
	iCoreWebView2Controller2Vtbl
	GetRasterizationScale              uintptr
	PutRasterizationScale              uintptr
	GetShouldDetectMonitorScaleChanges uintptr
	PutShouldDetectMonitorScaleChanges uintptr
	AddRasterizationScaleChanged       uintptr
	RemoveRasterizationScaleChanged    uintptr
	GetBoundsMode                      uintptr
	PutBoundsMode                      uintptr
}

type iCoreWebView2Controller4Vtbl struct {
	iCoreWebView2Controller3Vtbl
	GetAllowExternalDrop uintptr
	PutAllowExternalDrop uintptr
}

type iCoreWebView2Controller4 struct {
	Vtbl *iCoreWebView2Controller4Vtbl
}

type iCoreWebView2Vtbl struct {
	iUnknownVtbl
	GetSettings                            uintptr // 3
	GetSource                              uintptr // 4
	Navigate                               uintptr // 5
	NavigateToString                       uintptr // 6
	AddNavigationStarting                  uintptr // 7
	RemoveNavigationStarting               uintptr // 8
	AddContentLoading                      uintptr // 9
	RemoveContentLoading                   uintptr // 10
	AddSourceChanged                       uintptr // 11
	RemoveSourceChanged                    uintptr // 12
	AddHistoryChanged                      uintptr // 13
	RemoveHistoryChanged                   uintptr // 14
	AddNavigationCompleted                 uintptr // 15
	RemoveNavigationCompleted              uintptr // 16
	AddFrameNavigationStarting             uintptr // 17
	RemoveFrameNavigationStarting          uintptr // 18
	AddFrameNavigationCompleted            uintptr // 19
	RemoveFrameNavigationCompleted         uintptr // 20
	AddScriptDialogOpening                 uintptr // 21
	RemoveScriptDialogOpening              uintptr // 22
	AddPermissionRequested                 uintptr // 23
	RemovePermissionRequested              uintptr // 24
	AddProcessFailed                       uintptr // 25
	RemoveProcessFailed                    uintptr // 26
	AddScriptToExecuteOnDocumentCreated    uintptr // 27
	RemoveScriptToExecuteOnDocumentCreated uintptr // 28
	ExecuteScript                          uintptr // 29
	CapturePreview                         uintptr // 30
	Reload                                 uintptr // 31
	PostWebMessageAsJson                   uintptr // 32
	PostWebMessageAsString                 uintptr // 33
	AddWebMessageReceived                  uintptr // 34
	RemoveWebMessageReceived               uintptr // 35
}

type iCoreWebView2 struct {
	Vtbl *iCoreWebView2Vtbl
}

type iCoreWebView2SettingsVtbl struct {
	iUnknownVtbl
	GetIsScriptEnabled                uintptr
	PutIsScriptEnabled                uintptr
	GetIsWebMessageEnabled            uintptr
	PutIsWebMessageEnabled            uintptr
	GetAreDefaultScriptDialogsEnabled uintptr
	PutAreDefaultScriptDialogsEnabled uintptr
	GetIsStatusBarEnabled             uintptr
	PutIsStatusBarEnabled             uintptr
	GetAreDevToolsEnabled             uintptr
	PutAreDevToolsEnabled             uintptr
	GetAreDefaultContextMenusEnabled  uintptr
	PutAreDefaultContextMenusEnabled  uintptr
	GetAreHostObjectsAllowed          uintptr
	PutAreHostObjectsAllowed          uintptr
	GetIsZoomControlEnabled           uintptr
	PutIsZoomControlEnabled           uintptr
	GetIsBuiltInErrorPageEnabled      uintptr
	PutIsBuiltInErrorPageEnabled      uintptr
}

type iCoreWebView2Settings struct {
	Vtbl *iCoreWebView2SettingsVtbl
}

type iCoreWebView2WebMessageReceivedEventArgsVtbl struct {
	iUnknownVtbl
	GetSource                uintptr
	GetWebMessageAsJson      uintptr
	TryGetWebMessageAsString uintptr
}

type iCoreWebView2WebMessageReceivedEventArgs struct {
	Vtbl *iCoreWebView2WebMessageReceivedEventArgsVtbl
}

// COM 回调对象布局（首字段必须是 Vtbl 指针，后续字段由 Go 保持存活）。
type comHandlerVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	Invoke         uintptr
}

type comHandlerObject struct {
	vtbl   *comHandlerVtbl
	refCnt int32
	id     uintptr
	iid    guid
}

var (
	callbackInitOnce    sync.Once
	envHandlerVtbl      comHandlerVtbl
	ctrlHandlerVtbl     comHandlerVtbl
	compCtrlHandlerVtbl comHandlerVtbl
	cursorHandlerVtbl   comHandlerVtbl
	msgHandlerVtbl      comHandlerVtbl

	handlerMu        sync.RWMutex
	handlerSeq       atomic.Uintptr
	envHandlers      = map[uintptr]*WebView{}
	ctrlHandlers     = map[uintptr]*WebView{}
	compCtrlHandlers = map[uintptr]*WebView{}
	cursorHandlers   = map[uintptr]*WebView{}
	msgHandlers      = map[uintptr]*WebView{}
)

func initCOMCallbacks() {
	callbackInitOnce.Do(func() {
		qi := syscall.NewCallback(comHandlerQueryInterface)
		addRef := syscall.NewCallback(comHandlerAddRef)
		release := syscall.NewCallback(comHandlerRelease)

		envHandlerVtbl = comHandlerVtbl{
			QueryInterface: qi,
			AddRef:         addRef,
			Release:        release,
			Invoke:         syscall.NewCallback(envCompletedInvoke),
		}
		ctrlHandlerVtbl = comHandlerVtbl{
			QueryInterface: qi,
			AddRef:         addRef,
			Release:        release,
			Invoke:         syscall.NewCallback(ctrlCompletedInvoke),
		}
		compCtrlHandlerVtbl = comHandlerVtbl{
			QueryInterface: qi,
			AddRef:         addRef,
			Release:        release,
			Invoke:         syscall.NewCallback(compCtrlCompletedInvoke),
		}
		cursorHandlerVtbl = comHandlerVtbl{
			QueryInterface: qi,
			AddRef:         addRef,
			Release:        release,
			Invoke:         syscall.NewCallback(cursorChangedInvoke),
		}
		msgHandlerVtbl = comHandlerVtbl{
			QueryInterface: qi,
			AddRef:         addRef,
			Release:        release,
			Invoke:         syscall.NewCallback(webMessageReceivedInvoke),
		}
	})
}

// rawPtr 将 COM / Win32 回调传入的原生地址安全转为 unsafe.Pointer（非 Go 托管指针，避免 go vet unsafeptr 误报）。
func rawPtr(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

func comHandlerQueryInterface(thisPtr, riidPtr, ppvObjectPtr uintptr) uintptr {
	if ppvObjectPtr == 0 {
		return 0x80004003 // E_POINTER
	}
	obj := (*comHandlerObject)(rawPtr(thisPtr))
	riid := *(*guid)(rawPtr(riidPtr))
	if riid == iidIUnknown || riid == obj.iid {
		*(*uintptr)(rawPtr(ppvObjectPtr)) = thisPtr
		atomic.AddInt32(&obj.refCnt, 1)
		return sOK
	}
	*(*uintptr)(rawPtr(ppvObjectPtr)) = 0
	return eNoInterface
}

func comHandlerAddRef(thisPtr uintptr) uintptr {
	obj := (*comHandlerObject)(rawPtr(thisPtr))
	return uintptr(atomic.AddInt32(&obj.refCnt, 1))
}

func comHandlerRelease(thisPtr uintptr) uintptr {
	obj := (*comHandlerObject)(rawPtr(thisPtr))
	return uintptr(atomic.AddInt32(&obj.refCnt, -1))
}

func envCompletedInvoke(thisPtr, result, envPtr uintptr) uintptr {
	obj := (*comHandlerObject)(rawPtr(thisPtr))
	handlerMu.RLock()
	w := envHandlers[obj.id]
	handlerMu.RUnlock()
	if w != nil {
		w.onEnvironmentCreated(int32(result), (*iCoreWebView2Environment)(rawPtr(envPtr)))
	}
	return sOK
}

func ctrlCompletedInvoke(thisPtr, result, ctrlPtr uintptr) uintptr {
	obj := (*comHandlerObject)(rawPtr(thisPtr))
	handlerMu.RLock()
	w := ctrlHandlers[obj.id]
	handlerMu.RUnlock()
	if w != nil {
		w.onControllerCreated(int32(result), (*iCoreWebView2Controller)(rawPtr(ctrlPtr)))
	}
	return sOK
}

func webMessageReceivedInvoke(thisPtr, senderPtr, argsPtr uintptr) uintptr {
	obj := (*comHandlerObject)(rawPtr(thisPtr))
	handlerMu.RLock()
	w := msgHandlers[obj.id]
	handlerMu.RUnlock()
	if w == nil || argsPtr == 0 {
		return sOK
	}
	args := (*iCoreWebView2WebMessageReceivedEventArgs)(rawPtr(argsPtr))
	var jsonStrPtr *uint16
	hr, _, _ := syscall.SyscallN(args.Vtbl.GetWebMessageAsJson, argsPtr, uintptr(unsafe.Pointer(&jsonStrPtr)))
	if int32(hr) >= 0 && jsonStrPtr != nil {
		msg := utf16PtrToString(jsonStrPtr)
		procCoTaskMemFree.Call(uintptr(unsafe.Pointer(jsonStrPtr)))
		if w.opts.OnMessage != nil {
			w.opts.OnMessage(msg)
		}
	}
	return sOK
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	const maxLen = 1 << 24
	slice := unsafe.Slice(p, maxLen)
	n := 0
	for n < maxLen && slice[n] != 0 {
		n++
	}
	return syscall.UTF16ToString(slice[:n])
}

// Options 配置 WebView2 创建行为与回调（所有回调均在创建线程 / STA 线程上触发）。
type Options struct {
	UserDataFolder      string
	InitialBounds       Rect
	UseComposition      bool // 启用 DirectComposition 视觉托管，使透明背景可原生透出 Win11 亚克力 / Mica
	TransparentBg       bool
	DisableDevTools     bool
	DisableContextMenu  bool
	DisableExternalDrop bool // 禁止 Chromium 接管外部拖放，交由宿主窗口处理 WM_DROPFILES
	OnReady             func(w *WebView)
	OnError             func(err error)
	OnMessage           func(jsonMsg string)
	OnCursorChanged     func(hCursor uintptr)
}

// WebView 封装托管在指定 Win32 HWND 上的原生 WebView2 实例。
type WebView struct {
	hwnd uintptr
	opts Options

	env         *iCoreWebView2Environment
	dcomp       *dcompSurface
	compCtrl    *iCoreWebView2CompositionController
	compErr     error
	ctrl        *iCoreWebView2Controller
	ctrl2       *iCoreWebView2Controller2
	ctrl4       *iCoreWebView2Controller4
	core        *iCoreWebView2
	msgToken    int64
	hasToken    bool
	cursorToken int64
	hasCurToken bool
	closed      bool
	ready       bool

	// 保持 COM 回调对象在 WebView 生命周期内不被 GC 回收。
	envObj      *comHandlerObject
	ctrlObj     *comHandlerObject
	compCtrlObj *comHandlerObject
	cursorObj   *comHandlerObject
	msgObj      *comHandlerObject
}

// InitCOMSTA 在当前线程初始化 WinRT / COM 单线程单元（WebView2 与 Composition 视觉托管必需）。
// 返回的 cleanup 函数应在线程退出前调用。
func InitCOMSTA() (func(), error) {
	// 优先使用 RoInitialize(RO_INIT_SINGLETHREADED=0)，它同时初始化 COM STA 与 WinRT。
	if procRoInitialize.Find() == nil {
		hr, _, _ := procRoInitialize.Call(0)
		if int32(hr) >= 0 {
			return func() {
				procRoUninitialize.Call()
			}, nil
		}
		if uint32(hr) == 0x80010106 { // RPC_E_CHANGED_MODE
			return func() {}, nil
		}
	}
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	if int32(hr) < 0 {
		if uint32(hr) == 0x80010106 {
			return func() {}, nil
		}
		return nil, fmt.Errorf("CoInitializeEx 失败: HRESULT=0x%08X", uint32(hr))
	}
	return func() {
		procCoUninitialize.Call()
	}, nil
}

// CreateAsync 在指定 HWND 上异步创建 WebView2 控件。
// 调用线程必须处于 STA 且运行 Win32 消息循环；创建完成后触发 opts.OnReady 或 opts.OnError。
func CreateAsync(hwnd uintptr, opts Options) (*WebView, error) {
	if hwnd == 0 {
		return nil, errors.New("无效窗口句柄")
	}
	initCOMCallbacks()

	w := &WebView{
		hwnd: hwnd,
		opts: opts,
	}
	w.envObj = &comHandlerObject{
		vtbl:   &envHandlerVtbl,
		refCnt: 1,
		id:     handlerSeq.Add(1),
		iid:    iidEnvCompletedHandler,
	}
	w.ctrlObj = &comHandlerObject{
		vtbl:   &ctrlHandlerVtbl,
		refCnt: 1,
		id:     handlerSeq.Add(1),
		iid:    iidCtrlCompletedHandler,
	}
	w.compCtrlObj = &comHandlerObject{
		vtbl:   &compCtrlHandlerVtbl,
		refCnt: 1,
		id:     handlerSeq.Add(1),
		iid:    iidCompCtrlCompletedHandler,
	}
	w.cursorObj = &comHandlerObject{
		vtbl:   &cursorHandlerVtbl,
		refCnt: 1,
		id:     handlerSeq.Add(1),
		iid:    iidCursorChangedHandler,
	}
	w.msgObj = &comHandlerObject{
		vtbl:   &msgHandlerVtbl,
		refCnt: 1,
		id:     handlerSeq.Add(1),
		iid:    iidWebMessageReceivedHandler,
	}

	handlerMu.Lock()
	envHandlers[w.envObj.id] = w
	ctrlHandlers[w.ctrlObj.id] = w
	compCtrlHandlers[w.compCtrlObj.id] = w
	cursorHandlers[w.cursorObj.id] = w
	msgHandlers[w.msgObj.id] = w
	handlerMu.Unlock()

	if err := createCoreWebView2Environment(opts.UserDataFolder, uintptr(unsafe.Pointer(w.envObj))); err != nil {
		w.unregisterHandlers()
		return nil, err
	}
	return w, nil
}

func (w *WebView) unregisterHandlers() {
	handlerMu.Lock()
	if w.envObj != nil {
		delete(envHandlers, w.envObj.id)
	}
	if w.ctrlObj != nil {
		delete(ctrlHandlers, w.ctrlObj.id)
	}
	if w.compCtrlObj != nil {
		delete(compCtrlHandlers, w.compCtrlObj.id)
	}
	if w.cursorObj != nil {
		delete(cursorHandlers, w.cursorObj.id)
	}
	if w.msgObj != nil {
		delete(msgHandlers, w.msgObj.id)
	}
	handlerMu.Unlock()
}

func (w *WebView) fail(err error) {
	if w.closed {
		return
	}
	if w.opts.OnError != nil {
		w.opts.OnError(err)
	}
}

func (w *WebView) onEnvironmentCreated(hr int32, env *iCoreWebView2Environment) {
	if w.closed {
		return
	}
	if hr < 0 || env == nil {
		w.fail(fmt.Errorf("创建 WebView2 环境失败: HRESULT=0x%08X", uint32(hr)))
		return
	}
	syscall.SyscallN(env.Vtbl.AddRef, uintptr(unsafe.Pointer(env)))
	w.env = env

	if w.opts.UseComposition {
		var env3 *iCoreWebView2Environment3
		qhr, _, _ := syscall.SyscallN(
			env.Vtbl.QueryInterface,
			uintptr(unsafe.Pointer(env)),
			uintptr(unsafe.Pointer(&iidICoreWebView2Environment3)),
			uintptr(unsafe.Pointer(&env3)),
		)
		if int32(qhr) >= 0 && env3 != nil {
			r, _, _ := syscall.SyscallN(
				env3.Vtbl.CreateCoreWebView2CompositionController,
				uintptr(unsafe.Pointer(env3)),
				w.hwnd,
				uintptr(unsafe.Pointer(w.compCtrlObj)),
			)
			syscall.SyscallN(env3.Vtbl.Release, uintptr(unsafe.Pointer(env3)))
			if int32(r) >= 0 {
				return
			}
			w.compErr = fmt.Errorf("CreateCoreWebView2CompositionController call failed: HRESULT=0x%08X", uint32(r))
		} else {
			w.compErr = fmt.Errorf("QueryInterface(Environment3) failed: HRESULT=0x%08X", uint32(qhr))
		}
	}

	r, _, _ := syscall.SyscallN(
		env.Vtbl.CreateCoreWebView2Controller,
		uintptr(unsafe.Pointer(env)),
		w.hwnd,
		uintptr(unsafe.Pointer(w.ctrlObj)),
	)
	if int32(r) < 0 {
		w.fail(fmt.Errorf("CreateCoreWebView2Controller 失败: HRESULT=0x%08X", uint32(r)))
	}
}

func (w *WebView) onCompositionControllerCreated(hr int32, compCtrl *iCoreWebView2CompositionController) {
	if w.closed {
		return
	}
	if hr < 0 || compCtrl == nil {
		w.compErr = fmt.Errorf("onCompositionControllerCreated failed: HRESULT=0x%08X", uint32(hr))
		if w.dcomp != nil {
			w.dcomp.close()
			w.dcomp = nil
		}
		if w.env != nil {
			r, _, _ := syscall.SyscallN(
				w.env.Vtbl.CreateCoreWebView2Controller,
				uintptr(unsafe.Pointer(w.env)),
				w.hwnd,
				uintptr(unsafe.Pointer(w.ctrlObj)),
			)
			if int32(r) >= 0 {
				return
			}
		}
		w.fail(fmt.Errorf("创建 WebView2 CompositionController 失败: HRESULT=0x%08X", uint32(hr)))
		return
	}

	syscall.SyscallN(compCtrl.Vtbl.AddRef, uintptr(unsafe.Pointer(compCtrl)))
	w.compCtrl = compCtrl

	dcomp, dcompErr := createDCompSurface(w.hwnd)
	if dcompErr != nil {
		w.compErr = dcompErr
	} else {
		w.dcomp = dcomp
		syscall.SyscallN(
			compCtrl.Vtbl.PutRootVisualTarget,
			uintptr(unsafe.Pointer(compCtrl)),
			uintptr(unsafe.Pointer(w.dcomp.visual)),
		)
		w.dcomp.commit()
	}

	var curToken int64
	chr, _, _ := syscall.SyscallN(
		compCtrl.Vtbl.AddCursorChanged,
		uintptr(unsafe.Pointer(compCtrl)),
		uintptr(unsafe.Pointer(w.cursorObj)),
		uintptr(unsafe.Pointer(&curToken)),
	)
	if int32(chr) >= 0 {
		w.cursorToken = curToken
		w.hasCurToken = true
	}

	var ctrl *iCoreWebView2Controller
	qhr, _, _ := syscall.SyscallN(
		compCtrl.Vtbl.QueryInterface,
		uintptr(unsafe.Pointer(compCtrl)),
		uintptr(unsafe.Pointer(&iidICoreWebView2Controller)),
		uintptr(unsafe.Pointer(&ctrl)),
	)
	if int32(qhr) < 0 || ctrl == nil {
		w.fail(fmt.Errorf("QueryInterface(ICoreWebView2Controller) 失败: HRESULT=0x%08X", uint32(qhr)))
		return
	}
	w.onControllerCreated(0, ctrl)
	syscall.SyscallN(ctrl.Vtbl.Release, uintptr(unsafe.Pointer(ctrl)))
}

func (w *WebView) onControllerCreated(hr int32, ctrl *iCoreWebView2Controller) {
	if w.closed {
		return
	}
	if hr < 0 || ctrl == nil {
		w.fail(fmt.Errorf("创建 WebView2 Controller 失败: HRESULT=0x%08X", uint32(hr)))
		return
	}
	syscall.SyscallN(ctrl.Vtbl.AddRef, uintptr(unsafe.Pointer(ctrl)))
	w.ctrl = ctrl

	// 查询 ICoreWebView2Controller2 以支持透明背景色（供 Win11 Mica 材质穿透）。
	var ctrl2 *iCoreWebView2Controller2
	qhr, _, _ := syscall.SyscallN(
		ctrl.Vtbl.QueryInterface,
		uintptr(unsafe.Pointer(ctrl)),
		uintptr(unsafe.Pointer(&iidICoreWebView2Controller2)),
		uintptr(unsafe.Pointer(&ctrl2)),
	)
	if int32(qhr) >= 0 && ctrl2 != nil {
		w.ctrl2 = ctrl2
		if w.opts.TransparentBg {
			w.SetBackgroundColor(0, 0, 0, 0)
		}
	}

	// 查询 ICoreWebView2Controller4 以支持关闭外部拖放（宿主窗口自行处理文件拖入）。
	var ctrl4 *iCoreWebView2Controller4
	q4hr, _, _ := syscall.SyscallN(
		ctrl.Vtbl.QueryInterface,
		uintptr(unsafe.Pointer(ctrl)),
		uintptr(unsafe.Pointer(&iidICoreWebView2Controller4)),
		uintptr(unsafe.Pointer(&ctrl4)),
	)
	if int32(q4hr) >= 0 && ctrl4 != nil {
		w.ctrl4 = ctrl4
		if w.opts.DisableExternalDrop {
			w.SetAllowExternalDrop(false)
		}
	}

	var core *iCoreWebView2
	chr, _, _ := syscall.SyscallN(
		ctrl.Vtbl.GetCoreWebView2,
		uintptr(unsafe.Pointer(ctrl)),
		uintptr(unsafe.Pointer(&core)),
	)
	if int32(chr) < 0 || core == nil {
		w.fail(fmt.Errorf("GetCoreWebView2 失败: HRESULT=0x%08X", uint32(chr)))
		return
	}
	w.core = core

	w.applySettings()

	// 注册 JS -> Go 消息监听。
	var token int64
	mhr, _, _ := syscall.SyscallN(
		core.Vtbl.AddWebMessageReceived,
		uintptr(unsafe.Pointer(core)),
		uintptr(unsafe.Pointer(w.msgObj)),
		uintptr(unsafe.Pointer(&token)),
	)
	if int32(mhr) >= 0 {
		w.msgToken = token
		w.hasToken = true
	}

	if w.opts.InitialBounds.Right > w.opts.InitialBounds.Left && w.opts.InitialBounds.Bottom > w.opts.InitialBounds.Top {
		w.SetBounds(w.opts.InitialBounds)
	}
	w.SetVisible(true)
	w.ready = true

	if w.opts.OnReady != nil {
		w.opts.OnReady(w)
	}
}

func (w *WebView) applySettings() {
	if w.core == nil {
		return
	}
	var settings *iCoreWebView2Settings
	hr, _, _ := syscall.SyscallN(
		w.core.Vtbl.GetSettings,
		uintptr(unsafe.Pointer(w.core)),
		uintptr(unsafe.Pointer(&settings)),
	)
	if int32(hr) < 0 || settings == nil {
		return
	}
	defer syscall.SyscallN(settings.Vtbl.Release, uintptr(unsafe.Pointer(settings)))

	syscall.SyscallN(settings.Vtbl.PutIsScriptEnabled, uintptr(unsafe.Pointer(settings)), 1)
	syscall.SyscallN(settings.Vtbl.PutIsWebMessageEnabled, uintptr(unsafe.Pointer(settings)), 1)
	syscall.SyscallN(settings.Vtbl.PutIsStatusBarEnabled, uintptr(unsafe.Pointer(settings)), 0)
	syscall.SyscallN(settings.Vtbl.PutIsZoomControlEnabled, uintptr(unsafe.Pointer(settings)), 0)
	syscall.SyscallN(settings.Vtbl.PutAreDefaultScriptDialogsEnabled, uintptr(unsafe.Pointer(settings)), 0)
	if w.opts.DisableDevTools {
		syscall.SyscallN(settings.Vtbl.PutAreDevToolsEnabled, uintptr(unsafe.Pointer(settings)), 0)
	}
	if w.opts.DisableContextMenu {
		syscall.SyscallN(settings.Vtbl.PutAreDefaultContextMenusEnabled, uintptr(unsafe.Pointer(settings)), 0)
	}
}

// IsReady 返回 WebView2 是否已完成初始化。
func (w *WebView) IsReady() bool {
	return w != nil && w.ready && !w.closed
}

// SetBackgroundColor 设置 WebView2 默认背景色（A=0 为完全透明，用于透出 Win11 Mica 材质）。
func (w *WebView) SetBackgroundColor(a, r, g, b byte) {
	if w == nil || w.ctrl2 == nil || w.closed {
		return
	}
	// COREWEBVIEW2_COLOR 为 4 字节结构体 {A, R, G, B}，在 Windows x64 ABI 中打包为单个 32 位寄存器值传入。
	packed := uint32(a) | uint32(r)<<8 | uint32(g)<<16 | uint32(b)<<24
	syscall.SyscallN(w.ctrl2.Vtbl.PutDefaultBackgroundColor, uintptr(unsafe.Pointer(w.ctrl2)), uintptr(packed))
}

// SetAllowExternalDrop 控制是否允许从 WebView2 外部拖放内容进入网页（默认 true）。
func (w *WebView) SetAllowExternalDrop(allow bool) {
	if w == nil || w.ctrl4 == nil || w.closed {
		return
	}
	var v uintptr
	if allow {
		v = 1
	}
	syscall.SyscallN(w.ctrl4.Vtbl.PutAllowExternalDrop, uintptr(unsafe.Pointer(w.ctrl4)), v)
}

// SetVisible 控制 WebView2 可见性。
func (w *WebView) SetVisible(visible bool) {
	if w == nil || w.ctrl == nil || w.closed {
		return
	}
	var v uintptr
	if visible {
		v = 1
	}
	syscall.SyscallN(w.ctrl.Vtbl.PutIsVisible, uintptr(unsafe.Pointer(w.ctrl)), v)
}

// SetBounds 调整 WebView2 渲染区域（相对于宿主窗口客户区）。
func (w *WebView) SetBounds(r Rect) {
	if w == nil || w.ctrl == nil || w.closed {
		return
	}
	// RECT 为 16 字节（> 8 字节），在 Windows x64 ABI 中按地址传入。
	syscall.SyscallN(w.ctrl.Vtbl.PutBounds, uintptr(unsafe.Pointer(w.ctrl)), uintptr(unsafe.Pointer(&r)))
}

// MoveFocus 将键盘焦点移入 WebView2（Composition 模式下窗口激活或点击时确保输入框和 IME 正常工作）。
func (w *WebView) MoveFocus() {
	if w == nil || w.ctrl == nil || w.closed {
		return
	}
	syscall.SyscallN(w.ctrl.Vtbl.MoveFocus, uintptr(unsafe.Pointer(w.ctrl)), 0)
}

// NotifyParentWindowPositionChanged 在宿主窗口移动后通知 WebView2 更新弹出层位置。
func (w *WebView) NotifyParentWindowPositionChanged() {
	if w == nil || w.ctrl == nil || w.closed {
		return
	}
	syscall.SyscallN(w.ctrl.Vtbl.NotifyParentWindowPositionChanged, uintptr(unsafe.Pointer(w.ctrl)))
}

// NavigateToString 直接加载内嵌 HTML 字符串。
func (w *WebView) NavigateToString(html string) error {
	if w == nil || w.core == nil || w.closed {
		return errors.New("WebView2 未就绪")
	}
	p, err := syscall.UTF16PtrFromString(html)
	if err != nil {
		return err
	}
	hr, _, _ := syscall.SyscallN(w.core.Vtbl.NavigateToString, uintptr(unsafe.Pointer(w.core)), uintptr(unsafe.Pointer(p)))
	runtimeKeepAlivePtr(p)
	if int32(hr) < 0 {
		return fmt.Errorf("NavigateToString 失败: HRESULT=0x%08X", uint32(hr))
	}
	return nil
}

// PostWebMessageAsJson 向前端发送 JSON 消息（前端通过 window.chrome.webview.addEventListener('message', ...) 接收）。
func (w *WebView) PostWebMessageAsJson(jsonStr string) error {
	if w == nil || w.core == nil || w.closed {
		return errors.New("WebView2 未就绪")
	}
	p, err := syscall.UTF16PtrFromString(jsonStr)
	if err != nil {
		return err
	}
	hr, _, _ := syscall.SyscallN(w.core.Vtbl.PostWebMessageAsJson, uintptr(unsafe.Pointer(w.core)), uintptr(unsafe.Pointer(p)))
	runtimeKeepAlivePtr(p)
	if int32(hr) < 0 {
		return fmt.Errorf("PostWebMessageAsJson 失败: HRESULT=0x%08X", uint32(hr))
	}
	return nil
}

// Close 关闭并释放全部 WebView2 COM 对象。
func (w *WebView) Close() {
	if w == nil || w.closed {
		return
	}
	w.closed = true
	w.ready = false

	if w.core != nil && w.hasToken {
		syscall.SyscallN(w.core.Vtbl.RemoveWebMessageReceived, uintptr(unsafe.Pointer(w.core)), uintptr(w.msgToken))
		w.hasToken = false
	}
	if w.compCtrl != nil && w.hasCurToken {
		syscall.SyscallN(w.compCtrl.Vtbl.RemoveCursorChanged, uintptr(unsafe.Pointer(w.compCtrl)), uintptr(w.cursorToken))
		w.hasCurToken = false
	}
	if w.compCtrl != nil {
		syscall.SyscallN(w.compCtrl.Vtbl.PutRootVisualTarget, uintptr(unsafe.Pointer(w.compCtrl)), 0)
	}
	if w.ctrl != nil {
		syscall.SyscallN(w.ctrl.Vtbl.Close, uintptr(unsafe.Pointer(w.ctrl)))
	}
	if w.core != nil {
		syscall.SyscallN(w.core.Vtbl.Release, uintptr(unsafe.Pointer(w.core)))
		w.core = nil
	}
	if w.ctrl2 != nil {
		syscall.SyscallN(w.ctrl2.Vtbl.Release, uintptr(unsafe.Pointer(w.ctrl2)))
		w.ctrl2 = nil
	}
	if w.ctrl4 != nil {
		syscall.SyscallN(w.ctrl4.Vtbl.Release, uintptr(unsafe.Pointer(w.ctrl4)))
		w.ctrl4 = nil
	}
	if w.ctrl != nil {
		syscall.SyscallN(w.ctrl.Vtbl.Release, uintptr(unsafe.Pointer(w.ctrl)))
		w.ctrl = nil
	}
	if w.compCtrl != nil {
		syscall.SyscallN(w.compCtrl.Vtbl.Release, uintptr(unsafe.Pointer(w.compCtrl)))
		w.compCtrl = nil
	}
	if w.dcomp != nil {
		w.dcomp.commit()
		w.dcomp.close()
		w.dcomp = nil
	}
	if w.env != nil {
		syscall.SyscallN(w.env.Vtbl.Release, uintptr(unsafe.Pointer(w.env)))
		w.env = nil
	}
	w.unregisterHandlers()
}
