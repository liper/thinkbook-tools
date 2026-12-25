//go:build windows

package app

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"thinkbook-tools/internal/applog"
	"thinkbook-tools/internal/sysmon"
)

const (
	wmTaskbarSample     = wmApp + 4
	wmTaskbarOpenConfig = wmApp + 5
	wmContextMenu       = 0x007B
	wmDisplayChange     = 0x007E
	wmLButtonDblClk     = 0x0203
	wmRButtonDown       = 0x0204

	csDblClks = 0x0008

	wsClipSiblings = 0x04000000
	wsExLayered    = 0x00080000
	wsExNoActivate = 0x08000000

	gwlStyle = ^uintptr(15) // -16

	ulwAlpha   = 0x00000002
	acSrcOver  = 0x00
	acSrcAlpha = 0x01

	swShowNormal = 1

	taskbarSampleInterval = 500 * time.Millisecond
)

var (
	procFindWindowW         = modUser32.NewProc("FindWindowW")
	procFindWindowExW       = modUser32.NewProc("FindWindowExW")
	procGetWindowRect       = modUser32.NewProc("GetWindowRect")
	procIsWindow            = modUser32.NewProc("IsWindow")
	procIsWindowVisible     = modUser32.NewProc("IsWindowVisible")
	procSetParent           = modUser32.NewProc("SetParent")
	procGetWindowLongPtrW   = modUser32.NewProc("GetWindowLongPtrW")
	procMonitorFromWindow   = modUser32.NewProc("MonitorFromWindow")
	procUpdateLayeredWindow = modUser32.NewProc("UpdateLayeredWindow")
	procShellExecuteW       = modShell32.NewProc("ShellExecuteW")

	taskbarClassOnce sync.Once
	taskbarClassErr  error

	taskbarPaneMu sync.RWMutex
	taskbarPanes  = make(map[uintptr]*taskbarPane)
)

type blendFunction struct {
	BlendOp             byte
	BlendFlags          byte
	SourceConstantAlpha byte
	AlphaFormat         byte
}

// taskbarDisplay 描述一个检测到的 Windows 任务栏及其所属显示器。
type taskbarDisplay struct {
	Hwnd         uintptr
	Monitor      uintptr
	IsPrimary    bool
	SecondaryIdx int  // 主屏为 -1，副屏按屏幕从左到右、从上到下排序为 0, 1, ...
	IsVertical   bool // 任务栏位于屏幕左侧/右侧时监控窗格不支持挂载
	MonRect      rect
	DPI          int
}

func taskbarWindowVertical(r rect) bool {
	w := r.Right - r.Left
	h := r.Bottom - r.Top
	return w > 0 && h > 0 && h > w
}

func (d taskbarDisplay) ResolutionText() string {
	w := d.MonRect.Right - d.MonRect.Left
	h := d.MonRect.Bottom - d.MonRect.Top
	pct := int(math.Round(float64(d.DPI) * 100.0 / 96.0))
	if w > 0 && h > 0 {
		return fmt.Sprintf("%d×%d (%d%%)", w, h, pct)
	}
	return fmt.Sprintf("%d%%", pct)
}

func (d taskbarDisplay) DisplayLabel() string {
	if d.IsPrimary {
		return "主显示器 · " + d.ResolutionText()
	}
	return fmt.Sprintf("副显示器 %d · %s", d.SecondaryIdx+1, d.ResolutionText())
}

// listTaskbarDisplays 枚举主任务栏（Shell_TrayWnd）与所有副屏任务栏（Shell_SecondaryTrayWnd）。
func listTaskbarDisplays() []taskbarDisplay {
	var primary *taskbarDisplay
	var secondaries []taskbarDisplay

	primaryClass, _ := syscall.UTF16PtrFromString("Shell_TrayWnd")
	if hPrimary, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(primaryClass)), 0); hPrimary != 0 {
		info := inspectTaskbarWindow(hPrimary, true)
		primary = &info
	}

	// 使用 FindWindowExW 按类名迭代查找所有副屏任务栏，避免每次调用注册 syscall.NewCallback
	// （Go 在 Windows 下全局回调表上限 2000 且永不回收，周期性注册会定时 panic 退出）。
	secClass, _ := syscall.UTF16PtrFromString("Shell_SecondaryTrayWnd")
	var rawSecondary []uintptr
	var prev uintptr
	for i := 0; i < 64; i++ {
		h, _, _ := procFindWindowExW.Call(0, prev, uintptr(unsafe.Pointer(secClass)), 0)
		if h == 0 {
			break
		}
		rawSecondary = append(rawSecondary, h)
		prev = h
	}

	for _, h := range rawSecondary {
		secondaries = append(secondaries, inspectTaskbarWindow(h, false))
	}

	sort.Slice(secondaries, func(i, j int) bool {
		if secondaries[i].MonRect.Left != secondaries[j].MonRect.Left {
			return secondaries[i].MonRect.Left < secondaries[j].MonRect.Left
		}
		if secondaries[i].MonRect.Top != secondaries[j].MonRect.Top {
			return secondaries[i].MonRect.Top < secondaries[j].MonRect.Top
		}
		return secondaries[i].Hwnd < secondaries[j].Hwnd
	})
	for i := range secondaries {
		secondaries[i].SecondaryIdx = i
	}

	out := make([]taskbarDisplay, 0, 1+len(secondaries))
	if primary != nil {
		out = append(out, *primary)
	}
	out = append(out, secondaries...)
	return out
}

func inspectTaskbarWindow(hwnd uintptr, isPrimary bool) taskbarDisplay {
	d := taskbarDisplay{
		Hwnd:         hwnd,
		IsPrimary:    isPrimary,
		SecondaryIdx: -1,
		DPI:          96,
	}
	if procMonitorFromWindow.Find() == nil {
		hMon, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultToNearest)
		d.Monitor = hMon
		if hMon != 0 {
			var mi monitorInfo
			mi.CbSize = uint32(unsafe.Sizeof(mi))
			if ret, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi))); ret != 0 {
				d.MonRect = mi.RcMonitor
			}
			d.DPI = getDPIForMonitor(hMon)
		}
	}
	if procGetDpiForWindow.Find() == nil {
		if dpi, _, _ := procGetDpiForWindow.Call(hwnd); dpi > 0 {
			d.DPI = int(dpi)
		}
	}
	var tbRect rect
	if ret, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&tbRect))); ret != 0 {
		d.IsVertical = taskbarWindowVertical(tbRect)
	}
	if d.DPI <= 0 {
		d.DPI = 96
	}
	return d
}

func getDPIForMonitor(hMon uintptr) int {
	if hMon != 0 && procGetDpiForMonitor.Find() == nil {
		var dx, dy uint32
		if hr, _, _ := procGetDpiForMonitor.Call(hMon, mdtEffectiveDPI, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy))); hr == 0 && dx >= 96 {
			return int(dx)
		}
	}
	return 96
}

