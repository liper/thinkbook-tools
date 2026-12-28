//go:build windows

package app

import (
	"image"
	stdcolor "image/color"
	"math"
	"syscall"
	"unsafe"

	"thinkbook-tools/internal/hw"
)

const (
	biRGB        = 0
	dibRGBColors = 0
	smCxSmIcon   = 49
)

var (
	modGdi32                   = syscall.NewLazyDLL("gdi32.dll")
	procCreateDIBSection       = modGdi32.NewProc("CreateDIBSection")
	procCreateBitmap           = modGdi32.NewProc("CreateBitmap")
	procDeleteObject           = modGdi32.NewProc("DeleteObject")
	procCreateIconIndirect     = modUser32.NewProc("CreateIconIndirect")
	procDestroyIcon            = modUser32.NewProc("DestroyIcon")
	procGetSystemMetrics       = modUser32.NewProc("GetSystemMetrics")
	procGetSystemMetricsForDpi = modUser32.NewProc("GetSystemMetricsForDpi")
)

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

type rgba struct {
	R, G, B, A uint8
}

// getSmallIconSizeForWindow 返回指定窗口所在屏幕 DPI 下的标准小图标尺寸（100%=16, 150%=24, 200%=32）。
func getSmallIconSizeForWindow(hwnd uintptr) int {
	if hwnd != 0 && procGetDpiForWindow.Find() == nil && procGetSystemMetricsForDpi.Find() == nil {
		if dpi, _, _ := procGetDpiForWindow.Call(hwnd); dpi >= 96 {
			if sz, _, _ := procGetSystemMetricsForDpi.Call(smCxSmIcon, dpi); sz >= 16 && sz <= 128 {
				return int(sz)
			}
		}
	}
	if procGetSystemMetrics.Find() == nil {
		if sz, _, _ := procGetSystemMetrics.Call(smCxSmIcon); sz >= 16 && sz <= 128 {
			return int(sz)
		}
	}
	return 32
}

