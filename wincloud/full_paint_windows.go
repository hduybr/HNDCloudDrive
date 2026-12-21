//go:build windows && amd64

package wincloud

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

//go:embed assets/icon.png
var fullLogo []byte

//go:embed assets/drive-blue.png
var blueDrive []byte

//go:embed assets/drive-teal.png
var tealDrive []byte

type panelRect struct{ left, top, right, bottom int32 }
type panelPaint struct {
	dc           uintptr
	erase        int32
	rc           panelRect
	restore, inc int32
	reserved     [32]byte
}
type panelBitmap struct {
	size         uint32
	w, h         int32
	planes, bits uint16
	rest         [6]uint32
}
type panelPicture struct {
	header panelBitmap
	pixels []byte
}
type panelImages struct {
	brand, badge panelPicture
	disks        [2]panelPicture
}

func (p *panelPicture) load(raw []byte, bg uint32) error {
	pic, e := png.Decode(bytes.NewReader(raw))
	if e != nil {
		return e
	}
	b := pic.Bounds()
	canvas := image.NewRGBA(b)
	draw.Draw(canvas, b, image.NewUniform(color.RGBA{byte(bg >> 16), byte(bg >> 8), byte(bg), 255}), image.Point{}, draw.Src)
	draw.Draw(canvas, b, pic, b.Min, draw.Over)
	p.pixels = canvas.Pix
	for i := 0; i < len(p.pixels); i += 4 {
		p.pixels[i], p.pixels[i+2] = p.pixels[i+2], p.pixels[i]
	}
	p.header = panelBitmap{size: 40, w: int32(b.Dx()), h: -int32(b.Dy()), planes: 1, bits: 32}
	return nil
}
func (a *panelImages) load() error {
	if e := a.brand.load(fullLogo, 0xf1f7ff); e != nil {
		return e
	}
	if e := a.badge.load(fullLogo, 0xffffff); e != nil {
		return e
	}
	if e := a.disks[0].load(blueDrive, 0xffffff); e != nil {
		return e
	}
	if e := a.disks[1].load(tealDrive, 0xffffff); e != nil {
		return e
	}
	for i := range a.disks {
		if a.disks[i].header.w <= diskW || -a.disks[i].header.h <= diskH {
			return errors.New("drive artwork too small")
		}
		a.disks[i].prepareDisk()
	}
	return nil
}

var panelGDI = windows.NewLazySystemDLL("gdi32.dll")

type panelCanvas struct {
	dc     uintptr
	labels *[]func(uintptr)
	lang   int
}

const (
	ink    = 0x162439
	muted  = 0x35465c
	white  = 0xffffff
	accent = 0x086ee6
	green  = 0x078a57
)