// selectTaskbarDisplays 按显示位置配置选出对应的任务栏显示器（不检查启用状态与任务栏方向）。
func selectTaskbarDisplays(cfg sysmon.Config, displays []taskbarDisplay) (selected []taskbarDisplay, fellBackToPrimary bool) {
	if len(displays) == 0 {
		return nil, false
	}
	cfg = cfg.Normalize()

	var primary *taskbarDisplay
	var secondaries []taskbarDisplay
	for i := range displays {
		if displays[i].IsPrimary {
			primary = &displays[i]
		} else {
			secondaries = append(secondaries, displays[i])
		}
	}

	switch cfg.DisplayMode {
	case sysmon.DisplayAll:
		return displays, false
	case sysmon.DisplaySecondary:
		if cfg.SecondaryIndex >= 0 && cfg.SecondaryIndex < len(secondaries) {
			return []taskbarDisplay{secondaries[cfg.SecondaryIndex]}, false
		}
		// 副屏未连接或索引越界：临时回退到主显示器
		if primary != nil {
			return []taskbarDisplay{*primary}, true
		}
		if len(secondaries) > 0 {
			return []taskbarDisplay{secondaries[0]}, false
		}
		return nil, false
	default:
		if primary != nil {
			return []taskbarDisplay{*primary}, false
		}
		return []taskbarDisplay{displays[0]}, false
	}
}

// resolveTaskbarTargets 按选项 B 解析需要挂载任务栏监控的目标显示器。
// 当模式为指定副屏但副屏未连接/索引越界时，自动临时回退到主显示器；
// 位于屏幕左侧/右侧的垂直任务栏不支持挂载，会被直接跳过。
func resolveTaskbarTargets(cfg sysmon.Config, displays []taskbarDisplay) (targets []taskbarDisplay, fellBackToPrimary bool) {
	cfg = cfg.Normalize()
	if !cfg.Enabled || len(displays) == 0 {
		return nil, false
	}
	selected, fallback := selectTaskbarDisplays(cfg, displays)
	for _, d := range selected {
		if d.IsVertical {
			continue
		}
		targets = append(targets, d)
	}
	if len(targets) == 0 {
		return nil, false
	}
	return targets, fallback
}

// taskbarPlacementUnsupported 判断当前显示位置配置是否命中了左侧/右侧的垂直任务栏。
func taskbarPlacementUnsupported(cfg sysmon.Config, displays []taskbarDisplay) bool {
	selected, _ := selectTaskbarDisplays(cfg, displays)
	for _, d := range selected {
		if d.IsVertical {
			return true
		}
	}
	return false
}

// isTaskbarLightTheme 检测 Windows 任务栏当前是否为浅色底（默认始终启用自适应）。
// 任务栏遵循 SystemUsesLightTheme，而非应用主题 AppsUseLightTheme。
func isTaskbarLightTheme() bool {
	return queryPersonalizeDWORD("SystemUsesLightTheme", 0) != 0
}

// taskbarTextColor 根据 Windows 11 任务栏当前深浅色与强调色设置返回高对比度文字颜色。
// 深色任务栏使用纯白 #FFFFFF，浅色任务栏使用纯黑 #000000。
func taskbarTextColor() rgba {
	lightTaskbar := isTaskbarLightTheme()
	// 若开启了“在开始菜单和任务栏上显示强调色”(ColorPrevalence=1 且非浅色模式)，
	// 任务栏实际底色为系统强调色，根据强调色亮度自动选择黑白字。
	if !lightTaskbar && queryPersonalizeDWORD("ColorPrevalence", 0) != 0 {
		accent := getSystemAccentColor()
		if relativeLuminance(accent) > 0.54 {
			return rgba{0, 0, 0, 255}
		}
		return rgba{255, 255, 255, 255}
	}
	if lightTaskbar {
		return rgba{0, 0, 0, 255}
	}
	return rgba{255, 255, 255, 255}
}

// pickTaskbarColor 根据当前任务栏文字颜色判断底色深浅：白色文字对应深色任务栏，黑色文字对应浅色任务栏。
func pickTaskbarColor(normal, onDark, onLight rgba) rgba {
	if relativeLuminance(normal) > 0.5 {
		return onDark
	}
	return onLight
}

// batteryDischargeLevelColor 返回放电严重度对应颜色：1 黄、2 橙黄、3 橙红、4 软红，0 保持默认色。
func batteryDischargeLevelColor(level int, normal rgba) rgba {
	switch level {
	case 4:
		return pickTaskbarColor(normal, rgba{248, 113, 113, 255}, rgba{185, 28, 28, 255}) // #F87171 / #B91C1C
	case 3:
		return pickTaskbarColor(normal, rgba{247, 107, 71, 255}, rgba{194, 65, 12, 255}) // #F76B47 / #C2410C
	case 2:
		return pickTaskbarColor(normal, rgba{245, 158, 11, 255}, rgba{180, 83, 9, 255}) // #F59E0B / #B45309
	case 1:
		return pickTaskbarColor(normal, rgba{253, 224, 71, 255}, rgba{161, 98, 7, 255}) // #FDE047 / #A16207
	default:
		return normal
	}
}

// batteryPowerTextColor 按充放电方向与放电功率返回电池功率文字颜色：
// 充电绿色；放电 <10W 默认色，其后按 10/20/30/40W 分档递增；零功率或无效读数沿用默认色。
func batteryPowerTextColor(rateMW int32, hasRate bool, normal rgba) rgba {
	if !hasRate || rateMW == 0 {
		return normal
	}
	if rateMW > 0 {
		return pickTaskbarColor(normal, rgba{74, 222, 128, 255}, rgba{21, 128, 61, 255}) // #4ADE80 / #15803D
	}
	watts := math.Abs(float64(rateMW)) / 1000.0
	switch {
	case watts >= 40:
		return batteryDischargeLevelColor(4, normal)
	case watts >= 30:
		return batteryDischargeLevelColor(3, normal)
	case watts >= 20:
		return batteryDischargeLevelColor(2, normal)
	case watts >= 10:
		return batteryDischargeLevelColor(1, normal)
	default:
		return normal
	}
}

// batteryRemainingTextColor 按剩余放电时间着色：>2h 默认色，其后按 120/90/60/30 分钟分档递增。
func batteryRemainingTextColor(mode sysmon.BatteryTimeMode, minutes int, normal rgba) rgba {
	if mode != sysmon.BatteryTimeRemaining || minutes < 0 {
		return normal
	}
	switch {
	case minutes <= 30:
		return batteryDischargeLevelColor(4, normal)
	case minutes <= 60:
		return batteryDischargeLevelColor(3, normal)
	case minutes <= 90:
		return batteryDischargeLevelColor(2, normal)
	case minutes <= 120:
		return batteryDischargeLevelColor(1, normal)
	default:
		return normal
	}
}