// createPARGBBitmap 根据任意画布绘制回调创建 32 位预乘 Alpha 的顶向下 DIB 位图（可用于菜单 hbmpItem 或创建 HICON）。
func createPARGBBitmap(size int, draw func(img *image.NRGBA)) uintptr {
	if size <= 0 {
		size = 32
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw(img)

	// 必须使用 40 字节 BITMAPINFOHEADER + BI_RGB(0) 创建 32 位预乘 Alpha DIB，
	// Windows 菜单绘制器才会走 AlphaBlend 透明混合；若用 BI_BITFIELDS 会退回不透明 BitBlt 产生黑底。
	var hdr bitmapInfoHeader
	hdr.Size = uint32(unsafe.Sizeof(hdr))
	hdr.Width = int32(size)
	hdr.Height = -int32(size) // top-down DIB
	hdr.Planes = 1
	hdr.BitCount = 32
	hdr.Compression = biRGB

	var bits unsafe.Pointer
	hBitmap, _, _ := procCreateDIBSection.Call(
		0,
		uintptr(unsafe.Pointer(&hdr)),
		dibRGBColors,
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if hBitmap == 0 || bits == nil {
		return 0
	}

	pixels := unsafe.Slice((*uint32)(bits), size*size)
	for y := 0; y < size; y++ {
		rowOff := y * img.Stride
		dstOff := y * size
		for x := 0; x < size; x++ {
			i := rowOff + x*4
			a := uint32(img.Pix[i+3])
			r := (uint32(img.Pix[i+0]) * a) / 255
			g := (uint32(img.Pix[i+1]) * a) / 255
			b := (uint32(img.Pix[i+2]) * a) / 255
			pixels[dstOff+x] = (a << 24) | (r << 16) | (g << 8) | b
		}
	}
	return hBitmap
}

func createIconFromDrawer(size int, draw func(img *image.NRGBA)) uintptr {
	hColor := createPARGBBitmap(size, draw)
	if hColor == 0 {
		return 0
	}
	defer procDeleteObject.Call(hColor)

	hMask, _, _ := procCreateBitmap.Call(uintptr(size), uintptr(size), 1, 1, 0)
	if hMask == 0 {
		return 0
	}
	defer procDeleteObject.Call(hMask)

	ii := iconInfo{
		FIcon:    1,
		HbmMask:  hMask,
		HbmColor: hColor,
	}
	hIcon, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	return hIcon
}

// CreateAppIcon 创建应用主图标（托盘与窗口图标），默认 32x32（支持任意尺寸）。
func CreateAppIcon(size int) uintptr {
	if size <= 0 {
		size = 32
	}
	return createIconFromDrawer(size, drawAppIcon)
}

// CreateAppMenuBitmap 创建菜单用的应用主图标 32-bit PARGB 位图。
func CreateAppMenuBitmap(size int) uintptr {
	return createPARGBBitmap(size, drawAppIcon)
}

// CreateAppIconForTheme 按背景深浅创建应用主图标：light=true 使用深色描边，保证浅色任务栏可辨识。
func CreateAppIconForTheme(size int, light bool) uintptr {
	if size <= 0 {
		size = 32
	}
	stroke := iconStrokeOnDark
	if light {
		stroke = iconStrokeOnLight
	}
	return createIconFromDrawer(size, func(img *image.NRGBA) {
		drawAppIconWithStroke(img, stroke, rgba{})
	})
}

// CreateAppMenuBitmapForTheme 按菜单背景深浅创建应用主图标位图。
func CreateAppMenuBitmapForTheme(size int, light bool) uintptr {
	stroke := iconStrokeOnDark
	if light {
		stroke = iconStrokeOnLight
	}
	return createPARGBBitmap(size, func(img *image.NRGBA) {
		drawAppIconWithStroke(img, stroke, rgba{})
	})
}

// CreateChargeMenuBitmap 创建菜单用的充电模式（电池）图标 32-bit PARGB 位图。
func CreateChargeMenuBitmap(mode hw.ChargeMode, size int) uintptr {
	return createPARGBBitmap(size, func(img *image.NRGBA) {
		drawChargeModeIcon(img, mode)
	})
}

// CreatePerfMenuBitmap 创建菜单用的性能模式（仪表盘）图标 32-bit PARGB 位图。
func CreatePerfMenuBitmap(mode hw.PerfMode, size int) uintptr {
	return createPARGBBitmap(size, func(img *image.NRGBA) {
		drawPerfModeIcon(img, mode)
	})
}

// CreateBatteryHealthMenuBitmap 创建菜单用的电池健康（心形脉搏）图标 32-bit PARGB 位图。
func CreateBatteryHealthMenuBitmap(healthPercent float64, ok bool, size int) uintptr {
	return createPARGBBitmap(size, func(img *image.NRGBA) {
		drawBatteryHealthIcon(img, healthPercent, ok)
	})
}

func DestroyIconHandle(hIcon uintptr) {
	if hIcon != 0 {
		procDestroyIcon.Call(hIcon)
	}
}

func DestroyBitmapHandle(hBmp uintptr) {
	if hBmp != 0 {
		procDeleteObject.Call(hBmp)
	}
}

// ---------- 矢量/抗锯齿辅助绘制 ----------

func blendOver(dst rgba, src rgba) rgba {
	if src.A == 0 {
		return dst
	}
	if src.A == 255 || dst.A == 0 {
		return src
	}
	sa := float64(src.A) / 255.0
	da := float64(dst.A) / 255.0
	outA := sa + da*(1-sa)
	if outA <= 0 {
		return rgba{}
	}
	r := (float64(src.R)*sa + float64(dst.R)*da*(1-sa)) / outA
	g := (float64(src.G)*sa + float64(dst.G)*da*(1-sa)) / outA
	b := (float64(src.B)*sa + float64(dst.B)*da*(1-sa)) / outA
	return rgba{
		R: uint8(clamp255(r)),
		G: uint8(clamp255(g)),
		B: uint8(clamp255(b)),
		A: uint8(clamp255(outA * 255.0)),
	}
}

func clamp255(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return math.Round(v)
}

func lerpColor(a, b rgba, t float64) rgba {
	if t <= 0 {
		return a
	}
	if t >= 1 {
		return b
	}
	return rgba{
		R: uint8(clamp255(float64(a.R) + (float64(b.R)-float64(a.R))*t)),
		G: uint8(clamp255(float64(a.G) + (float64(b.G)-float64(a.G))*t)),
		B: uint8(clamp255(float64(a.B) + (float64(b.B)-float64(a.B))*t)),
		A: uint8(clamp255(float64(a.A) + (float64(b.A)-float64(a.A))*t)),
	}
}

// renderSupersampled 使用 4x4 超采样抗锯齿在 [0,1]x[0,1] 归一化坐标系下绘制图标。
func renderSupersampled(img *image.NRGBA, sample func(u, v float64) rgba) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	const ss = 4
	const inv = 1.0 / float64(ss*ss)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var rSum, gSum, bSum, aSum float64
			for sy := 0; sy < ss; sy++ {
				v := (float64(y) + (float64(sy)+0.5)/float64(ss)) / float64(h)
				for sx := 0; sx < ss; sx++ {
					u := (float64(x) + (float64(sx)+0.5)/float64(ss)) / float64(w)
					c := sample(u, v)
					af := float64(c.A) / 255.0
					rSum += float64(c.R) * af
					gSum += float64(c.G) * af
					bSum += float64(c.B) * af
					aSum += af
				}
			}
			aAvg := aSum * inv
			if aAvg <= 1e-4 {
				img.SetNRGBA(x, y, stdcolor.NRGBA{})
				continue
			}
			img.SetNRGBA(x, y, stdcolor.NRGBA{
				R: uint8(clamp255((rSum * inv) / aAvg)),
				G: uint8(clamp255((gSum * inv) / aAvg)),
				B: uint8(clamp255((bSum * inv) / aAvg)),
				A: uint8(clamp255(aAvg * 255.0)),
			})
		}
	}
}

