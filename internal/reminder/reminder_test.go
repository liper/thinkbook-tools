package reminder

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var loc = time.FixedZone("CST", 8*3600)

func at(y int, m time.Month, d, h, min int) time.Time {
	return time.Date(y, m, d, h, min, 0, 0, loc)
}

func TestParseTime(t *testing.T) {
	ok := map[string][2]int{
		"09:05":   {9, 5},
		"9:05":    {9, 5},
		"00:00":   {0, 0},
		"23:59":   {23, 59},
		" 08:30 ": {8, 30},
	}
	for in, want := range ok {
		h, m, err := ParseTime(in)
		if err != nil {
			t.Fatalf("ParseTime(%q) 意外报错: %v", in, err)
		}
		if h != want[0] || m != want[1] {
			t.Fatalf("ParseTime(%q) = %d:%d, want %d:%d", in, h, m, want[0], want[1])
		}
	}
	for _, in := range []string{"24:00", "09:60", "0905", "09:5", "", "ab:cd"} {
		if _, _, err := ParseTime(in); err == nil {
			t.Fatalf("ParseTime(%q) 应当报错", in)
		}
	}
}

func TestValidateTextLimit(t *testing.T) {
	base := Reminder{Time: "09:00", Repeat: RepeatDaily}

	exact := base
	exact.Text = strings.Repeat("汉", MaxTextRunes)
	if err := exact.Validate(); err != nil {
		t.Fatalf("%d 个汉字应当合法: %v", MaxTextRunes, err)
	}

	tooLong := base
	tooLong.Text = strings.Repeat("汉", MaxTextRunes+1)
	if err := tooLong.Validate(); err == nil {
		t.Fatalf("%d 个汉字应当超限", MaxTextRunes+1)
	}

	emoji := base
	emoji.Text = strings.Repeat("🔔", MaxTextRunes)
	if err := emoji.Validate(); err != nil {
		t.Fatalf("emoji 按字符计数，%d 个应当合法: %v", MaxTextRunes, err)
	}

	empty := base
	empty.Text = "   "
	if err := empty.Validate(); err == nil {
		t.Fatal("空白内容应当报错")
	}
}

func TestValidateRepeat(t *testing.T) {
	r := Reminder{Time: "09:00", Text: "喝水", Repeat: RepeatCustom}
	if err := r.Validate(); err == nil {
		t.Fatal("自定义未勾选任何星期应当报错")
	}
	r.Weekdays = []int{Monday}
	if err := r.Validate(); err != nil {
		t.Fatalf("自定义勾选一天应当合法: %v", err)
	}
	r.Repeat = "weekly"
	if err := r.Validate(); err == nil {
		t.Fatal("未知重复方式应当报错")
	}
}

func TestNormalizeWeekdays(t *testing.T) {
	if got := NormalizeWeekdays(RepeatNone, []int{Monday, Friday}); got != nil {
		t.Fatalf("不重复应当清空星期, got %v", got)
	}
	daily := NormalizeWeekdays(RepeatDaily, nil)
	if len(daily) != 7 || daily[0] != Monday || daily[6] != Sunday {
		t.Fatalf("每天应当全选七天, got %v", daily)
	}
	custom := NormalizeWeekdays(RepeatCustom, []int{Friday, Monday, Monday, 9, 0})
	if len(custom) != 2 || custom[0] != Monday || custom[1] != Friday {
		t.Fatalf("自定义应当去重排序并剔除非法值, got %v", custom)
	}
}

func TestShouldFireWindow(t *testing.T) {
	r := Reminder{Time: "09:00", Text: "喝水", Repeat: RepeatDaily}

	if !r.ShouldFire(at(2026, 12, 11, 9, 0)) {
		t.Fatal("到点应当触发")
	}
	if !r.ShouldFire(at(2026, 12, 11, 9, 1)) {
		t.Fatal("补发窗口内应当触发")
	}
	if r.ShouldFire(at(2026, 12, 11, 8, 59)) {
		t.Fatal("未到点不应触发")
	}
	if r.ShouldFire(at(2026, 12, 11, 9, 3)) {
		t.Fatal("超过补发窗口不应触发（错过不补发）")
	}
}

