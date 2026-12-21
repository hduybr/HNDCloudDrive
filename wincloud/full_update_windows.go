//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/internal/previewupdate"
)

const (
	checkUpdateID = 740 + iota
	installUpdateID
	laterUpdateID
)

type updateResult struct {
	offer  previewupdate.Offer
	failed bool
}
type panelUpdates struct {
	next            time.Time
	checking        <-chan updateResult
	manual          bool
	available       previewupdate.Offer
	download        <-chan *previewupdate.Package
	cancel          context.CancelFunc
	staged          *previewupdate.Package
	onExit          **previewupdate.Package
	original, badge uintptr
	notice          string
	until           time.Time
}

// Keep state on the window thread. Workers only return immutable results.
func (f *fullWindow) checkRelease(manual bool) {
	u := &f.updates
	if u.download != nil || u.staged != nil {
		return
	}
	if u.checking != nil {
		u.manual = u.manual || manual
		return
	}
	u.manual = manual
	u.next = time.Now().Add(24 * time.Hour)
	ch := make(chan updateResult, 1)
	u.checking = ch
	v := f.version
	go func() {
		o, e := previewupdate.Check(context.Background(), v)
		ch <- updateResult{o, e != nil}
	}()
	f.invalidate()
}
func (f *fullWindow) updateMenu() {
	u := &f.updates
	if u.download != nil || u.staged != nil {
		return
	}
	if u.available.Version == "" || u.checking != nil {
		f.checkRelease(true)
		return
	}
	f.menu = &panelMenu{title: f.tr("Bản mới") + " · " + u.available.Version, x: 15, y: 53, entries: []panelItem{
		{"Cập nhật ngay", "\ue896", installUpdateID}, {"Để sau", "\ue823", laterUpdateID},
	}}
	// An accidental second Enter must never start a download.
	f.focus = menuID + 1
	f.hover = 0
	f.invalidate()
}
func (f *fullWindow) downloadRelease() {
	u := &f.updates
	if u.download != nil || u.checking != nil || u.staged != nil || u.available.Version == "" {
		return
	}
	if f.progress != "" || len(f.waiting) > 0 || f.pending.Command != 0 {
		f.updateNotice("Đang bận. Hãy thử cập nhật lại.")
		return
	}
	for _, d := range f.view.Drives {
		if !d.Shared && d.Mounted && (!d.Ready || !d.Idle) {
			f.updateNotice("Đang bận. Hãy thử cập nhật lại.")
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	u.cancel = cancel
	ch := make(chan *previewupdate.Package, 1)
	u.download = ch
	offer, v := u.available, f.version
	go func() {
		p, _ := offer.Stage(ctx, v)
		ch <- p
	}()
	f.invalidate()
}
func (u *panelUpdates) close() {
	if u.cancel != nil {
		u.cancel()
		p := <-u.download
		p.Discard()
	}
	u.staged.Discard()
	if u.badge != 0 {
		trayUser.NewProc("DestroyIcon").Call(u.badge)
	}
}
func (f *fullWindow) updateNotice(key string) {
	u := &f.updates
	u.notice = key
	u.until = time.Now().Add(10 * time.Second)
	f.invalidate()
}
func (f *fullWindow) updateSummary() string {
	u := &f.updates
	switch {
	case u.download != nil:
		return f.tr("Đang tải và kiểm tra SHA-256…")
	case u.manual && u.checking != nil:
		return f.tr("Đang kiểm tra cập nhật…")
	case u.notice != "":
		return f.tr(u.notice)
	}
	return ""
}
func (f *fullWindow) updateTick() {
	u := &f.updates
	if u.onExit == nil {
		return
	}
	now := time.Now()
	if u.notice != "" && now.After(u.until) {
		u.notice = ""
		f.invalidate()
	}
	if f.menu == nil && now.After(u.next) && u.checking == nil && u.download == nil && u.staged == nil {
		f.checkRelease(false)
	}
	if f.busy {
		return
	}
	select {
	case r := <-u.checking:
		manual := u.manual
		u.checking = nil
		u.manual = false
		if r.failed {
			if manual {
				f.updateNotice("Chưa kiểm tra được bản mới.")
			}
			return
		}
		changed := r.offer.Version != u.available.Version
		u.available = r.offer
		if changed {
			f.updateBadge()
		}
		if r.offer.Version == "" {
			if manual {
				f.updateNotice("Đang dùng bản mới nhất.")
			}
		} else if manual && f.menu == nil && !f.about {
			f.updateMenu()
		} else if changed || manual {
			f.updateBalloon()
		}
		f.invalidate()
	case p := <-u.download:
		u.cancel()
		u.cancel = nil
		u.download = nil
		if p == nil {
			u.available = previewupdate.Offer{}
			f.updateBadge()
			f.updateNotice("Lỗi tải hoặc xác minh bộ cài.")
			return
		}
		if f.pending.Command != 0 || len(f.waiting) > 0 || f.about || f.menu != nil {
			p.Discard()
			f.updateNotice("Đang bận. Hãy thử cập nhật lại.")
			return
		}
		u.staged = p
		f.start(607)
	default:
	}
}
func (f *fullWindow) finishUpdate(exit bool) {
	u := &f.updates
	if u.staged == nil {
		return
	}
	if exit {
		*u.onExit = u.staged
	} else {
		u.staged.Discard()
		f.updateNotice("Đang bận. Hãy thử cập nhật lại.")
	}
	u.staged = nil
}
func (f *fullWindow) updateItem() panelItem {
	label := "Kiểm tra cập nhật"
	if f.updates.available.Version != "" {
		label = "Đã có bản mới"
	}
	return panelItem{label, "\ue895", checkUpdateID}
}
func (f *fullWindow) updateBadge() {
	u := &f.updates
	f.notify.Icon = u.original
	tip := "HND CloudDrive"
	if u.available.Version != "" {
		if u.badge == 0 {
			u.badge = updateIcon()
		}
		if u.badge != 0 {
			f.notify.Icon = u.badge
		}
		tip += " · " + f.tr("Bản mới") + " " + u.available.Version
	}
	traySetTip(&f.notify, tip)
	f.ensureTray()
}
func (f *fullWindow) updateBalloon() {
	b := f.notify
	b.Flags = 0x10
	b.InfoFlags = 1
	title, _ := windows.UTF16FromString("HND CloudDrive · " + f.updates.available.Version)
	text, _ := windows.UTF16FromString(f.tr("Đã có bản mới. Nhấn để xem."))
	copy(b.Title[:], title)
	copy(b.Info[:], text)
	trayCallNotify(1, &b)
}
func updateIcon() uintptr {
	src, e := png.Decode(bytes.NewReader(fullLogo))
	if e != nil {
		return 0
	}
	r := src.Bounds()
	im := image.NewNRGBA(r)
	draw.Draw(im, r, src, r.Min, draw.Src)
	size := r.Dx()
	radius := size / 5
	for y := 0; y <= radius*2; y++ {
		for x := 0; x <= radius*2; x++ {
			d := (x-radius)*(x-radius) + (y-radius)*(y-radius)
			if d <= radius*radius {
				c := color.NRGBA{235, 43, 55, 255}
				if d > radius*radius*65/100 {
					c = color.NRGBA{255, 255, 255, 255}
				}
				im.SetNRGBA(size-1-x, y, c)
			}
		}
	}
	var buf bytes.Buffer
	if png.Encode(&buf, im) != nil {
		return 0
	}
	data := buf.Bytes()
	icon, _, _ := trayUser.NewProc("CreateIconFromResourceEx").Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 1, 0x30000, 32, 32, 0)
	runtime.KeepAlive(data)
	return icon
}