// metricPercentTextColor 按占用率返回 CPU / 内存文字颜色：<60% 默认色、60%-84% 琥珀色、>=85% 红色。
func metricPercentTextColor(percent int, normal rgba) rgba {
	switch {
	case percent >= 85:
		return pickTaskbarColor(normal, rgba{248, 113, 113, 255}, rgba{185, 28, 28, 255}) // #F87171 / #B91C1C
	case percent >= 60:
		return pickTaskbarColor(normal, rgba{251, 191, 36, 255}, rgba{180, 83, 9, 255}) // #FBBF24 / #B45309
	default:
		return normal
	}
}

// taskbarMonitorManager 管理后台 500ms 采集循环与所有已挂载的任务栏监控窗口。
// 所有窗口操作均在主 UI 线程执行。
type taskbarMonitorManager struct {
	ownerHWND uintptr
	cfg       sysmon.Config

	sampler   *sysmon.Sampler
	samplerMu sync.Mutex
	mu        sync.Mutex
	latest    sysmon.Snapshot
	stopCh    chan struct{}
	doneCh    chan struct{}
	running   bool

	panes             []*taskbarPane
	displays          []taskbarDisplay
	fellBackToPrimary bool
	tickCount         uint64
	battDisplay       batteryDisplayState
	battAutoVis       batteryAutoVisibilityState
}

func newTaskbarMonitorManager(ownerHWND uintptr) *taskbarMonitorManager {
	return &taskbarMonitorManager{
		ownerHWND:   ownerHWND,
		cfg:         sysmon.DefaultConfig(),
		sampler:     sysmon.NewSampler(),
		battDisplay: batteryDisplayState{minutes: -1},
	}
}

// ApplyConfig 应用新配置（启用/禁用、切换主副屏/全屏、显示项目开关与顺序），并在必要时启停采样协程。
func (m *taskbarMonitorManager) ApplyConfig(cfg sysmon.Config) {
	prevAuto := m.cfg.BatteryAutoHide
	m.cfg = cfg.Normalize()
	if m.cfg.BatteryAutoHide != prevAuto {
		m.mu.Lock()
		m.battAutoVis.reset()
		m.mu.Unlock()
	}
	if len(m.displays) == 0 {
		m.displays = listTaskbarDisplays()
	}
	applog.Infof("taskbar", "apply config enabled=%v mode=%s secIdx=%d items=%d battAuto=%v", m.cfg.Enabled, m.cfg.DisplayMode.Label(), m.cfg.SecondaryIndex, len(m.cfg.VisibleItems()), m.cfg.BatteryAutoHide)
	if !m.cfg.Enabled || len(m.cfg.VisibleItems()) == 0 {
		m.stopSampler()
		m.destroyAllPanes()
		m.fellBackToPrimary = false
		return
	}
	m.startSampler()
	if m.refreshPanesInPlace() {
		return
	}
	m.Rebuild()
}

// refreshPanesInPlace 在目标显示器未变化时原地刷新已有任务栏窗口的列布局与绘制，避免销毁重建闪烁。
func (m *taskbarMonitorManager) refreshPanesInPlace() bool {
	if len(m.panes) == 0 || len(m.displays) == 0 {
		return false
	}
	targets, fallback := resolveTaskbarTargets(m.cfg, m.displays)
	if len(targets) != len(m.panes) {
		return false
	}
	for i, p := range m.panes {
		if p.hwnd == 0 || p.display.Hwnd != targets[i].Hwnd {
			return false
		}
	}
	m.fellBackToPrimary = fallback
	snap, items := m.snapshotAndItems()
	textCol := taskbarTextColor()
	for i, p := range m.panes {
		p.cfg = m.cfg
		p.rebuildMetrics(targets[i].DPI)
		p.applySnapshot(snap, items, textCol, true)
	}
	return true
}

// RefreshDisplays 重新枚举显示器列表（供配置子页刷新副屏列表）。
func (m *taskbarMonitorManager) RefreshDisplays() []taskbarDisplay {
	m.displays = listTaskbarDisplays()
	return m.displays
}

// SyncPlacement 重新检测任务栏位置与方向，并在目标显示器变化时原地刷新或重建监控窗格。
func (m *taskbarMonitorManager) SyncPlacement() {
	m.displays = listTaskbarDisplays()
	if !m.cfg.Enabled || len(m.cfg.VisibleItems()) == 0 {
		return
	}
	if m.refreshPanesInPlace() {
		return
	}
	m.Rebuild()
}

// TaskbarPlacementUnsupported 供主面板判断是否显示“仅支持上下”提示。
func (m *taskbarMonitorManager) TaskbarPlacementUnsupported() bool {
	if m == nil {
		return false
	}
	if len(m.displays) == 0 {
		m.displays = listTaskbarDisplays()
	}
	return taskbarPlacementUnsupported(m.cfg, m.displays)
}

// SecondaryDisplays 返回最近一次枚举到的所有副显示器。
func (m *taskbarMonitorManager) SecondaryDisplays() []taskbarDisplay {
	if len(m.displays) == 0 {
		m.displays = listTaskbarDisplays()
	}
	var out []taskbarDisplay
	for _, d := range m.displays {
		if !d.IsPrimary {
			out = append(out, d)
		}
	}
	return out
}

func (m *taskbarMonitorManager) FellBackToPrimary() bool {
	return m.fellBackToPrimary
}

// Rebuild 按当前配置与当前已连接显示器重建所有任务栏窗口（用于配置变更、热插拔、explorer 重启）。
func (m *taskbarMonitorManager) Rebuild() {
	m.displays = listTaskbarDisplays()
	m.destroyAllPanes()
	if !m.cfg.Enabled || len(m.cfg.VisibleItems()) == 0 {
		m.fellBackToPrimary = false
		return
	}

	targets, fallback := resolveTaskbarTargets(m.cfg, m.displays)
	m.fellBackToPrimary = fallback
	if fallback {
		applog.Warnf("taskbar", "selected secondary display unavailable (index=%d), fallback to primary", m.cfg.SecondaryIndex)
	}
	applog.Infof("taskbar", "rebuild panes displays=%d targets=%d fallback=%v", len(m.displays), len(targets), fallback)

	snap, items := m.snapshotAndItems()
	textCol := taskbarTextColor()
	for _, target := range targets {
		p, err := newTaskbarPane(m.ownerHWND, target, m.cfg)
		if err != nil {
			applog.Warnf("taskbar", "create pane failed primary=%v secIdx=%d: %v", target.IsPrimary, target.SecondaryIdx, err)
			continue
		}
		p.applySnapshot(snap, items, textCol, true)
		m.panes = append(m.panes, p)
	}
}

