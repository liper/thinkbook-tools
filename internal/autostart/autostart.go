//go:build windows

// Package autostart 管理开机自启注册表项（HKCU\Software\Microsoft\Windows\CurrentVersion\Run）。
package autostart

import (
	"fmt"
	"os"
	"path/filepath"

	"thinkbook-tools/internal/winreg"
)

const (
	runRegPath         = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName       = `ThinkBookTools`
	legacyRunValueName = `ThinkBookChargeTray`
)

func IsEnabled() bool {
	key, err := winreg.Open(winreg.CurrentUser, runRegPath, false)
	if err != nil {
		return false
	}
	defer key.Close()
	return key.HasStringValue(runValueName)
}

func SetEnabled(enable bool) error {
	key, err := winreg.Open(winreg.CurrentUser, runRegPath, true)
	if err != nil {
		return fmt.Errorf("打开开机自启注册表项失败: %w", err)
	}
	defer key.Close()

	if !enable {
		if err := key.DeleteValue(runValueName); err != nil {
			return fmt.Errorf("移除开机自启项失败: %w", err)
		}
		key.DeleteValue(legacyRunValueName)
		return nil
	}

	exePath, err := os.Executable()
	if err != nil {
		return err
	}
	exePath, err = filepath.Abs(exePath)
	if err != nil {
		return err
	}

	if err := key.SetStringValue(runValueName, `"`+exePath+`"`); err != nil {
		return fmt.Errorf("写入开机自启项失败: %w", err)
	}
	// 清理旧版应用名遗留的自启项，避免重复启动
	key.DeleteValue(legacyRunValueName)
	return nil
}
