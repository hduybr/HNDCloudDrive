//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unicode"
	"unsafe"
)

const (
	vConnect = 101 + iota
	vSample
	vForget
	vBack
	vNext
	vOpen
	vList
	vInfo
	vPath
	vReady = 0x8010
)

type viewerLocation struct{ id, name, token string }
type viewerResult struct {
	page viewerPage
	path []viewerLocation
	err  error
}
type viewerWindow struct {
	h        uintptr
	controls map[int]uintptr
	busy     bool
	cancel   context.CancelFunc
	result   chan viewerResult
	page     viewerPage
	path     []viewerLocation
}

var viewerWindows sync.Map
var viewerProc = syscall.NewCallback(viewerWindowProc)

func cleanLabel(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, s)
}
func viewText(h uintptr, s string) {
	p := trayUTF(s)
	trayUser.NewProc("SetWindowTextW").Call(h, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
}
func (a *viewerWindow) info(s string) { viewText(a.controls[vInfo], s) }
func (a *viewerWindow) toggle() {
	for _, id := range []int{vConnect, vSample, vForget, vBack, vNext, vOpen, vList} {
		enabled := !a.busy
		switch id {
		case vBack:
			enabled = enabled && len(a.path) > 1
		case vNext:
			enabled = enabled && a.page.next != ""
		case vOpen, vList:
			enabled = enabled && len(a.page.files) > 0
		}
		var flag uintptr
		if enabled {
			flag = 1
		}
		trayUser.NewProc("EnableWindow").Call(a.controls[id], flag)
	}
}
func (a *viewerWindow) load(path []viewerLocation, login bool) {
	if a.busy || len(path) == 0 {
		return
	}
	target := path[len(path)-1]
	ctx, cancel := context.WithCancel(context.Background())
	a.busy = true
	a.cancel = cancel
	a.toggle()
	a.info("Đang kết nối Google Drive…   /   Connecting to Google Drive…")
	go func() {
		defer cancel()
		page, err := viewerLoad(ctx, target.id, target.token, login)
		a.result <- viewerResult{page, path, err}
		trayPost.Call(a.h, vReady, 0, 0)
	}()
}
func (a *viewerWindow) clearList() {
	a.page = viewerPage{}
	a.path = nil
	trayUser.NewProc("SendMessageW").Call(a.controls[vList], 0x184, 0, 0)
	viewText(a.controls[vPath], "My Drive")
}
func (a *viewerWindow) finish() {
	var r viewerResult
	select {
	case r = <-a.result:
	default:
		return
	}
	a.busy = false
	defer a.toggle()
	if r.err != nil {
		switch {
		case errors.Is(r.err, auth.ErrViewerScope):
			a.info("Google chưa cấp đúng quyền chỉ xem thông tin tệp. / Metadata-only access required.")
		case errors.Is(r.err, auth.ErrReauthorize):
			a.clearList()
			a.info("Phiên đã hết hạn. Chọn Quên rồi kết nối lại. / Forget and reconnect.")
		case errors.Is(r.err, errViewerLogin):
			a.info("Chưa đăng nhập. Kiểm tra quyền thử nghiệm và Drive API. / Check test access and Drive API.")
		default:
			a.info("Chưa đọc được Drive. Kiểm tra mạng, quyền và cấu hình. / Check access and retry.")
		}
		return
	}
	a.clearList()
	a.page, a.path = r.page, r.path
	q := r.page.quota
	limit := ""
	if q.Limit != nil {
		limit = fmt.Sprintf(" / %.2f GiB", float64(*q.Limit)/(1<<30))
	}
	a.info(fmt.Sprintf("%s   ·   Google %.2f GiB%s   ·   Drive %.2f GiB", cleanLabel(q.Email), float64(q.Usage)/(1<<30), limit, float64(q.DriveUsage)/(1<<30)))
	viewText(a.controls[vPath], fmt.Sprintf("%d   ·   %s", len(a.page.files), cleanLabel(a.path[len(a.path)-1].name)))
	send := trayUser.NewProc("SendMessageW")
	send.Call(a.controls[vList], 11, 0, 0)
	defer func() {
		send.Call(a.controls[vList], 11, 1, 0)
		trayUser.NewProc("InvalidateRect").Call(a.controls[vList], 0, 1)
	}()
	for _, f := range a.page.files {
		prefix := "       "
		if f.MimeType == drive.FolderMime {
			prefix = "[+]   "
		}
		s := trayUTF(prefix + cleanLabel(f.Name))
		index, _, _ := send.Call(a.controls[vList], 0x180, 0, uintptr(unsafe.Pointer(s)))
		runtime.KeepAlive(s)
		if int32(index) < 0 {
			a.clearList()
			a.info("Không hiển thị được danh sách. / List unavailable.")
			return
		}
	}
	viewText(a.controls[vConnect], "Làm mới / Refresh")
}
func (a *viewerWindow) command(id int) {
	if a.busy {
		return
	}
	switch id {
	case vConnect:
		if len(a.path) > 0 {
			a.load(a.path, false)
			return
		}
		if _, _, err := auth.ViewerConfig(); errors.Is(err, os.ErrNotExist) {
			if demoNotice("Chọn tệp OAuth Desktop JSON của dự án Google Cloud bạn tin cậy. Chỉ xem tên, thông tin tệp và dung lượng. Không tải nội dung hay đồng bộ. Phiên được mã hóa trên máy.\n\nSelect a trusted Desktop OAuth JSON. This viewer reads file metadata and quota only. The session is encrypted on this PC.", 0x41) != 1 {
				return
			}
			path := chooseViewerJSON(a.h)
			if path == "" {
				return
			}
			if err := auth.ImportViewerConfig(path); err != nil {
				a.info("Cần tệp Google Desktop OAuth JSON hợp lệ. / Invalid client file.")
				return
			}
		}
		a.load([]viewerLocation{{"root", "My Drive", ""}}, true)
	case vForget:
		if demoNotice("Xóa cấu hình và phiên xem trên máy này? Tài khoản và tệp trên Google không bị thay đổi.\n\nForget this local session and configuration? Google permissions are managed separately.", 0x124) != 6 {
			return
		}
		a.clearList()
		if auth.ForgetViewer() != nil {
			a.info("Không xóa được phiên. / Could not forget session.")
		} else {
			a.info("Đã quên phiên trên máy này. / Local session removed.")
		}
		viewText(a.controls[vConnect], "Đăng nhập Google / Sign in")
		a.toggle()
	case vSample:
		// Keep the message pump responsive and isolate the local sample process.
		exe, e := os.Executable()
		if e == nil {
			var proc *os.Process
			proc, e = os.StartProcess(exe, []string{exe, "--sample"}, &os.ProcAttr{})
			if e == nil {
				_ = proc.Release()
			}
		}
		if e != nil {
			a.info("Không mở được ổ mẫu. / Sample unavailable.")
		}
	case vBack:
		if len(a.path) > 1 {
			a.load(a.path[:len(a.path)-1], false)
		}
	case vNext:
		if a.page.next != "" && len(a.path) > 0 {
			loc := a.path[len(a.path)-1]
			loc.token = a.page.next
			a.load(append(a.path, loc), false)
		}
	case vOpen:
		i, _, _ := trayUser.NewProc("SendMessageW").Call(a.controls[vList], 0x188, 0, 0)
		if i >= uintptr(len(a.page.files)) {
			return
		}
		f := a.page.files[i]
		if f.MimeType == drive.FolderMime {
			a.load(append(a.path, viewerLocation{f.ID, f.Name, ""}), false)
			return
		}
		size := ""
		if f.Size != nil {
			size = fmt.Sprintf("\n%d bytes", *f.Size)
		}
		demoNotice(cleanLabel(f.Name)+"\n"+cleanLabel(f.MimeType)+size+"\n\nChỉ xem thông tin. / Metadata only.", 0x40)
	}
}
func viewerWindowProc(h uintptr, m uint32, w, l uintptr) uintptr {
	if v, ok := viewerWindows.Load(h); ok {
		a := v.(*viewerWindow)
		switch m {
		case 0x111:
			id := int(w & 0xffff)
			if id == vList && w>>16 == 2 {
				id = vOpen
			}
			if id != vList {
				a.command(id)
			}
			return 0
		case vReady:
			a.finish()
			return 0
		case 2:
			if a.cancel != nil {
				a.cancel()
			}
			trayUser.NewProc("PostQuitMessage").Call(0)
			return 0
		}
	}
	r, _, _ := trayDef.Call(h, uintptr(m), w, l)
	return r
}

// RunViewer opens a read-only catalog. No personal filesystem is mounted.
func RunViewer(connect bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	guard, err := windows.CreateMutex(nil, false, trayUTF("Local\\HNDCloudDriveMetadataViewer"))
	if guard != 0 {
		defer windows.CloseHandle(guard)
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		prev, _, _ := trayUser.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(trayUTF("HNDCloudDriveMetadataViewer"))), 0)
		if prev != 0 {
			trayUser.NewProc("ShowWindow").Call(prev, 9)
			trayUser.NewProc("SetForegroundWindow").Call(prev)
		}
		return nil
	}
	if err != nil {
		return err
	}
	instance, _, _ := trayKernel.NewProc("GetModuleHandleW").Call(0)
	name := trayUTF("HNDCloudDriveMetadataViewer")
	cursor, _, _ := trayUser.NewProc("LoadCursorW").Call(0, 32512)
	cls := trayClass{Size: uint32(unsafe.Sizeof(trayClass{})), Proc: viewerProc, Instance: instance, Name: name, Cursor: cursor, Brush: 16}
	atom, _, _ := trayUser.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&cls)))
	if atom == 0 {
		return errors.New("viewer class unavailable")
	}
	defer func() {
		trayUser.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(name)), instance)
		runtime.KeepAlive(name)
	}()
	create := func(class, title string, style uintptr, x, y, width, height int, parent uintptr, id int) uintptr {
		c, t := trayUTF(class), trayUTF(title)
		h, _, _ := trayUser.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(t)), style, uintptr(x), uintptr(y), uintptr(width), uintptr(height), parent, uintptr(id), instance, 0)
		runtime.KeepAlive(c)
		runtime.KeepAlive(t)
		return h
	}
	sx, _, _ := trayUser.NewProc("GetSystemMetrics").Call(0)
	sy, _, _ := trayUser.NewProc("GetSystemMetrics").Call(1)
	h := create("HNDCloudDriveMetadataViewer", "HND CloudDrive Preview · "+AppVersion+" · "+AppAuthor, 0xca0000, max(0, (int(sx)-700)/2), max(0, (int(sy)-476)/2), 700, 476, 0, 0)
	if h == 0 {
		return errors.New("viewer window unavailable")
	}
	a := &viewerWindow{h: h, controls: map[int]uintptr{}, result: make(chan viewerResult, 1)}
	viewerWindows.Store(h, a)
	defer viewerWindows.Delete(h)
	font, _, _ := windows.NewLazySystemDLL("gdi32.dll").NewProc("GetStockObject").Call(17)
	for _, c := range []struct {
		id          int
		class, text string
		x, y, w, h  int
		style       uintptr
	}{
		{vConnect, "BUTTON", "Đăng nhập Google / Sign in", 16, 14, 218, 34, 0x10000},
		{vSample, "BUTTON", "Thử ổ X: / Sample", 245, 14, 183, 34, 0x10000},
		{vForget, "BUTTON", "Quên phiên / Forget", 440, 14, 218, 34, 0x10000},
		{vInfo, "STATIC", "Google Drive   ·   Chỉ xem thông tin tệp / Read-only metadata", 17, 60, 645, 24, 0x80},
		{vPath, "STATIC", "My Drive", 17, 88, 645, 21, 0x80},
		{vList, "LISTBOX", "", 17, 111, 642, 253, 0xa10101},
		{vBack, "BUTTON", "Quay lại / Back", 17, 380, 152, 32, 0x10000},
		{vOpen, "BUTTON", "Mở thư mục / Details", 180, 380, 263, 32, 0x10000},
		{vNext, "BUTTON", "Trang tiếp / Next", 455, 380, 204, 32, 0x10000},
	} {
		child := create(c.class, c.text, 0x50000000|c.style, c.x, c.y, c.w, c.h, h, c.id)
		if child == 0 {
			return errors.New("viewer control unavailable")
		}
		a.controls[c.id] = child
		trayUser.NewProc("SendMessageW").Call(child, 0x30, font, 1)
	}
	a.toggle()
	trayUser.NewProc("ShowWindow").Call(h, 5)
	trayUser.NewProc("UpdateWindow").Call(h)
	if connect {
		trayPost.Call(h, 0x111, vConnect, 0)
	} else if _, store, err := auth.ViewerConfig(); err == nil {
		if _, err := store.Load(); err == nil {
			a.load([]viewerLocation{{"root", "My Drive", ""}}, false)
		}
	}
	var message trayMsg
	for {
		r, _, _ := trayUser.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if r == 0 {
			return nil
		}
		if int32(r) == -1 {
			return errors.New("viewer message loop failed")
		}
		if used, _, _ := trayUser.NewProc("IsDialogMessageW").Call(h, uintptr(unsafe.Pointer(&message))); used == 0 {
			trayUser.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&message)))
			trayUser.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&message)))
		}
	}
}
