//go:build windows

package sysmon

import (
	"fmt"

	"thinkbook-tools/internal/winreg"
)

const taskbarMonitorRegPath = `Software\ThinkBookTools\TaskbarMonitor`

// DisplayMode 控制任务栏监控显示在哪一块显示器上。
type DisplayMode uint32

const (
	// DisplayPrimary 仅在主显示器任务栏显示。
	DisplayPrimary DisplayMode = 0
	// DisplaySecondary 在指定的副显示器任务栏显示（若副屏未连接则临时回退主显示器）。
	DisplaySecondary DisplayMode = 1
	// DisplayAll 在所有已连接显示器的任务栏上同时显示。
	DisplayAll DisplayMode = 2
)

func (m DisplayMode) Label() string {
	switch m {
	case DisplayPrimary:
		return "仅主屏"
	case DisplaySecondary:
		return "指定副屏"
	case DisplayAll:
		return "全部屏幕"
	default:
		return "仅主屏"
	}
}

func sanitizeDisplayMode(v uint32) DisplayMode {
	switch DisplayMode(v) {
	case DisplayPrimary, DisplaySecondary, DisplayAll:
		return DisplayMode(v)
	default:
		return DisplayPrimary
	}
}

// ItemKind 表示任务栏监控中可单独开关和排序的显示项目。
type ItemKind uint32

const (
	// ItemNetSpeed 实时网速（↑ / ↓ 两行）。
	ItemNetSpeed ItemKind = 0
	// ItemPerf 性能（CPU / 内存 两行）。
	ItemPerf ItemKind = 1
	// ItemBattery 电量信息（功率 / 剩余 两行）。
	ItemBattery ItemKind = 2

	itemKindCount = 3
)

func (k ItemKind) Label() string {
	switch k {
	case ItemPerf:
		return "性能"
	case ItemBattery:
		return "电量"
	default:
		return "网速"
	}
}

// ItemDesc 返回显示项目在配置页中的简短说明。
func (k ItemKind) ItemDesc() string {
	switch k {
	case ItemPerf:
		return "CPU · 内存"
	case ItemBattery:
		return "功率 · 剩余"
	default:
		return "↑↓ 实时网速"
	}
}

func sanitizeItemKind(v uint32) (ItemKind, bool) {
	switch ItemKind(v) {
	case ItemNetSpeed, ItemPerf, ItemBattery:
		return ItemKind(v), true
	default:
		return ItemNetSpeed, false
	}
}

func defaultItemOrder() [itemKindCount]ItemKind {
	return [itemKindCount]ItemKind{ItemNetSpeed, ItemPerf, ItemBattery}
}

const itemOrderVersionMark = 0x80000000

func encodeItemOrder(order [itemKindCount]ItemKind) uint32 {
	return itemOrderVersionMark | uint32(order[0]) | uint32(order[1])<<8 | uint32(order[2])<<16
}

// decodeItemOrder 兼容旧版仅保存两项顺序的编码（无版本标记）：前两项沿用，补上电量项。
func decodeItemOrder(v uint32) ([itemKindCount]ItemKind, bool) {
	if v&itemOrderVersionMark == 0 {
		first, ok1 := sanitizeItemKind(v & 0xFF)
		second, ok2 := sanitizeItemKind((v >> 8) & 0xFF)
		if ok1 && ok2 && first != second && first != ItemBattery && second != ItemBattery {
			return [itemKindCount]ItemKind{first, second, ItemBattery}, true
		}
		return defaultItemOrder(), false
	}
	v &^= itemOrderVersionMark
	var out [itemKindCount]ItemKind
	var seen uint32
	for i := 0; i < itemKindCount; i++ {
		kind, ok := sanitizeItemKind((v >> (8 * i)) & 0xFF)
		if !ok || seen&(1<<uint(kind)) != 0 {
			return defaultItemOrder(), false
		}
		seen |= 1 << uint(kind)
		out[i] = kind
	}
	return out, true
}

