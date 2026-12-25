//go:build windows

package app

import (
	"math"
	"syscall"
	"unsafe"

	"thinkbook-tools/internal/winreg"
)

const (
	wmEraseBkgnd                  = 0x0014
	wmSettingChange               = 0x001A
	wmActivate                    = 0x0006
	wmSetFocus                    = 0x0007
	wmMouseMove                   = 0x0200
	wmLButtonDown                 = 0x0201
	wmMouseWheel                  = 0x020A
	wmMouseLeave                  = 0x02A3
	wmSetCursor                   = 0x0020
	wmDpiChanged                  = 0x02E0
	wmDwmColorizationColorChanged = 0x0320

	waInactive = 0

	wsPopup        = 0x80000000
	wsChild        = 0x40000000
	wsExToolWindow = 0x00000080

	swpNoMove     = 0x0002
	swpShowWindow = 0x0040
	swHide        = 0

	monitorDefaultToNearest = 2
	mdtEffectiveDPI         = 0

	tmeLeave = 0x00000002

	idcArrow = 32512

	transparentBkMode = 1
	cleartypeQuality  = 5
	fwNormal          = 400

	dtLeft        = 0x00000000
	dtCenter      = 0x00000001
	dtRight       = 0x00000002
	dtVCenter     = 0x00000004
	dtSingleLine  = 0x00000020
	dtEndEllipsis = 0x00008000
	dtNoPrefix    = 0x00000800

	dwmwaUseImmersiveDarkMode = 20
	dwmwaSystemBackdropType   = 38
	dwmsbtNone                = 1
	dwmsbtTransientWindow     = 3

	htClient = 1
)

var (
	modDwmapi = syscall.NewLazyDLL("dwmapi.dll")

	procShowWindow                   = modUser32.NewProc("ShowWindow")
	procSendMessageW                 = modUser32.NewProc("SendMessageW")
	procSetWindowLongPtrW            = modUser32.NewProc("SetWindowLongPtrW")
	procDrawTextW                    = modUser32.NewProc("DrawTextW")
	procLoadCursorW                  = modUser32.NewProc("LoadCursorW")
	procSetCursor                    = modUser32.NewProc("SetCursor")
	procTrackMouseEvent              = modUser32.NewProc("TrackMouseEvent")
	procSetCapture                   = modUser32.NewProc("SetCapture")
	procReleaseCapture               = modUser32.NewProc("ReleaseCapture")
	procScreenToClient               = modUser32.NewProc("ScreenToClient")
	procMonitorFromRect              = modUser32.NewProc("MonitorFromRect")
	procGetMonitorInfoW              = modUser32.NewProc("GetMonitorInfoW")
	procCopyRect                     = modUser32.NewProc("CopyRect")
	procGetDpiForMonitor             = modShcore.NewProc("GetDpiForMonitor")
	procDwmSetWindowAttribute        = modDwmapi.NewProc("DwmSetWindowAttribute")
	procDwmExtendFrameIntoClientArea = modDwmapi.NewProc("DwmExtendFrameIntoClientArea")
	procDwmGetColorizationColor      = modDwmapi.NewProc("DwmGetColorizationColor")
	procCreateCompatibleDC           = modGdi32.NewProc("CreateCompatibleDC")
	procDeleteDC                     = modGdi32.NewProc("DeleteDC")
	procSelectObject                 = modGdi32.NewProc("SelectObject")
	procCreateFontW                  = modGdi32.NewProc("CreateFontW")
	procSetBkMode                    = modGdi32.NewProc("SetBkMode")
	procSetTextColor                 = modGdi32.NewProc("SetTextColor")
	procGetTextExtentPoint32W        = modGdi32.NewProc("GetTextExtentPoint32W")
	procGdiFlush                     = modGdi32.NewProc("GdiFlush")

	defaultFluentAccent = rgba{0, 120, 212, 255}
)

type dwmMargins struct {
	Left, Right, Top, Bottom int32
}

type size2D struct {
	CX, CY int32
}

type rect struct {
	Left, Top, Right, Bottom int32
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor rect
	RcWork    rect
	DwFlags   uint32
}

func scaleDIP(dip int, dpi int) int32 {
	if dpi <= 0 {
		dpi = 96
	}
	return int32(math.Round(float64(dip) * float64(dpi) / 96.0))
}

func relativeLuminance(c rgba) float64 {
	return (0.2126*float64(c.R) + 0.7152*float64(c.G) + 0.0722*float64(c.B)) / 255.0
}

func queryPersonalizeDWORD(name string, defaultVal uint32) uint32 {
	return winreg.GetDWORD(winreg.CurrentUser, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, name, defaultVal)
}

func getSystemAccentColor() rgba {
	if val := winreg.GetDWORD(winreg.CurrentUser, `Software\Microsoft\Windows\DWM`, `AccentColor`, 0); (val & 0x00FFFFFF) != 0 {
		return rgba{
			R: uint8(val & 0xFF),
			G: uint8((val >> 8) & 0xFF),
			B: uint8((val >> 16) & 0xFF),
			A: 255,
		}
	}
	if procDwmGetColorizationColor.Find() == nil {
		var color uint32
		var opaqueBlend int32
		hr, _, _ := procDwmGetColorizationColor.Call(uintptr(unsafe.Pointer(&color)), uintptr(unsafe.Pointer(&opaqueBlend)))
		if hr == 0 && (color&0x00FFFFFF) != 0 {
			return rgba{
				R: uint8((color >> 16) & 0xFF),
				G: uint8((color >> 8) & 0xFF),
				B: uint8(color & 0xFF),
				A: 255,
			}
		}
	}
	return defaultFluentAccent
}

