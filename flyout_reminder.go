//go:build windows

package main

import (
	"fmt"
	"syscall"
	"unsafe"

	"thinkbook-tools/internal/reminder"
)

// 提醒页动作。为了不与 flyout.go 里既有枚举冲突，这里使用独立的高位区间，
// 并在 handleClick 顶部统一派发。
const (
	actReminderConfig flyoutAction = 200 + iota
	actReminderModeNone
	actReminderModeDaily
	actReminderModeCustom
	actReminderDayMon
	actReminderDayTue
	actReminderDayWed
	actReminderDayThu
	actReminderDayFri
	actReminderDaySat
	actReminderDaySun
	actReminderSave
	actReminderCancel
	actReminderRowBase // + 列表行下标：载入该行进入编辑
)

// actReminderDeleteBase 与行区间错开，避免与 actReminderRowBase 的下标重叠。
const actReminderDeleteBase = actReminderRowBase + 100

// remMaxRows 是提醒页列表一次最多展示的条数。
const remMaxRows = 5

const (
	wsChild       = 0x40000000
	wsVisible     = 0x10000000
	wsTabStop     = 0x00010000
	esNumber      = 0x00002000
	esAutoHScroll = 0x00000080

	wmSetFont      = 0x0030
	wmGetText      = 0x000D
	wmSetText      = 0x000C
	wmCtlColorEdit = 0x0133
	emSetLimitText = 0x00C5

	vkReturn = 0x0D
	vkTab    = 0x09
)

var (
	procSendMessageW      = modUser32.NewProc("SendMessageW")
	procSetFocus          = modUser32.NewProc("SetFocus")
	procSetWindowLongPtrW = modUser32.NewProc("SetWindowLongPtrW")
	procCallWindowProcW   = modUser32.NewProc("CallWindowProcW")
	procCreateSolidBrush  = modGdi32.NewProc("CreateSolidBrush")
	procSetBkColor        = modGdi32.NewProc("SetBkColor")

	remEditCallback = syscall.NewCallback(remEditWndProc)
)

// remEditOrigProc 是 EDIT 标准控件的原始窗口过程，子类化后仍需转给它处理其余消息。
var remEditOrigProc uintptr

var remDayActions = [7]flyoutAction{
	actReminderDayMon, actReminderDayTue, actReminderDayWed, actReminderDayThu,
	actReminderDayFri, actReminderDaySat, actReminderDaySun,
}

var remDayLabels = [7]string{"一", "二", "三", "四", "五", "六", "日"}

type reminderLayout struct {
	formCard  rect
	timeLabel rect
	hourEdit  rect
	colon     rect
	minEdit   rect
	textLabel rect
	textEdit  rect
	modeLabel rect
	modeTrack rect
	modeBtns  [3]rect
	dayLabel  rect
	dayBtns   [7]rect
	saveBtn   rect
	cancelBtn rect
	listCard  rect
	listRows  [remMaxRows]rect
	rowText   [remMaxRows]rect
	rowMeta   [remMaxRows]rect
	rowDelete [remMaxRows]rect
}

type reminderEditor struct {
	layout    reminderLayout
	mode      reminder.RepeatMode
	days      [7]bool
	editingID string

	hourHwnd uintptr
	minHwnd  uintptr
	textHwnd uintptr
	font     uintptr
	brush    uintptr
}