// sdRoundedBox 返回点 (px,py) 到中心在 (cx,cy)、半宽 hx、半高 hy、圆角 r 的圆角矩形有符号距离。
func sdRoundedBox(px, py, cx, cy, hx, hy, r float64) float64 {
	qx := math.Abs(px-cx) - (hx - r)
	qy := math.Abs(py-cy) - (hy - r)
	out := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	in := math.Min(math.Max(qx, qy), 0)
	return out + in - r
}

// sdSegment 返回点 (px,py) 到线段 (ax,ay)-(bx,by) 的距离。
func sdSegment(px, py, ax, ay, bx, by float64) float64 {
	pax, pay := px-ax, py-ay
	bax, bay := bx-ax, by-ay
	denom := bax*bax + bay*bay
	h := 0.0
	if denom > 0 {
		h = (pax*bax + pay*bay) / denom
		if h < 0 {
			h = 0
		} else if h > 1 {
			h = 1
		}
	}
	return math.Hypot(pax-bax*h, pay-bay*h)
}

func pointInPolygon(px, py float64, poly [][2]float64) bool {
	inside := false
	j := len(poly) - 1
	for i := 0; i < len(poly); i++ {
		xi, yi := poly[i][0], poly[i][1]
		xj, yj := poly[j][0], poly[j][1]
		if ((yi > py) != (yj > py)) && (px < (xj-xi)*(py-yi)/(yj-yi+1e-12)+xi) {
			inside = !inside
		}
		j = i
	}
	return inside
}

// ---------- 1. 应用主图标：ThinkBook 显示器 + 蓝色 T 徽标（透明背景，与标题栏图标原始样式一致） ----------

