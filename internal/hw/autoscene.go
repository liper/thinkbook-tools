//go:build windows

package hw

import (
	"fmt"
	"strings"
	"time"

	"thinkbook-tools/internal/winreg"
)

const (
	autoPowerRegPath = `Software\ThinkBookTools\AutoPower`
)

type AutoSceneConfig struct {
	Enabled       bool
	ACPerf        PerfMode // PerfUnknown 表示不切换
	DCPerf        PerfMode // PerfUnknown 表示不切换
	ACHz          uint32   // 0 表示不切换
	DCHz          uint32   // 0 表示不切换
	AutoDynamicHz bool     // 刷新率为「不变」时：离电开启动态刷新率、插电关闭动态刷新率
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

	key, err := winreg.Open(winreg.CurrentUser, autoPowerRegPath, false)
	if err != nil {
		return cfg
	}
	defer key.Close()

	if v, ok := key.GetDWORD("Enabled"); ok {
		cfg.Enabled = v != 0
	}
	if v, ok := key.GetDWORD("ACPerf"); ok {
		cfg.ACPerf = sanitizePerfMode(v)
	}
	if v, ok := key.GetDWORD("DCPerf"); ok {
		cfg.DCPerf = sanitizePerfMode(v)
	}
	if v, ok := key.GetDWORD("ACHz"); ok {
		cfg.ACHz = v
	}
	if v, ok := key.GetDWORD("DCHz"); ok {
		cfg.DCHz = v
	}
	if v, ok := key.GetDWORD("AutoDynamicHz"); ok {
		cfg.AutoDynamicHz = v != 0
	}
	return cfg
}

