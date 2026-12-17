//go:build windows

package autostart

import (
	"fmt"
	"os"
	"testing"

	"thinkbook-tools/internal/winreg"
)

func TestSyncRunValueRewritesStaleExePath(t *testing.T) {
	key, err := winreg.Open(winreg.CurrentUser, runRegPath, true)
	if err != nil {
		t.Skipf("无法打开 Run 注册表项，跳过: %v", err)
	}
	defer key.Close()

	valueName := fmt.Sprintf("ThinkBookToolsSelfHealTest_%d", os.Getpid())
	defer key.DeleteValue(valueName)

	oldCommand := `"C:\OldVersion\thinkbook-tools-v1.8.3.exe"`
	newCommand := `"C:\NewVersion\thinkbook-tools-v1.8.4.exe"`

	if err := key.SetStringValue(valueName, oldCommand); err != nil {
		t.Fatalf("写入旧 exe 路径失败: %v", err)
	}

	updated, err := syncRunValue(&key, valueName, oldCommand, newCommand)
	if err != nil {
		t.Fatalf("syncRunValue failed: %v", err)
	}
	if !updated {
		t.Fatalf("旧 exe 路径应被判定为过期并更新")
	}
	stored, ok := key.GetStringValue(valueName)
	if !ok || stored != newCommand {
		t.Fatalf("自愈后路径 = %q ok=%v, want %q", stored, ok, newCommand)
	}

	// 再次同步相同路径应保持幂等，不重复写入
	updated, err = syncRunValue(&key, valueName, stored, newCommand)
	if err != nil {
		t.Fatalf("second syncRunValue failed: %v", err)
	}
	if updated {
		t.Fatalf("路径已是最新时不应再次更新")
	}
}