type dibCanvas struct {
	w, h   int
	pixels []uint32
}

func newDIBCanvas(w, h int) (uintptr, *dibCanvas) {
	if w <= 0 || h <= 0 {
		return 0, nil
	}
	var hdr bitmapInfoHeader
	hdr.Size = uint32(unsafe.Sizeof(hdr))
	hdr.Width = int32(w)
	hdr.Height = -int32(h)
	hdr.Planes = 1
	hdr.BitCount = 32
	hdr.Compression = biRGB

	var bits unsafe.Pointer
	hBmp, _, _ := procCreateDIBSection.Call(0, uintptr(unsafe.Pointer(&hdr)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hBmp == 0 || bits == nil {
		return 0, nil
	}
	return hBmp, &dibCanvas{
		w:      w,
		h:      h,
		pixels: unsafe.Slice((*uint32)(bits), w*h),
	}
}

func packPremulBGRA(c rgba) uint32 {
	if c.A == 0 {
		return 0
	}
	if c.A == 255 {
		return (0xFF << 24) | (uint32(c.R) << 16) | (uint32(c.G) << 8) | uint32(c.B)
	}
	a := float64(c.A) / 255.0
	r := uint32(clamp255(float64(c.R) * a))
	g := uint32(clamp255(float64(c.G) * a))
	b := uint32(clamp255(float64(c.B) * a))
	return (uint32(c.A) << 24) | (r << 16) | (g << 8) | b
}

func (c *dibCanvas) clear(bg rgba) {
	p := packPremulBGRA(bg)
	for i := range c.pixels {
		c.pixels[i] = p
	}
}

func (c *dibCanvas) blendPixel(x, y int, src rgba, cov float64) {
	if x < 0 || x >= c.w || y < 0 || y >= c.h || cov <= 0 {
		return
	}
	sa := (float64(src.A) / 255.0) * cov
	if sa <= 0.001 {
		return
	}
	idx := y*c.w + x
	if sa >= 0.999 {
		c.pixels[idx] = (0xFF << 24) | (uint32(src.R) << 16) | (uint32(src.G) << 8) | uint32(src.B)
		return
	}
	dst := c.pixels[idx]
	da := float64((dst>>24)&0xFF) / 255.0
	dr := float64((dst >> 16) & 0xFF)
	dg := float64((dst >> 8) & 0xFF)
	db := float64(dst & 0xFF)
	inv := 1.0 - sa

	outA := sa + da*inv
	outA8 := uint32(clamp255(outA * 255.0))
	if outA8 == 0 {
		c.pixels[idx] = 0
		return
	}
	r := uint32(clamp255(float64(src.R)*sa + dr*inv))
	g := uint32(clamp255(float64(src.G)*sa + dg*inv))
	b := uint32(clamp255(float64(src.B)*sa + db*inv))
	if r > outA8 {
		r = outA8
	}
	if g > outA8 {
		g = outA8
	}
	if b > outA8 {
		b = outA8
	}
	c.pixels[idx] = (outA8 << 24) | (r << 16) | (g << 8) | b
}

func measureTextWidth(hdc uintptr, font uintptr, text string) int32 {
	if text == "" {
		return 0
	}
	u16, err := syscall.UTF16FromString(text)
	if err != nil || len(u16) <= 1 {
		return 0
	}
	oldFont, _, _ := procSelectObject.Call(hdc, font)
	var sz size2D
	procGetTextExtentPoint32W.Call(hdc, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&sz)))
	procSelectObject.Call(hdc, oldFont)
	return sz.CX
}

// textSurface 使用离屏 32 位黑底白字字形缓冲区提取覆盖率，再以预乘 Alpha 合成到 dibCanvas，
// 供任务栏透明分层窗口绘制高清晰文字。
type textSurface struct {
	dc     uintptr
	bmp    uintptr
	oldBmp uintptr
	w, h   int
	pixels []uint32
}

func newTextSurface(refDC uintptr, w, h int) *textSurface {
	hBmp, cv := newDIBCanvas(w, h)
	if hBmp == 0 || cv == nil {
		return nil
	}
	dc, _, _ := procCreateCompatibleDC.Call(refDC)
	if dc == 0 {
		procDeleteObject.Call(hBmp)
		return nil
	}
	oldBmp, _, _ := procSelectObject.Call(dc, hBmp)
	procSetBkMode.Call(dc, transparentBkMode)
	procSetTextColor.Call(dc, 0x00FFFFFF)
	return &textSurface{
		dc:     dc,
		bmp:    hBmp,
		oldBmp: oldBmp,
		w:      w,
		h:      h,
		pixels: cv.pixels,
	}
}

func (ts *textSurface) close() {
	if ts == nil {
		return
	}
	if ts.dc != 0 {
		if ts.oldBmp != 0 {
			procSelectObject.Call(ts.dc, ts.oldBmp)
		}
		procDeleteDC.Call(ts.dc)
		ts.dc = 0
	}
	if ts.bmp != 0 {
		procDeleteObject.Call(ts.bmp)
		ts.bmp = 0
	}
}

func (ts *textSurface) drawTextLine(cv *dibCanvas, font uintptr, r rect, text string, col rgba, flags uint32) {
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

	darkGlyph := relativeLuminance(col) < 0.45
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
			if darkGlyph && cov < 0.99 {
				cov = math.Pow(cov, 0.86)
			}
			cv.blendPixel(x, y, col, cov)
		}
	}
}
