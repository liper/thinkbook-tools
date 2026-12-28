//go:build windows

package hw

import (
	"syscall"
)

// 本包统一持有的 Win32 模块句柄。LazyDLL 是惰性 LoadLibrary，
// 由系统引用计数管理，集中声明便于查找依赖来源。
var (
	modAdvapi32 = syscall.NewLazyDLL("advapi32.dll")
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modMscms    = syscall.NewLazyDLL("mscms.dll")
	modOle32    = syscall.NewLazyDLL("ole32.dll")
	modOleAut32 = syscall.NewLazyDLL("oleaut32.dll")
	modPowrProf = syscall.NewLazyDLL("powrprof.dll")
	modRpcrt4   = syscall.NewLazyDLL("rpcrt4.dll")
	modSetupAPI = syscall.NewLazyDLL("setupapi.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")
	modUser32   = syscall.NewLazyDLL("user32.dll")
)