func computeReminderLayout(dpi int) reminderLayout {
	s := func(dip int) int32 { return scaleDIP(dip, dpi) }
	mkRect := func(x, y, w, h int) rect {
		return rect{Left: s(x), Top: s(y), Right: s(x + w), Bottom: s(y + h)}
	}

	const pad = 12
	const cw = flyoutWidthDIP - pad*2 // 288
	const formX = pad + 56
	const formW = cw - 68 // 220

	modePillW := (formW - 4*4) / 3
	dayCellW := formW / 7

	var L reminderLayout
	L.formCard = mkRect(pad, 46, cw, 152)

	L.timeLabel = mkRect(pad+12, 56, 40, 20)
	L.hourEdit = mkRect(formX, 52, 42, 26)
	L.colon = mkRect(formX+44, 52, 10, 26)
	L.minEdit = mkRect(formX+56, 52, 42, 26)

	L.textLabel = mkRect(pad+12, 90, 40, 20)
	L.textEdit = mkRect(formX, 86, formW, 26)

	L.modeLabel = mkRect(pad+12, 124, 40, 20)
	L.modeTrack = mkRect(formX, 120, formW, 30)
	for i := 0; i < 3; i++ {
		L.modeBtns[i] = mkRect(formX+4+i*(modePillW+4), 124, modePillW, 22)
	}

	L.dayLabel = mkRect(pad+12, 164, 40, 20)
	for i := 0; i < 7; i++ {
		L.dayBtns[i] = mkRect(formX+i*dayCellW, 160, dayCellW-2, 26)
	}

	halfW := (cw - 8) / 2
	L.saveBtn = mkRect(pad, 204, halfW, 30)
	L.cancelBtn = mkRect(pad+halfW+8, 204, halfW, 30)

	L.listCard = mkRect(pad, 240, cw, flyoutHeightDIP-240-pad)
	for i := 0; i < remMaxRows; i++ {
		top := 244 + i*28
		L.listRows[i] = mkRect(pad+2, top, cw-4, 27)
		L.rowText[i] = mkRect(pad+12, top, cw-110, 27)
		L.rowMeta[i] = mkRect(pad+cw-96, top, 60, 27)
		L.rowDelete[i] = mkRect(pad+cw-32, top+3, 24, 21)
	}
	return L
}

// ---------- 编辑控件（标准 EDIT 子窗口，自带输入法与光标） ----------

func (f *flyoutWindow) ensureReminderEdits() {
	if f.hwnd == 0 {
		return
	}
	if f.rem.font == 0 {
		f.rem.font = createUIFont(scaleDIP(13, f.dpi), fwNormal)
	}
	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("EDIT")

	newEdit := func(style uintptr, limit int) uintptr {
		hwnd, _, _ := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(className)),
			0,
			uintptr(wsChild|wsVisible|wsTabStop|esAutoHScroll|style),
			0, 0, 10, 10,
			f.hwnd, 0, hInst, 0,
		)
		if hwnd == 0 {
			return 0
		}
		procSendMessageW.Call(hwnd, wmSetFont, f.rem.font, 1)
		procSendMessageW.Call(hwnd, emSetLimitText, uintptr(limit), 0)
		// GWL_WNDPROC = -4，需要经变量转换才能作为无符号参数传入
		gwlWndProcIdx := int32(-4)
		orig, _, _ := procSetWindowLongPtrW.Call(hwnd, uintptr(gwlWndProcIdx), remEditCallback)
		if remEditOrigProc == 0 && orig != 0 {
			remEditOrigProc = orig
		}
		return hwnd
	}

	if f.rem.hourHwnd == 0 {
		f.rem.hourHwnd = newEdit(esNumber, 2)
	}
	if f.rem.minHwnd == 0 {
		f.rem.minHwnd = newEdit(esNumber, 2)
	}
	if f.rem.textHwnd == 0 {
		f.rem.textHwnd = newEdit(0, reminder.MaxTextRunes)
	}
	f.syncReminderEditPositions()
}

func (f *flyoutWindow) syncReminderEditPositions() {
	L := f.rem.layout
	place := func(hwnd uintptr, r rect) {
		if hwnd == 0 {
			return
		}
		procSetWindowPos.Call(
			hwnd, 0,
			uintptr(r.Left), uintptr(r.Top),
			uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top),
			uintptr(swpNoZOrder|swpNoActivate),
		)
	}
	place(f.rem.hourHwnd, L.hourEdit)
	place(f.rem.minHwnd, L.minEdit)
	place(f.rem.textHwnd, L.textEdit)
}

func (f *flyoutWindow) destroyReminderEdits() {
	for _, hwnd := range []uintptr{f.rem.hourHwnd, f.rem.minHwnd, f.rem.textHwnd} {
		if hwnd != 0 {
			procDestroyWindow.Call(hwnd)
		}
	}
	f.rem.hourHwnd, f.rem.minHwnd, f.rem.textHwnd = 0, 0, 0
}

func (f *flyoutWindow) ensureReminderBrush() uintptr {
	if f.rem.brush != 0 {
		return f.rem.brush
	}
	bg := f.theme.trackBg
	f.rem.brush, _, _ = procCreateSolidBrush.Call(uintptr(uint32(bg.R) | uint32(bg.G)<<8 | uint32(bg.B)<<16))
	return f.rem.brush
}