func panelColor(v uint32) uintptr { return uintptr((v&255)<<16 | v&0xff00 | v>>16) }
func (g panelCanvas) box(x, y, w, h, r int, fill, line uint32) {
	brush, _, _ := panelGDI.NewProc("CreateSolidBrush").Call(panelColor(fill))
	pen, _, _ := panelGDI.NewProc("CreatePen").Call(0, 2, panelColor(line))
	old, _, _ := panelGDI.NewProc("SelectObject").Call(g.dc, brush)
	oldPen, _, _ := panelGDI.NewProc("SelectObject").Call(g.dc, pen)
	panelGDI.NewProc("RoundRect").Call(g.dc, uintptr(x*2), uintptr(y*2), uintptr((x+w)*2), uintptr((y+h)*2), uintptr(r*4), uintptr(r*4))
	panelGDI.NewProc("SelectObject").Call(g.dc, oldPen)
	panelGDI.NewProc("SelectObject").Call(g.dc, old)
	panelGDI.NewProc("DeleteObject").Call(brush)
	panelGDI.NewProc("DeleteObject").Call(pen)
}
func (g panelCanvas) pic(p *panelPicture, x, y, w, h int) {
	panelGDI.NewProc("StretchDIBits").Call(g.dc, uintptr(x*2), uintptr(y*2), uintptr(w*2), uintptr(h*2), 0, 0, uintptr(p.header.w), uintptr(-p.header.h), uintptr(unsafe.Pointer(&p.pixels[0])), uintptr(unsafe.Pointer(&p.header)), 0, 0xcc0020)
	runtime.KeepAlive(p)
}
func (g panelCanvas) text(x, y, w, h, size, weight int, c uint32, align int, s string) {
	if s == "" {
		return
	}
	// Draw type at the final pixel size, after filtering only the artwork.
	*g.labels = append(*g.labels, func(target uintptr) {
		g.drawText(target, x, y, w, h, size, weight, c, align, s)
	})
}
func (g panelCanvas) drawText(target uintptr, x, y, w, h, size, weight int, c uint32, align int, s string) {
	g.dc = target
	family := "Segoe UI"
	if strings.IndexFunc(s, func(r rune) bool { return r >= 0x3400 && r <= 0x9fff }) >= 0 {
		family = "Microsoft YaHei UI"
	}
	if g.lang == 3 {
		family = "Yu Gothic UI"
	}
	if g.lang == 4 {
		family = "Malgun Gothic"
	}
	if weight == 0 {
		family = "Segoe MDL2 Assets"
		weight = 400
	}
	name := trayUTF(family)
	font, _, _ := panelGDI.NewProc("CreateFontW").Call(uintptr(-size), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(name)))
	runtime.KeepAlive(name)
	old, _, _ := panelGDI.NewProc("SelectObject").Call(g.dc, font)
	panelGDI.NewProc("SetTextColor").Call(g.dc, panelColor(c))
	t := trayUTF(strings.ReplaceAll(s, "\x00", ""))
	rc := panelRect{int32(x), int32(y), int32(x + w), int32(y + h)}
	trayUser.NewProc("DrawTextW").Call(g.dc, uintptr(unsafe.Pointer(t)), ^uintptr(0), uintptr(unsafe.Pointer(&rc)), uintptr(0x8824|align))
	runtime.KeepAlive(t)
	panelGDI.NewProc("SelectObject").Call(g.dc, old)
	panelGDI.NewProc("DeleteObject").Call(font)
}
func (f *fullWindow) hot(id int) bool { return f.hover == id || f.focus == id }
func (f *fullWindow) paint() {
	var ps panelPaint
	dc, _, _ := trayUser.NewProc("BeginPaint").Call(f.h, uintptr(unsafe.Pointer(&ps)))
	defer trayUser.NewProc("EndPaint").Call(f.h, uintptr(unsafe.Pointer(&ps)))
	f.paintFrame(dc)
}
func (f *fullWindow) paintFrame(dc uintptr) {
	mem, _, _ := panelGDI.NewProc("CreateCompatibleDC").Call(dc)
	defer panelGDI.NewProc("DeleteDC").Call(mem)
	var ptr unsafe.Pointer
	dibInfo := struct {
		header  panelBitmap
		palette uint32
	}{header: panelBitmap{size: 40, w: panelW * 2, h: -panelH * 2, planes: 1, bits: 32}}
	bitmap, _, _ := panelGDI.NewProc("CreateDIBSection").Call(dc, uintptr(unsafe.Pointer(&dibInfo)), 0, uintptr(unsafe.Pointer(&ptr)), 0, 0)
	runtime.KeepAlive(&dibInfo)
	defer panelGDI.NewProc("DeleteObject").Call(bitmap)
	if mem == 0 || bitmap == 0 || ptr == nil {
		return
	}
	old, _, _ := panelGDI.NewProc("SelectObject").Call(mem, bitmap)
	defer panelGDI.NewProc("SelectObject").Call(mem, old)
	panelGDI.NewProc("SetBkMode").Call(mem, 1)
	panelGDI.NewProc("SetStretchBltMode").Call(mem, 4)
	labels := make([]func(uintptr), 0, 32)
	g := panelCanvas{mem, &labels, f.lang}
	g.box(0, 0, panelW, panelH, 0, 0xe3efff, 0xe3efff)
	g.box(0, 0, panelW, panelH, 23, 0xeaf3ff, 0xc8d9ee)
	g.box(1, 1, panelW-2, 80, 22, 0xf1f7ff, 0xf1f7ff)
	g.pic(&f.images.brand, 19, 16, 34, 34)
	if f.updates.available.Version != "" {
		g.box(43, 14, 11, 11, 6, 0xed3345, white)
	}
	if f.hot(logoID) {
		g.text(49, 16, 12, 34, 10, 600, accent, 1, "▾")
	}
	g.text(58, 14, 135, 38, 16, 650, ink, 0, "HND CloudDrive")
	button := func(id, x, w int, label string, sz int, c uint32) {
		outline := uint32(0xdce6f4)
		if f.hot(id) {
			outline = accent
		}
		g.box(x, 18, w, 33, 17, 0xdbe6f4, 0xdbe6f4)
		g.box(x, 17, w, 32, 16, white, outline)
		g.text(x, 16, w, 32, sz, 600, c, 1, label)
	}
	add := f.tr("+  Thêm tài khoản")
	if len(f.view.Drives) == 0 {
		add = f.tr("Thêm tài khoản")
	}
	button(languageID, 194, 96, "", 12, ink)
	g.flag(199, 27, f.lang)
	g.text(219, 16, 61, 32, 12, 600, ink, 1, languages[f.lang])
	g.text(278, 16, 10, 32, 12, 600, muted, 1, "▾")
	button(603, 295, 132, add, 12, accent)
	button(miniID, 440, 32, "−", 17, ink)
	button(closeID, 482, 32, "×", 17, ink)
	if len(f.view.Drives) == 0 {
		g.box(19, 70, 496, 215, 20, white, 0xdce7f6)
		g.pic(&f.images.badge, 234, 90, 66, 66)
		g.text(28, 165, 478, 26, 16, 600, ink, 1, "Google Drive  ·  OneDrive  ·  Dropbox")
		g.text(36, 198, 462, 21, 13, 400, muted, 1, f.tr("Đăng nhập để mở tài khoản dưới dạng ổ đĩa trên máy."))
		g.text(28, 221, 478, 22, 13, 400, muted, 1, f.tr("Quyền Drive cho phép đọc, tạo, sửa và xóa tệp thật."))
		if f.hot(612) {
			g.box(182, 244, 170, 26, 13, 0xe4efff, 0xe4efff)
		}
		g.text(34, 245, 466, 22, 13, 600, accent, 1, f.tr("Quyền riêng tư"))
	}
	for i := 0; i < 2; i++ {
		d, ok := f.card(firstCard + i)
		if !ok {
			continue
		}
		x := f.left(i)
		line := uint32(0xdce7f6)
		if f.hot(firstCard+i) || f.hot(firstMore+i) || f.menu != nil && f.menu.letter == d.Letter {
			line = accent
		}
		g.box(x, 72, 241, 215, 20, 0xdce9f9, 0xdce9f9)
		g.box(x, 70, 241, 215, 20, white, line)
		if f.hot(firstMore + i) {
			g.box(x+201, 79, 30, 26, 13, 0xe4efff, 0xe4efff)
		}
		g.text(x+201, 74, 30, 29, 18, 700, muted, 1, "···")
		art := i
		if d.Microsoft {
			art = 0
		}
		f.images.disks[art].blitDisk(unsafe.Slice((*byte)(ptr), panelW*panelH*16), x+62, 93)
		if !d.Ready {
			g.box(x+151, 151, 10, 10, 5, 0x8793a2, white)
		}
		g.text(x+10, 184, 221, 23, 16, 600, ink, 1, d.heading())
		g.text(x+10, 206, 221, 20, 13, 400, muted, 1, d.Email)
		col := uint32(0x217ff4)
		if d.Dropbox {
			col = 0x0061ff
		} else if i == 1 && !d.Microsoft {
			col = 0x10aca2
		}
		g.box(x+36, 239, 169, 5, 3, 0xe4eaf2, 0xe4eaf2)
		if d.Ready && d.Quota.Known && d.Quota.Limit > 0 {
			n := int(min(1.0, float64(d.Quota.Used)/float64(d.Quota.Limit)) * 169)
			if n > 0 {
				g.box(x+36, 239, max(4, n), 5, 3, col, col)
			}
		}
		label := d.Status
		if d.Idle && d.Ready && !d.Local {
			label = d.Quota.summary()
		}
		g.text(x+8, 248, 225, 22, 12, 400, muted, 1, f.localStatus(label))
	}
	count := 0
	for _, d := range f.view.Drives {
		if d.Ready {
			count++
		}
	}
	summary := fmt.Sprintf(f.tr("%d ổ đã kết nối"), count)
	status := f.view.Status
	if f.progress != "" {
		status = f.progress
	}
	if status != "" {
		summary = f.localStatus(status)
	}
	if f.hot(logoID) {
		summary = f.tr("Menu ứng dụng · Quyền riêng tư · Thoát")
	}
	if note := f.updateSummary(); note != "" && f.progress == "" {
		summary = note
	}
	col := uint32(green)
	symbol := "\ue930"
	if count != len(f.view.Drives) || status != "" || count == 0 {
		col = accent
		symbol = "\ue946"
	}
	span := 360
	if len(f.view.Drives) > 2 {
		span = 250
		g.text(300, 290, 110, 40, 14, 600, accent, 1, fmt.Sprintf("‹     %d / %d     ›", f.page+1, (len(f.view.Drives)+1)/2))
	}
	g.text(20, 290, 22, 40, 16, 0, col, 1, symbol)
	if f.hot(statusID) {
		col = accent
	} else {
		col = muted
	}
	g.text(47, 290, span, 40, 13, 400, col, 0, summary)
	info := uint32(muted)
	if f.hot(aboutID) {
		info = accent
	}
	g.text(424, 290, 24, 40, 14, 0, info, 1, "\ue946")
	g.text(450, 290, 76, 40, 13, 400, info, 0, f.tr("Giới thiệu"))
	baseCount := 0
	if f.menu != nil {
		baseCount = len(labels)
		f.paintMenu(g)
	}
	if f.about {
		labels = labels[:0]
		baseCount = 0
		f.paintAbout(g)
	}
	// Composite into one native-size frame to keep hover redraws flicker-free.
	frame, _, _ := panelGDI.NewProc("CreateCompatibleDC").Call(dc)
	if frame == 0 {
		return
	}
	defer panelGDI.NewProc("DeleteDC").Call(frame)
	surface, _, _ := panelGDI.NewProc("CreateCompatibleBitmap").Call(dc, panelW, panelH)
	if surface == 0 {
		return
	}
	defer panelGDI.NewProc("DeleteObject").Call(surface)
	prev, _, _ := panelGDI.NewProc("SelectObject").Call(frame, surface)
	defer panelGDI.NewProc("SelectObject").Call(frame, prev)
	panelGDI.NewProc("SetBkMode").Call(frame, 1)
	panelGDI.NewProc("SetStretchBltMode").Call(frame, 4)
	panelGDI.NewProc("SetBrushOrgEx").Call(frame, 0, 0, 0)
	panelGDI.NewProc("StretchBlt").Call(frame, 0, 0, panelW, panelH, mem, 0, 0, panelW*2, panelH*2, 0xcc0020)
	if baseCount > 0 {
		m := f.menu
		saved, _, _ := panelGDI.NewProc("SaveDC").Call(frame)
		if saved != 0 {
			panelGDI.NewProc("ExcludeClipRect").Call(frame, uintptr(m.x), uintptr(m.y), uintptr(m.x+251), uintptr(m.y+45+34*len(m.entries)))
			for _, draw := range labels[:baseCount] {
				draw(frame)
			}
			panelGDI.NewProc("RestoreDC").Call(frame, saved)
		}
	}
	for _, draw := range labels[baseCount:] {
		draw(frame)
	}
	panelGDI.NewProc("BitBlt").Call(dc, 0, 0, panelW, panelH, frame, 0, 0, 0xcc0020)

}
func (f *fullWindow) paintMenu(g panelCanvas) {
	m := f.menu
	x, y := m.x, m.y
	h := 42 + len(m.entries)*34
	g.box(x+1, y+3, 250, h, 17, 0xc4d3e9, 0xc4d3e9)
	g.box(x, y, 250, h, 17, 0xf6faff, 0xb9cbe2)
	g.text(x+16, y+3, 215, 29, 12, 600, muted, 0, m.title)
	for i, it := range m.entries {
		yy := y + 34 + i*34
		c := uint32(ink)
		if it.id == 606 || it.id == 607 {
			c = 0xc13239
		}
		if it.id == 610 || it.id == 606 || it.id == 607 {
			g.box(x+14, yy-1, 222, 1, 0, 0xd3dce8, 0xd3dce8)
		}
		if f.hover == menuID+i || f.hover == 0 && f.focus == menuID+i {
			g.box(x+6, yy+1, 238, 32, 10, accent, accent)
			c = white
		}
		if it.id > languageID && it.id <= languageID+len(languages) {
			lang := it.id - languageID - 1
			g.flag(x+17, yy+11, lang)
			if lang == f.lang {
				g.text(x+210, yy, 25, 34, 15, 0, c, 1, "\ue73e")
			}
		} else {
			g.text(x+15, yy, 22, 34, 15, 0, c, 1, it.glyph)
		}
		g.text(x+44, yy, 180, 34, 14, 400, c, 0, f.tr(it.label))
		if it.id == 614 {
			for _, d := range f.view.Drives {
				if d.Letter == m.letter && d.Auto {
					g.text(x+210, yy, 25, 34, 15, 0, c, 1, "\ue73e")
				}
			}
		}
	}
}
func (f *fullWindow) paintAbout(g panelCanvas) {
	g.box(1, 1, panelW-2, panelH-2, 23, 0xe0ebfc, 0xe0ebfc)
	g.box(111, 12, 312, 312, 22, 0xc7d8ed, 0xc7d8ed)
	g.box(111, 10, 312, 312, 22, white, 0xc6d6eb)
	g.pic(&f.images.badge, 225, 21, 84, 84)
	g.text(112, 109, 310, 26, 20, 650, ink, 1, "HND CloudDrive")
	g.text(112, 137, 310, 22, 14, 400, muted, 1, f.tr("Phiên bản ")+f.version)
	b, date, clock := fullBuildLabels(f.version, f.stamp)
	for i, row := range [][2]string{{f.tr("Tác giả"), "Hoàng Ngọc Duy"}, {"Build", b}, {f.tr("Ngày build"), date}, {f.tr("Giờ build"), clock}} {
		g.text(135, 169+i*24, 91, 22, 13, 400, muted, 0, f.tr(row[0]))
		g.text(228, 169+i*24, 171, 22, 13, 600, ink, 2, f.tr(row[1]))
	}
	g.box(211, 272, 112, 34, 17, accent, accent)
	g.text(211, 272, 112, 34, 14, 600, white, 1, f.tr("Đóng"))
}

