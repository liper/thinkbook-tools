//go:build windows

package app

import (
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"thinkbook-tools/internal/applog"
)

var (
	modOle32             = syscall.NewLazyDLL("ole32.dll")
	procOleInitialize    = modOle32.NewProc("OleInitialize")
	procRegisterDragDrop = modOle32.NewProc("RegisterDragDrop")
	procRevokeDragDrop   = modOle32.NewProc("RevokeDragDrop")
	procReleaseStgMedium = modOle32.NewProc("ReleaseStgMedium")
)

const (
	cfHDrop         = 15
	dvAspectContent = 1
	tymedHGlobal    = 1
	dropEffectNone  = 0
	dropEffectCopy  = 1
)

type dropGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	iidDropIUnknown    = dropGUID{0x00000000, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidDropIDropTarget = dropGUID{0x00000122, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

// formatEtc 对应 FORMATETC（cfFormat 为 WORD，指针字段按 8 字节对齐）。
type formatEtc struct {
	CfFormat uint16
	_        [6]byte
	Ptd      uintptr
	DwAspect uint32
	Lindex   int32
	Tymed    uint32
}

type stgMedium struct {
	Tymed          uint32
	_              [4]byte
	HGlobal        uintptr
	PUnkForRelease uintptr
}

type iDataObjectVtbl struct {
	QueryInterface        uintptr
	AddRef                uintptr
	Release               uintptr
	GetData               uintptr
	GetDataHere           uintptr
	QueryGetData          uintptr
	GetCanonicalFormatEtc uintptr
	SetData               uintptr
	EnumFormatEtc         uintptr
	DAdvise               uintptr
	DUnadvise             uintptr
	EnumDAdvise           uintptr
}

type iDataObject struct {
	Vtbl *iDataObjectVtbl
}

type iDropTargetVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	DragEnter      uintptr
	DragOver       uintptr
	DragLeave      uintptr
	Drop           uintptr
}

// fileDropTarget 是注册到设置窗口 HWND 上的 OLE 拖放目标，
// 用于在拖拽悬停时给出视觉反馈（DragAcceptFiles 无法提供进入/离开事件）。
type fileDropTarget struct {
	vtbl     *iDropTargetVtbl
	refCnt   int32
	win      *settingsWindow
	hasFiles bool
}

var (
	dropVtblOnce sync.Once
	dropVtbl     iDropTargetVtbl
)

func dropRawPtr(addr uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&addr))
}

func dropTargetQueryInterface(this, riidPtr, ppv uintptr) uintptr {
	if ppv == 0 {
		return 0x80004003
	}
	obj := (*fileDropTarget)(dropRawPtr(this))
	riid := *(*dropGUID)(dropRawPtr(riidPtr))
	if riid == iidDropIUnknown || riid == iidDropIDropTarget {
		*(*uintptr)(dropRawPtr(ppv)) = this
		atomic.AddInt32(&obj.refCnt, 1)
		return 0
	}
	*(*uintptr)(dropRawPtr(ppv)) = 0
	return 0x80004002
}

func dropTargetAddRef(this uintptr) uintptr {
	obj := (*fileDropTarget)(dropRawPtr(this))
	return uintptr(atomic.AddInt32(&obj.refCnt, 1))
}

func dropTargetRelease(this uintptr) uintptr {
	obj := (*fileDropTarget)(dropRawPtr(this))
	return uintptr(atomic.AddInt32(&obj.refCnt, -1))
}

func dataObjectHasFiles(pDataObj uintptr) bool {
	obj := (*iDataObject)(dropRawPtr(pDataObj))
	fe := formatEtc{CfFormat: cfHDrop, DwAspect: dvAspectContent, Lindex: -1, Tymed: tymedHGlobal}
	hr, _, _ := syscall.SyscallN(obj.Vtbl.QueryGetData, pDataObj, uintptr(unsafe.Pointer(&fe)))
	return int32(hr) >= 0
}

func dataObjectGetHDrop(pDataObj uintptr) (stgMedium, bool) {
	obj := (*iDataObject)(dropRawPtr(pDataObj))
	fe := formatEtc{CfFormat: cfHDrop, DwAspect: dvAspectContent, Lindex: -1, Tymed: tymedHGlobal}
	var medium stgMedium
	hr, _, _ := syscall.SyscallN(obj.Vtbl.GetData, pDataObj, uintptr(unsafe.Pointer(&fe)), uintptr(unsafe.Pointer(&medium)))
	if int32(hr) < 0 || medium.Tymed != tymedHGlobal || medium.HGlobal == 0 {
		return stgMedium{}, false
	}
	return medium, true
}

