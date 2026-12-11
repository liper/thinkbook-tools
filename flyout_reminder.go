//go:build windows

package main

import (
	"fmt"
	"math"
	"syscall"
	"unsafe"

	"thinkbook-tools/internal/reminder"
)

// 提醒页动作。为了不与 flyout.go 里既有枚举冲突，这里使用独立的高位区间，
// 并在 handleClick 顶部统一派发。
const (
	actReminderConfig flyoutAction = 200 + iota
	actReminderHourDec
	actReminderHourInc
	actReminderMinDec
	actReminderMinInc
	actReminderFocusText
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
	actReminderRowBase // + 列表可见行下标：载入该行进入编辑
)

// actReminderDeleteBase 与行区间错开，避免与 actReminderRowBase 的下标重叠。
const actReminderDeleteBase = actReminderRowBase + 100

// remMaxRows 是提醒页双行卡片列表一次可见的条数（超出时支持滚轮滚动查看全部）。
const remMaxRows = 5

const (
	wsChild       = 0x40000000
	wsVisible     = 0x10000000
	wsTabStop     = 0x00010000
	esAutoHScroll = 0x00000080

	wmSetFocus     = 0x0007
	wmKillFocus    = 0x0008
	wmSetText      = 0x000C
	wmGetText      = 0x000D
	wmSetFont      = 0x0030
	wmCtlColorEdit = 0x0133
	emSetLimitText = 0x00C5
	emSetCueBanner = 0x1501

	vkReturn = 0x0D
	mkShift  = 0x0004
)

var (
	procSendMessageW      = modUser32.NewProc("SendMessageW")
	procSetFocus          = modUser32.NewProc("SetFocus")
	procSetWindowLongPtrW = modUser32.NewProc("SetWindowLongPtrW")
	procCallWindowProcW   = modUser32.NewProc("CallWindowProcW")
	procCreateSolidBrush  = modGdi32.NewProc("CreateSolidBrush")
	procSetBkColor        = modGdi32.NewProc("SetBkColor")

	remEditCallback = syscall.NewCallback(remEditWndProc)
	remEditOrigProc uintptr
)

var remDayActions = [7]flyoutAction{
	actReminderDayMon, actReminderDayTue, actReminderDayWed, actReminderDayThu,
	actReminderDayFri, actReminderDaySat, actReminderDaySun,
}

var remDayLabels = [7]string{"一", "二", "三", "四", "五", "六", "日"}

type reminderLayout struct {
	headerStatus rect

	formCard  rect
	timeLabel rect
	timePick  rect // 整体时间步进器区域（供边界测试与对齐）
	hourBox   rect
	hourDec   rect
	hourVal   rect
	hourInc   rect
	timeColon rect
	minBox    rect
	minDec    rect
	minVal    rect
	minInc    rect

	textLabel rect
	textBox   rect // WinUI 3 外层圆角容器
	textEdit  rect // 内嵌 Win32 EDIT 区域

	modeLabel rect
	modeTrack rect
	modeBtns  [3]rect

	dayLabel rect
	dayBtns  [7]rect

	saveBtn   rect
	cancelBtn rect

	listCard    rect
	listRows    [remMaxRows]rect
	rowTimePill [remMaxRows]rect
	rowText     [remMaxRows]rect
	rowMeta     [remMaxRows]rect
	rowDelete   [remMaxRows]rect
}