func normalizeItemOrder(order [itemKindCount]ItemKind) [itemKindCount]ItemKind {
	raw := encodeItemOrder(order)
	decoded, ok := decodeItemOrder(raw)
	if !ok {
		return defaultItemOrder()
	}
	return decoded
}

// Config 保存任务栏监控的持久化设置。
type Config struct {
	Enabled         bool
	DisplayMode     DisplayMode
	SecondaryIndex  int // 0-based 副显示器序号，仅 DisplayMode == DisplaySecondary 时生效
	ShowNet         bool
	ShowPerf        bool
	ShowBattery     bool
	BatteryAutoHide bool                    // 开启后仅当电池功率不为 0 时在任务栏显示电量信息
	Order           [itemKindCount]ItemKind // 显示顺序：索引 0 对应任务栏最左列，依次向右
}

// DefaultConfig 返回默认配置：默认关闭，开启后默认显示在主显示器，网速、性能在左中，电量信息默认关闭。
func DefaultConfig() Config {
	return Config{
		Enabled:         false,
		DisplayMode:     DisplayPrimary,
		SecondaryIndex:  0,
		ShowNet:         true,
		ShowPerf:        true,
		ShowBattery:     false,
		BatteryAutoHide: false,
		Order:           defaultItemOrder(),
	}
}

// Normalize 规范化配置字段，防止异常值导致越界。
func (c Config) Normalize() Config {
	c.DisplayMode = sanitizeDisplayMode(uint32(c.DisplayMode))
	if c.SecondaryIndex < 0 {
		c.SecondaryIndex = 0
	}
	c.Order = normalizeItemOrder(c.Order)
	return c
}

// VisibleItems 返回当前开启的显示项目，按任务栏从左到右的展示顺序排列。
func (c Config) VisibleItems() []ItemKind {
	c = c.Normalize()
	out := make([]ItemKind, 0, itemKindCount)
	for _, kind := range c.Order {
		if c.ItemEnabled(kind) {
			out = append(out, kind)
		}
	}
	return out
}

// BatteryRateActive 判断采样快照中的电池功率是否达到有效充放电门槛（>= 0.5W），
// 过滤满电浮充与静置时的微小漂移。
func BatteryRateActive(snap Snapshot) bool {
	if !snap.HasBatteryRate {
		return false
	}
	return float64(snap.BatteryRateMW) >= batteryMinValidRateMW || float64(snap.BatteryRateMW) <= -batteryMinValidRateMW
}

// VisibleItemsForBatteryActive 根据外部已防抖的电池活跃状态返回当前实际应展示的项目列表。
func (c Config) VisibleItemsForBatteryActive(batteryActive bool) []ItemKind {
	items := c.VisibleItems()
	if !c.BatteryAutoHide || batteryActive {
		return items
	}
	out := make([]ItemKind, 0, len(items))
	for _, kind := range items {
		if kind == ItemBattery {
			continue
		}
		out = append(out, kind)
	}
	return out
}

// VisibleItemsForSnapshot 按实时采样快照返回当前实际应展示的项目列表。
// 当开启 BatteryAutoHide 时，仅在电池功率读数有效且达到有效充放电门槛（>= 0.5W）时保留电量项。
func (c Config) VisibleItemsForSnapshot(snap Snapshot) []ItemKind {
	return c.VisibleItemsForBatteryActive(BatteryRateActive(snap))
}

// ItemEnabled 返回指定显示项目是否开启。
func (c Config) ItemEnabled(kind ItemKind) bool {
	switch kind {
	case ItemPerf:
		return c.ShowPerf
	case ItemBattery:
		return c.ShowBattery
	default:
		return c.ShowNet
	}
}

