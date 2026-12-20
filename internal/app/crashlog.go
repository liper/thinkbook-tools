//go:build windows

package app

import (
	"runtime/debug"

	"thinkbook-tools/internal/applog"
)

// writeCrashRecord 将未捕获 panic 现场与堆栈写入统一日志系统并立即刷盘。
func writeCrashRecord(source string, recovered any, stack []byte) {
	applog.WriteFatal(source, recovered, stack)
}

// recoverAndLogPanic 用于后台 goroutine 顶层 defer：发生 panic 时将堆栈落盘，防止静默带崩整个托盘进程。
func recoverAndLogPanic(source string) {
	if r := recover(); r != nil {
		writeCrashRecord(source, r, debug.Stack())
	}
}
