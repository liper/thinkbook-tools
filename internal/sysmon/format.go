//go:build windows

package sysmon

import (
	"fmt"
	"math"
)

// FormatSpeed 按固化配置（unit_byte=true, speed_short_mode=true,
// separate_value_unit_with_space=true, digits_number=4）格式化速率字符串。
//
// 示例：
//   - 0 B/s         -> "0 B"
//   - 512 B/s       -> "512 B"
//   - 1536 B/s      -> "1.50 K"
//   - 12.4 KB/s     -> "12.4 K"
//   - 512.0 KB/s    -> "512 K"
//   - 1.25 MB/s     -> "1.25 M"
//   - 128.4 MB/s    -> "128 M"
//   - 1.05 GB/s     -> "1.05 G"
func FormatSpeed(bytesPerSec float64) string {
	if bytesPerSec <= 0 || math.IsNaN(bytesPerSec) || math.IsInf(bytesPerSec, 0) {
		return "0 B"
	}

	const (
		kb = 1024.0
		mb = 1024.0 * kb
		gb = 1024.0 * mb
	)

	if bytesPerSec < kb {
		v := int(math.Round(bytesPerSec))
		if v >= 1024 {
			return "1.00 K"
		}
		return fmt.Sprintf("%d B", v)
	}

	var val float64
	var unit string
	switch {
	case bytesPerSec < mb:
		val = bytesPerSec / kb
		unit = "K"
		if val >= 999.5 {
			val = bytesPerSec / mb
			unit = "M"
		}
	case bytesPerSec < gb:
		val = bytesPerSec / mb
		unit = "M"
		if val >= 999.5 {
			val = bytesPerSec / gb
			unit = "G"
		}
	default:
		val = bytesPerSec / gb
		unit = "G"
	}

	return fmt.Sprintf("%s %s", formatCompact4(val), unit)
}

func formatCompact4(val float64) string {
	switch {
	case val < 9.995:
		return fmt.Sprintf("%.2f", val)
	case val < 99.95:
		return fmt.Sprintf("%.1f", val)
	default:
		return fmt.Sprintf("%.0f", val)
	}
}

// FormatPercent 格式化 CPU / 内存占用百分比（0%～100%）。
func FormatPercent(pct int) string {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return fmt.Sprintf("%d%%", pct)
}

// FormatBatteryPower 格式化电池充放电功率（rateMW 来自电池驱动，充电为正、放电为负）。
func FormatBatteryPower(rateMW int32, hasRate bool) string {
	if !hasRate {
		return "--"
	}
	w := float64(rateMW) / 1000.0
	switch {
	case rateMW > 0:
		if w >= 99.95 {
			return fmt.Sprintf("+%.0f W", w)
		}
		return fmt.Sprintf("+%.1f W", w)
	case rateMW < 0:
		if w <= -99.95 {
			return fmt.Sprintf("%.0f W", w)
		}
		return fmt.Sprintf("%.1f W", w)
	default:
		return "0.0 W"
	}
}

// FormatBatteryRemainingTime 格式化预计剩余使用时长（分钟），未知返回 "--"。
func FormatBatteryRemainingTime(minutes int) string {
	if minutes < 0 {
		return "--"
	}
	if minutes < 1 {
		return "<1m"
	}
	h := minutes / 60
	m := minutes % 60
	if h >= 100 {
		return "99h+"
	}
	if h == 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dh%02dm", h, m)
}