// 线稿配色：深色底用浅描边，浅色底用深板岩描边，T 字恒为天青蓝。
var (
	iconStrokeOnDark  = rgba{241, 245, 249, 255}
	iconStrokeOnLight = rgba{30, 41, 59, 255}
	iconAccentColor   = rgba{56, 189, 248, 255}
	iconFileHalo      = rgba{15, 23, 42, 150} // 内嵌文件图标淡描边：深色底隐形，浅色底提供对比
)

func drawAppIconWithStroke(img *image.NRGBA, stroke, halo rgba) {
	// 归一化几何取自 webui/index.html 标题栏 SVG（viewBox 0 0 20 20），整体放大以对齐
	// 任务栏其他应用图标的视觉占比（内容填充约 86%，线宽同步略加粗避免线稿显小）
	scx, scy := 0.5, 0.41    // 屏幕中心
	shx, shy := 0.38, 0.29   // 屏幕半宽/半高
	sr := 0.10               // 屏幕圆角
	hw := 0.05               // 线宽
	hwHalo := hw + 0.022

	renderSupersampled(img, func(u, v float64) rgba {
		dScreen := math.Abs(sdRoundedBox(u, v, scx, scy, shx, shy, sr))
		dBase := sdSegment(u, v, 0.12, 0.86, 0.88, 0.86)
		dTH := sdSegment(u, v, 0.38, 0.29, 0.62, 0.29)
		dTV := sdSegment(u, v, 0.50, 0.29, 0.50, 0.53)

		var out rgba
		// 淡描边仅围绕白色线稿（蓝色 T 在深浅底上本身可见）
		if halo.A > 0 && (dScreen <= hwHalo || dBase <= hwHalo) {
			out = blendOver(out, halo)
		}
		if dScreen <= hw || dBase <= hw {
			out = blendOver(out, stroke)
		}
		if dTH <= hw || dTV <= hw {
			out = blendOver(out, iconAccentColor)
		}
		return out
	})
}

func drawAppIcon(img *image.NRGBA) {
	drawAppIconWithStroke(img, iconStrokeOnDark, rgba{})
}

// drawAppIconFile 供内嵌 .exe 文件图标使用：附加淡色外缘使线稿在浅色资源管理器背景也可辨识。
func drawAppIconFile(img *image.NRGBA) {
	drawAppIconWithStroke(img, iconStrokeOnDark, iconFileHalo)
}

// ---------- 2. 充电模式图标（沿用原 32x32 电池图标风格，并支持高分屏任意尺寸清晰渲染） ----------