// OnSampleReady 在主 UI 线程响应后台 500ms 采样完成消息。
func (m *taskbarMonitorManager) OnSampleReady() {
	if !m.cfg.Enabled || len(m.cfg.VisibleItems()) == 0 {
		return
	}
	m.tickCount++

	// 每 5 秒（10 ticks）核对任务栏方向/显示器列表与副屏回退恢复，处理不触发 WM_DISPLAYCHANGE 的情况。
	if m.tickCount%10 == 0 {
		cur := listTaskbarDisplays()
		m.displays = cur
		targets, fallback := resolveTaskbarTargets(m.cfg, cur)
		if len(targets) != len(m.panes) || (m.fellBackToPrimary && !fallback) {
			m.Rebuild()
			return
		}
		m.fellBackToPrimary = fallback
	}

	// 任务栏位于左侧/右侧时跳过挂载，避免空窗格触发每 500ms 无限重建。
	if len(m.panes) == 0 && taskbarPlacementUnsupported(m.cfg, m.displays) {
		return
	}

	// 检测任务栏句柄是否因 explorer 重启或显示器热插拔失效；若失效或当前无面板则自动重建。
	needRebuild := len(m.panes) == 0
	if !needRebuild {
		for _, p := range m.panes {
			if !p.isParentValid() {
				needRebuild = true
				break
			}
		}
	}
	if needRebuild {
		m.Rebuild()
		return
	}

	snap, items := m.snapshotAndItems()
	textCol := taskbarTextColor()
	ensureTop := m.tickCount%4 == 0 // 每 2 秒校准一次 Z-order，防止被 Win11 XAML 宿主覆盖
	for _, p := range m.panes {
		p.applySnapshot(snap, items, textCol, ensureTop)
	}
}

// OnThemeChanged 在系统深浅色或强调色变更时立即重绘所有任务栏监控窗。
func (m *taskbarMonitorManager) OnThemeChanged() {
	if m == nil {
		return
	}
	m.displays = listTaskbarDisplays()
	if m.cfg.Enabled && len(m.cfg.VisibleItems()) > 0 {
		// refreshPanesInPlace 会按新主题重建绘制；若方向/目标变化则走 Rebuild 挂载或移除窗格。
		if m.refreshPanesInPlace() {
			return
		}
		m.Rebuild()
	}
}

// OnDisplayOrTaskbarChanged 在显示器插拔、分辨率变更或 explorer 重启时重新挂载。
func (m *taskbarMonitorManager) OnDisplayOrTaskbarChanged() {
	m.displays = listTaskbarDisplays()
	if !m.cfg.Enabled || len(m.cfg.VisibleItems()) == 0 {
		m.fellBackToPrimary = false
		return
	}
	m.Rebuild()
}

// Stop 在程序退出时停止采集并销毁所有任务栏子窗口。
func (m *taskbarMonitorManager) Stop() {
	m.stopSampler()
	m.destroyAllPanes()
	m.samplerMu.Lock()
	if m.sampler != nil {
		m.sampler.Close()
	}
	m.samplerMu.Unlock()
}

const (
	batteryDisplayMinDeltaMinutes      = 2
	batteryDisplayRefreshInterval      = 10 * time.Second
	batteryDisplayShortHorizonMinutes  = 30
	batteryDisplayShortMinDeltaMinutes = 1
	batteryDisplayShortRefreshInterval = 5 * time.Second

	batteryAutoShowDelay = 2 * time.Second
	batteryAutoHideDelay = 5 * time.Second
)

// batteryAutoVisibilityState 为电量「自动展示」提供非对称时间防抖（快显慢隐）：
//   - 功率有效门槛由 sysmon.BatteryRateActive（>= 0.5W）过滤浮充微漂移；
//   - 隐藏 -> 显示：连续有效充放电满 2 秒展开；
//   - 显示 -> 隐藏：连续归零（或低于 0.5W）满 5 秒再收起，避免停充临界点反复伸缩。
type batteryAutoVisibilityState struct {
	initialized bool
	visible     bool
	pending     bool
	pendingVal  bool
	pendingAt   time.Time
}

func (s *batteryAutoVisibilityState) reset() {
	*s = batteryAutoVisibilityState{}
}

func (s *batteryAutoVisibilityState) evaluate(snap sysmon.Snapshot, now time.Time) bool {
	if !snap.Valid {
		return s.visible
	}
	active := sysmon.BatteryRateActive(snap)
	if !s.initialized {
		s.initialized = true
		s.visible = active
		s.pending = false
		return s.visible
	}
	if active == s.visible {
		s.pending = false
		return s.visible
	}
	if !s.pending || s.pendingVal != active {
		s.pending = true
		s.pendingVal = active
		s.pendingAt = now
		return s.visible
	}
	delay := batteryAutoHideDelay
	if active {
		delay = batteryAutoShowDelay
	}
	if now.Sub(s.pendingAt) >= delay {
		s.visible = active
		s.pending = false
	}
	return s.visible
}

// batteryDisplayState 抑制剩余/充满时间文本的频繁跳动：
// 常规时段（>=30m）相差 ≥2 分钟且间隔 ≥10 秒才刷新；临近耗尽/充满（<30m）收紧为 ≥1 分钟且间隔 ≥5 秒；
// 方向切换或估算失效时立即同步，避免在「充满」标签下继续显示旧的剩余时间。
type batteryDisplayState struct {
	mode      sysmon.BatteryTimeMode
	minutes   int
	valid     bool
	lastShown time.Time
}

func (d *batteryDisplayState) reset() {
	*d = batteryDisplayState{minutes: -1}
}

func (d *batteryDisplayState) apply(snap sysmon.Snapshot, now time.Time) sysmon.Snapshot {
	rawMode := snap.BatteryTimeMode
	rawMinutes := snap.BatteryTimeMinutes
	if rawMode == sysmon.BatteryTimeNone || rawMinutes < 0 {
		rawMode = snap.BatteryTimeMode
		if rawMode != sysmon.BatteryTimeRemaining && rawMode != sysmon.BatteryTimeToFull {
			rawMode = sysmon.BatteryTimeNone
		}
		rawMinutes = -1
	}

	switch {
	case rawMode != d.mode:
		// 充放电方向切换：立即展示新方向对应的状态与时间
		d.mode = rawMode
		d.minutes = rawMinutes
		d.valid = rawMinutes >= 0
		d.lastShown = now
	case !d.valid:
		if rawMinutes >= 0 {
			d.minutes = rawMinutes
			d.valid = true
			d.lastShown = now
		} else {
			d.minutes = -1
		}
	case rawMinutes < 0:
		// 估算失效立即显示 "--"
		d.minutes = -1
		d.valid = false
		d.lastShown = now
	case d.valid:
		diff := rawMinutes - d.minutes
		if diff < 0 {
			diff = -diff
		}
		minDelta := batteryDisplayMinDeltaMinutes
		minInterval := batteryDisplayRefreshInterval
		if d.minutes < batteryDisplayShortHorizonMinutes || rawMinutes < batteryDisplayShortHorizonMinutes {
			minDelta = batteryDisplayShortMinDeltaMinutes
			minInterval = batteryDisplayShortRefreshInterval
		}
		if diff >= minDelta && now.Sub(d.lastShown) >= minInterval {
			d.minutes = rawMinutes
			d.lastShown = now
		}
	}

	snap.BatteryTimeMode = d.mode
	snap.BatteryTimeMinutes = -1
	if d.valid {
		snap.BatteryTimeMinutes = d.minutes
	}
	return snap
}