type reminderEditor struct {
	layout       reminderLayout
	hour         int
	minute       int
	mode         reminder.RepeatMode
	days         [7]bool
	editingID    string
	scrollOffset int
	textFocused  bool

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
	const labelX = pad + 12           // 24
	const labelW = 36
	const formX = pad + 56 // 68
	const formW = cw - 68  // 220

	var L reminderLayout
	L.headerStatus = mkRect(flyoutWidthDIP-pad-84, 14, 84, 22)

	// 1. 表单卡片 (46..198, h=152)
	L.formCard = mkRect(pad, 46, cw, 152)

	// Row 1: WinUI 3 时间步进器 ([ - 09 + ] : [ - 00 + ])，总宽 102+16+102 = 220
	L.timeLabel = mkRect(labelX, 56, labelW, 28)
	L.timePick = mkRect(formX, 56, formW, 28)
	L.hourBox = mkRect(formX, 56, 102, 28)
	L.hourDec = mkRect(formX+3, 59, 24, 22)
	L.hourVal = mkRect(formX+27, 56, 48, 28)
	L.hourInc = mkRect(formX+75, 59, 24, 22)
	L.timeColon = mkRect(formX+102, 56, 16, 28)
	minX := formX + 118
	L.minBox = mkRect(minX, 56, 102, 28)
	L.minDec = mkRect(minX+3, 59, 24, 22)
	L.minVal = mkRect(minX+27, 56, 48, 28)
	L.minInc = mkRect(minX+75, 59, 24, 22)

	// Row 2: WinUI 3 圆角内容输入框（内嵌 EDIT 垂直居中并留出左右内边距）
	L.textLabel = mkRect(labelX, 92, labelW, 28)
	L.textBox = mkRect(formX, 92, formW, 28)
	L.textEdit = mkRect(formX+8, 97, formW-16, 18)

	// Row 3: 重复方式三段选择条 (68*3 + 4*4 = 220)
	L.modeLabel = mkRect(labelX, 128, labelW, 28)
	L.modeTrack = mkRect(formX, 128, formW, 28)
	const modePillW = 68
	for i := 0; i < 3; i++ {
		L.modeBtns[i] = mkRect(formX+4+i*(modePillW+4), 131, modePillW, 22)
	}

	// Row 4: 7 枚等宽星期胶囊 (7*28 + 6*4 = 220，无叠字)
	L.dayLabel = mkRect(labelX, 164, labelW, 24)
	const dayW = 28
	const dayGap = 4
	for i := 0; i < 7; i++ {
		L.dayBtns[i] = mkRect(formX+i*(dayW+dayGap), 164, dayW, 24)
	}

	// 2. 操作按钮行：主次分明 (192 + 8 + 88 = 288)
	L.saveBtn = mkRect(pad, 206, 192, 30)
	L.cancelBtn = mkRect(pad+200, 206, 88, 30)

	// 3. 提醒列表卡片 (244..468, h=224)：5 条舒展双行项，超出时滚轮滚动
	L.listCard = mkRect(pad, 244, cw, flyoutHeightDIP-244-pad)
	for i := 0; i < remMaxRows; i++ {
		top := 250 + i*42
		L.listRows[i] = mkRect(pad+3, top, cw-6, 41)
		L.rowTimePill[i] = mkRect(pad+10, top+8, 48, 25)
		L.rowText[i] = mkRect(pad+66, top+5, cw-102, 17)
		L.rowMeta[i] = mkRect(pad+66, top+22, cw-102, 14)
		L.rowDelete[i] = mkRect(pad+cw-32, top+8, 24, 24)
	}
	return L
}

// reminderInputBgColor 返回与当前 WinUI 3 亚克力卡片协调的不透明输入框底色，
// 确保外层圆角绘制与内嵌 EDIT 的 WM_CTLCOLOREDIT 画刷色值完全一致。
func reminderInputBgColor(dark bool) rgba {
	if dark {
		return rgba{38, 41, 48, 255}
	}
	return rgba{255, 255, 255, 255}
}

// ---------- 内嵌内容输入框 ----------

