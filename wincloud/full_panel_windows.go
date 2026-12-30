//go:build windows && amd64

package wincloud

import (
	"errors"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/internal/previewupdate"
)

const fullClass = "HNDCloudDriveFull"
const fullActivateMsg = 0x8056 // explicit second launch; never emitted by startup mode

// ReauthorizeGoogle is an explicit user gesture, never a timer or enrollment command.
const ReauthorizeGoogle = 620
const RetryGoogleConfig = 621

type FullAction struct {
	Upgrade bool
	Update  func(FullView)

	Command      int
	Letter, Path string
	AccountKey   string
}
type FullQuota struct {
	Known       bool
	Used, Limit int64
}
type FullDrive struct {
	SharedNeedsReopen  bool
	RecoveryPending    bool
	GoogleConfigTarget string
	GoogleTarget       string // exact profile key, only set on a verified reauthorization requirement
	QuickKey           uintptr
	Local              bool
	Dropbox            bool

	Microsoft                             bool
	MountDone                             <-chan struct{}
	Letter, Title, Email, Status, Offline string
	Shared, Mounted, Ready, Idle, Auto    bool
	Quota                                 FullQuota
}
type FullView struct {
	Refresh <-chan struct{}
	Partial bool

	DuplicateOne  string
	Drives        []FullDrive
	Choices       []string
	Owner, Status string
	Exit          bool
}
type fullWindow struct {
	reauthMenuKey string
	updates       panelUpdates
	notify        trayNotify
	taskbar       uint32
	fastUntil     time.Time
	trayRetryAt   time.Time
	trayRetryHide bool

	shellKey                           string
	opening                            map[string]time.Time
	waiting                            map[string]openWait
	openResult                         chan string
	lang                               int
	integrated                         bool
	h                                  uintptr
	run                                func(FullAction) FullView
	result                             chan FullView
	busy                               bool
	next                               time.Time
	view                               FullView
	version, stamp, selected, progress string
	page, focus, hover                 int
	menu                               *panelMenu
	about                              bool
	pending                            FullAction
	images                             panelImages
}

var fullActive *fullWindow
var fullProc = syscall.NewCallback(fullWindowProc)

func (f *fullWindow) ensureTray() bool {
	return f.notify.Icon != 0 && (trayCallNotify(1, &f.notify) || trayCallNotify(0, &f.notify))
}

const (
	fullHide          uintptr = 0 // SW_HIDE
	fullShow          uintptr = 5 // SW_SHOW
	fullMinNoActivate uintptr = 7 // SW_SHOWMINNOACTIVE
	fullRestore       uintptr = 9 // SW_RESTORE
)

// Login startup and explicit launch use the same account-start action. Only
// initial visibility changes. If Explorer is not ready, leave a nonactivating
// taskbar entry and retry notification icon registration.
func fullStartVisibility(background, trayReady bool) uintptr {
	if !background {
		return fullShow
	}
	if trayReady {
		return fullHide
	}
	return fullMinNoActivate
}
func startFullWindow(background bool, tray func(bool) bool, show func(uintptr), start func(int)) {
	mode := fullStartVisibility(background, tray(background))
	// CreateWindow leaves the panel hidden. Avoid a first ShowWindow call on
	// login with a ready tray, since parent STARTUPINFO can override nCmdShow.
	if mode != fullHide {
		show(mode)
	}
	start(1)
}
func restoreExistingFull(background bool, activate func()) {
	if !background {
		activate()
	}
}
func (f *fullWindow) registerTray(wantsHidden bool) bool {
	if f.ensureTray() {
		f.trayRetryAt = time.Time{}
		f.trayRetryHide = false
		return true
	}
	f.trayRetryAt = time.Now().Add(2 * time.Second)
	f.trayRetryHide = wantsHidden
	return false
}
func (f *fullWindow) retryFullTray(now time.Time) {
	if f.trayRetryAt.IsZero() || now.Before(f.trayRetryAt) {
		return
	}
	hidden := f.trayRetryHide
	if f.registerTray(hidden) && hidden {
		iconic, _, _ := trayUser.NewProc("IsIconic").Call(f.h)
		if iconic != 0 {
			trayUser.NewProc("ShowWindow").Call(f.h, fullHide)
		}
	}
}

