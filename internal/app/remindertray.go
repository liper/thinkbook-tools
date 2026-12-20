//go:build windows

package app

import (
	"fmt"
	"sort"
	"time"

	"thinkbook-tools/internal/applog"
	"thinkbook-tools/internal/reminder"
)

// reminderCheckInterval 是调度器单次休眠的上限。即使没有待触发提醒，
// 也会按此间隔重新评估，以覆盖系统睡眠/唤醒与系统时钟跳变。
const reminderCheckInterval = 30 * time.Second

// loadReminders 读取提醒列表；已错过补发窗口的「不重复」提醒会被丢弃并立即落盘。
func (a *trayApp) loadReminders() {
	a.reminderFired = map[string]string{}

	store, err := reminder.DefaultStore()
	if err != nil {
		a.reminderLoadErr = err
		return
	}
	a.reminderStore = store

	list, err := store.Load()
	if err != nil {
		a.reminderLoadErr = err
		applog.Warnf("reminder", "load reminders failed: %v", err)
	}

	now := time.Now()
	kept := make([]reminder.Reminder, 0, len(list))
	for _, r := range list {
		if r.Expired(now) {
			continue
		}
		kept = append(kept, r)
	}

	a.reminderMu.Lock()
	a.reminders = kept
	a.reminderMu.Unlock()
}

// persistRemindersLocked 将当前列表写入磁盘，调用方必须已持有 reminderMu。
func (a *trayApp) persistRemindersLocked() error {
	if a.reminderStore.Path == "" {
		return nil
	}
	return a.reminderStore.Save(a.reminders)
}

// startReminderLoop 在后台按「下一次触发时间」休眠，到点后把检查派回 UI 线程。
func (a *trayApp) startReminderLoop() {
	go func() {
		defer recoverAndLogPanic("reminder-loop")
		for {
			time.Sleep(a.nextReminderWait())
			a.postMainUI(a.checkReminders)
		}
	}()
}

func (a *trayApp) nextReminderWait() time.Duration {
	now := time.Now()
	wait := reminderCheckInterval

	a.reminderMu.Lock()
	for _, r := range a.reminders {
		if due, ok := r.NextAfter(now); ok {
			if d := time.Until(due); d < wait {
				wait = d
			}
		}
	}
	a.reminderMu.Unlock()

	if wait < time.Second {
		wait = time.Second
	}
	return wait
}

// checkReminders 评估当前时刻应触发的提醒，必须在 UI 线程调用。
func (a *trayApp) checkReminders() {
	now := time.Now()

	a.reminderMu.Lock()
	if len(a.reminders) == 0 {
		a.reminderMu.Unlock()
		return
	}
	if a.reminderFired == nil {
		a.reminderFired = map[string]string{}
	}

	kept := make([]reminder.Reminder, 0, len(a.reminders))
	changed := false
	for _, r := range a.reminders {
		if r.Expired(now) {
			changed = true
			continue
		}
		if r.ShouldFire(now) {
			key := r.Time + "@" + now.Format("2006-01-02")
			if a.reminderFired[r.ID] != key {
				a.reminderFired[r.ID] = key
				a.notifyReminder(r)
				if r.Repeat == reminder.RepeatNone {
					changed = true
					continue
				}
			}
		}
		kept = append(kept, r)
	}

	var saveErr error
	if changed {
		a.reminders = kept
		saveErr = a.persistRemindersLocked()
	}
	a.reminderMu.Unlock()

	if saveErr != nil {
		a.updateTrayIcon("提醒保存失败", saveErr.Error(), niifError|niifNoSound)
	}
	if changed && a.flyout != nil && a.flyout.visible {
		a.flyout.repaint()
	}
}

func (a *trayApp) notifyReminder(r reminder.Reminder) {
	applog.Infof("reminder", "fire reminder id=%s time=%s repeat=%s", r.ID, r.Time, r.Summary())
	a.updateTrayIcon("定时提醒", r.Text, niifInfo)
}

// listReminders 返回提醒列表的副本，供界面与命令行读取。
func (a *trayApp) listReminders() []reminder.Reminder {
	a.reminderMu.Lock()
	defer a.reminderMu.Unlock()
	out := make([]reminder.Reminder, len(a.reminders))
	copy(out, a.reminders)
	return out
}

// saveReminder 新增或更新一条提醒（ID 为空视为新增），并立即落盘。
func (a *trayApp) saveReminder(r reminder.Reminder) error {
	r = r.Normalized()
	if err := r.Validate(); err != nil {
		return err
	}
	// 统一成两位小时，保证列表按时间字符串排序时顺序正确
	if hour, minute, err := reminder.ParseTime(r.Time); err == nil {
		r.Time = fmt.Sprintf("%02d:%02d", hour, minute)
	}

	a.reminderMu.Lock()
	defer a.reminderMu.Unlock()

	if r.ID == "" {
		r.ID = reminder.NewID()
		r.CreatedAt = time.Now()
	}

	replaced := false
	for i, old := range a.reminders {
		if old.ID == r.ID {
			a.reminders[i] = r
			replaced = true
			break
		}
	}
	if !replaced {
		a.reminders = append(a.reminders, r)
	}
	sort.SliceStable(a.reminders, func(i, j int) bool {
		if a.reminders[i].Time != a.reminders[j].Time {
			return a.reminders[i].Time < a.reminders[j].Time
		}
		return a.reminders[i].ID < a.reminders[j].ID
	})
	return a.persistRemindersLocked()
}

// deleteReminder 按 ID 删除一条提醒。
func (a *trayApp) deleteReminder(id string) error {
	a.reminderMu.Lock()
	defer a.reminderMu.Unlock()

	for i, r := range a.reminders {
		if r.ID == id {
			a.reminders = append(a.reminders[:i], a.reminders[i+1:]...)
			delete(a.reminderFired, id)
			return a.persistRemindersLocked()
		}
	}
	return nil
}