const batteryFullDisplayPercent = 99

// batteryTimeDisplay 选择任务栏电量第二行的标签与文本：
// 放电显示「剩余」，充电显示「充满」；插电但未充电（已充满或养护停充）改为「状态」，避免显示无意义的 "--"。
func batteryTimeDisplay(snap sysmon.Snapshot) (label, value string) {
	switch snap.BatteryTimeMode {
	case sysmon.BatteryTimeRemaining:
		return "剩余", sysmon.FormatBatteryRemainingTime(snap.BatteryTimeMinutes)
	case sysmon.BatteryTimeToFull:
		return "充满", sysmon.FormatBatteryRemainingTime(snap.BatteryTimeMinutes)
	}
	if snap.BatteryPercent >= 0 && snap.BatteryPluggedIn {
		if snap.BatteryPercent >= batteryFullDisplayPercent {
			return "状态", "已充满"
		}
		return "状态", "已停充"
	}
	return "剩余", "--"
}

// SetChargeTargetPercent 同步电池目标充电上限（养护模式 80%，常规/快充 100%）。
func (m *taskbarMonitorManager) SetChargeTargetPercent(pct int) {
	if m == nil || m.sampler == nil {
		return
	}
	m.sampler.SetChargeTargetPercent(pct)
}

func (m *taskbarMonitorManager) snapshot() sysmon.Snapshot {
	snap, _ := m.snapshotAndItems()
	return snap
}

func (m *taskbarMonitorManager) snapshotAndItems() (sysmon.Snapshot, []sysmon.ItemKind) {
	now := time.Now()
	m.mu.Lock()
	snap := m.battDisplay.apply(m.latest, now)
	battActive := true
	if m.cfg.BatteryAutoHide {
		battActive = m.battAutoVis.evaluate(m.latest, now)
	}
	m.mu.Unlock()
	return snap, m.cfg.VisibleItemsForBatteryActive(battActive)
}

func (m *taskbarMonitorManager) startSampler() {
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	m.stopCh = stopCh
	m.doneCh = doneCh
	m.running = true
	m.mu.Unlock()

	go func() {
		defer close(doneCh)
		defer recoverAndLogPanic("taskbar-sampler")

		sampleOnce := func() sysmon.Snapshot {
			m.samplerMu.Lock()
			defer m.samplerMu.Unlock()
			return m.sampler.Sample()
		}

		// 立即采样一次拿到初始内存/基准，避免开启后空白等待
		first := sampleOnce()
		m.mu.Lock()
		m.latest = first
		m.mu.Unlock()
		if m.ownerHWND != 0 {
			procPostMessageW.Call(m.ownerHWND, wmTaskbarSample, 0, 0)
		}

		ticker := time.NewTicker(taskbarSampleInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				snap := sampleOnce()
				m.mu.Lock()
				m.latest = snap
				m.mu.Unlock()
				if m.ownerHWND != 0 {
					procPostMessageW.Call(m.ownerHWND, wmTaskbarSample, 0, 0)
				}
			}
		}
	}()
}

func (m *taskbarMonitorManager) stopSampler() {
	m.mu.Lock()
	if !m.running {
		m.mu.Unlock()
		return
	}
	ch := m.stopCh
	done := m.doneCh
	m.stopCh = nil
	m.doneCh = nil
	m.running = false
	m.battDisplay.reset()
	m.battAutoVis.reset()
	m.mu.Unlock()
	close(ch)
	if done != nil {
		<-done
	}
}

func (m *taskbarMonitorManager) destroyAllPanes() {
	for _, p := range m.panes {
		p.destroy()
	}
	m.panes = nil
}

// taskbarPane 代表挂载到某一个任务栏上的监控子窗口。
type taskbarPane struct {
	ownerHWND uintptr
	display   taskbarDisplay
	hwnd      uintptr
	dpi       int
	cfg       sysmon.Config

	font         uintptr
	netNameW     int32
	netValW      int32
	perfNameW    int32
	perfValW     int32
	batteryNameW int32
	batteryValW  int32
	spaceW       int32
	colonW       int32
	colGap       int32
	padX         int32
	lineH        int32
	paneW        int32
	paneH        int32

	lastX        int32
	lastY        int32
	lastW        int32
	lastH        int32
	hiddenByAuto bool

	// 复用每窗口内存 DC 与文本离屏画布，避免 500ms 周期频繁分配释放 GDI 对象
	memDC  uintptr
	dibBmp uintptr
	oldBmp uintptr
	canvas *dibCanvas
	ts     *textSurface
	surfW  int
	surfH  int
}

func ensureTaskbarPaneClass() error {
	taskbarClassOnce.Do(func() {
		hInst, _, _ := procGetModuleHandleW.Call(0)
		className, _ := syscall.UTF16PtrFromString("ThinkBookTaskbarMonClass")
		cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
		wc := wndClassEx{
			CbSize:        uint32(unsafe.Sizeof(wndClassEx{})),
			Style:         csDblClks,
			LpfnWndProc:   syscall.NewCallback(taskbarPaneWndProc),
			HInstance:     hInst,
			HCursor:       cursor,
			LpszClassName: className,
		}
		atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
		if atom == 0 {
			taskbarClassErr = fmt.Errorf("注册任务栏监控窗口类失败: %w", err)
		}
	})
	return taskbarClassErr
}

func newTaskbarPane(ownerHWND uintptr, display taskbarDisplay, cfg sysmon.Config) (*taskbarPane, error) {
	if err := ensureTaskbarPaneClass(); err != nil {
		return nil, err
	}
	if display.Hwnd == 0 {
		return nil, fmt.Errorf("无效的任务栏句柄")
	}

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("ThinkBookTaskbarMonClass")
	title, _ := syscall.UTF16PtrFromString("ThinkBookTaskbarMonitor")

	// 先以 WS_POPUP + WS_EX_LAYERED 创建，再 SetParent 挂载并切换为 WS_CHILD，
	// 规避跨进程直接以父窗口创建 WS_CHILD 时的兼容性差异。
	hwnd, _, err := procCreateWindowExW.Call(
		uintptr(wsExLayered|wsExToolWindow|wsExNoActivate),
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(wsPopup|wsClipSiblings),
		0, 0, 120, 40,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return nil, fmt.Errorf("创建任务栏监控窗口失败: %w", err)
	}

	p := &taskbarPane{
		ownerHWND: ownerHWND,
		display:   display,
		hwnd:      hwnd,
		dpi:       display.DPI,
		cfg:       cfg.Normalize(),
		lastX:     -1,
		lastY:     -1,
	}

	taskbarPaneMu.Lock()
	taskbarPanes[hwnd] = p
	taskbarPaneMu.Unlock()

	// 挂载为目标任务栏的子窗口
	procSetParent.Call(hwnd, display.Hwnd)
	style, _, _ := procGetWindowLongPtrW.Call(hwnd, gwlStyle)
	style = (style &^ uintptr(wsPopup)) | uintptr(wsChild|wsClipSiblings)
	procSetWindowLongPtrW.Call(hwnd, gwlStyle, style)

	p.rebuildMetrics(display.DPI)
	return p, nil
}

