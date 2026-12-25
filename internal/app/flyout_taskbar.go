//go:build windows

package app

import (
	"fmt"
	"math"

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

// 显示项目开关动作放在 600+，避免与 actTaskbarSecondaryBase 的连续下标区间重叠。
const (
	actTaskbarToggleNet flyoutAction = 600 + iota
	actTaskbarTogglePerf
	actTaskbarToggleBattery
	actTaskbarToggleBatteryAuto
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

	itemsCard  rect
	itemsTitle rect
	itemsHint  rect
	itemRows   [3]rect

	infoCard rect
	infoRows [2]rect
}

func computeTaskbarViewLayout(dpi int, secCount int) taskbarViewLayout {
	s := func(v int) int32 { return scaleDIP(v, dpi) }
	mkRect := func(x, y, w, h int) rect {
		return rect{Left: s(x), Top: s(y), Right: s(x + w), Bottom: s(y + h)}
	}
	if secCount < 0 {
		secCount = 0
	}
	if secCount > taskbarMaxSecondaryRows {
		secCount = taskbarMaxSecondaryRows
	}

	const pad = 12
	const secTop = 148
	cw := flyoutWidthDIP - pad*2
	trackW := cw - 24
	pillW := (trackW - 12) / 3
	segX0 := pad + 16
	segX1 := segX0 + pillW + 2
	segX2 := segX1 + pillW + 2

	// 副显示器卡片按实际行数收缩：空态 104 DIP，有行时按行高累加，下方卡片整体上移。
	// 3/4 台副屏时略微收紧行距与行高，为下方 3 个显示项目与默认高度的快捷说明留出空间。
	secRowH, secPitch := 32, 38
	switch secCount {
	case 3:
		secRowH, secPitch = 32, 36
	case taskbarMaxSecondaryRows:
		secRowH, secPitch = 22, 27
	}
	secH := 104
	if secCount > 0 {
		secH = 32 + (secCount-1)*secPitch + secRowH + 10
	}
	itemsTop := secTop + secH + 8
	const itemsH = 120
	infoTop := itemsTop + itemsH + 8
	const infoH = 74 // 快捷说明卡片保持默认高度（1 + 36 + 36 + 1）

	L := taskbarViewLayout{
		modeCard:  mkRect(pad, 48, cw, 92),
		modeTitle: mkRect(pad+12, 54, 100, 20),
		modeBadge: mkRect(pad+114, 55, cw-126, 18),
		modeTrack: mkRect(pad+12, 76, trackW, 32),
		modeBtns: [3]rect{
			mkRect(segX0, 80, pillW, 24),
			mkRect(segX1, 80, pillW, 24),
			mkRect(segX2, 80, pillW, 24),
		},
		modeDesc: mkRect(pad+12, 112, cw-24, 20),

		secCard:       mkRect(pad, secTop, cw, secH),
		secTitle:      mkRect(pad+12, secTop+6, 150, 20),
		secRefreshBtn: mkRect(pad+cw-70, secTop+5, 58, 22),
		secEmptyRect:  mkRect(pad+16, secTop+20, cw-32, 60),

		itemsCard:  mkRect(pad, itemsTop, cw, itemsH),
		itemsTitle: mkRect(pad+12, itemsTop+5, cw-24, 20),
		itemsHint:  mkRect(pad+12, itemsTop+5, cw-24, 20),

		infoCard: mkRect(pad, infoTop, cw, infoH),
		infoRows: [2]rect{
			mkRect(pad+12, infoTop+1, cw-24, 36),
			mkRect(pad+12, infoTop+37, cw-24, 36),
		},
	}

	for i := 0; i < taskbarMaxSecondaryRows; i++ {
		L.secRows[i] = mkRect(pad+8, secTop+32+i*secPitch, cw-16, secRowH)
	}
	for i := 0; i < 3; i++ {
		L.itemRows[i] = mkRect(pad+8, itemsTop+28+i*29, cw-16, 28)
	}
	return L
}

func (f *flyoutWindow) taskbarSecondaryRowCount() int {
	n := len(f.taskbarSecondaries())
	if n > taskbarMaxSecondaryRows {
		n = taskbarMaxSecondaryRows
	}
	return n
}

func taskbarItemToggleRect(row rect, dpi int) rect {
	w := scaleDIP(40, dpi)
	h := scaleDIP(21, dpi)
	right := row.Right - scaleDIP(10, dpi)
	top := row.Top + (row.Bottom-row.Top-h)/2
	return rect{Left: right - w, Top: top, Right: right, Bottom: top + h}
}

// taskbarBatteryAutoRect 返回电量行主开关左侧的「自动」胶囊按钮区域。
func taskbarBatteryAutoRect(row rect, dpi int) rect {
	toggle := taskbarItemToggleRect(row, dpi)
	w := scaleDIP(46, dpi)
	h := scaleDIP(21, dpi)
	gap := scaleDIP(8, dpi)
	right := toggle.Left - gap
	top := row.Top + (row.Bottom-row.Top-h)/2
	return rect{Left: right - w, Top: top, Right: right, Bottom: top + h}
}

func taskbarItemToggleAction(kind sysmon.ItemKind) flyoutAction {
	switch kind {
	case sysmon.ItemPerf:
		return actTaskbarTogglePerf
	case sysmon.ItemBattery:
		return actTaskbarToggleBattery
	default:
		return actTaskbarToggleNet
	}
}

// taskbarItemRowAt 返回指定客户区坐标所在的项目行及其对应显示项目（按当前顺序映射）。
func (f *flyoutWindow) taskbarItemRowAt(x, y int32) (sysmon.ItemKind, rect, bool) {
	if f == nil || f.app == nil || f.view != flyoutViewTaskbarMonitor {
		return 0, rect{}, false
	}
	TL := computeTaskbarViewLayout(f.dpi, f.taskbarSecondaryRowCount())
	order := f.app.taskbarCfg.Normalize().Order
	for i := 0; i < len(order); i++ {
		if TL.itemRows[i].contains(x, y) {
			return order[i], TL.itemRows[i], true
		}
	}
	return 0, rect{}, false
}

func (f *flyoutWindow) beginReorder(kind sysmon.ItemKind, row rect, cursorY int32) {
	f.reordering = true
	f.reorderKind = kind
	f.reorderGrabDY = cursorY - row.Top
	f.reorderY = cursorY
	f.pressedAction = actNone
	f.hoverAction = actNone
	procSetCapture.Call(f.hwnd)
	f.repaint()
}

func (f *flyoutWindow) endReorder() {
	if !f.reordering {
		return
	}
	f.reordering = false
	procReleaseCapture.Call()
	f.repaint()
}

// updateReorder 按当前光标所在行实时调整显示顺序；顺序变化立即写回配置并刷新任务栏。
func (f *flyoutWindow) updateReorder(y int32) {
	if !f.reordering || f.app == nil {
		return
	}
	TL := computeTaskbarViewLayout(f.dpi, f.taskbarSecondaryRowCount())
	// 找到与光标垂直距离最近的显示项目行作为目标位置
	target := 0
	best := int32(1 << 30)
	for i := 0; i < 3; i++ {
		center := (TL.itemRows[i].Top + TL.itemRows[i].Bottom) / 2
		d := y - center
		if d < 0 {
			d = -d
		}
		if d < best {
			best = d
			target = i
		}
	}
	if f.app.taskbarCfg.Normalize().Order[target] == f.reorderKind {
		return
	}
	kind := f.reorderKind
	f.updateTaskbarConfig(func(c *sysmon.Config) {
		*c = c.MoveItemTo(kind, target)
	})
}

func (f *flyoutWindow) taskbarSecondaries() []taskbarDisplay {
	if f.app != nil && f.app.taskbarMon != nil {
		return f.app.taskbarMon.SecondaryDisplays()
	}
	return nil
}

func (f *flyoutWindow) rebuildTaskbarHits() {
	L := f.layout
	secs := f.taskbarSecondaries()
	visible := len(secs)
	if visible > taskbarMaxSecondaryRows {
		visible = taskbarMaxSecondaryRows
	}
	TL := computeTaskbarViewLayout(f.dpi, visible)
	hits := []hitRegion{
		{action: actBack, bounds: L.detailBackBtn},
		{action: actToggleTaskbarMon, bounds: L.sceneToggleHeader},
		{action: actTaskbarModePrimary, bounds: TL.modeBtns[0]},
		{action: actTaskbarModeSecondary, bounds: TL.modeBtns[1]},
		{action: actTaskbarModeAll, bounds: TL.modeBtns[2]},
		{action: actTaskbarRefreshDisplays, bounds: TL.secRefreshBtn},
	}

	for i := 0; i < visible; i++ {
		hits = append(hits, hitRegion{
			action: actTaskbarSecondaryBase + flyoutAction(i),
			bounds: TL.secRows[i],
		})
	}

	cfg := f.app.taskbarCfg.Normalize()
	order := cfg.Order
	for i := 0; i < len(order); i++ {
		if order[i] == sysmon.ItemBattery {
			hits = append(hits, hitRegion{
				action:   actTaskbarToggleBatteryAuto,
				bounds:   taskbarBatteryAutoRect(TL.itemRows[i], f.dpi),
				disabled: !cfg.ShowBattery,
			})
		}
		hits = append(hits, hitRegion{
			action: taskbarItemToggleAction(order[i]),
			bounds: taskbarItemToggleRect(TL.itemRows[i], f.dpi),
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

	case actTaskbarToggleNet:
		f.updateTaskbarConfig(func(c *sysmon.Config) {
			c.ShowNet = !c.ShowNet
		})
		return

	case actTaskbarTogglePerf:
		f.updateTaskbarConfig(func(c *sysmon.Config) {
			c.ShowPerf = !c.ShowPerf
		})
		return

	case actTaskbarToggleBattery:
		f.updateTaskbarConfig(func(c *sysmon.Config) {
			c.ShowBattery = !c.ShowBattery
		})
		return

	case actTaskbarToggleBatteryAuto:
		f.updateTaskbarConfig(func(c *sysmon.Config) {
			if c.ShowBattery {
				c.BatteryAutoHide = !c.BatteryAutoHide
			}
		})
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
	secs := f.taskbarSecondaries()
	visibleSec := len(secs)
	if visibleSec > taskbarMaxSecondaryRows {
		visibleSec = taskbarMaxSecondaryRows
	}
	TL := computeTaskbarViewLayout(f.dpi, visibleSec)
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

	visible := visibleSec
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

	// 4. 卡片 3：显示项目（网速 / 性能 开关与拖拽排序）
	cv.fillElevatedRoundedRect(TL.itemsCard, sf(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)

	// 5. 卡片 4：快捷操作说明
	cv.fillElevatedRoundedRect(TL.infoCard, sf(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)
	cv.drawHLine(TL.infoCard.Left+s(12), TL.infoCard.Right-s(12), TL.infoRows[0].Bottom, th.divider)

	// 6. 绘制文字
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

	// 显示项目卡片：拖拽手柄 + 名称 + 说明 + 开关；行顺序从上到下对应任务栏从左到右
	ts.drawTextLine(cv, fSection, TL.itemsTitle, "显示项目", th.textPrimary, dtLeft)
	ts.drawTextLine(cv, fSmall, TL.itemsHint, "拖动调整顺序", th.textMuted, dtRight)

	order := cfg.Normalize().Order
	drawItemRow := func(kind sysmon.ItemKind, row rect) {
		toggleAct := taskbarItemToggleAction(kind)
		toggleRect := taskbarItemToggleRect(row, f.dpi)
		dragging := f.reordering && kind == f.reorderKind

		rowBg := rgba{}
		rowBorder := rgba{}
		rowActive := f.hoverAction == toggleAct || f.pressedAction == toggleAct
		rowPressed := f.pressedAction == toggleAct
		if kind == sysmon.ItemBattery && (f.hoverAction == actTaskbarToggleBatteryAuto || f.pressedAction == actTaskbarToggleBatteryAuto) {
			rowActive = true
			if f.pressedAction == actTaskbarToggleBatteryAuto {
				rowPressed = true
			}
		}
		if dragging {
			rowBg = rgba{th.accentBlue.R, th.accentBlue.G, th.accentBlue.B, 32}
			if th.dark {
				rowBg.A = 44
			}
			rowBorder = rgba{th.accentBlue.R, th.accentBlue.G, th.accentBlue.B, 150}
		} else if rowActive {
			rowBg = th.cardHoverBg
			if rowPressed {
				rowBg = th.cardPressedBg
			}
		}
		if rowBg.A > 0 || rowBorder.A > 0 {
			cv.fillRoundedRect(row, sf(6), rowBg, rowBorder, px1)
		}

		gripCol := th.textMuted
		if dragging {
			gripCol = th.accentBlue
		}
		drawTaskbarDragGrip(cv, rect{row.Left + s(8), row.Top, row.Left + s(26), row.Bottom}, gripCol, f.dpi)
		labelRect := rect{row.Left + s(30), row.Top, row.Left + s(70), row.Bottom}
		ts.drawTextLine(cv, fBodyBold, labelRect, kind.Label(), th.textPrimary, dtLeft)

		descRight := toggleRect.Left - s(8)
		descText := kind.ItemDesc()
		if kind == sysmon.ItemBattery {
			autoRect := taskbarBatteryAutoRect(row, f.dpi)
			descRight = autoRect.Left - s(8)
			if cfg.ShowBattery && cfg.BatteryAutoHide {
				descText = "非0W显示"
			}
			// 绘制「自动」胶囊按钮：电量开启时可切换，电量关闭时呈禁用灰显
			if !cfg.ShowBattery {
				cv.fillRoundedRect(autoRect, sf(4), rgba{th.btnBg.R, th.btnBg.G, th.btnBg.B, th.btnBg.A / 2}, th.divider, px1)
				ts.drawTextLine(cv, fSmall, autoRect, "自动", th.textMuted, dtCenter)
			} else if cfg.BatteryAutoHide {
				bg := f.actionFill(actTaskbarToggleBatteryAuto, th.accentBlue, blendOver(th.accentBlue, rgba{255, 255, 255, 22}), blendOver(th.accentBlue, rgba{0, 0, 0, 24}))
				cv.fillRoundedRect(autoRect, sf(4), bg, rgba{}, 0)
				ts.drawTextLine(cv, fSmall, autoRect, "自动", contrastTextColor(th.accentBlue), dtCenter)
			} else {
				bg := f.actionFill(actTaskbarToggleBatteryAuto, th.btnBg, th.btnHoverBg, th.btnPressedBg)
				cv.fillElevatedRoundedRect(autoRect, sf(4), bg, th.btnBorderTop, th.btnBorderBottom, px1)
				ts.drawTextLine(cv, fSmall, autoRect, "自动", th.textSecondary, dtCenter)
			}
		}

		descRect := rect{labelRect.Right, row.Top, descRight, row.Bottom}
		ts.drawTextLine(cv, fSmall, descRect, descText, th.textMuted, dtRight)
		f.drawToggle(cv, toggleRect, cfg.ItemEnabled(kind), false, f.hoverAction == toggleAct, f.pressedAction == toggleAct)
	}

	for i := 0; i < len(order); i++ {
		if f.reordering && order[i] == f.reorderKind {
			continue
		}
		drawItemRow(order[i], TL.itemRows[i])
	}
	if f.reordering {
		for i := 0; i < len(order); i++ {
			if order[i] != f.reorderKind {
				continue
			}
			row := TL.itemRows[i]
			dragTop := f.reorderY - f.reorderGrabDY
			minTop := TL.itemRows[0].Top
			maxTop := TL.itemRows[len(order)-1].Bottom - (row.Bottom - row.Top)
			if dragTop < minTop {
				dragTop = minTop
			}
			if dragTop > maxTop {
				dragTop = maxTop
			}
			dy := dragTop - row.Top
			ghost := rect{row.Left, row.Top + dy, row.Right, row.Bottom + dy}
			drawItemRow(order[i], ghost)
		}
	}
}

func drawTaskbarDragGrip(cv *dibCanvas, r rect, col rgba, dpi int) {
	if cv == nil || col.A == 0 {
		return
	}
	scale := float64(dpi) / 96.0
	if scale <= 0 {
		scale = 1
	}
	rad := math.Max(1.0, 1.15*scale)
	cx := float64(r.Left+r.Right) * 0.5
	cy := float64(r.Top+r.Bottom) * 0.5
	gx := 2.1 * scale
	gy := 4.6 * scale
	for row := -1; row <= 1; row++ {
		for colSign := -1; colSign <= 1; colSign += 2 {
			cv.fillCircle(cx+float64(colSign)*gx, cy+float64(row)*gy, rad, col)
		}
	}
}
