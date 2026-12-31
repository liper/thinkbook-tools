//go:build windows

package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type uiNoticePayload struct {
	Title       string `json:"title"`
	PillText    string `json:"pillText,omitempty"`
	PillTone    string `json:"pillTone,omitempty"` // accent | success | warn | danger | neutral
	Message     string `json:"message"`
	Detail      string `json:"detail,omitempty"`
	Action      string `json:"action,omitempty"`      // biosReboot | openBatteryModal
	ActionLabel string `json:"actionLabel,omitempty"` // e.g. 立即重启
	CreatedUnix int64  `json:"createdUnix"`
}

var uiNoticeMu sync.Mutex

func uiNoticePath() string {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return ""
	}
	return filepath.Join(appData, "ThinkBookTools", "ui-notice.json")
}

// publishUINotice 将提权子进程或托盘触发的提示消息写入共享状态并通知设置窗口以应用内 WinUI 弹窗展示。
func publishUINotice(n uiNoticePayload) {
	publishUINoticeWithMask(n, reloadMaskHardware)
}

// publishUINoticeWithMask 写入提示消息并仅按指定模块掩码通知设置窗口局部刷新，避免无关硬件轮询延迟弹窗。
func publishUINoticeWithMask(n uiNoticePayload, mask uintptr) {
	p := uiNoticePath()
	if p != "" {
		uiNoticeMu.Lock()
		if n.CreatedUnix == 0 {
			n.CreatedUnix = time.Now().Unix()
		}
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if data, err := json.Marshal(n); err == nil {
			_ = os.WriteFile(p, data, 0o644)
		}
		uiNoticeMu.Unlock()
	}
	if mask != 0 {
		notifySettingsWindowReload(mask)
	}
}

// consumePendingUINotice 读取并原子消费待展示的应用内提示（超过 30 秒的陈旧消息自动丢弃）。
func consumePendingUINotice() *uiNoticePayload {
	p := uiNoticePath()
	if p == "" {
		return nil
	}
	uiNoticeMu.Lock()
	defer uiNoticeMu.Unlock()

	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	_ = os.Remove(p)

	var n uiNoticePayload
	if err := json.Unmarshal(data, &n); err != nil {
		return nil
	}
	if n.CreatedUnix > 0 && time.Now().Unix()-n.CreatedUnix > 30 {
		return nil
	}
	return &n
}
