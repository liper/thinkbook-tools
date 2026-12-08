//go:build windows

package main

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

const (
	autoPowerRegPath = `Software\ThinkBookTools\AutoPower`
)

var (
	procRegCreateKeyExW = modAdvapi32.NewProc("RegCreateKeyExW")
)

type AutoSceneConfig struct {
	Enabled bool
	ACPerf  PerfMode // PerfUnknown 表示不切换
	DCPerf  PerfMode // PerfUnknown 表示不切换
	ACHz    uint32   // 0 表示不切换
	DCHz    uint32   // 0 表示不切换
}

func DefaultAutoSceneConfig(disp DisplayRefreshInfo) AutoSceneConfig {
	cfg := AutoSceneConfig{
		Enabled: false,
		ACPerf:  PerfBalanced,
		DCPerf:  PerfQuiet,
	}
	if disp.SupportsMultiHz() {
		cfg.ACHz = disp.HighHz
		cfg.DCHz = disp.LowHz
	}
	return cfg
}

func readRegDWORD(hKey uintptr, name string) (uint32, bool) {
	p, _ := syscall.UTF16PtrFromString(name)
	var typ uint32
	var val uint32
	size := uint32(unsafe.Sizeof(val))
	ret, _, _ := procRegQueryValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(p)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&val)),
		uintptr(unsafe.Pointer(&size)),
	)
	if ret != 0 || typ != regDword {
		return 0, false
	}
	return val, true
}

func writeRegDWORD(hKey uintptr, name string, val uint32) error {
	p, _ := syscall.UTF16PtrFromString(name)
	ret, _, _ := procRegSetValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(p)),
		0,
		regDword,
		uintptr(unsafe.Pointer(&val)),
		unsafe.Sizeof(val),
	)
	if ret != 0 {
		return fmt.Errorf("写入注册表项 %s 失败 (code=%d)", name, ret)
	}
	return nil
}

func sanitizePerfMode(v uint32) PerfMode {
	switch PerfMode(v) {
	case PerfQuiet, PerfBalanced, PerfPerformance:
		return PerfMode(v)
	default:
		return PerfUnknown
	}
}

func LoadAutoSceneConfig(disp DisplayRefreshInfo) AutoSceneConfig {
	cfg := DefaultAutoSceneConfig(disp)

	subKey, _ := syscall.UTF16PtrFromString(autoPowerRegPath)
	var hKey uintptr
	ret, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKey)),
		0,
		keyQueryValue,
		uintptr(unsafe.Pointer(&hKey)),
	)
	if ret != 0 {
		return cfg
	}
	defer procRegCloseKey.Call(hKey)

	if v, ok := readRegDWORD(hKey, "Enabled"); ok {
		cfg.Enabled = v != 0
	}
	if v, ok := readRegDWORD(hKey, "ACPerf"); ok {
		cfg.ACPerf = sanitizePerfMode(v)
	}
	if v, ok := readRegDWORD(hKey, "DCPerf"); ok {
		cfg.DCPerf = sanitizePerfMode(v)
	}
	if v, ok := readRegDWORD(hKey, "ACHz"); ok {
		cfg.ACHz = v
	}
	if v, ok := readRegDWORD(hKey, "DCHz"); ok {
		cfg.DCHz = v
	}
	return cfg
}

func SaveAutoSceneConfig(cfg AutoSceneConfig) error {
	subKey, _ := syscall.UTF16PtrFromString(autoPowerRegPath)
	var hKey uintptr
	ret, _, _ := procRegCreateKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKey)),
		0,
		0,
		0,
		keySetValue|keyQueryValue,
		0,
		uintptr(unsafe.Pointer(&hKey)),
		0,
	)
	if ret != 0 {
		return fmt.Errorf("创建配置注册表项失败 (code=%d)", ret)
	}
	defer procRegCloseKey.Call(hKey)

	var en uint32
	if cfg.Enabled {
		en = 1
	}
	if err := writeRegDWORD(hKey, "Enabled", en); err != nil {
		return err
	}
	if err := writeRegDWORD(hKey, "ACPerf", uint32(cfg.ACPerf)); err != nil {
		return err
	}
	if err := writeRegDWORD(hKey, "DCPerf", uint32(cfg.DCPerf)); err != nil {
		return err
	}
	if err := writeRegDWORD(hKey, "ACHz", cfg.ACHz); err != nil {
		return err
	}
	return writeRegDWORD(hKey, "DCHz", cfg.DCHz)
}

func (c AutoSceneConfig) SummaryText(pluggedIn bool) string {
	perf := c.DCPerf
	hz := c.DCHz
	if pluggedIn {
		perf = c.ACPerf
		hz = c.ACHz
	}
	var parts []string
	if perf != PerfUnknown {
		parts = append(parts, shortPerfLabel(perf, false))
	}
	if hz > 0 {
		parts = append(parts, fmt.Sprintf("%dHz", hz))
	}
	if len(parts) == 0 {
		return "不切换"
	}
	return strings.Join(parts, " + ")
}

type AutoSceneResult struct {
	PerfInfo    PerfModeInfo
	PerfChanged bool
	PerfErr     error
	DispInfo    DisplayRefreshInfo
	HzChanged   bool
	HzErr       error
	Summary     string
}

// ApplyAutoScene 根据当前插电/离电状态应用对应的性能模式与内置屏刷新率。
func ApplyAutoScene(cfg AutoSceneConfig, pluggedIn bool) AutoSceneResult {
	var res AutoSceneResult
	targetPerf := cfg.DCPerf
	targetHz := cfg.DCHz
	sceneName := "离电"
	if pluggedIn {
		targetPerf = cfg.ACPerf
		targetHz = cfg.ACHz
		sceneName = "插电"
	}

	var applied []string

	if targetPerf != PerfUnknown {
		cur, err := GetPerformanceMode()
		if err != nil || cur.Mode != targetPerf {
			next, setErr := SetPerformanceMode(targetPerf)
			res.PerfInfo = next
			res.PerfErr = setErr
			if setErr == nil {
				res.PerfChanged = true
				applied = append(applied, next.Mode.Label())
			}
		} else {
			res.PerfInfo = cur
		}
	}

	if targetHz > 0 {
		curDisp, err := GetInternalDisplayRefresh()
		if err == nil && curDisp.CurrentHz != targetHz {
			nextDisp, setErr := SetInternalDisplayRefresh(targetHz)
			res.DispInfo = nextDisp
			res.HzErr = setErr
			if setErr == nil {
				res.HzChanged = true
				applied = append(applied, fmt.Sprintf("%dHz", nextDisp.CurrentHz))
			}
		} else {
			res.DispInfo = curDisp
			res.HzErr = err
		}
	}

	if len(applied) > 0 {
		res.Summary = fmt.Sprintf("%s联动已切换：%s", sceneName, strings.Join(applied, " · "))
	}
	return res
}