func drawChargeModeIcon(img *image.NRGBA, mode hw.ChargeMode) {
	// 严格保留原有 32x32 网格设计，在 32x32 时像素完全一致；在 16/20/24 等尺寸下用 4x4 超采样平滑缩放。
	var fillColor, accentColor rgba
	switch mode {
	case hw.ModeConservation:
		fillColor = rgba{34, 197, 94, 255} // 翠绿
		accentColor = rgba{187, 247, 208, 255}
	case hw.ModeRapid:
		fillColor = rgba{245, 158, 11, 255} // 琥珀橙
		accentColor = rgba{254, 243, 199, 255}
	case hw.ModeNormal:
		fillColor = rgba{59, 130, 246, 255} // 天空蓝
		accentColor = rgba{191, 219, 254, 255}
	default:
		fillColor = rgba{148, 163, 184, 255} // 灰色
		accentColor = rgba{226, 232, 240, 255}
	}

	borderColor := rgba{248, 250, 252, 255}
	shadowColor := rgba{15, 23, 42, 210}
	innerBg := rgba{30, 41, 59, 215}

	var grid [32][32]rgba
	fillRect := func(x0, y0, x1, y1 int, c rgba) {
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				grid[y][x] = c
			}
		}
	}

	// 电池正极（顶部）
	fillRect(11, 1, 20, 4, borderColor)
	// 电池主体深色描边外廓（保证浅色/深色背景都清晰）
	fillRect(5, 4, 26, 30, shadowColor)
	// 电池主体白色边框
	fillRect(6, 5, 25, 29, borderColor)
	// 电池内部底色
	fillRect(8, 7, 23, 27, innerBg)

	// 切掉四角 1px 做轻微圆角
	grid[4][5] = rgba{}
	grid[4][26] = rgba{}
	grid[30][5] = rgba{}
	grid[30][26] = rgba{}

	switch mode {
	case hw.ModeConservation:
		fillRect(9, 12, 22, 26, fillColor)
		fillRect(9, 12, 22, 13, accentColor)
		fillRect(14, 17, 17, 20, accentColor)
		fillRect(15, 21, 16, 21, accentColor)
	case hw.ModeRapid:
		fillRect(9, 8, 22, 26, fillColor)
		bolt := [][2]int{
			{17, 10}, {16, 11}, {15, 12}, {14, 13}, {13, 14}, {12, 15},
			{13, 15}, {14, 15}, {15, 15}, {16, 15}, {17, 15}, {18, 15}, {19, 15},
			{18, 16}, {17, 17}, {16, 18}, {15, 19}, {14, 20}, {13, 21}, {14, 22},
			{16, 12}, {15, 13}, {14, 14}, {17, 16}, {16, 17}, {15, 18}, {14, 19},
		}
		for _, p := range bolt {
			grid[p[1]][p[0]] = accentColor
		}
	case hw.ModeNormal:
		fillRect(9, 8, 22, 26, fillColor)
		fillRect(9, 8, 22, 9, accentColor)
	default:
		fillRect(9, 17, 22, 26, fillColor)
	}

	b := img.Bounds()
	if b.Dx() == 32 && b.Dy() == 32 {
		for y := 0; y < 32; y++ {
			for x := 0; x < 32; x++ {
				c := grid[y][x]
				img.SetNRGBA(x, y, stdcolor.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A})
			}
		}
		return
	}

	renderSupersampled(img, func(u, v float64) rgba {
		gx := int(u * 32.0)
		gy := int(v * 32.0)
		if gx < 0 {
			gx = 0
		} else if gx >= 32 {
			gx = 31
		}
		if gy < 0 {
			gy = 0
		} else if gy >= 32 {
			gy = 31
		}
		return grid[gy][gx]
	})
}

// ---------- 3. 性能模式图标：动态仪表盘（随节能/智能/性能改变弧段颜色与指针方向） ----------

func drawPerfModeIcon(img *image.NRGBA, mode hw.PerfMode) {
	var accent rgba
	var needleDeg float64 // 0=右, -90=上, -180=左 (屏幕坐标系 y 向下)
	var litFrac float64   // 0..1 沿 240° 仪表弧点亮比例

	switch mode {
	case hw.PerfQuiet:
		accent = rgba{16, 185, 129, 255} // 翠绿（节能静音）
		needleDeg = -150.0               // 指向左上方
		litFrac = 0.28
	case hw.PerfBalanced:
		accent = rgba{59, 130, 246, 255} // 天空蓝（智能平衡）
		needleDeg = -90.0                // 指向正上方
		litFrac = 0.56
	case hw.PerfPerformance:
		accent = rgba{249, 115, 22, 255} // 炽热橙（性能释放）
		needleDeg = -28.0                // 指向右上方
		litFrac = 1.00
	default:
		accent = rgba{148, 163, 184, 255}
		needleDeg = -90.0
		litFrac = 0.50
	}

	cx, cy := 0.50, 0.54
	dialBg := rgba{30, 41, 59, 240}
	outerRim := rgba{241, 245, 249, 245}
	outerShadow := rgba{15, 23, 42, 220}
	trackBg := rgba{71, 85, 105, 230}
	needleColor := rgba{248, 250, 252, 255}

	// 仪表弧范围：从左下 150° 顺时针扫过顶部(-90°) 到右下 30°（总跨度 240°）
	const startDeg = 150.0
	const spanDeg = 240.0

	rad := needleDeg * math.Pi / 180.0
	nx := cx + math.Cos(rad)*0.27
	ny := cy + math.Sin(rad)*0.27

	renderSupersampled(img, func(u, v float64) rgba {
		d := math.Hypot(u-cx, v-cy)
		if d > 0.455 {
			return rgba{}
		}

		var out rgba
		switch {
		case d > 0.420:
			out = outerShadow
		case d > 0.378:
			out = outerRim
		default:
			out = dialBg
		}

		// 绘制 240° 仪表刻度弧
		if d >= 0.255 && d <= 0.340 {
			deg := math.Atan2(v-cy, u-cx) * 180.0 / math.Pi // [-180, 180]
			rel := deg - startDeg
			for rel < 0 {
				rel += 360.0
			}
			if rel <= spanDeg {
				progress := rel / spanDeg
				if progress <= litFrac {
					out = accent
				} else {
					out = trackBg
				}
			}
		}

		// 底部模式指示条
		if v >= 0.72 && v <= 0.80 && math.Abs(u-cx) <= 0.14 {
			out = accent
		}

		// 仪表指针
		if sdSegment(u, v, cx, cy, nx, ny) <= 0.036 {
			out = needleColor
		}
		// 中心轴点
		if d <= 0.072 {
			out = accent
		}
		if d <= 0.036 {
			out = needleColor
		}

		return out
	})
}