// MoveItemTo 将指定项目移动到目标显示位置（0 最左，依次向右），其余项目保持相对顺序顺延。
func (c Config) MoveItemTo(kind ItemKind, target int) Config {
	if target < 0 {
		target = 0
	}
	if target > itemKindCount-1 {
		target = itemKindCount - 1
	}
	c.Order = normalizeItemOrder(c.Order)
	cur := c.Order[:]
	from := -1
	for i, k := range cur {
		if k == kind {
			from = i
			break
		}
	}
	if from < 0 || from == target {
		return c
	}
	rest := make([]ItemKind, 0, itemKindCount-1)
	for _, k := range cur {
		if k != kind {
			rest = append(rest, k)
		}
	}
	out := make([]ItemKind, 0, itemKindCount)
	out = append(out, rest[:target]...)
	out = append(out, kind)
	out = append(out, rest[target:]...)
	copy(c.Order[:], out)
	return c
}

// SummaryText 返回用于主面板状态提示的简短描述。
func (c Config) SummaryText() string {
	if !c.Enabled {
		return "已关闭"
	}
	switch c.DisplayMode {
	case DisplaySecondary:
		return fmt.Sprintf("副屏 %d", c.SecondaryIndex+1)
	case DisplayAll:
		return "全部屏幕"
	default:
		return "主屏"
	}
}

// LoadConfig 从 HKCU\Software\ThinkBookTools\TaskbarMonitor 读取配置。
func LoadConfig() Config {
	cfg := DefaultConfig()
	key, err := winreg.Open(winreg.CurrentUser, taskbarMonitorRegPath, false)
	if err != nil {
		return cfg
	}
	defer key.Close()

	if v, ok := key.GetDWORD("Enabled"); ok {
		cfg.Enabled = v != 0
	}
	if v, ok := key.GetDWORD("DisplayMode"); ok {
		cfg.DisplayMode = sanitizeDisplayMode(v)
	}
	if v, ok := key.GetDWORD("SecondaryIndex"); ok {
		cfg.SecondaryIndex = int(v)
	}
	if v, ok := key.GetDWORD("ShowNet"); ok {
		cfg.ShowNet = v != 0
	}
	if v, ok := key.GetDWORD("ShowPerf"); ok {
		cfg.ShowPerf = v != 0
	}
	if v, ok := key.GetDWORD("ShowBattery"); ok {
		cfg.ShowBattery = v != 0
	}
	if v, ok := key.GetDWORD("BatteryAutoHide"); ok {
		cfg.BatteryAutoHide = v != 0
	}
	if v, ok := key.GetDWORD("ItemOrder"); ok {
		if order, valid := decodeItemOrder(v); valid {
			cfg.Order = order
		}
	}
	return cfg.Normalize()
}

// SaveConfig 将配置写入 HKCU\Software\ThinkBookTools\TaskbarMonitor。
func SaveConfig(cfg Config) error {
	cfg = cfg.Normalize()
	key, err := winreg.Create(winreg.CurrentUser, taskbarMonitorRegPath, true)
	if err != nil {
		return fmt.Errorf("创建任务栏监控配置注册表项失败: %w", err)
	}
	defer key.Close()

	var en uint32
	if cfg.Enabled {
		en = 1
	}
	if err := key.SetDWORD("Enabled", en); err != nil {
		return err
	}
	if err := key.SetDWORD("DisplayMode", uint32(cfg.DisplayMode)); err != nil {
		return err
	}
	if err := key.SetDWORD("SecondaryIndex", uint32(cfg.SecondaryIndex)); err != nil {
		return err
	}
	var showNet, showPerf, showBattery, batteryAutoHide uint32
	if cfg.ShowNet {
		showNet = 1
	}
	if cfg.ShowPerf {
		showPerf = 1
	}
	if cfg.ShowBattery {
		showBattery = 1
	}
	if cfg.BatteryAutoHide {
		batteryAutoHide = 1
	}
	if err := key.SetDWORD("ShowNet", showNet); err != nil {
		return err
	}
	if err := key.SetDWORD("ShowPerf", showPerf); err != nil {
		return err
	}
	if err := key.SetDWORD("ShowBattery", showBattery); err != nil {
		return err
	}
	if err := key.SetDWORD("BatteryAutoHide", batteryAutoHide); err != nil {
		return err
	}
	return key.SetDWORD("ItemOrder", encodeItemOrder(cfg.Order))
}
