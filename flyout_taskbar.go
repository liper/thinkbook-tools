//go:build windows

package main

import (
	"fmt"

	"thinkbook-tools/internal/sysmon"
)

// 任务栏监控配置页动作，使用独立高位区间 500+，避免与 flyout.go / flyout_reminder.go 枚举冲突。
const (
	actTaskbarConfig flyoutAction = 500 + iota
	actToggleTaskbarMon
	actTaskbarModePrimary
	actTaskbarModeSecondary
	actTaskbarModeAll
	actTaskbarRefreshDisplays
	actTaskbarSecondaryBase // + 副显示器列表下标
)

const taskbarMaxSecondaryRows = 4

type taskbarViewLayout struct {
	modeCard  rect
	modeTitle rect
	modeBadge rect
	modeTrack rect
	modeBtns  [3]rect
	modeDesc  rect

	secCard       rect
	secTitle      rect
	secRefreshBtn rect
	secRows       [taskbarMaxSecondaryRows]rect
	secEmptyRect  rect

	infoCard rect
	infoRows [2]rect
}

func computeTaskbarViewLayout(dpi int) taskbarViewLayout {
	s := func(v int) int32 { return scaleDIP(v, dpi) }
	mkRect := func(x, y, w, h int) rect {
		return rect{Left: s(x), Top: s(y), Right: s(x + w), Bottom: s(y + h)}
	}
	const pad = 12
	cw := flyoutWidthDIP - pad*2
	trackW := cw - 24
	pillW := (trackW - 12) / 3
	segX0 := pad + 16
	segX1 := segX0 + pillW + 2
	segX2 := segX1 + pillW + 2

	L := taskbarViewLayout{
		modeCard:  mkRect(pad, 48, cw, 102),
		modeTitle: mkRect(pad+12, 56, 100, 20),
		modeBadge: mkRect(pad+114, 57, cw-126, 18),
		modeTrack: mkRect(pad+12, 82, trackW, 32),
		modeBtns: [3]rect{
			mkRect(segX0, 86, pillW, 24),
			mkRect(segX1, 86, pillW, 24),
			mkRect(segX2, 86, pillW, 24),
		},
		modeDesc: mkRect(pad+12, 120, cw-24, 22),

		secCard:       mkRect(pad, 158, cw, 266),
		secTitle:      mkRect(pad+12, 166, 150, 20),
		secRefreshBtn: mkRect(pad+cw-70, 165, 58, 22),
		secEmptyRect:  mkRect(pad+16, 226, cw-32, 120),

		infoCard: mkRect(pad, 432, cw, flyoutHeightDIP-432-pad),
		infoRows: [2]rect{
			mkRect(pad+12, 433, cw-24, 36),
			mkRect(pad+12, 469, cw-24, 36),
		},
	}

	for i := 0; i < taskbarMaxSecondaryRows; i++ {
		L.secRows[i] = mkRect(pad+8, 196+i*42, cw-16, 38)
	}
	return L
}

func (f *flyoutWindow) taskbarSecondaries() []taskbarDisplay {
	if f.app != nil && f.app.taskbarMon != nil {
		return f.app.taskbarMon.SecondaryDisplays()
	}
	return nil
}

func (f *flyoutWindow) rebuildTaskbarHits() {
	L := f.layout
	TL := computeTaskbarViewLayout(f.dpi)
	hits := []hitRegion{
		{action: actBack, bounds: L.detailBackBtn},
		{action: actToggleTaskbarMon, bounds: L.sceneToggleHeader},
		{action: actTaskbarModePrimary, bounds: TL.modeBtns[0]},
		{action: actTaskbarModeSecondary, bounds: TL.modeBtns[1]},
		{action: actTaskbarModeAll, bounds: TL.modeBtns[2]},
		{action: actTaskbarRefreshDisplays, bounds: TL.secRefreshBtn},
	}

	secs := f.taskbarSecondaries()
	visible := len(secs)
	if visible > taskbarMaxSecondaryRows {
		visible = taskbarMaxSecondaryRows
	}
	for i := 0; i < visible; i++ {
		hits = append(hits, hitRegion{
			action: actTaskbarSecondaryBase + flyoutAction(i),
			bounds: TL.secRows[i],
		})
	}
	f.hits = hits
}

