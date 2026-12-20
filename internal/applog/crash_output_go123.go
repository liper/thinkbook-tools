//go:build windows && go1.23

package applog

import (
	"os"
	"runtime/debug"
)

// attachCrashOutput 利用 Go 1.23+ runtime/debug.SetCrashOutput 将无法被 recover()
// 捕获的 runtime fatal error / 原生内存异常也自动写入当前日志文件。
func attachCrashOutput(f *os.File) {
	if f == nil {
		return
	}
	_ = debug.SetCrashOutput(f, debug.CrashOptions{})
}
