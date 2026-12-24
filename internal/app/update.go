//go:build windows

package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"syscall"
	"time"
	"unsafe"

	"thinkbook-tools/internal/applog"
	"thinkbook-tools/internal/update"
	"thinkbook-tools/internal/winreg"
)

const (
	updateInitialDelay   = 5 * time.Second
	updateCheckInterval  = 24 * time.Hour
	updateRequestTimeout = 8 * time.Second
	updateRegPath        = `Software\ThinkBookTools\Update`
)

func (a *trayApp) loadUpdateState() {
	key, err := winreg.Open(winreg.CurrentUser, updateRegPath, false)
	if err != nil {
		return
	}
	defer key.Close()
	if v, ok := key.GetStringValue("NotifiedVersion"); ok {
		a.updateNotifiedVersion = v
	}
}

func saveNotifiedUpdateVersion(version string) error {
	key, err := winreg.Create(winreg.CurrentUser, updateRegPath, true)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue("NotifiedVersion", version)
}

// startUpdateLoop 启动后台更新检测：启动后延迟首次检查，之后每 24 小时检查一次。
func (a *trayApp) startUpdateLoop() {
	stopCh := make(chan struct{})
	a.updateStopCh = stopCh
	go func() {
		defer recoverAndLogPanic("update-loop")
		timer := time.NewTimer(updateInitialDelay)
		defer timer.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-timer.C:
				a.postMainUI(func() { a.checkUpdateAsync(false) })
				timer.Reset(updateCheckInterval)
			}
		}
	}()
}

func (a *trayApp) stopUpdateLoop() {
	if a.updateStopCh != nil {
		close(a.updateStopCh)
		a.updateStopCh = nil
	}
}

// checkUpdateAsync 在 UI 线程发起一次异步更新检查；manual 为 true 时无论结果都给出托盘反馈。
func (a *trayApp) checkUpdateAsync(manual bool) {
	if a.updateChecking {
		return
	}
	a.updateChecking = true
	a.updateErr = nil
	applog.Infof("update", "check started manual=%v current=%s", manual, appVersion)
	if a.flyout != nil && a.flyout.visible {
		a.flyout.repaint()
	}

	go func() {
		defer recoverAndLogPanic("update-check")
		ctx, cancel := context.WithTimeout(context.Background(), updateRequestTimeout)
		defer cancel()
		client := &http.Client{Timeout: updateRequestTimeout}
		rel, err := update.FetchLatest(ctx, update.DefaultRepo, client)
		a.postMainUI(func() { a.finishUpdateCheck(rel, err, manual) })
	}()
}

func (a *trayApp) finishUpdateCheck(rel update.Release, err error, manual bool) {
	a.updateChecking = false
	a.updateLastCheck = time.Now()

	if err != nil {
		a.updateErr = err
		applog.Warnf("update", "check failed: %v", err)
		if manual {
			if errors.Is(err, update.ErrNoRelease) {
				a.updateTrayIcon("检查更新", "GitHub 上暂无已发布的正式版本。", niifInfo|niifNoSound)
			} else {
				a.updateTrayIcon("检查更新失败", err.Error(), niifError|niifNoSound)
			}
		}
	} else {
		a.updateErr = nil
		if update.IsNewer(appVersion, rel.Tag) {
			a.updateRelease = rel
			applog.Infof("update", "newer release found current=%s latest=%s url=%s", appVersion, rel.Tag, rel.URL)
			if manual || a.updateNotifiedVersion != rel.Tag {
				a.updateNotifiedVersion = rel.Tag
				if saveErr := saveNotifiedUpdateVersion(rel.Tag); saveErr != nil {
					applog.Warnf("update", "save notified version failed: %v", saveErr)
				}
				a.updateTrayIcon("发现新版本", fmt.Sprintf("ThinkBook Tools %s 已发布，可在托盘菜单或面板版本号处打开下载页。", rel.Tag), niifInfo|niifNoSound)
			}
		} else {
			a.updateRelease = update.Release{}
			applog.Infof("update", "up to date current=%s latest=%s", appVersion, rel.Tag)
			if manual {
				a.updateTrayIcon("已是最新版本", fmt.Sprintf("当前 %s 已是最新版本。", appVersion), niifInfo|niifNoSound)
			}
		}
	}

	if a.flyout != nil && a.flyout.visible {
		a.flyout.repaint()
	}
}

func (a *trayApp) updateMenuText() (string, uint32) {
	if a.updateChecking {
		return "正在检查更新...", mfGrayed | mfDisabled
	}
	if a.updateRelease.Tag != "" {
		return fmt.Sprintf("发现新版本 %s · 打开下载页", a.updateRelease.Tag), mfString
	}
	return "检查更新", mfString
}

func (a *trayApp) openUpdateRelease() {
	raw := a.updateRelease.URL
	if raw == "" {
		return
	}
	if !isValidReleaseURL(raw) {
		applog.Warnf("update", "refuse to open non-GitHub release URL: %q", raw)
		return
	}
	openExternalURL(raw)
}

func isValidReleaseURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == "github.com"
}

func openExternalURL(raw string) {
	if procShellExecuteW.Find() != nil {
		return
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	path, _ := syscall.UTF16PtrFromString(raw)
	procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(path)), 0, 0, swShowNormal)
}