func (f *flyoutWindow) updateTaskbarConfig(mutate func(*sysmon.Config)) {
	next := f.app.taskbarCfg
	mutate(&next)
	next = next.Normalize()
	if err := sysmon.SaveConfig(next); err != nil {
		f.app.updateTrayIcon("保存配置失败", err.Error(), niifError|niifNoSound)
		return
	}
	f.app.taskbarCfg = next
	if f.app.taskbarMon != nil {
		f.app.taskbarMon.ApplyConfig(next)
	}
	f.repaint()
}

func (f *flyoutWindow) handleTaskbarClick(act flyoutAction) {
	switch act {
	case actTaskbarConfig:
		if f.app.taskbarMon != nil {
			f.app.taskbarMon.RefreshDisplays()
		}
		f.view = flyoutViewTaskbarMonitor
		f.hoverAction = actNone
		f.pressedAction = actNone
		f.repaint()
		return

	case actToggleTaskbarMon:
		f.updateTaskbarConfig(func(c *sysmon.Config) {
			c.Enabled = !c.Enabled
		})
		return

	case actTaskbarModePrimary:
		f.updateTaskbarConfig(func(c *sysmon.Config) {
			c.DisplayMode = sysmon.DisplayPrimary
		})
		return

	case actTaskbarModeSecondary:
		f.updateTaskbarConfig(func(c *sysmon.Config) {
			c.DisplayMode = sysmon.DisplaySecondary
		})
		return

	case actTaskbarModeAll:
		f.updateTaskbarConfig(func(c *sysmon.Config) {
			c.DisplayMode = sysmon.DisplayAll
		})
		return

	case actTaskbarRefreshDisplays:
		if f.app.taskbarMon != nil {
			f.app.taskbarMon.OnDisplayOrTaskbarChanged()
		}
		f.repaint()
		return
	}

	if act >= actTaskbarSecondaryBase && act < actTaskbarSecondaryBase+taskbarMaxSecondaryRows {
		idx := int(act - actTaskbarSecondaryBase)
		f.updateTaskbarConfig(func(c *sysmon.Config) {
			c.DisplayMode = sysmon.DisplaySecondary
			c.SecondaryIndex = idx
		})
	}
}