// The first ShowWindow may honor the shortcut's inherited minimized show
// state instead of SW_RESTORE. An explicit user action consumes that state
// and retries once if Windows still reports a hidden or minimized window.
func revealFull(show func(uintptr), stillHidden func() bool, focus func()) {
	show(fullRestore)
	if stillHidden() {
		show(fullRestore)
	}
	focus()
}
func revealFullHWND(h uintptr) {
	revealFull(func(mode uintptr) { trayUser.NewProc("ShowWindow").Call(h, mode) }, func() bool {
		visible, _, _ := trayUser.NewProc("IsWindowVisible").Call(h)
		iconic, _, _ := trayUser.NewProc("IsIconic").Call(h)
		return visible == 0 || iconic != 0
	}, func() { trayUser.NewProc("SetForegroundWindow").Call(h) })
}
func (f *fullWindow) restoreFullPanel() {
	f.trayRetryHide = false
	revealFullHWND(f.h)
}
func requestExistingFull(h uintptr) {
	// Transfer foreground permission when Windows permits it. The window's own
	// thread clears any pending tray fallback before restoring its panel.
	var pid uint32
	trayUser.NewProc("GetWindowThreadProcessId").Call(h, uintptr(unsafe.Pointer(&pid)))
	if pid != 0 {
		trayUser.NewProc("AllowSetForegroundWindow").Call(uintptr(pid))
	}
	if ok, _, _ := trayUser.NewProc("PostMessageW").Call(h, fullActivateMsg, 0, 0); ok == 0 {
		revealFullHWND(h)
	}
}
func (f *fullWindow) hideToTray() {
	f.menu = nil
	trayUser.NewProc("ShowWindow").Call(f.h, fullStartVisibility(true, f.registerTray(true)))
}
func (f *fullWindow) invalidate() {
	if f.h == 0 {
		return
	}
	trayUser.NewProc("InvalidateRect").Call(f.h, 0, 0)
}
func (f *fullWindow) start(id int) { f.startFor(id, "") }
func (f *fullWindow) startFor(id int, target string) {
	if id == ReauthorizeGoogle || id == RetryGoogleConfig {
		found := false
		for _, d := range f.view.Drives {
			if d.Letter == f.selected && target != "" && ((id == ReauthorizeGoogle && target == d.GoogleTarget) || (id == RetryGoogleConfig && target == d.GoogleConfigTarget)) && !d.Microsoft && !d.Dropbox && !d.Shared {
				found = true
				break
			}
		}
		if !found {
			return
		}
	}
	if id == 604 {
		f.openSelected()
		return
	}
	if f.busy {
		if id != 0 && f.progress == "" && f.pending.Command == 0 {
			f.pending = FullAction{Command: id, Letter: f.selected, AccountKey: target}
		}
		return
	}
	act := FullAction{Command: id, Letter: f.selected, AccountKey: target, Upgrade: id == 607 && f.updates.staged != nil}
	if id != 0 {
		f.invalidate()
	}
	haveGoogle := false
	for _, d := range f.view.Drives {
		if !d.Dropbox && !d.Microsoft && !d.Shared {
			haveGoogle = true
		}
	}
	if id == 603 && !f.integrated && !haveGoogle {
		f.busy = true
		act.Path = chooseViewerJSON(f.h, previewVietnamese)
		f.busy = false
		if act.Path == "" {
			return
		}
	}
	if id == ReauthorizeGoogle || id == 603 {
		f.progress = "Hãy chọn tài khoản và xác nhận quyền trong trình duyệt Google."
	}
	if id == 609 {
		f.progress = "Đang tìm bộ nhớ dùng chung…"
	}
	if id == 618 {
		f.progress = "Hãy đăng nhập Dropbox và kiểm tra quyền của rclone."
	}
	if id == 616 {
		f.progress = "Hãy đăng nhập Microsoft và cấp quyền cho rclone."
	}
	if id == 610 {
		if act.Letter == "" {
			return
		}
		msg, title := trayUTF(f.tr("Đồng bộ ổ ")+act.Letter+f.tr(": với thư mục riêng trên máy? Lần đầu tải về các tệp thông thường. Các lần tiếp theo có thể sửa tệp thật trên cả hai phía. Hãy đóng tệp đang sửa và sao lưu trước. Xung đột giữ hai bản.")), trayUTF(f.tr("Bản ngoại tuyến · Đồng bộ hai chiều"))
		f.busy = true
		yes, _, _ := trayUser.NewProc("MessageBoxW").Call(f.h, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x134)
		runtime.KeepAlive(msg)
		runtime.KeepAlive(title)
		f.busy = false
		if yes != 6 {
			return
		}
	}
	if id == 614 {
		if act.Letter == "" {
			return
		}
		msg, title := trayUTF(f.tr("Tự đồng bộ thư mục ngoại tuyến của ổ ")+act.Letter+f.tr(": mỗi 5 phút khi ứng dụng đang chạy? Tệp mới và thay đổi được tải lên Drive và tải về máy. Có thể tốn băng thông. Đóng tệp khi sửa xong.\r\n\r\nChọn Có (Yes) để bật, Không (No) để tắt hoặc Hủy (Cancel) để giữ nguyên.")), trayUTF(f.tr("Tự đồng bộ hai chiều · ")+act.Letter+":")
		f.busy = true
		choice, _, _ := trayUser.NewProc("MessageBoxW").Call(f.h, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x233)
		runtime.KeepAlive(msg)
		runtime.KeepAlive(title)
		f.busy = false
		switch choice {
		case 6:
			act.Command = 614
		case 7:
			act.Command = 615
		default:
			return
		}
	}
	if id == 607 {
		clear(f.waiting)
		f.progress = "Đang kiểm tra hàng đợi trước khi thoát…"
	}
	f.busy = true
	if id == 1 {
		f.progress = "Đang kiểm tra phiên đăng nhập…"
	}
	if id == 605 {
		f.progress = "Đang kết nối lại…"
	}
	if id == 606 {
		f.progress = "Đang kiểm tra tệp chờ tải lên…"
	}
	if id == 1 {
		ch, h := f.result, f.h
		act.Update = func(v FullView) {
			ch <- v
			if h != 0 {
				trayUser.NewProc("PostMessageW").Call(h, 0x8042, 0, 0)
			}
		}
	}
	go func() {
		f.result <- f.run(act)
		if f.h != 0 {
			trayUser.NewProc("PostMessageW").Call(f.h, 0x8042, 0, 0)
		}
	}()
}

