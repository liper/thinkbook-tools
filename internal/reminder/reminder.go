// Package reminder 管理定时提醒的数据模型、重复规则与本地持久化。
//
// 本包不依赖任何 UI 或 Win32 调用，便于单独测试。
package reminder

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// MaxTextRunes 是提醒文字的长度上限（按字符计，汉字与 emoji 均为 1）。
const MaxTextRunes = 20

// FireGraceWindow 是提醒的补发窗口：到点后这段时间内仍会触发，
// 超过即视为错过（应用未运行或系统睡眠），不再补发。
const FireGraceWindow = 2 * time.Minute

// RepeatMode 表示重复方式。
type RepeatMode string

const (
	// RepeatNone 只提醒一次，触发后从列表移除。
	RepeatNone RepeatMode = "none"
	// RepeatDaily 每天同一时间提醒。
	RepeatDaily RepeatMode = "daily"
	// RepeatCustom 在勾选的星期几提醒。
	RepeatCustom RepeatMode = "custom"
)

// Weekday 取值：1 = 周一 … 7 = 周日。
const (
	Monday    = 1
	Tuesday   = 2
	Wednesday = 3
	Thursday  = 4
	Friday    = 5
	Saturday  = 6
	Sunday    = 7
)

// AllWeekdays 是「每天」对应的完整星期集合。
var AllWeekdays = []int{Monday, Tuesday, Wednesday, Thursday, Friday, Saturday, Sunday}

var idSeq atomic.Uint64

var weekdayNames = [...]string{"一", "二", "三", "四", "五", "六", "日"}