// ensureReminderControls 创建内容输入框（标准 Win32 EDIT 子窗口，以完整保留中文输入法与光标编辑能力）。
func (f *flyoutWindow) ensureReminderControls() {
	if f.hwnd == 0 {
		return
	}
	if f.rem.font == 0 {
		f.rem.font = createUIFont(scaleDIP(12, f.dpi), fwNormal)
	}
	hInst, _, _ := procGetModuleHandleW.Call(0)
	gwlWndProcIdx := int32(-4)

	if f.rem.textHwnd == 0 {
		cls, _ := syscall.UTF16PtrFromString("EDIT")
		hwnd, _, _ := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(cls)),
			0,
			uintptr(wsChild|wsVisible|wsTabStop|esAutoHScroll),
			0, 0, 10, 10,
			f.hwnd, 0, hInst, 0,
		)
		if hwnd != 0 {
			f.rem.textHwnd = hwnd
			procSendMessageW.Call(hwnd, wmSetFont, f.rem.font, 1)
			procSendMessageW.Call(hwnd, emSetLimitText, uintptr(reminder.MaxTextRunes), 0)
			if cue, err := syscall.UTF16PtrFromString("输入提醒内容（回车保存）"); err == nil {
				procSendMessageW.Call(hwnd, emSetCueBanner, 1, uintptr(unsafe.Pointer(cue)))
			}
			prev, _, _ := procSetWindowLongPtrW.Call(hwnd, uintptr(gwlWndProcIdx), remEditCallback)
			if remEditOrigProc == 0 && prev != 0 {
				remEditOrigProc = prev
			}
		}
	}

	f.syncReminderEditPositions()
}

func (f *flyoutWindow) syncReminderEditPositions() {
	if f.rem.textHwnd == 0 {
		return
	}
	r := f.rem.layout.textEdit
	procSetWindowPos.Call(
		f.rem.textHwnd, 0,
		uintptr(r.Left), uintptr(r.Top),
		uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top),
		uintptr(swpNoZOrder|swpNoActivate),
	)
}

func (f *flyoutWindow) destroyReminderEdits() {
	if f.rem.textHwnd != 0 {
		procDestroyWindow.Call(f.rem.textHwnd)
		f.rem.textHwnd = 0
	}
	f.rem.textFocused = false
}

func (f *flyoutWindow) ensureReminderBrush() uintptr {
	if f.rem.brush != 0 {
		return f.rem.brush
	}
	bg := reminderInputBgColor(f.theme.dark)
	f.rem.brush, _, _ = procCreateSolidBrush.Call(uintptr(uint32(bg.R) | uint32(bg.G)<<8 | uint32(bg.B)<<16))
	return f.rem.brush
}

func (f *flyoutWindow) releaseReminderResources() {
	f.releaseReminderBrush()
	if f.rem.font != 0 {
		procDeleteObject.Call(f.rem.font)
		f.rem.font = 0
	}
}

// releaseReminderBrush 在主题变化后丢弃旧画刷，下次绘制时按新主题重建。
func (f *flyoutWindow) releaseReminderBrush() {
	if f.rem.brush != 0 {
		procDeleteObject.Call(f.rem.brush)
		f.rem.brush = 0
	}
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

func (f *flyoutWindow) setReminderTime(hour, minute int) {
	f.rem.hour = ((hour % 24) + 24) % 24
	f.rem.minute = ((minute % 60) + 60) % 60
}

func (f *flyoutWindow) reminderTime() (int, int, bool) {
	if f.rem.hour < 0 || f.rem.hour > 23 || f.rem.minute < 0 || f.rem.minute > 59 {
		return 0, 0, false
	}
	return f.rem.hour, f.rem.minute, true
}

func (f *flyoutWindow) stepReminderHour(delta int) {
	f.setReminderTime(f.rem.hour+delta, f.rem.minute)
	f.repaint()
}

func (f *flyoutWindow) stepReminderMinute(delta int) {
	f.setReminderTime(f.rem.hour, f.rem.minute+delta)
	f.repaint()
}

// remEditWndProc 接管内容输入框按键（Esc 返回、回车保存）以及焦点态通知以绘制 WinUI 3 底部聚焦高光条。
func remEditWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	f := globalFlyout
	if f != nil {
		switch message {
		case wmKeyDown:
			switch wParam {
			case vkEscape:
				f.leaveReminderView()
				return 0
			case vkReturn:
				f.saveReminderFromForm()
				return 0
			}
		case wmSetFocus:
			f.rem.textFocused = true
			f.repaint()
		case wmKillFocus:
			f.rem.textFocused = false
			f.repaint()
		}
	}
	if remEditOrigProc == 0 {
		return 0
	}
	ret, _, _ := procCallWindowProcW.Call(remEditOrigProc, hwnd, uintptr(message), wParam, lParam)
	return ret
}

