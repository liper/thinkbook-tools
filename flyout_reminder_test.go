//go:build windows

package main

import (
	"testing"

	"thinkbook-tools/internal/reminder"
)

func TestReminderLayoutFitsPanel(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		L := computeReminderLayout(dpi)
		panelW := int32(scaleDIP(flyoutWidthDIP, dpi))
		panelH := int32(scaleDIP(flyoutHeightDIP, dpi))

		if L.formCard.Bottom > L.listCard.Top {
			t.Fatalf("dpi=%d: 表单卡片与列表卡片重叠", dpi)
		}
		if L.listCard.Bottom > panelH || L.listCard.Right > panelW {
			t.Fatalf("dpi=%d: 列表卡片超出面板 (%d,%d) > (%d,%d)", dpi, L.listCard.Right, L.listCard.Bottom, panelW, panelH)
		}

		for name, r := range map[string]rect{"hour": L.hourEdit, "minute": L.minEdit, "text": L.textEdit} {
			if r.Left < L.formCard.Left || r.Right > L.formCard.Right || r.Top < L.formCard.Top || r.Bottom > L.formCard.Bottom {
				t.Fatalf("dpi=%d: %s 输入框超出表单卡片", dpi, name)
			}
		}

		for i := 1; i < 3; i++ {
			if L.modeBtns[i].Left < L.modeBtns[i-1].Right {
				t.Fatalf("dpi=%d: 重复方式按钮重叠", dpi)
			}
		}
		for i := 1; i < 7; i++ {
			if L.dayBtns[i].Left < L.dayBtns[i-1].Right {
				t.Fatalf("dpi=%d: 星期格子重叠", dpi)
			}
		}
		if L.dayBtns[6].Right > L.formCard.Right {
			t.Fatalf("dpi=%d: 星期格子超出表单卡片", dpi)
		}

		if L.cancelBtn.Left < L.saveBtn.Right {
			t.Fatalf("dpi=%d: 保存与取消按钮重叠", dpi)
		}
		if L.saveBtn.Bottom > L.listCard.Top {
			t.Fatalf("dpi=%d: 按钮行与列表卡片重叠", dpi)
		}
		for i := 0; i < remMaxRows; i++ {
			if L.listRows[i].Bottom > L.listCard.Bottom {
				t.Fatalf("dpi=%d: 第 %d 行超出列表卡片", dpi, i)
			}
			if L.rowDelete[i].Right > L.listCard.Right {
				t.Fatalf("dpi=%d: 第 %d 行删除按钮超出列表卡片", dpi, i)
			}
		}
	}
}

func TestReminderModeDrivesWeekdaySelection(t *testing.T) {
	f := &flyoutWindow{app: &trayApp{}}

	f.setReminderMode(reminder.RepeatCustom)
	f.rem.days[0] = true
	f.rem.days[4] = true

	f.setReminderMode(reminder.RepeatDaily)
	for i, on := range f.rem.days {
		if !on {
			t.Fatalf("每天模式应全选，第 %d 天未勾选", i)
		}
	}

	f.setReminderMode(reminder.RepeatNone)
	for i, on := range f.rem.days {
		if on {
			t.Fatalf("不重复模式应全部取消，第 %d 天仍勾选", i)
		}
	}

	f.setReminderMode(reminder.RepeatCustom)
	for i, on := range f.rem.days {
		if on {
			t.Fatalf("切回自定义应保留当前（空）勾选，第 %d 天被改动", i)
		}
	}
}

func TestReminderWeekdayHitsEditableOnlyInCustom(t *testing.T) {
	f := &flyoutWindow{app: &trayApp{}}
	f.rem.layout = computeReminderLayout(96)

	assertEditable := func(mode reminder.RepeatMode, wantEditable bool) {
		t.Helper()
		f.setReminderMode(mode)
		f.rebuildReminderHits()
		found := 0
		for _, h := range f.hits {
			if h.action < actReminderDayMon || h.action > actReminderDaySun {
				continue
			}
			found++
			if h.disabled == wantEditable {
				t.Fatalf("模式 %s: 星期格子 disabled=%v，期望 %v", mode, h.disabled, !wantEditable)
			}
		}
		if found != 7 {
			t.Fatalf("模式 %s: 应当有 7 个星期命中区，实际 %d", mode, found)
		}
	}

	assertEditable(reminder.RepeatNone, false)
	assertEditable(reminder.RepeatDaily, false)
	assertEditable(reminder.RepeatCustom, true)
}
