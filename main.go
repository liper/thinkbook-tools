//go:build windows

package main

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

const (
	attachParentProcess = ^uintptr(0) // (DWORD)-1
	fileTypeUnknown     = 0
)

var (
	procAttachConsole = modKernel32.NewProc("AttachConsole")
	procGetFileType   = modKernel32.NewProc("GetFileType")
)

func hasValidStdHandle(which int) bool {
	h, err := syscall.GetStdHandle(which)
	if err != nil || h == 0 || h == syscall.InvalidHandle {
		return false
	}
	ft, _, _ := procGetFileType.Call(uintptr(h))
	return ft != fileTypeUnknown
}

func attachParentConsole() {
	stdoutOK := hasValidStdHandle(syscall.STD_OUTPUT_HANDLE)
	stderrOK := hasValidStdHandle(syscall.STD_ERROR_HANDLE)
	if stdoutOK && stderrOK {
		return
	}
	ret, _, _ := procAttachConsole.Call(attachParentProcess)
	if ret == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		if !stdoutOK {
			os.Stdout = f
		}
		if !stderrOK {
			os.Stderr = f
		}
	}
}

func runCLI(args []string) int {
	attachParentConsole()
	cmd := strings.ToLower(strings.TrimSpace(args[0]))

	switch cmd {
	case "status", "get":
		exitCode := 0
		info, err := GetBatteryMode()
		if err != nil {
			fmt.Fprintf(os.Stderr, "充电模式读取失败: %v\n", err)
			exitCode = 1
		} else {
			fmt.Printf("当前充电模式: %s (raw=0x%08X, conservation=%v, rapid=%v, rapidSupported=%v)\n",
				info.Mode.Label(), info.Raw, info.Conservation, info.RapidCharge, info.RapidSupported)
		}
		perf, perfErr := GetPerformanceMode()
		if perfErr != nil {
			fmt.Fprintf(os.Stderr, "性能模式读取失败: %v\n", perfErr)
			exitCode = 1
		} else {
			fmt.Printf("当前性能模式: %s (dytc=0x%08X, dytcAvail=%v, overlay=%s)\n",
				perf.Mode.Label(), perf.DYTCRaw, perf.DYTCAvail, perf.OverlayGUID.String())
		}
		pwr := GetSystemPowerInfo()
		if pwr.Percent >= 0 {
			fmt.Printf("电池电量: %d%% (已插电=%v)\n", pwr.Percent, pwr.PluggedIn)
		}
		return exitCode

	case "conservation", "conserve", "smart", "on":
		return cliSwitch(ModeConservation)

	case "normal", "off":
		return cliSwitch(ModeNormal)

	case "rapid", "fast":
		return cliSwitch(ModeRapid)

	case "quiet", "eco", "low":
		return cliSwitchPerf(PerfQuiet)

	case "balanced", "auto":
		return cliSwitchPerf(PerfBalanced)

	case "performance", "beast":
		return cliSwitchPerf(PerfPerformance)

	case "perf":
		if len(args) < 2 {
			return cliPerfStatus()
		}
		switch strings.ToLower(strings.TrimSpace(args[1])) {
		case "status", "get":
			return cliPerfStatus()
		case "quiet", "eco", "low":
			return cliSwitchPerf(PerfQuiet)
		case "balanced", "smart", "auto":
			return cliSwitchPerf(PerfBalanced)
		case "performance", "high", "beast":
			return cliSwitchPerf(PerfPerformance)
		default:
			fmt.Fprintf(os.Stderr, "未知性能模式参数: %s（可选: status|quiet|balanced|performance）\n", args[1])
			return 2
		}

	case "-h", "--help", "help":
		fmt.Println("用法:")
		fmt.Println("  thinkbook-tools.exe                 启动系统托盘图标")
		fmt.Println("  thinkbook-tools.exe status          查看当前充电模式、性能模式与电量")
		fmt.Println("  thinkbook-tools.exe conservation    切换至养护模式")
		fmt.Println("  thinkbook-tools.exe normal          切换至常规模式")
		fmt.Println("  thinkbook-tools.exe rapid           切换至智能快充")
		fmt.Println("  thinkbook-tools.exe quiet           切换至节能模式")
		fmt.Println("  thinkbook-tools.exe balanced        切换至智能模式")
		fmt.Println("  thinkbook-tools.exe performance     切换至性能模式")
		fmt.Println("  thinkbook-tools.exe perf [status|quiet|balanced|performance]")
		return 0

	default:
		fmt.Fprintf(os.Stderr, "未知参数: %s（使用 --help 查看用法）\n", args[0])
		return 2
	}
}

func cliPerfStatus() int {
	perf, err := GetPerformanceMode()
	if err != nil {
		fmt.Fprintf(os.Stderr, "性能模式读取失败: %v\n", err)
		return 1
	}
	fmt.Printf("当前性能模式: %s (dytc=0x%08X, dytcAvail=%v, overlay=%s)\n",
		perf.Mode.Label(), perf.DYTCRaw, perf.DYTCAvail, perf.OverlayGUID.String())
	return 0
}

func cliSwitchPerf(target PerfMode) int {
	perf, err := SetPerformanceMode(target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "性能模式切换失败: %v\n", err)
		return 1
	}
	fmt.Printf("已切换性能模式至: %s (dytc=0x%08X, overlay=%s)\n",
		perf.Mode.Label(), perf.DYTCRaw, perf.OverlayGUID.String())
	if perf.Mode != target {
		fmt.Fprintf(os.Stderr, "警告: 回读性能模式为 %s，与目标 %s 不一致\n", perf.Mode.Label(), target.Label())
		return 1
	}
	return 0
}

func cliSwitch(target ChargeMode) int {
	info, err := SetBatteryMode(target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "切换失败: %v\n", err)
		return 1
	}
	fmt.Printf("已切换至: %s (raw=0x%08X)\n", info.Mode.Label(), info.Raw)
	if info.Mode != target {
		fmt.Fprintf(os.Stderr, "警告: 硬件回读模式为 %s，与目标 %s 不一致\n", info.Mode.Label(), target.Label())
		return 1
	}
	return 0
}

func main() {
	if len(os.Args) > 1 {
		os.Exit(runCLI(os.Args[1:]))
	}
	if err := runTray(); err != nil {
		showMessageBox("ThinkBook Tools - 启动失败", err.Error(), mbOK|mbIconError)
		syscall.Exit(1)
	}
}
