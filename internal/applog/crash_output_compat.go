//go:build windows && !go1.23

package applog

import "os"

func attachCrashOutput(_ *os.File) {}