func (p *taskbarPane) destroy() {
	if p == nil {
		return
	}
	p.releaseSurface()
	if p.font != 0 {
		procDeleteObject.Call(p.font)
		p.font = 0
	}
	if p.hwnd != 0 {
		taskbarPaneMu.Lock()
		delete(taskbarPanes, p.hwnd)
		taskbarPaneMu.Unlock()
		procDestroyWindow.Call(p.hwnd)
		p.hwnd = 0
	}
}

func (p *taskbarPane) isParentValid() bool {
	if p == nil || p.hwnd == 0 || p.display.Hwnd == 0 {
		return false
	}
	r1, _, _ := procIsWindow.Call(p.hwnd)
	r2, _, _ := procIsWindow.Call(p.display.Hwnd)
	return r1 != 0 && r2 != 0
}

func (p *taskbarPane) rebuildMetrics(dpi int) {
	if dpi <= 0 {
		dpi = 96
	}
	p.dpi = dpi
	p.cfg = p.cfg.Normalize()

	if p.font != 0 {
		procDeleteObject.Call(p.font)
		p.font = 0
	}
	// 中英文统一使用 Microsoft YaHei UI Regular（9pt / 12 DIP）。
	pxHeight := int32(math.Round(9.0 * float64(dpi) / 72.0))
	if pxHeight < 11 {
		pxHeight = 11
	}
	p.font = createNamedFont("Microsoft YaHei UI", pxHeight, fwNormal)
	if p.font == 0 {
		p.font = createNamedFont("Microsoft YaHei", pxHeight, fwNormal)
	}
	if p.font == 0 {
		p.font = createNamedFont("Segoe UI", pxHeight, fwNormal)
	}

	// 按项目分别测量固定槽位宽度：文字左对齐 + 1 空格 + 垂直对齐的 ":" + 1 空格 + 数值右对齐
	refDC, _, _ := procCreateCompatibleDC.Call(0)
	if refDC != 0 {
		defer procDeleteDC.Call(refDC)
		p.netNameW = maxInt32(measureTextWidth(refDC, p.font, "↑"), measureTextWidth(refDC, p.font, "↓"))
		p.netValW = maxInt32(measureTextWidth(refDC, p.font, "999M"), measureTextWidth(refDC, p.font, "1023B"))
		p.perfNameW = maxInt32(measureTextWidth(refDC, p.font, "CPU"), measureTextWidth(refDC, p.font, "内存"))
		p.perfValW = measureTextWidth(refDC, p.font, "100%")
		p.batteryNameW = maxInt32(measureTextWidth(refDC, p.font, "功率"), maxInt32(measureTextWidth(refDC, p.font, "剩余"), maxInt32(measureTextWidth(refDC, p.font, "充满"), measureTextWidth(refDC, p.font, "状态"))))
		p.batteryValW = maxInt32(measureTextWidth(refDC, p.font, "+99.9W"), maxInt32(measureTextWidth(refDC, p.font, "99h59m"), maxInt32(measureTextWidth(refDC, p.font, "已充满"), measureTextWidth(refDC, p.font, "已停充"))))
		p.spaceW = measureTextWidth(refDC, p.font, " ")
		p.colonW = measureTextWidth(refDC, p.font, ":")
	} else {
		p.netNameW = scaleDIP(10, dpi)
		p.netValW = scaleDIP(38, dpi)
		p.perfNameW = scaleDIP(28, dpi)
		p.perfValW = scaleDIP(30, dpi)
		p.batteryNameW = scaleDIP(28, dpi)
		p.batteryValW = scaleDIP(48, dpi)
		p.spaceW = scaleDIP(4, dpi)
		p.colonW = scaleDIP(4, dpi)
	}
	if p.spaceW < scaleDIP(3, dpi) {
		p.spaceW = scaleDIP(3, dpi)
	}
	if p.colonW < scaleDIP(3, dpi) {
		p.colonW = scaleDIP(3, dpi)
	}

	p.colGap = scaleDIP(10, dpi)
	p.padX = scaleDIP(4, dpi)
	p.lineH = pxHeight + scaleDIP(4, dpi)
	p.paneW = p.computeWidthForItems(p.cfg.VisibleItems())
}

func (p *taskbarPane) computeWidthForItems(items []sysmon.ItemKind) int32 {
	if len(items) == 0 {
		return 0
	}
	colW := func(kind sysmon.ItemKind) int32 {
		switch kind {
		case sysmon.ItemPerf:
			return p.perfNameW + p.spaceW + p.colonW + p.spaceW + p.perfValW
		case sysmon.ItemBattery:
			return p.batteryNameW + p.spaceW + p.colonW + p.spaceW + p.batteryValW
		default:
			return p.netNameW + p.spaceW + p.colonW + p.spaceW + p.netValW
		}
	}
	w := p.padX * 2
	for i, kind := range items {
		if i > 0 {
			w += p.colGap
		}
		w += colW(kind)
	}
	return w
}

func createNamedFont(face string, pxHeight int32, weight int32) uintptr {
	f, _ := syscall.UTF16PtrFromString(face)
	h, _, _ := procCreateFontW.Call(
		uintptr(int32(-pxHeight)),
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		1, // DEFAULT_CHARSET
		0, 0,
		cleartypeQuality,
		0,
		uintptr(unsafe.Pointer(f)),
	)
	return h
}

func (p *taskbarPane) ensureSurface(w, h int) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	if p.surfW == w && p.surfH == h && p.memDC != 0 && p.canvas != nil && p.ts != nil {
		return true
	}
	p.releaseSurface()

	dc, _, _ := procCreateCompatibleDC.Call(0)
	if dc == 0 {
		return false
	}
	bmp, cv := newDIBCanvas(w, h)
	if bmp == 0 || cv == nil {
		procDeleteDC.Call(dc)
		return false
	}
	oldBmp, _, _ := procSelectObject.Call(dc, bmp)
	ts := newTextSurface(dc, w, h)
	if ts == nil {
		procSelectObject.Call(dc, oldBmp)
		procDeleteObject.Call(bmp)
		procDeleteDC.Call(dc)
		return false
	}

	p.memDC = dc
	p.dibBmp = bmp
	p.oldBmp = oldBmp
	p.canvas = cv
	p.ts = ts
	p.surfW = w
	p.surfH = h
	return true
}

