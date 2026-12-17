//go:build windows

// Package autostart 管理开机自启注册表项（HKCU\Software\Microsoft\Windows\CurrentVersion\Run）。
package autostart

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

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

	command, err := currentRunCommand()
	if err != nil {
		return err
	}
	if err := key.SetStringValue(runValueName, command); err != nil {
		return fmt.Errorf("写入开机自启项失败: %w", err)
	}
	// 清理旧版应用名遗留的自启项，避免重复启动
	key.DeleteValue(legacyRunValueName)
	return nil
}

// SyncPath 在已启用开机自启时，将 Run 项中的启动命令校正为当前 exe 路径。
// 版本升级导致文件名变化后，启动新版本即可自动修复过期的自启路径。
func SyncPath() (bool, error) {
	key, err := winreg.Open(winreg.CurrentUser, runRegPath, true)
	if err != nil {
		return false, nil
	}
	defer key.Close()

	stored, ok := key.GetStringValue(runValueName)
	if !ok {
		return false, nil
	}
	command, err := currentRunCommand()
	if err != nil {
		return false, err
	}
	return syncRunValue(&key, runValueName, stored, command)
}

func syncRunValue(key *winreg.Key, valueName, stored, command string) (bool, error) {
	if isCurrentRunCommand(stored, command) {
		return false, nil
	}
	if err := key.SetStringValue(valueName, command); err != nil {
		return false, fmt.Errorf("更新开机自启路径失败: %w", err)
	}
	return true, nil
}

func currentRunCommand() (string, error) {
	exePath, err := os.Executable()
	if err != nil {
		return "", err
	}
	exePath, err = filepath.Abs(exePath)
	if err != nil {
		return "", err
	}
	return `"` + exePath + `"`, nil
}

func isCurrentRunCommand(stored, current string) bool {
	return strings.EqualFold(strings.TrimSpace(stored), current)
}