// applyReminderDPI 在 DPI 变化后重建输入框字体与布局，并保留已填内容。
func (f *flyoutWindow) applyReminderDPI() {
	f.rem.layout = computeReminderLayout(f.dpi)
	if f.view != flyoutViewReminder {
		f.releaseReminderResources()
		return
	}
	text := getWindowTextW(f.rem.textHwnd)
	f.destroyReminderEdits()
	f.releaseReminderResources()
	f.ensureReminderControls()
	setWindowTextW(f.rem.textHwnd, text)
}

// ---------- 视图切换、滚轮与表单 ----------

func (f *flyoutWindow) enterReminderView() {
	f.view = flyoutViewReminder
	f.hoverAction = actNone
	f.pressedAction = actNone
	f.rem.scrollOffset = 0
	f.rem.layout = computeReminderLayout(f.dpi)
	f.ensureReminderControls()
	f.resetReminderForm()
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
	f.setReminderTime(9, 0)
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
		f.setReminderTime(hour, minute)
	}
	setWindowTextW(f.rem.textHwnd, r.Text)
	if f.rem.textHwnd != 0 {
		procSetFocus.Call(f.rem.textHwnd)
	}
}

func (f *flyoutWindow) clampReminderScroll(total int) int {
	maxOff := total - remMaxRows
	if maxOff < 0 {
		maxOff = 0
	}
	if f.rem.scrollOffset > maxOff {
		f.rem.scrollOffset = maxOff
	}
	if f.rem.scrollOffset < 0 {
		f.rem.scrollOffset = 0
	}
	return maxOff
}

func (f *flyoutWindow) handleReminderWheel(wParam, lParam uintptr) {
	delta := int16((wParam >> 16) & 0xFFFF)
	if delta == 0 {
		return
	}
	step := 1
	if delta < 0 {
		step = -1
	}

	pt := point{
		X: int32(int16(lParam & 0xFFFF)),
		Y: int32(int16((lParam >> 16) & 0xFFFF)),
	}
	procScreenToClient.Call(f.hwnd, uintptr(unsafe.Pointer(&pt)))

	L := f.rem.layout
	if L.hourBox.contains(pt.X, pt.Y) {
		f.stepReminderHour(step)
		return
	}
	if L.minBox.contains(pt.X, pt.Y) {
		mul := 1
		if (wParam & mkShift) != 0 {
			mul = 5
		}
		f.stepReminderMinute(step * mul)
		return
	}
	if L.listCard.contains(pt.X, pt.Y) {
		list := f.app.listReminders()
		maxOff := f.clampReminderScroll(len(list))
		if maxOff == 0 {
			return
		}
		// 向上滚（step > 0）查看更靠前的条目，向下滚查看后续条目
		next := f.rem.scrollOffset - step
		if next < 0 {
			next = 0
		}
		if next > maxOff {
			next = maxOff
		}
		if next != f.rem.scrollOffset {
			f.rem.scrollOffset = next
			f.repaint()
		}
	}
}

// setReminderMode 切换重复方式：不重复时清空星期，每天时全选，自定义时保留当前勾选并允许编辑。
// 前两种模式下星期格仍显示选中状态，但命中区被禁用（见 rebuildReminderHits）。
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
	hour, minute, ok := f.reminderTime()
	if !ok {
		f.app.updateTrayIcon("提醒未保存", "请先选择提醒时间", niifError|niifNoSound)
		return
	}
	r := reminder.Reminder{
		ID:     f.rem.editingID,
		Time:   fmt.Sprintf("%02d:%02d", hour, minute),
		Text:   getWindowTextW(f.rem.textHwnd),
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
	f.clampReminderScroll(len(f.app.listReminders()))
	f.repaint()
}

