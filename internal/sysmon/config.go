//go:build windows

package sysmon

import (
	"fmt"

	"thinkbook-tools/internal/winreg"
)

const taskbarMonitorRegPath = `Software\ThinkBookTools\TaskbarMonitor`

// DisplayMode 控制任务栏监控显示在哪一块显示器上。
type DisplayMode uint32

const (
	// DisplayPrimary 仅在主显示器任务栏显示。
	DisplayPrimary DisplayMode = 0
	// DisplaySecondary 在指定的副显示器任务栏显示（若副屏未连接则临时回退主显示器）。
	DisplaySecondary DisplayMode = 1
	// DisplayAll 在所有已连接显示器的任务栏上同时显示。
	DisplayAll DisplayMode = 2
)

func (m DisplayMode) Label() string {
	switch m {
	case DisplayPrimary:
		return "仅主屏"
	case DisplaySecondary:
		return "指定副屏"
	case DisplayAll:
		return "全部屏幕"
	default:
		return "仅主屏"
	}
}

func sanitizeDisplayMode(v uint32) DisplayMode {
	switch DisplayMode(v) {
	case DisplayPrimary, DisplaySecondary, DisplayAll:
		return DisplayMode(v)
	default:
		return DisplayPrimary
	}
}

// Config 保存任务栏监控的持久化设置。
type Config struct {
	Enabled        bool
	DisplayMode    DisplayMode
	SecondaryIndex int // 0-based 副显示器序号，仅 DisplayMode == DisplaySecondary 时生效
}

// DefaultConfig 返回默认配置：默认关闭，开启后默认显示在主显示器。
func DefaultConfig() Config {
	return Config{
		Enabled:        false,
		DisplayMode:    DisplayPrimary,
		SecondaryIndex: 0,
	}
}

// Normalize 规范化配置字段，防止异常值导致越界。
func (c Config) Normalize() Config {
	c.DisplayMode = sanitizeDisplayMode(uint32(c.DisplayMode))
	if c.SecondaryIndex < 0 {
		c.SecondaryIndex = 0
	}
	return c
}

// SummaryText 返回用于主面板状态提示的简短描述。
func (c Config) SummaryText() string {
	if !c.Enabled {
		return "已关闭"
	}
	switch c.DisplayMode {
	case DisplaySecondary:
		return fmt.Sprintf("副屏 %d", c.SecondaryIndex+1)
	case DisplayAll:
		return "全部屏幕"
	default:
		return "主屏"
	}
}

// LoadConfig 从 HKCU\Software\ThinkBookTools\TaskbarMonitor 读取配置。
func LoadConfig() Config {
	cfg := DefaultConfig()
	key, err := winreg.Open(winreg.CurrentUser, taskbarMonitorRegPath, false)
	if err != nil {
		return cfg
	}
	defer key.Close()

	if v, ok := key.GetDWORD("Enabled"); ok {
		cfg.Enabled = v != 0
	}
	if v, ok := key.GetDWORD("DisplayMode"); ok {
		cfg.DisplayMode = sanitizeDisplayMode(v)
	}
	if v, ok := key.GetDWORD("SecondaryIndex"); ok {
		cfg.SecondaryIndex = int(v)
	}
	return cfg.Normalize()
}

// SaveConfig 将配置写入 HKCU\Software\ThinkBookTools\TaskbarMonitor。
func SaveConfig(cfg Config) error {
	cfg = cfg.Normalize()
	key, err := winreg.Create(winreg.CurrentUser, taskbarMonitorRegPath, true)
	if err != nil {
		return fmt.Errorf("创建任务栏监控配置注册表项失败: %w", err)
	}
	defer key.Close()

	var en uint32
	if cfg.Enabled {
		en = 1
	}
	if err := key.SetDWORD("Enabled", en); err != nil {
		return err
	}
	if err := key.SetDWORD("DisplayMode", uint32(cfg.DisplayMode)); err != nil {
		return err
	}
	return key.SetDWORD("SecondaryIndex", uint32(cfg.SecondaryIndex))
}