func TestCustomWeekdays(t *testing.T) {
	// 2026-12-11 是周五
	r := Reminder{
		Time:     "09:00",
		Text:     "喝水",
		Repeat:   RepeatCustom,
		Weekdays: []int{Monday, Wednesday},
	}
	if r.ShouldFire(at(2026, 12, 11, 9, 0)) {
		t.Fatal("周五不在勾选范围，不应触发")
	}
	if !r.ShouldFire(at(2026, 12, 14, 9, 0)) {
		t.Fatal("周一应当触发")
	}
	if !r.ShouldFire(at(2026, 12, 16, 9, 0)) {
		t.Fatal("周三应当触发")
	}
}

func TestOneShotRollsPastCreationTime(t *testing.T) {
	r := Reminder{
		Time:      "09:00",
		Text:      "开会",
		Repeat:    RepeatNone,
		CreatedAt: at(2026, 12, 11, 10, 0),
	}
	if r.ShouldFire(at(2026, 12, 11, 10, 30)) {
		t.Fatal("创建时刻已过当天触发点，当天不应触发")
	}
	if !r.ShouldFire(at(2026, 12, 12, 9, 0)) {
		t.Fatal("应当顺延到次日触发")
	}
	if r.Expired(at(2026, 12, 11, 10, 30)) {
		t.Fatal("尚未触发的不应判定为过期")
	}
	if !r.Expired(at(2026, 12, 12, 9, 5)) {
		t.Fatal("错过补发窗口后应当判定为过期")
	}
}

func TestExpiredOnlyForOneShot(t *testing.T) {
	daily := Reminder{Time: "09:00", Text: "喝水", Repeat: RepeatDaily}
	if daily.Expired(at(2026, 12, 12, 9, 5)) {
		t.Fatal("重复提醒不应过期")
	}
}

func TestNextAfter(t *testing.T) {
	daily := Reminder{Time: "09:00", Text: "喝水", Repeat: RepeatDaily}
	next, ok := daily.NextAfter(at(2026, 12, 11, 10, 0))
	if !ok || !next.Equal(at(2026, 12, 12, 9, 0)) {
		t.Fatalf("每天的下一次应为次日 09:00, got %v ok=%v", next, ok)
	}

	custom := Reminder{Time: "09:00", Text: "喝水", Repeat: RepeatCustom, Weekdays: []int{Saturday}}
	next, ok = custom.NextAfter(at(2026, 12, 11, 10, 0)) // 周五
	if !ok || !next.Equal(at(2026, 12, 12, 9, 0)) {
		t.Fatalf("周六的下一次应为 12-12 09:00, got %v ok=%v", next, ok)
	}
}

func TestSummary(t *testing.T) {
	cases := []struct {
		r    Reminder
		want string
	}{
		{Reminder{Repeat: RepeatNone}, "不重复"},
		{Reminder{Repeat: RepeatDaily}, "每天"},
		{Reminder{Repeat: RepeatCustom, Weekdays: []int{Monday, Friday}}, "周一、周五"},
		{Reminder{Repeat: RepeatCustom, Weekdays: AllWeekdays}, "每天"},
	}
	for _, c := range cases {
		if got := c.r.Summary(); got != c.want {
			t.Fatalf("Summary() = %q, want %q", got, c.want)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := Store{Path: filepath.Join(dir, "sub", "reminders.json")}

	list, err := s.Load()
	if err != nil || len(list) != 0 {
		t.Fatalf("文件不存在应返回空列表, got %v err=%v", list, err)
	}

	want := []Reminder{
		{ID: "a", Time: "09:00", Text: "喝水", Repeat: RepeatDaily, CreatedAt: at(2026, 12, 11, 8, 0)},
		{ID: "b", Time: "18:30", Text: "下班", Repeat: RepeatCustom, Weekdays: []int{Friday}, CreatedAt: at(2026, 12, 11, 8, 0)},
	}
	if err := s.Save(want); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(got) != 2 || got[0].Text != "喝水" || got[1].Weekdays[0] != Friday {
		t.Fatalf("往返数据不一致: %+v", got)
	}
}

func TestStoreSkipsInvalidEntries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "reminders.json")
	raw := `[{"id":"a","time":"09:00","text":"喝水","repeat":"daily"},
	         {"id":"b","time":"99:99","text":"坏时间","repeat":"daily"}]`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Store{Path: path}.Load()
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("应当只保留合法条目, got %+v", got)
	}
}

func TestStorePreservesCorruptFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "reminders.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (Store{Path: path}).Load(); err == nil {
		t.Fatal("损坏文件应当返回错误")
	}
	entries, _ := filepath.Glob(filepath.Join(dir, "reminders.json.corrupt-*"))
	if len(entries) != 1 {
		t.Fatalf("应当保留一份损坏备份, got %v", entries)
	}
}