func (f *flyoutWindow) paintTaskbarMonitor(cv *dibCanvas, ts *textSurface, px1 float64) {
	L := f.layout
	TL := computeTaskbarViewLayout(f.dpi)
	th := f.theme
	s := func(v int) int32 { return scaleDIP(v, f.dpi) }
	sf := func(v float64) float64 { return v * float64(f.dpi) / 96.0 }
	cfg := f.app.taskbarCfg

	// 1. 顶部 Header（‹ 返回 + 任务栏监控 + 右上角总开关）
	backBg := f.actionFill(actBack, th.btnBg, th.btnHoverBg, th.btnPressedBg)
	cv.fillElevatedRoundedRect(L.detailBackBtn, sf(5), backBg, th.btnBorderTop, th.btnBorderBottom, px1)
	f.drawToggle(cv, L.sceneToggleHeader, cfg.Enabled, false, f.hoverAction == actToggleTaskbarMon, f.pressedAction == actToggleTaskbarMon)

	// 2. 卡片 1：显示位置模式（仅主屏 / 指定副屏 / 全部屏幕）
	cv.fillElevatedRoundedRect(TL.modeCard, sf(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)
	cv.fillRoundedRect(TL.modeTrack, sf(6), th.trackBg, th.trackBorder, px1)

	modeSegments := []struct {
		mode  sysmon.DisplayMode
		act   flyoutAction
		r     rect
		label string
	}{
		{sysmon.DisplayPrimary, actTaskbarModePrimary, TL.modeBtns[0], "仅主屏"},
		{sysmon.DisplaySecondary, actTaskbarModeSecondary, TL.modeBtns[1], "指定副屏"},
		{sysmon.DisplayAll, actTaskbarModeAll, TL.modeBtns[2], "全部屏幕"},
	}
	for _, seg := range modeSegments {
		if cfg.DisplayMode == seg.mode {
			bg := f.actionFill(seg.act, th.accentBlue, blendOver(th.accentBlue, rgba{255, 255, 255, 22}), blendOver(th.accentBlue, rgba{0, 0, 0, 24}))
			cv.fillRoundedRect(seg.r, sf(4), bg, rgba{}, 0)
		} else if bg := f.actionFill(seg.act, rgba{}, th.pillHoverBg, th.pillPressedBg); bg.A > 0 {
			cv.fillRoundedRect(seg.r, sf(4), bg, rgba{}, 0)
		}
	}

	// 3. 卡片 2：副显示器列表
	cv.fillElevatedRoundedRect(TL.secCard, sf(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)
	refBg := f.actionFill(actTaskbarRefreshDisplays, th.btnBg, th.btnHoverBg, th.btnPressedBg)
	cv.fillElevatedRoundedRect(TL.secRefreshBtn, sf(4), refBg, th.btnBorderTop, th.btnBorderBottom, px1)

	secs := f.taskbarSecondaries()
	visible := len(secs)
	if visible > taskbarMaxSecondaryRows {
		visible = taskbarMaxSecondaryRows
	}
	for i := 0; i < visible; i++ {
		act := actTaskbarSecondaryBase + flyoutAction(i)
		selected := cfg.DisplayMode == sysmon.DisplaySecondary && cfg.SecondaryIndex == i
		rowRect := TL.secRows[i]
		if selected {
			selBg := rgba{th.accentBlue.R, th.accentBlue.G, th.accentBlue.B, 30}
			if th.dark {
				selBg.A = 40
			}
			cv.fillRoundedRect(rowRect, sf(6), selBg, rgba{th.accentBlue.R, th.accentBlue.G, th.accentBlue.B, 110}, px1)
			// 左侧 3px WinUI 3 强调指示条
			bar := rect{
				Left:   rowRect.Left + s(3),
				Top:    rowRect.Top + s(8),
				Right:  rowRect.Left + s(6),
				Bottom: rowRect.Bottom - s(8),
			}
			cv.fillRoundedRect(bar, sf(2), th.accentBlue, rgba{}, 0)
		} else if bg := f.actionFill(act, rgba{}, th.cardHoverBg, th.cardPressedBg); bg.A > 0 {
			cv.fillRoundedRect(rowRect, sf(6), bg, rgba{}, 0)
		}
	}

	// 4. 卡片 3：快捷操作说明
	cv.fillElevatedRoundedRect(TL.infoCard, sf(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)
	cv.drawHLine(TL.infoCard.Left+s(12), TL.infoCard.Right-s(12), TL.infoRows[0].Bottom, th.divider)

	// 5. 绘制文字
	fTitle := createUIFont(scaleDIP(14, f.dpi), fwSemiBold)
	fSection := createUIFont(scaleDIP(13, f.dpi), fwSemiBold)
	fBody := createUIFont(scaleDIP(12, f.dpi), fwNormal)
	fBodyBold := createUIFont(scaleDIP(12, f.dpi), fwSemiBold)
	fSmall := createUIFont(scaleDIP(11, f.dpi), fwNormal)
	defer procDeleteObject.Call(fTitle)
	defer procDeleteObject.Call(fSection)
	defer procDeleteObject.Call(fBody)
	defer procDeleteObject.Call(fBodyBold)
	defer procDeleteObject.Call(fSmall)

	ts.drawTextLine(cv, fSmall, L.detailBackBtn, "‹ 返回", th.textSecondary, dtCenter)
	ts.drawTextLine(cv, fTitle, L.detailTitle, "任务栏监控", th.textPrimary, dtLeft)

	ts.drawTextLine(cv, fSection, TL.modeTitle, "显示位置", th.textPrimary, dtLeft)
	statusText := "已关闭"
	statusCol := th.textMuted
	if cfg.Enabled {
		if f.app.taskbarMon != nil && f.app.taskbarMon.FellBackToPrimary() {
			statusText = "副屏未连·已回退主屏"
			statusCol = th.accentBlue
		} else {
			statusText = "已开启"
			statusCol = th.statusOk
		}
	}
	ts.drawTextLine(cv, fSmall, TL.modeBadge, statusText, statusCol, dtRight)

	for _, seg := range modeSegments {
		active := cfg.DisplayMode == seg.mode
		col := th.textSecondary
		font := fBody
		if active {
			col = contrastTextColor(th.accentBlue)
			font = fBodyBold
		}
		ts.drawTextLine(cv, font, seg.r, seg.label, col, dtCenter)
	}

	var desc string
	switch cfg.DisplayMode {
	case sysmon.DisplaySecondary:
		desc = "优先在所选副屏显示，断开时临时回退主屏"
	case sysmon.DisplayAll:
		desc = "在主显示器及全部副显示器任务栏同时显示"
	default:
		desc = "仅在主显示器任务栏右侧显示"
	}
	ts.drawTextLine(cv, fSmall, TL.modeDesc, desc, th.textMuted, dtLeft)

	secHeader := "副显示器"
	if len(secs) > 0 {
		secHeader = fmt.Sprintf("副显示器 · %d 台", len(secs))
	}
	ts.drawTextLine(cv, fSection, TL.secTitle, secHeader, th.textPrimary, dtLeft)
	ts.drawTextLine(cv, fSmall, TL.secRefreshBtn, "刷新列表", th.textSecondary, dtCenter)

	if visible == 0 {
		line1 := rect{TL.secEmptyRect.Left, TL.secEmptyRect.Top + s(28), TL.secEmptyRect.Right, TL.secEmptyRect.Top + s(50)}
		line2 := rect{TL.secEmptyRect.Left, TL.secEmptyRect.Top + s(54), TL.secEmptyRect.Right, TL.secEmptyRect.Top + s(76)}
		ts.drawTextLine(cv, fBody, line1, "当前未检测到副显示器", th.textSecondary, dtCenter)
		ts.drawTextLine(cv, fSmall, line2, "选择「指定副屏」时将自动回退到主屏显示", th.textMuted, dtCenter)
	} else {
		for i := 0; i < visible; i++ {
			d := secs[i]
			rowRect := TL.secRows[i]
			selected := cfg.DisplayMode == sysmon.DisplaySecondary && cfg.SecondaryIndex == i
			labelRect := rect{rowRect.Left + s(12), rowRect.Top, rowRect.Right - s(54), rowRect.Bottom}
			tagRect := rect{rowRect.Right - s(52), rowRect.Top, rowRect.Right - s(10), rowRect.Bottom}
			font := fBody
			col := th.textPrimary
			if selected {
				font = fBodyBold
			}
			ts.drawTextLine(cv, font, labelRect, d.DisplayLabel(), col, dtLeft)
			if selected {
				ts.drawTextLine(cv, fSmall, tagRect, "已选", th.accentBlue, dtRight)
			} else if cfg.DisplayMode == sysmon.DisplayAll && cfg.Enabled {
				ts.drawTextLine(cv, fSmall, tagRect, "同步中", th.textMuted, dtRight)
			}
		}
	}

	shortcuts := [2][2]string{
		{"双击监控区", "打开任务管理器"},
		{"右键监控区", "打开任务栏监控配置"},
	}
	for i, kv := range shortcuts {
		r := TL.infoRows[i]
		lRect := rect{r.Left, r.Top, r.Left + s(86), r.Bottom}
		vRect := rect{r.Left + s(88), r.Top, r.Right, r.Bottom}
		ts.drawTextLine(cv, fBody, lRect, kv[0], th.textSecondary, dtLeft)
		ts.drawTextLine(cv, fSmall, vRect, kv[1], th.textPrimary, dtRight)
	}
}