func (f *flyoutWindow) releaseReminderResources() {
	if f.rem.brush != 0 {
		procDeleteObject.Call(f.rem.brush)
		f.rem.brush = 0
	}
	if f.rem.font != 0 {
		procDeleteObject.Call(f.rem.font)
		f.rem.font = 0
	}
}

// releaseReminderBrush 在主题色变化后丢弃旧画刷，下次绘制时按新主题重建。
func (f *flyoutWindow) releaseReminderBrush() {
	if f.rem.brush != 0 {
		procDeleteObject.Call(f.rem.brush)
		f.rem.brush = 0
	}
}

// applyReminderDPI 在 DPI 变化后重建输入框（字体高度与布局都依赖 DPI），并保留已输入的内容。
func (f *flyoutWindow) applyReminderDPI() {
	f.rem.layout = computeReminderLayout(f.dpi)
	if f.view != flyoutViewReminder {
		f.releaseReminderResources()
		return
	}
	hour := getWindowTextW(f.rem.hourHwnd)
	minute := getWindowTextW(f.rem.minHwnd)
	text := getWindowTextW(f.rem.textHwnd)
	f.destroyReminderEdits()
	f.releaseReminderResources()
	f.ensureReminderEdits()
	setWindowTextW(f.rem.hourHwnd, hour)
	setWindowTextW(f.rem.minHwnd, minute)
	setWindowTextW(f.rem.textHwnd, text)
}

func getWindowTextW(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	buf := make([]uint16, 128)
	ret, _, _ := procSendMessageW.Call(hwnd, wmGetText, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])))
	if ret == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

func setWindowTextW(hwnd uintptr, s string) {
	if hwnd == 0 {
		return
	}
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return
	}
	procSendMessageW.Call(hwnd, wmSetText, 0, uintptr(unsafe.Pointer(p)))
}

// remEditWndProc 接管 EDIT 的按键：Esc 关闭浮层/返回，回车保存，Tab 在字段间跳转。
func remEditWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	f := globalFlyout
	if f != nil && message == wmKeyDown {
		switch wParam {
		case vkEscape:
			f.leaveReminderView()
			return 0
		case vkReturn:
			f.saveReminderFromForm()
			return 0
		case vkTab:
			f.focusNextReminderEdit(hwnd)
			return 0
		}
	}
	if remEditOrigProc == 0 {
		return 0
	}
	ret, _, _ := procCallWindowProcW.Call(remEditOrigProc, hwnd, uintptr(message), wParam, lParam)
	return ret
}

func (f *flyoutWindow) focusNextReminderEdit(current uintptr) {
	order := []uintptr{f.rem.hourHwnd, f.rem.minHwnd, f.rem.textHwnd}
	for i, h := range order {
		if h == current {
			procSetFocus.Call(order[(i+1)%len(order)])
			return
		}
	}
}

// ---------- 视图切换与表单 ----------

func (f *flyoutWindow) enterReminderView() {
	f.view = flyoutViewReminder
	f.hoverAction = actNone
	f.pressedAction = actNone
	f.rem.layout = computeReminderLayout(f.dpi)
	f.resetReminderForm()
	f.ensureReminderEdits()
	f.repaint()
	if f.rem.textHwnd != 0 {
		procSetFocus.Call(f.rem.textHwnd)
	}
}

func (f *flyoutWindow) leaveReminderView() {
	f.destroyReminderEdits()
	f.view = flyoutViewMain
	f.hoverAction = actNone
	f.pressedAction = actNone
	f.repaint()
}

func (f *flyoutWindow) resetReminderForm() {
	f.rem.editingID = ""
	f.rem.mode = reminder.RepeatNone
	for i := range f.rem.days {
		f.rem.days[i] = false
	}
	setWindowTextW(f.rem.hourHwnd, "")
	setWindowTextW(f.rem.minHwnd, "")
	setWindowTextW(f.rem.textHwnd, "")
}

func (f *flyoutWindow) loadReminderIntoForm(r reminder.Reminder) {
	f.rem.editingID = r.ID
	f.rem.mode = r.Repeat
	for i := range f.rem.days {
		f.rem.days[i] = false
	}
	for _, d := range reminder.NormalizeWeekdays(r.Repeat, r.Weekdays) {
		if d >= 1 && d <= 7 {
			f.rem.days[d-1] = true
		}
	}
	if hour, minute, err := reminder.ParseTime(r.Time); err == nil {
		setWindowTextW(f.rem.hourHwnd, fmt.Sprintf("%02d", hour))
		setWindowTextW(f.rem.minHwnd, fmt.Sprintf("%02d", minute))
	}
	setWindowTextW(f.rem.textHwnd, r.Text)
}