func (f *fullWindow) tick() {
	f.retryFullTray(time.Now())
	f.updateTick()
	select {
	case letter := <-f.openResult:
		if letter != "" {
			f.view.Status = "Chưa mở được ổ đĩa."
			f.invalidate()
		}
	case v := <-f.result:
		if v.Partial {
			f.view = v
			f.resumeOpens()
			f.invalidate()
			return
		}
		f.busy = false
		f.scheduleRefresh(v, time.Now())
		f.finishUpdate(v.Exit)
		if v.Exit {
			trayUser.NewProc("DestroyWindow").Call(f.h)
			return
		}
		if f.progress != "" || !reflect.DeepEqual(v, f.view) {
			f.invalidate()
		}
		f.progress = ""
		f.view = v
		if v.Owner != "" && len(v.Choices) == 0 {
			for i, d := range v.Drives {
				if d.Letter == v.Owner {
					f.page = i / 2
					f.focus = firstCard + i%2
				}
			}
		}
		f.syncExplorer(v.Drives)
		if v.DuplicateOne != "" && f.h != 0 {
			f.busy = true
			msg := trayUTF(strings.Replace([]string{"Tài khoản này đã kết nối ở ổ %s. Bạn muốn chọn một tài khoản Microsoft khác?", "This account is already connected as drive %s. Choose a different Microsoft account?", "此账号已连接到 %s 盘。是否选择其他 Microsoft 账号？", "このアカウントはドライブ %s に接続済みです。別のMicrosoftアカウントを選びますか？", "이 계정은 이미 %s 드라이브에 연결되어 있습니다. 다른 Microsoft 계정을 선택할까요?"}[f.lang], "%s", v.DuplicateOne, 1))
			title := trayUTF("HND CloudDrive · OneDrive")
			answer, _, _ := trayUser.NewProc("MessageBoxW").Call(f.h, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x24)
			runtime.KeepAlive(msg)
			runtime.KeepAlive(title)
			f.busy = false
			if answer == 6 {
				f.start(616)
			}
		}
		f.resumeOpens()
		if f.page*2 >= len(v.Drives) {
			f.page = 0
		}
		if f.menu != nil && f.menu.letter != "" {
			found := false
			for _, d := range v.Drives {
				if d.Letter == f.menu.letter {
					found = true
				}
			}
			if !found {
				f.menu = nil
			}
		}
		if len(v.Choices) > 0 {
			f.busy = true
			choice := f.shareMenu(v.Choices)
			if choice > 0 {
				go func() { f.result <- f.run(FullAction{Letter: v.Owner, Command: 999 + choice}) }()
			} else {
				f.busy = false
			}
		}
		if !f.busy && f.pending.Command != 0 {
			act := f.pending
			f.pending = FullAction{}
			f.selected = act.Letter
			f.startFor(act.Command, act.AccountKey)
		}
	default:
		if !f.busy && f.view.refreshDue(f.next, time.Now()) {
			f.start(0)
		}
	}
}
func fullWindowProc(h uintptr, msg uint32, w, l uintptr) uintptr {
	if f := fullActive; f != nil && f.h == h {
		x, y := int(int16(l)), int(int16(l>>16))
		switch msg {
		case fullExplorerMsg:
			return f.explorerAction(w, l)
		case fullExplorerMsg + 1:
			f.providerMenu()
			return 0
		case fullActivateMsg:
			f.restoreFullPanel()
			return 0
		case 0x0f:
			f.paint()
			return 0
		case 0x14:
			return 1
		case 0x113, 0x8042:
			f.tick()
			return 0
		case 0x8058:
			if w == 1 && l == 0x405 && f.updates.available.Version != "" {
				f.restoreFullPanel()
				if !f.about && f.menu == nil {
					f.updateMenu()
				}
				return 0
			}
			if w == 1 && (l == 0x202 || l == 0x205 || l == 0x203) {
				f.restoreFullPanel()
				if l == 0x205 && !f.busy {
					f.appMenu()
					f.invalidate()
				}
			}
			return 0
		case f.taskbar:
			if f.taskbar != 0 {
				visible, _, _ := trayUser.NewProc("IsWindowVisible").Call(h)
				hidden := visible == 0 || f.trayRetryHide
				if f.registerTray(hidden) {
					if hidden && visible != 0 {
						iconic, _, _ := trayUser.NewProc("IsIconic").Call(h)
						if iconic != 0 {
							trayUser.NewProc("ShowWindow").Call(h, fullHide)
						}
					}
				} else if visible == 0 {
					trayUser.NewProc("ShowWindow").Call(h, fullMinNoActivate)
				}
			}
			return 0
		case 0x112:
			if w&0xfff0 == 0xf020 {
				f.hideToTray()
				return 0
			}
		case 0x10:
			f.hideToTray()
			return 0
		case 2:
			trayCallNotify(2, &f.notify)
			trayUser.NewProc("PostQuitMessage").Call(0)
			return 0
		case 0x200:
			k := f.hit(x, y)
			if k != f.hover {
				f.hover = k
				f.invalidate()
			}
			if k != 0 {
				cursor, _, _ := trayUser.NewProc("LoadCursorW").Call(0, 32649)
				trayUser.NewProc("SetCursor").Call(cursor)
			}
			return 0
		case 0x201:
			if !f.about && f.menu == nil && f.hit(x, y) == 0 && y < 64 {
				trayUser.NewProc("ReleaseCapture").Call()
				trayUser.NewProc("SendMessageW").Call(h, 0xa1, 2, 0)
				return 0
			}
		case 0x202:
			f.click(x, y, false)
			return 0
		case 0x203:
			if !f.about && f.menu == nil {
				id := f.hit(x, y)
				if d, ok := f.card(id); ok && id <= secondCard {
					f.open(d)
				}
			}
			return 0
		case 0x204:
			return 0
		case 0x205:
			f.click(x, y, true)
			return 0
		case 0x100:
			f.keyboard(int(w))
			return 0
		case 0x104:
			if w == 121 {
				f.keyboard(121)
				return 0
			}
		case 0x20a:
			if f.menu == nil && !f.about {
				if int16(w>>16) < 0 {
					f.changePage(1)
				} else {
					f.changePage(-1)
				}
			}
			return 0
		case 0x06:
			if w&0xffff == 0 {
				f.menu = nil
				f.hover = 0
				f.invalidate()
			}
		}
	}
	r, _, _ := trayDef.Call(h, uintptr(msg), w, l)
	return r
}
func RunFullPanel(title, version, stamp string, integrated, background bool, run func(FullAction) FullView) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// Register before the mutex defer so Setup sees a clean shutdown.
	var setup *previewupdate.Package
	var launchError string
	defer func() {
		if setup != nil && setup.Launch() != nil {
			msg, title := trayUTF(launchError), trayUTF("HND CloudDrive")
			trayUser.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x10)
			runtime.KeepAlive(msg)
			runtime.KeepAlive(title)
		}
	}()
	mutex, e := windows.CreateMutex(nil, false, trayUTF("Local\\"+fullClass))
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	name := trayUTF(fullClass)
	if errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
		restoreExistingFull(background, func() {
			h, _, _ := trayUser.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(name)), 0)
			runtime.KeepAlive(name)
			if h != 0 {
				requestExistingFull(h)
			}
		})
		return nil
	}
	if e != nil {
		return e
	}
	instance, _, _ := trayKernel.NewProc("GetModuleHandleW").Call(0)
	cursor, _, _ := trayUser.NewProc("LoadCursorW").Call(0, 32512)
	big, _, _ := trayUser.NewProc("LoadImageW").Call(instance, 1, 1, 32, 32, 0x8000)
	small, _, _ := trayUser.NewProc("LoadImageW").Call(instance, 1, 1, 16, 16, 0x8000)
	class := trayClass{Size: uint32(unsafe.Sizeof(trayClass{})), Proc: fullProc, Style: 0x20008, Icon: big, SmallIcon: small, Instance: instance, Name: name, Cursor: cursor, Brush: 16}
	if atom, _, _ := trayUser.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return errors.New("class")
	}
	defer runtime.KeepAlive(name)

	var area panelRect
	trayUser.NewProc("SystemParametersInfoW").Call(48, 0, uintptr(unsafe.Pointer(&area)), 0)
	x := (int(area.right+area.left) - panelW) / 2
	y := (int(area.top+area.bottom) - panelH) / 2
	h := wuCreateWindow(fullClass, title, 0x800a0000, max(0, x), max(0, y), panelW, panelH, 0, 0, instance)
	if h == 0 {
		return errors.New("window")
	}
	f := &fullWindow{lang: savedLanguage(), h: h, integrated: integrated, run: run, result: make(chan FullView, 24), version: version, stamp: stamp}
	if err := f.images.load(); err != nil {
		trayUser.NewProc("DestroyWindow").Call(h)
		return err
	}
	region, _, _ := panelGDI.NewProc("CreateRoundRectRgn").Call(0, 0, panelW+1, panelH+1, 46, 46)
	if region != 0 {
		if ok, _, _ := trayUser.NewProc("SetWindowRgn").Call(h, region, 1); ok == 0 {
			panelGDI.NewProc("DeleteObject").Call(region)
		}
	}
	fullActive = f
	taskbar := trayUTF("TaskbarCreated")
	id, _, _ := trayUser.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(taskbar)))
	runtime.KeepAlive(taskbar)
	f.taskbar = uint32(id)
	f.notify = trayNotify{Size: uint32(unsafe.Sizeof(trayNotify{})), Window: h, ID: 1, Flags: 7, Callback: 0x8058, Icon: small}
	f.updates = panelUpdates{onExit: &setup, original: small, next: time.Now().Add(5 * time.Second)}
	defer f.updates.close()
	defer func() { launchError = f.tr("Không mở được bộ cài. Hãy mở lại HND CloudDrive.") }()
	traySetTip(&f.notify, "HND CloudDrive")
	defer f.syncExplorer(nil)
	defer func() { fullActive = nil }()
	trayUser.NewProc("SetTimer").Call(h, 1, 250, 0)
	startFullWindow(background, f.registerTray, func(mode uintptr) {
		if mode == fullShow {
			f.restoreFullPanel()
		} else {
			trayUser.NewProc("ShowWindow").Call(h, mode)
		}
	}, f.start)
	var m trayMsg
	for {
		n, _, _ := trayUser.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(n) <= 0 {
			return nil
		}

		trayUser.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&m)))
		trayUser.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
	}
}
func (f *fullWindow) shareMenu(names []string) int {
	menu, _, _ := trayUser.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return 0
	}
	defer trayUser.NewProc("DestroyMenu").Call(menu)
	for i, n := range names {
		if i == 0 {
			n = f.tr(n)
		}
		if !trayAppend(menu, 0, uintptr(i+1), strings.TrimSpace(n)) {
			return 0
		}
	}
	var bounds struct{ left, top, right, bottom int32 }
	ok, _, _ := trayUser.NewProc("GetWindowRect").Call(f.h, uintptr(unsafe.Pointer(&bounds)))
	if ok == 0 {
		return 0
	}
	id, _, _ := trayUser.NewProc("TrackPopupMenu").Call(menu, 0x180, uintptr(bounds.left+90), uintptr(bounds.top+100), 0, f.h, 0)
	return int(id)
}

// Poll locally while a new mount starts. Stop the fast loop even if a
// broken driver never becomes ready. Ready drives retain normal cadence.
func (f *fullWindow) scheduleRefresh(v FullView, now time.Time) {
	f.next = now.Add(3 * time.Second)
	waiting := false
	for _, d := range v.Drives {
		if !d.Mounted || d.Ready || d.MountDone == nil {
			continue
		}
		waiting = true
		fresh := true
		for _, old := range f.view.Drives {
			if old.MountDone == d.MountDone {
				fresh = false
				break
			}
		}
		if fresh {
			f.fastUntil = now.Add(5 * time.Second)
		}
	}
	if waiting && now.Before(f.fastUntil) {
		f.next = now.Add(200 * time.Millisecond)
	}
}

func (v FullView) refreshDue(next, now time.Time) bool {
	select {
	case <-v.Refresh:
		return true
	default:
		return now.After(next)
	}
}