func SaveAutoSceneConfig(cfg AutoSceneConfig) error {
	key, err := winreg.Create(winreg.CurrentUser, autoPowerRegPath, true)
	if err != nil {
		return fmt.Errorf("创建配置注册表项失败: %w", err)
	}
	defer key.Close()

	var en uint32
	if cfg.Enabled {
		en = 1
	}
	if err := key.SetDWORD("Enabled", en); err != nil {
		return err
	}
	if err := key.SetDWORD("ACPerf", uint32(cfg.ACPerf)); err != nil {
		return err
	}
	if err := key.SetDWORD("DCPerf", uint32(cfg.DCPerf)); err != nil {
		return err
	}
	if err := key.SetDWORD("ACHz", cfg.ACHz); err != nil {
		return err
	}
	if err := key.SetDWORD("DCHz", cfg.DCHz); err != nil {
		return err
	}
	var autoDyn uint32
	if cfg.AutoDynamicHz {
		autoDyn = 1
	}
	return key.SetDWORD("AutoDynamicHz", autoDyn)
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
		parts = append(parts, perf.ShortLabel())
	}
	if hz > 0 {
		parts = append(parts, fmt.Sprintf("%dHz", hz))
	} else if c.AutoDynamicHz {
		if pluggedIn {
			parts = append(parts, "关闭动态刷新率")
		} else {
			parts = append(parts, "开启动态刷新率")
		}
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

// ApplyAutoScene 根据当前插电/离电状态立即应用对应的性能模式与内置屏刷新率。
func ApplyAutoScene(cfg AutoSceneConfig, pluggedIn bool) AutoSceneResult {
	return ApplyAutoSceneWithSettle(cfg, pluggedIn, 0)
}

// ApplyAutoSceneWithSettle 在电源状态切换后应用联动策略。
// settleDelay > 0 时先短暂等待 Windows / 显卡驱动完成自身的 AC/DC 切换，
// 并在刷新率切换后进行回读校验与重试，避免切换瞬间被系统或驱动覆盖。
func ApplyAutoSceneWithSettle(cfg AutoSceneConfig, pluggedIn bool, settleDelay time.Duration) AutoSceneResult {
	var res AutoSceneResult
	targetPerf := cfg.DCPerf
	targetHz := cfg.DCHz
	sceneName := "离电"
	if pluggedIn {
		targetPerf = cfg.ACPerf
		targetHz = cfg.ACHz
		sceneName = "插电"
	}

	if settleDelay > 0 {
		time.Sleep(settleDelay)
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
		retryDelays := []time.Duration{0, 600 * time.Millisecond, 1200 * time.Millisecond}
		var lastDisp DisplayRefreshInfo
		var lastErr error
		changed := false

		for attempt, wait := range retryDelays {
			if wait > 0 {
				time.Sleep(wait)
			}
			curDisp, err := GetInternalDisplayRefresh()
			if err != nil {
				lastDisp = curDisp
				lastErr = err
				continue
			}
			lastDisp = curDisp
			if curDisp.CurrentHz == targetHz && !curDisp.DynamicRefreshEnabled {
				lastErr = nil
				// 首次即目标值时，若属于电源边沿切换，额外复核一次防止驱动稍后改回
				if attempt == 0 && settleDelay > 0 {
					time.Sleep(500 * time.Millisecond)
					if checkDisp, checkErr := GetInternalDisplayRefresh(); checkErr == nil {
						lastDisp = checkDisp
						if checkDisp.CurrentHz == targetHz && !checkDisp.DynamicRefreshEnabled {
							break
						}
					} else {
						break
					}
				} else {
					break
				}
			}

			nextDisp, setErr := SetInternalDisplayRefresh(targetHz)
			lastDisp = nextDisp
			lastErr = setErr
			if setErr == nil && nextDisp.CurrentHz == targetHz && !nextDisp.DynamicRefreshEnabled {
				changed = true
				// 电源边沿切换时短暂停顿复核，若驱动又改回则继续下一轮重试
				if settleDelay > 0 && attempt < len(retryDelays)-1 {
					time.Sleep(550 * time.Millisecond)
					if verifyDisp, verifyErr := GetInternalDisplayRefresh(); verifyErr == nil {
						lastDisp = verifyDisp
						if verifyDisp.CurrentHz == targetHz && !verifyDisp.DynamicRefreshEnabled {
							break
						}
						continue
					}
				}
				break
			}
		}

		res.DispInfo = lastDisp
		res.HzErr = lastErr
		if changed && lastErr == nil {
			res.HzChanged = true
			applied = append(applied, fmt.Sprintf("%dHz", lastDisp.CurrentHz))
		}
	} else if cfg.AutoDynamicHz {
		// 仅当目标刷新率为「不变」时，离电开启动态刷新率、插电关闭动态刷新率（不修改基础刷新率）
		wantDynamic := !pluggedIn
		retryDelays := []time.Duration{0, 600 * time.Millisecond, 1200 * time.Millisecond}
		var lastDisp DisplayRefreshInfo
		var lastErr error
		changed := false

		for attempt, wait := range retryDelays {
			if wait > 0 {
				time.Sleep(wait)
			}
			curDisp, err := GetInternalDisplayRefresh()
			if err != nil {
				lastDisp = curDisp
				lastErr = err
				continue
			}
			lastDisp = curDisp
			if curDisp.DynamicRefreshEnabled == wantDynamic {
				lastErr = nil
				if attempt == 0 && settleDelay > 0 {
					time.Sleep(500 * time.Millisecond)
					if checkDisp, checkErr := GetInternalDisplayRefresh(); checkErr == nil {
						lastDisp = checkDisp
						if checkDisp.DynamicRefreshEnabled == wantDynamic {
							break
						}
					} else {
						break
					}
				} else {
					break
				}
			}

			nextDisp, setErr := SetInternalDisplayDynamicRefresh(wantDynamic)
			lastDisp = nextDisp
			lastErr = setErr
			if setErr == nil && nextDisp.DynamicRefreshEnabled == wantDynamic {
				changed = true
				if settleDelay > 0 && attempt < len(retryDelays)-1 {
					time.Sleep(550 * time.Millisecond)
					if verifyDisp, verifyErr := GetInternalDisplayRefresh(); verifyErr == nil {
						lastDisp = verifyDisp
						if verifyDisp.DynamicRefreshEnabled == wantDynamic {
							break
						}
						continue
					}
				}
				break
			}
		}

		res.DispInfo = lastDisp
		res.HzErr = lastErr
		if changed && lastErr == nil {
			res.HzChanged = true
			if wantDynamic {
				applied = append(applied, "开启动态刷新率")
			} else {
				applied = append(applied, "关闭动态刷新率")
			}
		}
	}

	if len(applied) > 0 {
		res.Summary = fmt.Sprintf("%s联动已切换：%s", sceneName, strings.Join(applied, " · "))
	}
	return res
}
