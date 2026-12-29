//go:build windows

package app

import (
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"thinkbook-tools/internal/filelock"
	"thinkbook-tools/internal/winreg"
)

const (
	fileLockerRegPath = `Software\ThinkBookTools\FileLocker`
)

var (
	procDragQueryFileW   = modShell32.NewProc("DragQueryFileW")
	procCoInitializeEx   = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize   = modOle32.NewProc("CoUninitialize")
	procCoCreateInstance = modOle32.NewProc("CoCreateInstance")
	procCoTaskMemFree    = modOle32.NewProc("CoTaskMemFree")
)

func loadFileLockerDragDrop() bool {
	return winreg.GetDWORD(winreg.CurrentUser, fileLockerRegPath, "DragDropEnabled", 0) == 1
}

func saveFileLockerDragDrop(enabled bool) error {
	key, err := winreg.Create(winreg.CurrentUser, fileLockerRegPath, true)
	if err != nil {
		return err
	}
	defer key.Close()
	var v uint32
	if enabled {
		v = 1
	}
	return key.SetDWORD("DragDropEnabled", v)
}

// droppedFilePath 从 OLE 拖放的 HDROP 中取第一个文件路径（调用方负责释放 STGMEDIUM）。
func droppedFilePath(hDrop uintptr) string {
	n, _, _ := procDragQueryFileW.Call(hDrop, 0xFFFFFFFF, 0, 0)
	if n == 0 {
		return ""
	}
	buf := make([]uint16, 4096)
	got, _, _ := procDragQueryFileW.Call(hDrop, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if got == 0 || got >= uintptr(len(buf)) {
		return ""
	}
	return syscall.UTF16ToString(buf[:got])
}

// startFileLockQuery 异步查询文件占用并通过 fileLockerResult 事件推送结果。
func (w *settingsWindow) startFileLockQuery(path string) {
	w.postUI(func() {
		w.sendJSON(rpcEvent{Event: "fileLockerBusy", Data: map[string]string{"path": path}})
	})
	go func() {
		defer recoverAndLogPanic("filelocker-query")
		lockers, err := filelock.FindLockers(path)
		data := map[string]any{"path": path, "lockers": lockers}
		if err != nil {
			data["error"] = err.Error()
			data["lockers"] = []filelock.Locker{}
		}
		w.postUI(func() {
			w.sendJSON(rpcEvent{Event: "fileLockerResult", Data: data})
		})
	}()
}

type fileDlgGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	// CLSID_FileOpenDialog {DC1C5A9C-E88A-4DDE-A5A1-60F82A20AEF7}
	clsidFileOpenDialog = fileDlgGUID{0xDC1C5A9C, 0xE88A, 0x4DDE, [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	// IID_IFileOpenDialog {D57C7288-D4AD-4768-BE02-9D969532D960}
	iidIFileOpenDialog = fileDlgGUID{0xD57C7288, 0xD4AD, 0x4768, [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
)

// iFileOpenDialogVtbl 仅声明到 GetResult（槽位 20）为止。
type iFileOpenDialogVtbl struct {
	QueryInterface      uintptr
	AddRef              uintptr
	Release             uintptr
	Show                uintptr // 3 (IModalWindow)
	SetFileTypes        uintptr
	SetFileTypeIndex    uintptr
	GetFileTypeIndex    uintptr
	Advise              uintptr
	Unadvise            uintptr
	SetOptions          uintptr // 9
	GetOptions          uintptr // 10
	SetDefaultFolder    uintptr
	SetFolder           uintptr
	GetFolder           uintptr
	GetCurrentSelection uintptr
	SetFileName         uintptr
	GetFileName         uintptr
	SetTitle            uintptr // 17
	SetOkButtonLabel    uintptr
	SetFileNameLabel    uintptr
	GetResult           uintptr // 20
}

type iFileOpenDialog struct {
	Vtbl *iFileOpenDialogVtbl
}

type iShellItemVtbl struct {
	QueryInterface uintptr
	AddRef         uintptr
	Release        uintptr
	BindToHandler  uintptr
	GetParent      uintptr
	GetDisplayName uintptr // 5
	GetAttributes  uintptr
	Compare        uintptr
}

type iShellItem struct {
	Vtbl *iShellItemVtbl
}

func fileDlgUTF16ToString(p *uint16) string {
	if p == nil {
		return ""
	}
	const maxLen = 1 << 24
	s := unsafe.Slice(p, maxLen)
	n := 0
	for n < maxLen && s[n] != 0 {
		n++
	}
	return syscall.UTF16ToString(s[:n])
}

// browseFileToCheck 用现代 IFileOpenDialog 选择文件，返回选中路径（取消返回空）。
// 设 FOS_NOVALIDATE 并清除 FOS_FILEMUSTEXIST，避免对话框打开/校验文件——
// 否则独占锁定的文件会触发「该文件正在使用」。存在性交由 FindLockers 的 os.Stat 校验。
func browseFileToCheck(hwnd uintptr) string {
	// IFileOpenDialog 需 STA；本函数在 RPC goroutine 线程调用，独立初始化并锁定线程。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	procCoInitializeEx.Call(0, 2) // COINIT_APARTMENTTHREADED
	defer procCoUninitialize.Call()

	var dlg *iFileOpenDialog
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0, 1, // CLSCTX_INPROC_SERVER
		uintptr(unsafe.Pointer(&iidIFileOpenDialog)), uintptr(unsafe.Pointer(&dlg)),
	)
	if int32(hr) < 0 || dlg == nil {
		return ""
	}
	defer syscall.SyscallN(dlg.Vtbl.Release, uintptr(unsafe.Pointer(dlg)))

	var opts uint32
	syscall.SyscallN(dlg.Vtbl.GetOptions, uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(&opts)))
	opts &^= 0x1000             // 清除 FOS_FILEMUSTEXIST
	opts |= 0x100 | 0x800 | 0x8 // FOS_NOVALIDATE | FOS_PATHMUSTEXIST | FOS_NOCHANGEDIR
	syscall.SyscallN(dlg.Vtbl.SetOptions, uintptr(unsafe.Pointer(dlg)), uintptr(opts))

	title, _ := syscall.UTF16PtrFromString("选择要检查占用的文件")
	syscall.SyscallN(dlg.Vtbl.SetTitle, uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(title)))

	if hr, _, _ := syscall.SyscallN(dlg.Vtbl.Show, uintptr(unsafe.Pointer(dlg)), hwnd); int32(hr) < 0 {
		return ""
	}

	var item *iShellItem
	hr, _, _ = syscall.SyscallN(dlg.Vtbl.GetResult, uintptr(unsafe.Pointer(dlg)), uintptr(unsafe.Pointer(&item)))
	if int32(hr) < 0 || item == nil {
		return ""
	}
	defer syscall.SyscallN(item.Vtbl.Release, uintptr(unsafe.Pointer(item)))

	var psz *uint16
	hr, _, _ = syscall.SyscallN(item.Vtbl.GetDisplayName, uintptr(unsafe.Pointer(item)), 0x80058000, uintptr(unsafe.Pointer(&psz))) // SIGDN_FILESYSPATH
	if int32(hr) < 0 || psz == nil {
		return ""
	}
	defer procCoTaskMemFree.Call(uintptr(unsafe.Pointer(psz)))
	return fileDlgUTF16ToString(psz)
}

// closeLockingProcesses 结束指定占用进程：仅允许结束最新查询中非受保护的占用进程，
// 结束后重查返回剩余占用。
func closeLockingProcesses(path string, pids []uint32) (map[string]any, error) {
	latest, err := filelock.FindLockers(path)
	if err != nil {
		return nil, err
	}
	allowed := make(map[uint32]bool, len(latest))
	for _, l := range latest {
		if !l.Critical {
			allowed[l.PID] = true
		}
	}
	type killResult struct {
		PID   uint32 `json:"pid"`
		OK    bool   `json:"ok"`
		Error string `json:"error,omitempty"`
	}
	results := make([]killResult, 0, len(pids))
	for _, pid := range pids {
		if !allowed[pid] {
			results = append(results, killResult{PID: pid, Error: "进程不在占用列表或受系统保护"})
			continue
		}
		if err := filelock.Terminate(pid, 3*time.Second); err != nil {
			results = append(results, killResult{PID: pid, Error: err.Error()})
		} else {
			results = append(results, killResult{PID: pid, OK: true})
		}
	}
	remaining, err := filelock.FindLockers(path)
	if err != nil {
		return nil, fmt.Errorf("复查占用失败：%w", err)
	}
	return map[string]any{"results": results, "remaining": remaining}, nil
}