// Cache disks at the backing surface resolution. GDI draws the rest of
// the panel, but disk pixels do not depend on driver-specific DIB scaling.
const diskW, diskH = 232, 168

func (p *panelPicture) prepareDisk() {
	w, h := int(p.header.w), -int(p.header.h)
	dst := make([]byte, diskW*diskH*4)
	for y := 0; y < diskH; y++ {
		for x := 0; x < diskW; x++ {
			sx, sy := (2*x+1)*w-diskW, (2*y+1)*h-diskH
			ix, iy := sx/(2*diskW), sy/(2*diskH)
			ax, ay := sx%(2*diskW), sy%(2*diskH)
			for c := 0; c < 4; c++ {
				at := (iy*w+ix)*4 + c
				mix := func(i int) int { return int(p.pixels[i])*(2*diskW-ax) + int(p.pixels[i+4])*ax }
				dst[(y*diskW+x)*4+c] = byte((mix(at)*(2*diskH-ay) + mix(at+4*w)*ay) / (4 * diskW * diskH))
			}
		}
	}
	p.pixels = dst
	p.header.w = diskW
	p.header.h = -diskH
}
func (p *panelPicture) blitDisk(dst []byte, x, y int) {
	panelGDI.NewProc("GdiFlush").Call()
	for row := 0; row < diskH; row++ {
		at := ((y*2+row)*panelW*2 + x*2) * 4
		copy(dst[at:at+diskW*4], p.pixels[row*diskW*4:(row+1)*diskW*4])
	}
}