func (p *taskbarPane) releaseSurface() {
	if p.ts != nil {
		p.ts.close()
		p.ts = nil
	}
	if p.memDC != 0 {
		if p.oldBmp != 0 {
			procSelectObject.Call(p.memDC, p.oldBmp)
			p.oldBmp = 0
		}
		procDeleteDC.Call(p.memDC)
		p.memDC = 0
	}
	if p.dibBmp != 0 {
		procDeleteObject.Call(p.dibBmp)
		p.dibBmp = 0
	}
	p.canvas = nil
	p.surfW = 0
	p.surfH = 0
}

// computeRelativeRect 计算监控子窗口在父任务栏客户区中的目标位置与尺寸。
func (p *taskbarPane) computeRelativeRect() (x, y, w, h int32, ok bool) {
	var trayRect rect
	if ret, _, _ := procGetWindowRect.Call(p.display.Hwnd, uintptr(unsafe.Pointer(&trayRect))); ret == 0 {
		return 0, 0, 0, 0, false
	}
	trayW := trayRect.Right - trayRect.Left
	trayH := trayRect.Bottom - trayRect.Top
	if trayW <= 0 || trayH <= 0 {
		return 0, 0, 0, 0, false
	}

	// 检查 DPI 是否变化（如系统动态调缩放）
	curDPI := p.dpi
	if procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(p.display.Hwnd); d > 0 {
			curDPI = int(d)
		}
	}
	if curDPI != p.dpi {
		p.rebuildMetrics(curDPI)
	}

	w = p.paneW
	if w <= 0 {
		return 0, 0, 0, 0, false
	}
	h = trayH
	minH := p.lineH*2 + scaleDIP(2, p.dpi)
	if h < minH {
		h = minH
	}
	p.paneH = h

	gap := scaleDIP(6, p.dpi)
	if p.display.IsPrimary {
		// 主任务栏：紧贴通知区域 TrayNotifyWnd 左侧
		notifyName, _ := syscall.UTF16PtrFromString("TrayNotifyWnd")
		hNotify, _, _ := procFindWindowExW.Call(p.display.Hwnd, 0, uintptr(unsafe.Pointer(notifyName)), 0)
		if hNotify != 0 {
			var nrc rect
			if ret, _, _ := procGetWindowRect.Call(hNotify, uintptr(unsafe.Pointer(&nrc))); ret != 0 && nrc.Left > trayRect.Left {
				notifyLeft := nrc.Left - trayRect.Left
				x = notifyLeft - w - gap
			}
		}
		if x <= 0 {
			x = trayW - scaleDIP(210, p.dpi) - w
		}
	} else {
		// 副任务栏：优先尝试查找独立时钟子窗口，找不到（Win11 XAML 副屏时钟）则预留右侧时钟安全区
		var clockLeft int32
		for _, cls := range []string{"ClockButton", "TrayClockWClass"} {
			clsPtr, _ := syscall.UTF16PtrFromString(cls)
			hClk, _, _ := procFindWindowExW.Call(p.display.Hwnd, 0, uintptr(unsafe.Pointer(clsPtr)), 0)
			if hClk != 0 {
				var crc rect
				if ret, _, _ := procGetWindowRect.Call(hClk, uintptr(unsafe.Pointer(&crc))); ret != 0 && crc.Right-crc.Left > 20 && crc.Left > trayRect.Left {
					clockLeft = crc.Left - trayRect.Left
					break
				}
			}
		}
		if clockLeft > w+gap {
			x = clockLeft - w - gap
		} else {
			// Win11 副屏默认右侧日期/时间区域宽度约 92 DIP + 右边距 8 DIP
			x = trayW - scaleDIP(100, p.dpi) - w
		}
	}

	minX := scaleDIP(4, p.dpi)
	if x < minX {
		x = minX
	}
	if x+w > trayW-minX {
		x = trayW - minX - w
		if x < 0 {
			x = 0
		}
	}
	y = (trayH - h) / 2
	if y < 0 {
		y = 0
	}
	return x, y, w, h, true
}

func (p *taskbarPane) updateLayoutAndPosition(ensureTop bool) {
	x, y, w, h, ok := p.computeRelativeRect()
	if !ok {
		return
	}
	changed := x != p.lastX || y != p.lastY || w != p.lastW || h != p.lastH
	if !changed && !ensureTop {
		return
	}
	flags := uintptr(swpNoActivate | swpShowWindow)
	if !changed {
		flags |= swpNoMove | swpNoSize
	}
	// HWND_TOP = 0：保持在任务栏内部 XAML 宿主层之上
	procSetWindowPos.Call(p.hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), flags)
	p.lastX, p.lastY, p.lastW, p.lastH = x, y, w, h
}

// applySnapshot 按当前防抖后的实际显示项目动态调整窗格宽度与可见性并重绘。
func (p *taskbarPane) applySnapshot(snap sysmon.Snapshot, items []sysmon.ItemKind, textCol rgba, ensureTop bool) {
	if p == nil || p.hwnd == 0 {
		return
	}
	if len(items) == 0 {
		if !p.hiddenByAuto {
			procShowWindow.Call(p.hwnd, swHide)
			p.hiddenByAuto = true
		}
		return
	}
	wasHidden := p.hiddenByAuto
	p.paneW = p.computeWidthForItems(items)
	p.hiddenByAuto = false
	p.updateLayoutAndPosition(ensureTop || wasHidden)
	p.renderItems(snap, textCol, items)
}

func (p *taskbarPane) render(snap sysmon.Snapshot, textCol rgba) {
	p.renderItems(snap, textCol, p.cfg.VisibleItemsForSnapshot(snap))
}