func (f *flyoutWindow) handleReminderClick(act flyoutAction) {
	switch {
	case act == actReminderConfig:
		f.enterReminderView()
		return

	case act == actReminderHourDec:
		f.stepReminderHour(-1)
		return
	case act == actReminderHourInc:
		f.stepReminderHour(1)
		return
	case act == actReminderMinDec:
		f.stepReminderMinute(-1)
		return
	case act == actReminderMinInc:
		f.stepReminderMinute(1)
		return
	case act == actReminderFocusText:
		if f.rem.textHwnd != 0 {
			procSetFocus.Call(f.rem.textHwnd)
		}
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
	f.clampReminderScroll(len(list))
	if act >= actReminderRowBase && act < actReminderRowBase+remMaxRows {
		idx := f.rem.scrollOffset + int(act-actReminderRowBase)
		if idx >= 0 && idx < len(list) {
			f.loadReminderIntoForm(list[idx])
			f.repaint()
		}
		return
	}
	if act >= actReminderDeleteBase && act < actReminderDeleteBase+remMaxRows {
		idx := f.rem.scrollOffset + int(act-actReminderDeleteBase)
		if idx >= 0 && idx < len(list) {
			target := list[idx]
			if err := f.app.deleteReminder(target.ID); err != nil {
				f.app.updateTrayIcon("删除提醒失败", err.Error(), niifError|niifNoSound)
				return
			}
			if f.rem.editingID == target.ID {
				f.resetReminderForm()
			}
			f.clampReminderScroll(len(f.app.listReminders()))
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
		{action: actReminderHourDec, bounds: L.hourDec},
		{action: actReminderHourInc, bounds: L.hourInc},
		{action: actReminderMinDec, bounds: L.minDec},
		{action: actReminderMinInc, bounds: L.minInc},
		{action: actReminderFocusText, bounds: L.textBox},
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
	f.clampReminderScroll(len(list))
	visible := len(list) - f.rem.scrollOffset
	if visible > remMaxRows {
		visible = remMaxRows
	}
	for i := 0; i < visible; i++ {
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
	list := f.app.listReminders()
	maxOff := f.clampReminderScroll(len(list))

	// 1. 顶部栏（与其他子视图统一的 "‹ 返回" + 标题 + 右侧状态）
	backBg := f.actionFill(actBack, th.btnBg, th.btnHoverBg, th.btnPressedBg)
	cv.fillElevatedRoundedRect(f.layout.detailBackBtn, s(5), backBg, th.btnBorderTop, th.btnBorderBottom, px1)
	if f.rem.editingID != "" {
		badge := rect{
			Left:   L.headerStatus.Right - scaleDIP(52, f.dpi),
			Top:    L.headerStatus.Top + scaleDIP(2, f.dpi),
			Right:  L.headerStatus.Right,
			Bottom: L.headerStatus.Bottom - scaleDIP(2, f.dpi),
		}
		cv.fillRoundedRect(badge, s(4), rgba{th.accentFill.R, th.accentFill.G, th.accentFill.B, 38}, rgba{}, 0)
	}

	// 2. 表单卡片
	cv.fillElevatedRoundedRect(L.formCard, s(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)

	// 2a. 全自绘 WinUI 3 时间步进器
	cv.fillRoundedRect(L.hourBox, s(6), th.trackBg, th.trackBorder, px1)
	cv.fillRoundedRect(L.minBox, s(6), th.trackBg, th.trackBorder, px1)
	stepBtns := []struct {
		r   rect
		act flyoutAction
		lbl string
	}{
		{L.hourDec, actReminderHourDec, "−"},
		{L.hourInc, actReminderHourInc, "+"},
		{L.minDec, actReminderMinDec, "−"},
		{L.minInc, actReminderMinInc, "+"},
	}
	for _, b := range stepBtns {
		bg := f.actionFill(b.act, th.btnBg, th.btnHoverBg, th.btnPressedBg)
		cv.fillElevatedRoundedRect(b.r, s(4), bg, th.btnBorderTop, th.btnBorderBottom, px1)
	}

	// 2b. WinUI 3 圆角内容输入框外框 + 聚焦底部强调色指示条
	inputBg := reminderInputBgColor(th.dark)
	inputBTop, inputBBot := th.btnBorderTop, th.btnBorderBottom
	if f.rem.textFocused {
		inputBBot = th.accentFill
	}
	cv.fillElevatedRoundedRect(L.textBox, s(5), inputBg, inputBTop, inputBBot, px1)
	if f.rem.textFocused {
		lineH := int32(math.Max(2.0, math.Round(2.0*float64(f.dpi)/96.0)))
		inset := scaleDIP(3, f.dpi)
		focusBar := rect{
			Left:   L.textBox.Left + inset,
			Top:    L.textBox.Bottom - lineH,
			Right:  L.textBox.Right - inset,
			Bottom: L.textBox.Bottom,
		}
		cv.fillRoundedRect(focusBar, float64(lineH)*0.5, th.accentFill, rgba{}, 0)
	}

	// 2c. 重复方式三段选择条
	cv.fillRoundedRect(L.modeTrack, s(6), th.trackBg, th.trackBorder, px1)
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

	// 2d. 星期胶囊（不重复时柔和锁定，每天时半透明强调色锁定，自定义时完整可点）
	custom := f.rem.mode == reminder.RepeatCustom
	for i := 0; i < 7; i++ {
		act := remDayActions[i]
		cell := L.dayBtns[i]
		if f.rem.days[i] {
			fill := th.accentFill
			if !custom {
				fill.A = uint8(float64(fill.A) * 0.34)
			} else if f.pressedAction == act {
				fill.A = uint8(float64(fill.A) * 0.85)
			}
			cv.fillElevatedRoundedRect(cell, s(5), fill, rgba{255, 255, 255, 28}, rgba{0, 0, 0, 24}, px1)
		} else {
			bg := th.trackBg
			border := th.trackBorder
			if !custom {
				bg.A = uint8(float64(bg.A) * 0.55)
				border.A = uint8(float64(border.A) * 0.65)
			}
			cv.fillRoundedRect(cell, s(5), bg, border, px1)
			if custom {
				if hbg := f.actionFill(act, rgba{}, th.pillHoverBg, th.pillPressedBg); hbg.A > 0 {
					cv.fillRoundedRect(cell, s(5), hbg, rgba{}, 0)
				}
			}
		}
	}

	// 3. 操作按钮行
	saveBg := f.actionFill(actReminderSave, th.accentFill, th.accentFillHover, th.accentFillPress)
	cv.fillElevatedRoundedRect(L.saveBtn, s(5), saveBg, rgba{255, 255, 255, 40}, rgba{0, 0, 0, 34}, px1)
	cancelBg := f.actionFill(actReminderCancel, th.btnBg, th.btnHoverBg, th.btnPressedBg)
	cv.fillElevatedRoundedRect(L.cancelBtn, s(5), cancelBg, th.btnBorderTop, th.btnBorderBottom, px1)

	// 4. 提醒列表卡片
	cv.fillElevatedRoundedRect(L.listCard, s(8), th.cardBg, th.cardBorderTop, th.cardBorderBottom, px1)

	visible := len(list) - f.rem.scrollOffset
	if visible > remMaxRows {
		visible = remMaxRows
	}
	if visible < 0 {
		visible = 0
	}
	for i := 0; i < visible; i++ {
		r := list[f.rem.scrollOffset+i]
		row := L.listRows[i]
		isEditing := r.ID == f.rem.editingID
		if isEditing {
			cv.fillRoundedRect(row, s(6), th.cardHoverBg, rgba{}, 0)
			// WinUI 3 左侧 3px 强调色选中指示条
			indW := scaleDIP(3, f.dpi)
			ind := rect{
				Left:   row.Left + scaleDIP(2, f.dpi),
				Top:    row.Top + scaleDIP(10, f.dpi),
				Right:  row.Left + scaleDIP(2, f.dpi) + indW,
				Bottom: row.Bottom - scaleDIP(10, f.dpi),
			}
			cv.fillRoundedRect(ind, float64(indW)*0.5, th.accentFill, rgba{}, 0)
		} else if bg := f.actionFill(actReminderRowBase+flyoutAction(i), rgba{}, th.cardHoverBg, th.cardPressedBg); bg.A > 0 {
			cv.fillRoundedRect(row, s(6), bg, rgba{}, 0)
		}
		if i > 0 {
			cv.drawHLine(L.listCard.Left+scaleDIP(12, f.dpi), L.listCard.Right-scaleDIP(12, f.dpi), row.Top, th.divider)
		}

		// 左侧时间胶囊
		pillFill := rgba{th.accentFill.R, th.accentFill.G, th.accentFill.B, 34}
		if isEditing {
			pillFill.A = 56
		}
		cv.fillRoundedRect(L.rowTimePill[i], s(5), pillFill, rgba{}, 0)

		// 右侧删除按钮（悬停红底高亮）
		delBg := f.actionFill(actReminderDeleteBase+flyoutAction(i), rgba{}, th.btnDangerHoverBg, th.btnDangerBg)
		if delBg.A > 0 {
			cv.fillRoundedRect(L.rowDelete[i], s(5), delBg, rgba{}, 0)
		}
	}

	// 超出 4 条时绘制纤细 WinUI 3 右侧滚动条指示器
	if maxOff > 0 {
		trackTop := L.listCard.Top + scaleDIP(10, f.dpi)
		trackBot := L.listCard.Bottom - scaleDIP(10, f.dpi)
		trackH := trackBot - trackTop
		thumbH := trackH * int32(remMaxRows) / int32(len(list))
		if thumbH < scaleDIP(22, f.dpi) {
			thumbH = scaleDIP(22, f.dpi)
		}
		thumbTop := trackTop
		if maxOff > 0 {
			thumbTop = trackTop + (trackH-thumbH)*int32(f.rem.scrollOffset)/int32(maxOff)
		}
		barW := scaleDIP(3, f.dpi)
		bar := rect{
			Left:   L.listCard.Right - scaleDIP(5, f.dpi),
			Top:    thumbTop,
			Right:  L.listCard.Right - scaleDIP(5, f.dpi) + barW,
			Bottom: thumbTop + thumbH,
		}
		cv.fillRoundedRect(bar, float64(barW)*0.5, th.textMuted, rgba{}, 0)
	}

	// 5. 绘制全部文字
	fTitle := createUIFont(scaleDIP(14, f.dpi), fwSemiBold)
	fTime := createUIFont(scaleDIP(14, f.dpi), fwSemiBold)
	fBody := createUIFont(scaleDIP(12, f.dpi), fwNormal)
	fBodyBold := createUIFont(scaleDIP(12, f.dpi), fwSemiBold)
	fSmall := createUIFont(scaleDIP(11, f.dpi), fwNormal)
	defer procDeleteObject.Call(fTitle)
	defer procDeleteObject.Call(fTime)
	defer procDeleteObject.Call(fBody)
	defer procDeleteObject.Call(fBodyBold)
	defer procDeleteObject.Call(fSmall)

	ts.drawTextLine(cv, fSmall, f.layout.detailBackBtn, "‹ 返回", th.textPrimary, dtCenter)
	ts.drawTextLine(cv, fTitle, f.layout.detailTitle, "定时提醒", th.textPrimary, dtLeft)
	if f.rem.editingID != "" {
		badge := rect{
			Left:   L.headerStatus.Right - scaleDIP(52, f.dpi),
			Top:    L.headerStatus.Top + scaleDIP(2, f.dpi),
			Right:  L.headerStatus.Right,
			Bottom: L.headerStatus.Bottom - scaleDIP(2, f.dpi),
		}
		ts.drawTextLine(cv, fSmall, badge, "编辑中", th.accentBlue, dtCenter)
	} else if len(list) > 0 {
		ts.drawTextLine(cv, fSmall, L.headerStatus, fmt.Sprintf("共 %d 条", len(list)), th.textMuted, dtRight)
	}

	ts.drawTextLine(cv, fBody, L.timeLabel, "时间", th.textSecondary, dtLeft)
	ts.drawTextLine(cv, fTime, L.hourVal, fmt.Sprintf("%02d", f.rem.hour), th.textPrimary, dtCenter)
	ts.drawTextLine(cv, fTime, L.timeColon, ":", th.textSecondary, dtCenter)
	ts.drawTextLine(cv, fTime, L.minVal, fmt.Sprintf("%02d", f.rem.minute), th.textPrimary, dtCenter)
	for _, b := range stepBtns {
		col := th.textSecondary
		if f.hoverAction == b.act || f.pressedAction == b.act {
			col = th.textPrimary
		}
		ts.drawTextLine(cv, fBodyBold, b.r, b.lbl, col, dtCenter)
	}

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
		font := fSmall
		switch {
		case f.rem.days[i] && custom:
			col = contrastTextColor(th.accentFill)
			font = fBodyBold
		case f.rem.days[i] && !custom:
			col = th.accentBlue
			font = fBodyBold
		case !custom:
			col = th.textMuted
		}
		ts.drawTextLine(cv, font, L.dayBtns[i], remDayLabels[i], col, dtCenter)
	}

	saveLabel := "添加提醒"
	cancelLabel := "清空"
	if f.rem.editingID != "" {
		saveLabel = "保存修改"
		cancelLabel = "取消编辑"
	}
	ts.drawTextLine(cv, fBodyBold, L.saveBtn, saveLabel, contrastTextColor(th.accentFill), dtCenter)
	ts.drawTextLine(cv, fBody, L.cancelBtn, cancelLabel, th.textSecondary, dtCenter)

	if len(list) == 0 {
		midY := (L.listCard.Top + L.listCard.Bottom) / 2
		r1 := rect{Left: L.listCard.Left + scaleDIP(12, f.dpi), Top: midY - scaleDIP(18, f.dpi), Right: L.listCard.Right - scaleDIP(12, f.dpi), Bottom: midY}
		r2 := rect{Left: L.listCard.Left + scaleDIP(12, f.dpi), Top: midY + scaleDIP(2, f.dpi), Right: L.listCard.Right - scaleDIP(12, f.dpi), Bottom: midY + scaleDIP(20, f.dpi)}
		ts.drawTextLine(cv, fBody, r1, "暂无定时提醒", th.textSecondary, dtCenter)
		ts.drawTextLine(cv, fSmall, r2, "设置时间与内容后点击「添加提醒」", th.textMuted, dtCenter)
		return
	}

	for i := 0; i < visible; i++ {
		r := list[f.rem.scrollOffset+i]
		ts.drawTextLine(cv, fBodyBold, L.rowTimePill[i], r.Time, th.accentBlue, dtCenter)
		ts.drawTextLine(cv, fBodyBold, L.rowText[i], r.Text, th.textPrimary, dtLeft|dtEndEllipsis)
		ts.drawTextLine(cv, fSmall, L.rowMeta[i], r.Summary(), th.textMuted, dtLeft|dtEndEllipsis)

		delCol := th.textMuted
		delAct := actReminderDeleteBase + flyoutAction(i)
		if f.hoverAction == delAct || f.pressedAction == delAct {
			delCol = th.btnDangerText
		}
		ts.drawTextLine(cv, fBody, L.rowDelete[i], "×", delCol, dtCenter)
	}
}

// handleCtlColorEdit 让内嵌输入框使用与圆角外框完全一致的主题底色与文字色。
func (f *flyoutWindow) handleCtlColorEdit(hdc uintptr) uintptr {
	bg := reminderInputBgColor(f.theme.dark)
	fg := f.theme.textPrimary
	procSetBkColor.Call(hdc, uintptr(uint32(bg.R)|uint32(bg.G)<<8|uint32(bg.B)<<16))
	procSetTextColor.Call(hdc, uintptr(uint32(fg.R)|uint32(fg.G)<<8|uint32(fg.B)<<16))
	return f.ensureReminderBrush()
}