// Reminder 是一条定时提醒。
type Reminder struct {
	ID        string     `json:"id"`
	Time      string     `json:"time"` // "HH:MM"
	Text      string     `json:"text"`
	Repeat    RepeatMode `json:"repeat"`
	Weekdays  []int      `json:"weekdays,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
}

// NewID 生成本地唯一的 16 位十六进制提醒 ID（纳秒时间戳混合原子序号，无需引入 crypto/rand）。
func NewID() string {
	v := uint64(time.Now().UnixNano()) ^ (idSeq.Add(1) * 0x9e3779b97f4a7c15)
	return fmt.Sprintf("%016x", v)
}

// ParseTime 解析 "HH:MM"（小时允许 1~2 位，分钟必须 2 位）。
func ParseTime(s string) (hour, minute int, err error) {
	trimmed := strings.TrimSpace(s)
	colon := strings.IndexByte(trimmed, ':')
	if colon < 1 || colon > 2 || len(trimmed)-colon-1 != 2 {
		return 0, 0, fmt.Errorf("时间格式应为 HH:MM，收到 %q", s)
	}
	hStr := trimmed[:colon]
	mStr := trimmed[colon+1:]
	if !isAllASCIIDigits(hStr) || !isAllASCIIDigits(mStr) {
		return 0, 0, fmt.Errorf("时间格式应为 HH:MM，收到 %q", s)
	}
	hour = atoi(hStr)
	minute = atoi(mStr)
	if hour > 23 || minute > 59 {
		return 0, 0, fmt.Errorf("时间超出范围: %q", s)
	}
	return hour, minute, nil
}

func isAllASCIIDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

// NormalizeWeekdays 按重复方式归一化星期集合：
// 不重复 → 清空，每天 → 周一到周日全选，自定义 → 去重排序后的合法集合。
func NormalizeWeekdays(mode RepeatMode, days []int) []int {
	switch mode {
	case RepeatNone:
		return nil
	case RepeatDaily:
		out := make([]int, len(AllWeekdays))
		copy(out, AllWeekdays)
		return out
	case RepeatCustom:
		seen := map[int]bool{}
		var out []int
		for _, d := range days {
			if d >= Monday && d <= Sunday && !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
		sort.Ints(out)
		return out
	default:
		return nil
	}
}

// Validate 校验提醒内容是否合法。
func (r Reminder) Validate() error {
	if _, _, err := ParseTime(r.Time); err != nil {
		return err
	}
	text := strings.TrimSpace(r.Text)
	if text == "" {
		return errors.New("提醒内容不能为空")
	}
	if utf8.RuneCountInString(text) > MaxTextRunes {
		return fmt.Errorf("提醒内容不能超过 %d 个字符", MaxTextRunes)
	}
	switch r.Repeat {
	case RepeatNone, RepeatDaily, RepeatCustom:
	default:
		return fmt.Errorf("未知的重复方式: %q", r.Repeat)
	}
	if r.Repeat == RepeatCustom && len(r.Weekdays) == 0 {
		return errors.New("自定义重复至少需要勾选一天")
	}
	return nil
}

// Normalized 返回字段已归一化的副本（文字去首尾空格、星期按重复方式规整）。
func (r Reminder) Normalized() Reminder {
	r.Time = strings.TrimSpace(r.Time)
	r.Text = strings.TrimSpace(r.Text)
	r.Weekdays = NormalizeWeekdays(r.Repeat, r.Weekdays)
	return r
}

func (r Reminder) allows(weekday time.Weekday) bool {
	d := int(weekday)
	if d == 0 {
		d = Sunday
	}
	switch r.Repeat {
	case RepeatNone, RepeatDaily:
		return true
	case RepeatCustom:
		for _, w := range r.Weekdays {
			if w == d {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (r Reminder) dueOn(day time.Time) time.Time {
	hour, minute, _ := ParseTime(r.Time)
	return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, day.Location())
}

// Occurrence 返回在 now 时刻「应当触发的那一次」的时间点。
// 不重复的提醒只会安排在创建时刻之后，因此今天已过的时间点会顺延到次日。
func (r Reminder) Occurrence(now time.Time) (time.Time, bool) {
	due := r.dueOn(now)
	if !r.allows(due.Weekday()) {
		return time.Time{}, false
	}
	if r.Repeat == RepeatNone && !r.CreatedAt.IsZero() && due.Before(r.CreatedAt) {
		due = due.AddDate(0, 0, 1)
	}
	return due, true
}

// ShouldFire 判断 now 是否处在该提醒的触发窗口内。
func (r Reminder) ShouldFire(now time.Time) bool {
	due, ok := r.Occurrence(now)
	if !ok {
		return false
	}
	if now.Before(due) {
		return false
	}
	return now.Sub(due) < FireGraceWindow
}

// Expired 判断「不重复」的提醒是否已经错过（不再有未来触发点）。
func (r Reminder) Expired(now time.Time) bool {
	if r.Repeat != RepeatNone {
		return false
	}
	due, ok := r.Occurrence(now)
	if !ok {
		return true
	}
	return !now.Before(due.Add(FireGraceWindow))
}

// NextAfter 返回严格晚于 now 的下一次触发时间，用于调度器休眠与界面展示。
func (r Reminder) NextAfter(now time.Time) (time.Time, bool) {
	for i := 0; i <= 7; i++ {
		day := now.AddDate(0, 0, i)
		due := r.dueOn(day)
		if !r.allows(due.Weekday()) {
			continue
		}
		if r.Repeat == RepeatNone && !r.CreatedAt.IsZero() && due.Before(r.CreatedAt) {
			continue
		}
		if due.After(now) {
			return due, true
		}
	}
	return time.Time{}, false
}

// Summary 返回重复方式的简短描述。
func (r Reminder) Summary() string {
	switch r.Repeat {
	case RepeatNone:
		return "不重复"
	case RepeatDaily:
		return "每天"
	case RepeatCustom:
		var parts []string
		for _, d := range NormalizeWeekdays(RepeatCustom, r.Weekdays) {
			parts = append(parts, "周"+weekdayNames[d-1])
		}
		if len(parts) == 7 {
			return "每天"
		}
		return strings.Join(parts, "、")
	default:
		return "未知"
	}
}

// Store 负责提醒列表的 JSON 持久化。
type Store struct {
	Path string
}

// DefaultStore 返回默认存储位置（%APPDATA%\ThinkBookTools\reminders.json）。
func DefaultStore() (Store, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return Store{}, fmt.Errorf("获取用户配置目录失败: %w", err)
	}
	return Store{Path: filepath.Join(dir, "ThinkBookTools", "reminders.json")}, nil
}

// Load 读取提醒列表；文件不存在视为空列表。
// 文件损坏时会把原文件改名保留，避免后续保存覆盖用户数据。
func (s Store) Load() ([]Reminder, error) {
	data, err := os.ReadFile(s.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("读取提醒列表失败: %w", err)
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil
	}
	var list []Reminder
	if err := json.Unmarshal(data, &list); err != nil {
		backup := fmt.Sprintf("%s.corrupt-%s", s.Path, time.Now().Format("20060102-150405"))
		_ = os.Rename(s.Path, backup)
		return nil, fmt.Errorf("提醒列表已损坏，原文件已保留为 %s: %w", filepath.Base(backup), err)
	}
	var valid []Reminder
	for _, r := range list {
		if r.Validate() == nil {
			valid = append(valid, r.Normalized())
		}
	}
	return valid, nil
}

// Save 以「临时文件 + 改名」的方式原子写入提醒列表。
func (s Store) Save(list []Reminder) error {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return fmt.Errorf("创建配置目录失败: %w", err)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化提醒列表失败: %w", err)
	}
	tmp := s.Path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("写入提醒列表失败: %w", err)
	}
	if err := os.Rename(tmp, s.Path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("替换提醒列表失败: %w", err)
	}
	return nil
}
