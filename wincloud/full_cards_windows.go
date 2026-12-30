//go:build windows && amd64

package wincloud

import (
	"fmt"
	"runtime"
	"strings"
	"time"
	"unsafe"
)

const (
	panelW = 534
	panelH = 336
	logoID = 700 + iota
	miniID
	closeID
	aboutID
	statusID
	prevID
	nextID
	firstCard
	secondCard
	firstMore
	secondMore
	dismissID
	menuID = 800
)

type panelItem struct {
	label, glyph string
	id           int
}
type panelMenu struct {
	letter, title string
	x, y          int
	entries       []panelItem
}

func (d FullDrive) name() string {
	if d.Title != "" {
		return d.Title
	}
	return "Google Drive"
}
func (d FullDrive) heading() string { return d.name() + " (" + d.Letter + ":)" }
func driveActions(d FullDrive) []panelItem {
	var rows []panelItem
	if d.Mounted && !d.SharedNeedsReopen {
		rows = append(rows, panelItem{"Mở ổ đĩa", "\ue8da", 604})
	}
	if !d.Shared {
		if d.GoogleTarget != "" && !d.Microsoft && !d.Dropbox {
			rows = append(rows, panelItem{"Đăng nhập lại Google…", "\ue72e", ReauthorizeGoogle})
		} else if d.GoogleConfigTarget != "" && !d.Microsoft && !d.Dropbox {
			rows = append(rows, panelItem{"Kiểm tra lại cấu hình Google", "\ue72c", RetryGoogleConfig})
		} else if d.RecoveryPending {
			rows = append(rows, panelItem{"Hướng dẫn khôi phục ổ…", "\ue946", statusID})
		} else if !d.Mounted {
			rows = append(rows, panelItem{"Kết nối lại", "\ue72c", 605})
		}
		rows = append(rows, panelItem{"Mở bản trên máy", "\ue7f8", 619})
		if d.GoogleTarget == "" && d.GoogleConfigTarget == "" && !d.RecoveryPending && !d.Local && !d.Microsoft && !d.Dropbox {
			rows = append(rows, panelItem{"Mục dùng chung…", "\ue716", 609})
		}
		rows = append(rows, panelItem{"Mở thư mục ngoại tuyến", "\ue7f8", 611})
		if d.Mounted && !d.Local && d.GoogleTarget == "" && d.GoogleConfigTarget == "" && !d.RecoveryPending {
			rows = append(rows, panelItem{"Đồng bộ ngay", "\ue895", 610})
		}
		if !d.Local && d.GoogleTarget == "" && d.GoogleConfigTarget == "" && !d.RecoveryPending {
			rows = append(rows, panelItem{"Tự đồng bộ", "\ue823", 614})
		}
	}
	if d.Mounted {
		rows = append(rows, panelItem{"Ngắt ổ đĩa", "\ue8d8", 606})
	}
	return rows
}
func (f *fullWindow) showOptions(d FullDrive) {
	f.reauthMenuKey = d.GoogleTarget
	if d.GoogleConfigTarget != "" {
		f.reauthMenuKey = d.GoogleConfigTarget
	}
	f.selected = d.Letter
	f.menu = &panelMenu{d.Letter, d.heading(), 264, 42, driveActions(d)}
	if f.page*2 < len(f.view.Drives) && f.view.Drives[f.page*2].Letter != d.Letter {
		f.menu.x = 20
	}
	f.focus = 0
	f.hover = 0
	f.invalidate()
}
func (f *fullWindow) appMenu() {
	f.menu = &panelMenu{title: "HND CloudDrive", x: 15, y: 53, entries: []panelItem{
		{"Thêm tài khoản", "\ue710", 603}, {"Quyền riêng tư", "\ue72e", 612}, {"Giới thiệu", "\ue946", aboutID}, f.updateItem(), {"Thoát ứng dụng", "\ue7e8", 607},
	}}
	f.focus = 0
	f.hover = 0
	f.invalidate()
}
func (f *fullWindow) card(id int) (FullDrive, bool) {
	if id == firstMore || id == secondMore {
		id -= firstMore - firstCard
	}
	n := f.page*2 + id - firstCard
	if (id == firstCard || id == secondCard) && n >= 0 && n < len(f.view.Drives) {
		return f.view.Drives[n], true
	}
	return FullDrive{}, false
}
func (f *fullWindow) changePage(delta int) {
	p := f.page + delta
	if p >= 0 && p*2 < len(f.view.Drives) {
		f.page = p
		f.hover = 0
		f.focus = firstCard
		f.invalidate()
	}
}
func (f *fullWindow) left(i int) int {
	if len(f.view.Drives) == f.page*2+1 {
		return (panelW - 241) / 2
	}
	return 19 + 255*i
}
func (f *fullWindow) hit(x, y int) int {
	if f.about {
		if x >= 211 && x < 323 && y >= 270 && y < 307 {
			return dismissID
		}
		return 0
	}
	if m := f.menu; m != nil {
		x -= m.x
		y -= m.y + 34
		if x >= 6 && x < 244 && y >= 0 && y < len(m.entries)*34 {
			return menuID + y/34
		}
		return 0
	}
	if y >= 14 && y < 52 {
		switch {
		case x >= 15 && x < 58:
			return logoID
		case x >= 193 && x < 293:
			return languageID
		case x >= 295 && x < 428:
			return 603
		case x >= 438 && x < 474:
			return miniID
		case x >= 480 && x < 517:
			return closeID
		}
	}
	if len(f.view.Drives) == 0 && y >= 244 && y <= 272 && x >= 180 && x <= 354 {
		return 612
	}
	if y >= 70 && y < 285 {
		for i := 0; i < 2; i++ {
			if _, ok := f.card(firstCard + i); !ok {
				continue
			}
			dx := x - f.left(i)
			if dx < 0 || dx >= 241 {
				continue
			}
			if dx >= 198 && y < 112 {
				return firstMore + i
			}
			return firstCard + i
		}
	}
	if y >= 290 && y <= 330 {
		if x >= 422 {
			return aboutID
		}
		if len(f.view.Drives) > 2 && x >= 301 && x <= 412 {
			if x < 351 {
				return prevID
			}
			return nextID
		}
		return statusID
	}
	return 0
}
func (f *fullWindow) open(d FullDrive) {
	f.selected = d.Letter
	if d.SharedNeedsReopen {
		f.detail()
		return
	}
	if d.Mounted {
		f.requestOpen(d)
	} else if d.GoogleTarget != "" && !d.Shared {
		f.startFor(ReauthorizeGoogle, d.GoogleTarget)
	} else if d.GoogleConfigTarget != "" && !d.Shared {
		f.startFor(RetryGoogleConfig, d.GoogleConfigTarget)
	} else if !d.Shared {
		f.start(605)
	}
}
func (f *fullWindow) click(x, y int, right bool) {
	id := f.hit(x, y)
	if f.menu != nil || f.about {
		f.activate(id)
		return
	}
	if right {
		if d, ok := f.card(id); ok {
			f.showOptions(d)
		} else {
			f.appMenu()
		}
		return
	}
	f.activate(id)
}
func (f *fullWindow) detail() {
	text := f.localStatus(f.view.Status)
	for _, d := range f.view.Drives {
		if d.Letter == f.selected || f.selected == "" {
			text += "\r\n\r\n" + d.heading() + "\r\n" + d.Email + "\r\n" + f.localStatus(d.Status)
			if d.RecoveryPending {
				text += "\r\n" + f.tr("Đóng tệp đang mở và sao lưu riêng các chỉnh sửa còn chờ. Mở bản trên máy để kiểm tra tệp đã lưu; thư mục này có thể không chứa hết tệp chờ tải. Không xóa bộ đệm hoặc ép tắt tiến trình. Nếu hàng đợi vẫn kẹt, hãy yêu cầu hỗ trợ khôi phục.")
			}
			if d.Offline != "" {
				text += "\r\n" + f.localStatus(d.Offline)
			}
		}
	}
	body := trayUTF(strings.TrimSpace(text) + f.tr("\r\n\r\nThay đổi trên ổ trực tuyến sẽ cập nhật Drive, kể cả thao tác xóa. Nhấn biểu tượng HND để thoát ứng dụng."))
	title := trayUTF(f.tr("HND CloudDrive · Trạng thái"))
	trayUser.NewProc("MessageBoxW").Call(f.h, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(title)), 0x40)
	runtime.KeepAlive(body)
	runtime.KeepAlive(title)
}
func (f *fullWindow) activate(id int) {
	defer f.invalidate()
	if f.about {
		if id == dismissID {
			f.about = false
			f.focus = 0
		}
		return
	}
	if m := f.menu; m != nil {
		f.menu = nil
		f.hover = 0
		f.focus = 0
		i := id - menuID
		if i < 0 || i >= len(m.entries) {
			return
		}
		id = m.entries[i].id
		if m.letter != "" {
			f.selected = m.letter
		}
	}
	switch id {
	case firstCard, secondCard:
		if d, ok := f.card(id); ok {
			f.selected = d.Letter
			f.focus = id
		}
	case firstMore, secondMore:
		if d, ok := f.card(id); ok {
			f.showOptions(d)
		}
	case checkUpdateID:
		f.updateMenu()
	case installUpdateID:
		f.downloadRelease()
	case laterUpdateID:
		return
	case languageID:
		f.languageMenu()
	case languageID + 1, languageID + 2, languageID + 3, languageID + 4, languageID + 5:
		f.setLanguage(id - languageID - 1)
		if f.updates.available.Version != "" {
			f.updateBadge()
		}
	case logoID:
		f.appMenu()
	case miniID, closeID:
		f.hideToTray()
	case aboutID:
		f.about = true
		f.focus = dismissID
	case prevID:
		f.changePage(-1)
	case nextID:
		f.changePage(1)
	case statusID:
		f.detail()
	case 603:
		f.providerMenu()
	case 617:
		f.start(603)
	case ReauthorizeGoogle, RetryGoogleConfig:
		f.startFor(id, f.reauthMenuKey)
	case 619, 618, 616, 604, 605, 606, 607, 609, 610, 611, 612, 614:
		f.start(id)
	}
}
func (f *fullWindow) keyboard(k int) {
	if k == 27 {
		f.menu = nil
		f.about = false
		f.focus = 0
		f.invalidate()
		return
	}
	if f.about {
		if k == 13 || k == 32 {
			f.activate(dismissID)
		}
		return
	}
	if k == 93 || k == 121 {
		if d, ok := f.card(f.focus); ok {
			f.showOptions(d)
		} else {
			f.appMenu()
		}
		return
	}
	if k == 13 || k == 32 {
		if d, ok := f.card(f.focus); ok && f.focus <= secondCard && f.menu == nil {
			f.open(d)
		} else {
			f.activate(f.focus)
		}
		return
	}
	if k == 33 || k == 34 {
		if f.menu == nil {
			f.changePage(2*k - 67)
		}
		return
	}
	if k != 9 && (k < 37 || k > 40) {
		return
	}
	var ids []int
	if f.menu != nil {
		for i := range f.menu.entries {
			ids = append(ids, menuID+i)
		}
	} else {
		ids = []int{logoID, languageID, 603}
		if len(f.view.Drives) == 0 {
			ids = append(ids, 612)
		}
		for i := 0; i < 2; i++ {
			if _, ok := f.card(firstCard + i); ok {
				ids = append(ids, firstCard+i, firstMore+i)
			}
		}
		if len(f.view.Drives) > 2 {
			ids = append(ids, prevID, nextID)
		}
		ids = append(ids, statusID, aboutID, miniID, closeID)
	}
	shift, _, _ := trayUser.NewProc("GetKeyState").Call(16)
	inc := 1
	if k == 37 || k == 38 || k == 9 && shift&0x8000 != 0 {
		inc = -1
	}
	pos := -1
	for i, n := range ids {
		if n == f.focus {
			pos = i
		}
	}
	if pos < 0 && inc < 0 {
		pos = 0
	}
	f.focus = ids[(pos+len(ids)+inc)%len(ids)]
	f.hover = 0
	f.invalidate()
}
func fullAmount(n int64) string {
	if n == 0 {
		return "0"
	}
	units := []string{"B", "KB", "MB", "GB", "TB", "PB", "EB"}
	a := float64(n)
	i := 0
	for a >= 1000 && i < len(units)-1 {
		i++
		a /= 1000
	}
	return strings.ReplaceAll(strings.TrimSuffix(fmt.Sprintf("%.1f", a), ".0"), ".", ",") + " " + units[i]
}
func (q FullQuota) summary() string {
	if !q.Known {
		return "Chưa có thông tin dung lượng"
	}
	s := "Đã dùng " + fullAmount(q.Used)
	if q.Limit > 0 {
		s += " / " + fullAmount(q.Limit)
	}
	return s
}
func fullBuildLabels(version, stamp string) (string, string, string) {
	build := strings.TrimPrefix(version, "0.1.0-dev.")
	t, e := time.Parse(time.RFC3339, stamp)
	if e != nil {
		return build, "Chưa ghi", "Chưa ghi"
	}
	t = t.In(time.FixedZone("ICT", 7*3600))
	return build, t.Format("02/01/2006"), t.Format("15:04:05") + " (GMT+7)"
}

func (f *fullWindow) providerMenu() {
	f.menu = &panelMenu{title: f.tr("Thêm tài khoản"), x: 259, y: 52, entries: []panelItem{
		{"Google Drive", "\ue753", 617}, {"Microsoft OneDrive", "\ue9f5", 616}, {"Dropbox", "\ue7b8", 618},
	}}
	f.focus = menuID
	f.hover = 0
	f.invalidate()
}