func dropTargetDragEnter(this, pDataObj, keys, pt, pdwEffect uintptr) uintptr {
	obj := (*fileDropTarget)(dropRawPtr(this))
	effect := uint32(dropEffectNone)
	obj.hasFiles = false
	enabled := obj.win != nil && obj.win.dragDropEnabled.Load()
	hasFiles := pDataObj != 0 && dataObjectHasFiles(pDataObj)
	if enabled && hasFiles {
		obj.hasFiles = true
		effect = dropEffectCopy
		w := obj.win
		w.postUI(func() {
			w.sendJSON(rpcEvent{Event: "fileLockerDragEnter"})
		})
	}
	if pdwEffect != 0 {
		*(*uint32)(dropRawPtr(pdwEffect)) = effect
	}
	return 0
}

func dropTargetDragOver(this, keys, pt, pdwEffect uintptr) uintptr {
	obj := (*fileDropTarget)(dropRawPtr(this))
	effect := uint32(dropEffectNone)
	if obj.win != nil && obj.hasFiles && obj.win.dragDropEnabled.Load() {
		effect = dropEffectCopy
	}
	if pdwEffect != 0 {
		*(*uint32)(dropRawPtr(pdwEffect)) = effect
	}
	return 0
}

func dropTargetDragLeave(this uintptr) uintptr {
	obj := (*fileDropTarget)(dropRawPtr(this))
	obj.hasFiles = false
	if obj.win != nil {
		w := obj.win
		w.postUI(func() {
			w.sendJSON(rpcEvent{Event: "fileLockerDragLeave"})
		})
	}
	return 0
}

func dropTargetDrop(this, pDataObj, keys, pt, pdwEffect uintptr) uintptr {
	obj := (*fileDropTarget)(dropRawPtr(this))
	effect := uint32(dropEffectNone)
	var path string
	if obj.win != nil && obj.win.dragDropEnabled.Load() && pDataObj != 0 {
		if medium, ok := dataObjectGetHDrop(pDataObj); ok {
			effect = dropEffectCopy
			path = droppedFilePath(medium.HGlobal)
			procReleaseStgMedium.Call(uintptr(unsafe.Pointer(&medium)))
		}
	}
	if pdwEffect != 0 {
		*(*uint32)(dropRawPtr(pdwEffect)) = effect
	}
	obj.hasFiles = false
	if obj.win != nil {
		w := obj.win
		w.postUI(func() {
			w.sendJSON(rpcEvent{Event: "fileLockerDragLeave"})
		})
		if path != "" {
			w.startFileLockQuery(path)
		}
	}
	return 0
}

func registerFileDropTarget(w *settingsWindow) {
	dropVtblOnce.Do(func() {
		dropVtbl = iDropTargetVtbl{
			QueryInterface: syscall.NewCallback(dropTargetQueryInterface),
			AddRef:         syscall.NewCallback(dropTargetAddRef),
			Release:        syscall.NewCallback(dropTargetRelease),
			DragEnter:      syscall.NewCallback(dropTargetDragEnter),
			DragOver:       syscall.NewCallback(dropTargetDragOver),
			DragLeave:      syscall.NewCallback(dropTargetDragLeave),
			Drop:           syscall.NewCallback(dropTargetDrop),
		}
	})
	if w == nil || w.hwnd == 0 || w.dropTarget != nil {
		return
	}
	// RegisterDragDrop 依赖 OLE 拖放子系统，需 OleInitialize（仅 COM/RoInitialize 不够，
	// 否则返回 E_OUTOFMEMORY）。线程已是 STA，重复初始化安全。
	procOleInitialize.Call(0)
	t := &fileDropTarget{vtbl: &dropVtbl, refCnt: 1, win: w}
	hr, _, _ := procRegisterDragDrop.Call(w.hwnd, uintptr(unsafe.Pointer(t)))
	if int32(hr) < 0 {
		applog.Warnf("filelocker", "RegisterDragDrop failed hr=0x%08X", uint32(hr))
		return
	}
	w.dropTarget = t
}

func revokeFileDropTarget(w *settingsWindow) {
	if w == nil || w.hwnd == 0 {
		return
	}
	procRevokeDragDrop.Call(w.hwnd)
	w.dropTarget = nil
}