// setReminderMode 切换重复方式：不重复时清空星期，每天时全选，自定义时保留当前勾选并允许编辑。
func (f *flyoutWindow) setReminderMode(mode reminder.RepeatMode) {
	f.rem.mode = mode
	switch mode {
	case reminder.RepeatNone:
		for i := range f.rem.days {
			f.rem.days[i] = false
		}
	case reminder.RepeatDaily:
		for i := range f.rem.days {
			f.rem.days[i] = true
		}
	}
	f.repaint()
}

func (f *flyoutWindow) saveReminderFromForm() {
	hourText := getWindowTextW(f.rem.hourHwnd)
	minText := getWindowTextW(f.rem.minHwnd)
	text := getWindowTextW(f.rem.textHwnd)

	r := reminder.Reminder{
		ID:     f.rem.editingID,
		Time:   hourText + ":" + minText,
		Text:   text,
		Repeat: f.rem.mode,
	}
	for i, on := range f.rem.days {
		if on {
			r.Weekdays = append(r.Weekdays, i+1)
		}
	}
	r = r.Normalized()
	if err := r.Validate(); err != nil {
		f.app.updateTrayIcon("提醒未保存", err.Error(), niifError|niifNoSound)
		return
	}
	if err := f.app.saveReminder(r); err != nil {
		f.app.updateTrayIcon("提醒保存失败", err.Error(), niifError|niifNoSound)
		return
	}
	f.resetReminderForm()
	f.repaint()
}

func (f *flyoutWindow) handleReminderClick(act flyoutAction) {
	switch {
	case act == actReminderConfig:
		f.enterReminderView()
		return

	case act == actReminderModeNone:
		f.setReminderMode(reminder.RepeatNone)
		return
	case act == actReminderModeDaily:
		f.setReminderMode(reminder.RepeatDaily)
		return
	case act == actReminderModeCustom:
		f.setReminderMode(reminder.RepeatCustom)
		return

	case act == actReminderSave:
		f.saveReminderFromForm()
		return

	case act == actReminderCancel:
		f.resetReminderForm()
		f.repaint()
		return
	}

	if act >= actReminderDayMon && act <= actReminderDaySun {
		if f.rem.mode != reminder.RepeatCustom {
			return
		}
		idx := int(act - actReminderDayMon)
		f.rem.days[idx] = !f.rem.days[idx]
		f.repaint()
		return
	}

	list := f.app.listReminders()
	if act >= actReminderRowBase && act < actReminderRowBase+remMaxRows {
		idx := int(act - actReminderRowBase)
		if idx < len(list) {
			f.loadReminderIntoForm(list[idx])
			f.repaint()
		}
		return
	}
	if act >= actReminderDeleteBase && act < actReminderDeleteBase+remMaxRows {
		idx := int(act - actReminderDeleteBase)
		if idx < len(list) {
			if err := f.app.deleteReminder(list[idx].ID); err != nil {
				f.app.updateTrayIcon("删除提醒失败", err.Error(), niifError|niifNoSound)
				return
			}
			if f.rem.editingID == list[idx].ID {
				f.resetReminderForm()
			}
			f.repaint()
		}
		return
	}
}

func (f *flyoutWindow) rebuildReminderHits() {
	L := f.rem.layout
	custom := f.rem.mode == reminder.RepeatCustom
	hits := []hitRegion{
		{action: actBack, bounds: f.layout.detailBackBtn},
		{action: actReminderModeNone, bounds: L.modeBtns[0]},
		{action: actReminderModeDaily, bounds: L.modeBtns[1]},
		{action: actReminderModeCustom, bounds: L.modeBtns[2]},
		{action: actReminderSave, bounds: L.saveBtn},
		{action: actReminderCancel, bounds: L.cancelBtn},
	}
	for i := 0; i < 7; i++ {
		hits = append(hits, hitRegion{action: remDayActions[i], bounds: L.dayBtns[i], disabled: !custom})
	}
	list := f.app.listReminders()
	for i := 0; i < remMaxRows && i < len(list); i++ {
		// 删除按钮必须排在整行之前，命中测试取第一个匹配项
		hits = append(hits, hitRegion{action: actReminderDeleteBase + flyoutAction(i), bounds: L.rowDelete[i]})
		hits = append(hits, hitRegion{action: actReminderRowBase + flyoutAction(i), bounds: L.listRows[i]})
	}
	f.hits = hits
}