// ---------- 4. 电池健康图标：心形脉搏徽章（随健康度百分比动态变色） ----------

var healthHeartLowerPoly = [][2]float64{
	{0.295, 0.530},
	{0.500, 0.745},
	{0.705, 0.530},
	{0.605, 0.435},
	{0.395, 0.435},
}

var healthPulsePts = [][2]float64{
	{0.310, 0.515},
	{0.415, 0.515},
	{0.460, 0.415},
	{0.525, 0.595},
	{0.575, 0.515},
	{0.690, 0.515},
}

func drawBatteryHealthIcon(img *image.NRGBA, healthPercent float64, ok bool) {
	var heartTop, heartBot rgba
	switch {
	case !ok || healthPercent <= 0:
		heartTop = rgba{148, 163, 184, 255} // 灰色（未知/读取失败）
		heartBot = rgba{100, 116, 139, 255}
	case healthPercent >= 85.0:
		heartTop = rgba{52, 211, 153, 255} // 翠绿（健康良好）
		heartBot = rgba{16, 185, 129, 255}
	case healthPercent >= 70.0:
		heartTop = rgba{251, 191, 36, 255} // 琥珀黄（轻度衰减）
		heartBot = rgba{245, 158, 11, 255}
	default:
		heartTop = rgba{248, 113, 113, 255} // 珊瑚红（建议维护）
		heartBot = rgba{239, 68, 68, 255}
	}

	cx, cy := 0.50, 0.50
	dialBg := rgba{30, 41, 59, 240}
	outerRim := rgba{241, 245, 249, 245}
	outerShadow := rgba{15, 23, 42, 220}
	pulseColor := rgba{248, 250, 252, 255}

	renderSupersampled(img, func(u, v float64) rgba {
		d := math.Hypot(u-cx, v-cy)
		if d > 0.455 {
			return rgba{}
		}

		var out rgba
		switch {
		case d > 0.420:
			out = outerShadow
		case d > 0.378:
			out = outerRim
		default:
			out = dialBg
		}

		// 光滑心形（双圆上瓣 + 严格相切的下三角）
		inHeart := math.Hypot(u-0.395, v-0.435) <= 0.138 ||
			math.Hypot(u-0.605, v-0.435) <= 0.138 ||
			pointInPolygon(u, v, healthHeartLowerPoly)
		if inHeart {
			t := (v - 0.30) / 0.45
			out = lerpColor(heartTop, heartBot, t)
		}

		// 白色心电脉搏折线
		for i := 0; i < len(healthPulsePts)-1; i++ {
			a := healthPulsePts[i]
			b := healthPulsePts[i+1]
			if sdSegment(u, v, a[0], a[1], b[0], b[1]) <= 0.026 {
				out = pulseColor
				break
			}
		}

		return out
	})
}