func (p *taskbarPane) renderItems(snap sysmon.Snapshot, textCol rgba, items []sysmon.ItemKind) {
	if p == nil || p.hwnd == 0 {
		return
	}
	if len(items) == 0 {
		return
	}
	w := int(p.lastW)
	h := int(p.lastH)
	if w <= 0 || h <= 0 {
		w = int(p.paneW)
		h = int(p.paneH)
	}
	if !p.ensureSurface(w, h) {
		return
	}

	// 使用 Alpha=1 的极微透明背景，肉眼完全不可见，但确保矩形内任意位置都能稳定命中双击事件。
	p.canvas.clear(rgba{0, 0, 0, 1})

	rowH := p.lineH
	if int(rowH*2) > h {
		rowH = int32(h / 2)
	}
	topPad := (int32(h) - rowH*2) / 2
	if topPad < 0 {
		topPad = 0
	}
	row0Top := topPad
	row0Bot := row0Top + rowH
	row1Top := row0Bot
	row1Bot := row1Top + rowH

	upStr := sysmon.FormatSpeed(snap.UpBytesPerSec)
	downStr := sysmon.FormatSpeed(snap.DownBytesPerSec)
	cpuStr := sysmon.FormatPercent(snap.CPUPercent)
	memStr := sysmon.FormatPercent(snap.MemPercent)
	powerStr := sysmon.FormatBatteryPower(snap.BatteryRateMW, snap.HasBatteryRate && !snap.BatteryRateRelative)
	remainLabel, remainStr := batteryTimeDisplay(snap)

	x := p.padX
	for i, kind := range items {
		if i > 0 {
			x += p.colGap
		}
		var nameW, valW int32
		var topName, bottomName, topVal, bottomVal string
		topValCol, bottomValCol := textCol, textCol
		switch kind {
		case sysmon.ItemPerf:
			nameW, valW = p.perfNameW, p.perfValW
			topName, topVal = "CPU", cpuStr
			bottomName, bottomVal = "内存", memStr
			topValCol = metricPercentTextColor(snap.CPUPercent, textCol)
			bottomValCol = metricPercentTextColor(snap.MemPercent, textCol)
		case sysmon.ItemBattery:
			nameW, valW = p.batteryNameW, p.batteryValW
			topName, topVal = "功率", powerStr
			bottomName, bottomVal = remainLabel, remainStr
			topValCol = batteryPowerTextColor(snap.BatteryRateMW, snap.HasBatteryRate && !snap.BatteryRateRelative, textCol)
			bottomValCol = batteryRemainingTextColor(snap.BatteryTimeMode, snap.BatteryTimeMinutes, textCol)

		default:
			nameW, valW = p.netNameW, p.netValW
			topName, topVal = "↑", upStr
			bottomName, bottomVal = "↓", downStr
		}
		nameX := x
		colonX := nameX + nameW + p.spaceW
		valX := colonX + p.colonW + p.spaceW
		drawTaskbarText(p.ts, p.canvas, p.font, rect{nameX, row0Top, nameX + nameW, row0Bot}, topName, textCol, dtLeft)
		drawTaskbarText(p.ts, p.canvas, p.font, rect{colonX, row0Top, colonX + p.colonW, row0Bot}, ":", textCol, dtCenter)
		drawTaskbarText(p.ts, p.canvas, p.font, rect{valX, row0Top, valX + valW, row0Bot}, topVal, topValCol, dtRight)
		drawTaskbarText(p.ts, p.canvas, p.font, rect{nameX, row1Top, nameX + nameW, row1Bot}, bottomName, textCol, dtLeft)
		drawTaskbarText(p.ts, p.canvas, p.font, rect{colonX, row1Top, colonX + p.colonW, row1Bot}, ":", textCol, dtCenter)
		drawTaskbarText(p.ts, p.canvas, p.font, rect{valX, row1Top, valX + valW, row1Bot}, bottomVal, bottomValCol, dtRight)
		x = valX + valW
	}

	sz := size2D{CX: int32(w), CY: int32(h)}
	ptSrc := point{X: 0, Y: 0}
	bf := blendFunction{
		BlendOp:             acSrcOver,
		BlendFlags:          0,
		SourceConstantAlpha: 255,
		AlphaFormat:         acSrcAlpha,
	}
	// pptDst 传 nil：保留 SetWindowPos 设置的父窗口相对位置，仅更新分层像素与尺寸。
	procUpdateLayeredWindow.Call(
		p.hwnd,
		0,
		0,
		uintptr(unsafe.Pointer(&sz)),
		p.memDC,
		uintptr(unsafe.Pointer(&ptSrc)),
		0,
		uintptr(unsafe.Pointer(&bf)),
		ulwAlpha,
	)
}

func taskbarPaneWndProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmLButtonDblClk:
		go launchTaskManager()
		return 0
	case wmRButtonDown, wmContextMenu:
		// 拦截右键默认行为，避免弹出 Windows 任务栏右键菜单
		return 0
	case wmRButtonUp:
		taskbarPaneMu.RLock()
		p := taskbarPanes[hwnd]
		taskbarPaneMu.RUnlock()
		if p != nil && p.ownerHWND != 0 {
			procPostMessageW.Call(p.ownerHWND, wmTaskbarOpenConfig, 0, 0)
		}
		return 0
	case wmDpiChanged:
		taskbarPaneMu.RLock()
		p := taskbarPanes[hwnd]
		taskbarPaneMu.RUnlock()
		if p != nil {
			newDPI := int(wParam & 0xFFFF)
			if newDPI > 0 {
				p.rebuildMetrics(newDPI)
				p.updateLayoutAndPosition(true)
			}
		}
		return 0
	case wmEraseBkgnd:
		return 1
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, msg, wParam, lParam)
	return ret
}

func launchTaskManager() {
	if procShellExecuteW.Find() != nil {
		return
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	file, _ := syscall.UTF16PtrFromString(`C:\Windows\System32\Taskmgr.exe`)
	procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0,
		0,
		swShowNormal,
	)
}

func maxInt32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

// drawTaskbarText 专用于透明分层任务栏窗口：在离屏 ClearType 转灰度覆盖率的基础上
// 应用与 Win11 DirectWrite 接近的对比度增益，使亮/暗色文字与右侧系统时钟粗细与亮度一致。
func drawTaskbarText(ts *textSurface, cv *dibCanvas, font uintptr, r rect, text string, col rgba, flags uint32) {
	if ts == nil || cv == nil || text == "" || col.A == 0 {
		return
	}
	x0 := int(r.Left) - 2
	y0 := int(r.Top) - 2
	x1 := int(r.Right) + 2
	y1 := int(r.Bottom) + 2
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > ts.w {
		x1 = ts.w
	}
	if y1 > ts.h {
		y1 = ts.h
	}
	if x0 >= x1 || y0 >= y1 {
		return
	}

	for y := y0; y < y1; y++ {
		row := y * ts.w
		for x := x0; x < x1; x++ {
			ts.pixels[row+x] = 0
		}
	}

	oldFont, _, _ := procSelectObject.Call(ts.dc, font)
	p, _ := syscall.UTF16PtrFromString(text)
	rc := r
	procDrawTextW.Call(ts.dc, uintptr(unsafe.Pointer(p)), ^uintptr(0), uintptr(unsafe.Pointer(&rc)), uintptr(flags|dtSingleLine|dtVCenter|dtEndEllipsis|dtNoPrefix))
	procSelectObject.Call(ts.dc, oldFont)
	procGdiFlush.Call()

	// 浅色文字仅做极轻微伽马校正（0.94），避免边缘加胖偏粗；深色文字（浅色任务栏）用 0.88 保持清晰锐利。
	gamma := 0.94
	if relativeLuminance(col) < 0.45 {
		gamma = 0.88
	}
	for y := y0; y < y1; y++ {
		row := y * ts.w
		for x := x0; x < x1; x++ {
			px := ts.pixels[row+x] & 0x00FFFFFF
			if px == 0 {
				continue
			}
			r8 := (px >> 16) & 0xFF
			g8 := (px >> 8) & 0xFF
			b8 := px & 0xFF
			cov := float64(r8+g8+b8) / (3.0 * 255.0)
			if cov < 0.99 {
				cov = math.Pow(cov, gamma)
			}
			cv.blendPixel(x, y, col, cov)
		}
	}
}