// ---------- 绘制 ----------

func (f *flyoutWindow) paintReminders(cv *dibCanvas, ts *textSurface, px1 float64) {
	L := f.rem.layout
	th := f.theme
	s := func(dip int) float64 { return float64(scaleDIP(dip, f.dpi)) }

	backBg := f.actionFill(actBack, th.btnBg, th.btnHoverBg, th.btnPressedBg)
	cv.fillElevatedRoundedRect(f.layout.detailBackBtn, s(5), backBg, th.btnBorderTop, th.btnBorderBottom, px1)

	cv.fillElevatedRoundedRect(L.formCard, s(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)
	cv.fillRoundedRect(L.modeTrack, s(6), th.trackBg, th.trackBorder, px1)

	for _, r := range []rect{L.hourEdit, L.minEdit, L.textEdit} {
		cv.fillRoundedRect(r, s(4), th.trackBg, th.trackBorder, px1)
	}

	modes := []struct {
		act   flyoutAction
		label string
		mode  reminder.RepeatMode
	}{
		{actReminderModeNone, "不重复", reminder.RepeatNone},
		{actReminderModeDaily, "每天", reminder.RepeatDaily},
		{actReminderModeCustom, "自定义", reminder.RepeatCustom},
	}
	for i, m := range modes {
		if f.rem.mode == m.mode {
			fill := th.accentFill
			if f.pressedAction == m.act {
				fill.A = uint8(float64(fill.A) * 0.85)
			}
			cv.fillElevatedRoundedRect(L.modeBtns[i], s(4), fill, rgba{255, 255, 255, 36}, rgba{0, 0, 0, 32}, px1)
		} else if bg := f.actionFill(m.act, rgba{}, th.pillHoverBg, th.pillPressedBg); bg.A > 0 {
			cv.fillRoundedRect(L.modeBtns[i], s(4), bg, rgba{}, 0)
		}
	}

	custom := f.rem.mode == reminder.RepeatCustom
	for i := 0; i < 7; i++ {
		act := remDayActions[i]
		on := f.rem.days[i]
		cell := L.dayBtns[i]
		if on && custom {
			fill := th.accentFill
			if f.pressedAction == act {
				fill.A = uint8(float64(fill.A) * 0.85)
			}
			cv.fillElevatedRoundedRect(cell, s(4), fill, rgba{255, 255, 255, 36}, rgba{0, 0, 0, 32}, px1)
		} else {
			cv.fillRoundedRect(cell, s(4), th.trackBg, th.trackBorder, px1)
			if custom {
				if bg := f.actionFill(act, rgba{}, th.pillHoverBg, th.pillPressedBg); bg.A > 0 {
					cv.fillRoundedRect(cell, s(4), bg, rgba{}, 0)
				}
			}
		}
	}

	saveBg := f.actionFill(actReminderSave, th.accentFill, th.accentFillHover, th.accentFillPress)
	cv.fillElevatedRoundedRect(L.saveBtn, s(5), saveBg, rgba{255, 255, 255, 36}, rgba{0, 0, 0, 32}, px1)
	cancelBg := f.actionFill(actReminderCancel, th.btnBg, th.btnHoverBg, th.btnPressedBg)
	cv.fillElevatedRoundedRect(L.cancelBtn, s(5), cancelBg, th.btnBorderTop, th.btnBorderBottom, px1)

	cv.fillElevatedRoundedRect(L.listCard, s(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)

	list := f.app.listReminders()
	for i := 0; i < remMaxRows && i < len(list); i++ {
		r := list[i]
		row := L.listRows[i]
		if r.ID == f.rem.editingID {
			cv.fillRoundedRect(row, s(4), th.cardHoverBg, rgba{}, 0)
		} else if bg := f.actionFill(actReminderRowBase+flyoutAction(i), rgba{}, th.cardHoverBg, th.cardPressedBg); bg.A > 0 {
			cv.fillRoundedRect(row, s(4), bg, rgba{}, 0)
		}
		if i > 0 {
			cv.drawHLine(L.listCard.Left+scaleDIP(12, f.dpi), L.listCard.Right-scaleDIP(12, f.dpi), row.Top, th.divider)
		}
		delBg := f.actionFill(actReminderDeleteBase+flyoutAction(i), rgba{}, th.btnDangerHoverBg, th.btnDangerBg)
		if delBg.A > 0 {
			cv.fillRoundedRect(L.rowDelete[i], s(4), delBg, rgba{}, 0)
		}
	}

	fTitle := createUIFont(scaleDIP(14, f.dpi), fwSemiBold)
	fBody := createUIFont(scaleDIP(12, f.dpi), fwNormal)
	fBodyBold := createUIFont(scaleDIP(12, f.dpi), fwSemiBold)
	fSmall := createUIFont(scaleDIP(11, f.dpi), fwNormal)
	defer procDeleteObject.Call(fTitle)
	defer procDeleteObject.Call(fBody)
	defer procDeleteObject.Call(fBodyBold)
	defer procDeleteObject.Call(fSmall)

	ts.drawTextLine(cv, fSmall, f.layout.detailBackBtn, "返回", th.textSecondary, dtCenter)
	ts.drawTextLine(cv, fTitle, f.layout.detailTitle, "定时提醒", th.textPrimary, dtLeft)

	ts.drawTextLine(cv, fBody, L.timeLabel, "时间", th.textSecondary, dtLeft)
	ts.drawTextLine(cv, fBody, L.colon, ":", th.textSecondary, dtCenter)
	ts.drawTextLine(cv, fBody, L.textLabel, "内容", th.textSecondary, dtLeft)
	ts.drawTextLine(cv, fBody, L.modeLabel, "重复", th.textSecondary, dtLeft)
	ts.drawTextLine(cv, fBody, L.dayLabel, "星期", th.textSecondary, dtLeft)

	for i, m := range modes {
		col := th.textSecondary
		font := fBody
		if f.rem.mode == m.mode {
			col = contrastTextColor(th.accentFill)
			font = fBodyBold
		}
		ts.drawTextLine(cv, font, L.modeBtns[i], m.label, col, dtCenter)
	}

	for i := 0; i < 7; i++ {
		col := th.textSecondary
		font := fBody
		switch {
		case !custom:
			col = th.textMuted
		case f.rem.days[i]:
			col = contrastTextColor(th.accentFill)
			font = fBodyBold
		}
		ts.drawTextLine(cv, font, L.dayBtns[i], remDayLabels[i], col, dtCenter)
	}

	ts.drawTextLine(cv, fBodyBold, L.saveBtn, "保存", contrastTextColor(th.accentFill), dtCenter)
	ts.drawTextLine(cv, fBody, L.cancelBtn, "取消", th.textSecondary, dtCenter)

	if len(list) == 0 {
		ts.drawTextLine(cv, fBody, L.listCard, "暂无提醒，在上方填写后保存", th.textMuted, dtCenter)
		return
	}
	for i := 0; i < remMaxRows && i < len(list); i++ {
		r := list[i]
		line := fmt.Sprintf("%s  %s", r.Time, r.Text)
		ts.drawTextLine(cv, fBodyBold, L.rowText[i], line, th.textPrimary, dtLeft|dtEndEllipsis)
		ts.drawTextLine(cv, fSmall, L.rowMeta[i], r.Summary(), th.textMuted, dtRight)
		ts.drawTextLine(cv, fBody, L.rowDelete[i], "×", th.textSecondary, dtCenter)
	}
	if len(list) > remMaxRows {
		note := rect{
			Left:   L.listCard.Left + scaleDIP(12, f.dpi),
			Top:    L.listCard.Bottom - scaleDIP(20, f.dpi),
			Right:  L.listCard.Right - scaleDIP(12, f.dpi),
			Bottom: L.listCard.Bottom - scaleDIP(4, f.dpi),
		}
		ts.drawTextLine(cv, fSmall, note, fmt.Sprintf("仅显示前 %d 条，共 %d 条", remMaxRows, len(list)), th.textMuted, dtRight)
	}
}

// handleCtlColorEdit 让内嵌 EDIT 使用当前主题的底色与文字色。
func (f *flyoutWindow) handleCtlColorEdit(hdc uintptr) uintptr {
	bg := f.theme.trackBg
	fg := f.theme.textPrimary
	procSetBkColor.Call(hdc, uintptr(uint32(bg.R)|uint32(bg.G)<<8|uint32(bg.B)<<16))
	procSetTextColor.Call(hdc, uintptr(uint32(fg.R)|uint32(fg.G)<<8|uint32(fg.B)<<16))
	return f.ensureReminderBrush()
}
