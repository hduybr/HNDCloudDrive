//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

const trayMessage = 0x8001
const trayStatusMessage = 0x8002
const trayDoneMessage = 0x8003
const startupKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
const startupValue = "HNDCloudDrivePreview"

var trayUser = windows.NewLazySystemDLL("user32.dll")
var trayShell = windows.NewLazySystemDLL("shell32.dll")
var trayKernel = windows.NewLazySystemDLL("kernel32.dll")
var shellNotify = trayShell.NewProc("Shell_NotifyIconW")
var trayDef = trayUser.NewProc("DefWindowProcW")
var trayPost = trayUser.NewProc("PostMessageW")
var trayWindows sync.Map
var trayWndProc = syscall.NewCallback(trayWindowProc)

type trayClass struct {
	Size, Style                   uint32
	Proc                          uintptr
	ClassExtra, WindowExtra       int32
	Instance, Icon, Cursor, Brush uintptr
	Menu, Name                    *uint16
	SmallIcon                     uintptr
}
type trayPoint struct{ X, Y int32 }
type trayMsg struct {
	Window  uintptr
	Message uint32
	W, L    uintptr
	Time    uint32
	Point   trayPoint
	Private uint32
}
type trayNotify struct {
	Size                uint32
	Window              uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	Title               [64]uint16
	InfoFlags           uint32
	GUID                [16]byte
	BalloonIcon         uintptr
}
type trayStatus struct {
	Text   string
	Report WorkerReport
}
type TrayReport struct {
	Worker                                                                    WorkerReport
	IconAdded, Version4, MenuBuilt, StatusUpdated, IconRemoved, WorkerStopped bool
}
type trayApp struct {
	hwnd, taskbarMessage uintptr
	notify               trayNotify
	latest               atomic.Value
	current              string
	report               TrayReport
	cancel               context.CancelFunc
	workspace, command   string
	startupName          string
	validateFolder       func() error
	localReport          *atomic.Value               // path to an already-created on-device review report
	rescueLocal          func() (string, int, error) // explicit user-confirmed local-only recovery
	rescueActive         *atomic.Bool
	rescueWait           *sync.WaitGroup

	test     bool
	readonly bool
	twoWay   bool // bound primary Google Z: sync, not an additional view-only account

	unified bool
}

func trayUTF(s string) *uint16 { v, _ := windows.UTF16PtrFromString(s); return v }
func traySetTip(n *trayNotify, text string) {
	clear(n.Tip[:])
	chars, _ := windows.UTF16FromString(text)
	if len(chars) > len(n.Tip) {
		chars = chars[:len(n.Tip)-1]
	}
	copy(n.Tip[:], chars)
}
func trayCallNotify(op uintptr, n *trayNotify) bool {
	ok, _, _ := shellNotify.Call(op, uintptr(unsafe.Pointer(n)))
	runtime.KeepAlive(n)
	return ok != 0
}
func (a *trayApp) addIcon() error {
	a.notify.Flags = 0x87 // MESSAGE, ICON, TIP, SHOWTIP
	traySetTip(&a.notify, a.current)
	if !trayCallNotify(0, &a.notify) {
		return errors.New("Windows notification icon could not be added")
	}
	a.report.IconAdded = true
	a.notify.Version = 4
	a.report.Version4 = trayCallNotify(4, &a.notify)
	if !a.report.Version4 {
		trayCallNotify(2, &a.notify)
		return errors.New("Windows notification version 4 unavailable")
	}
	return nil
}
func (a *trayApp) update() {
	st := a.latest.Load().(trayStatus)
	a.report.Worker = st.Report
	if st.Text == a.current {
		return
	}
	a.current = st.Text
	a.notify.Flags = 0x84
	traySetTip(&a.notify, a.current)
	if trayCallNotify(1, &a.notify) {
		a.report.StatusUpdated = true
	}
}
func startupCommand(exe, config string) (string, error) {
	return startupCommandFor(exe, config, "--worker-tray")
}
func startupCommandFor(exe, config, action string) (string, error) {
	if action != "--worker-tray" && action != "--worker-native-tray" && action != "--worker-app" && action != "--worker-my-drive-view" {
		return "", errors.New("invalid startup action")
	}

	if !filepath.IsAbs(exe) || !filepath.IsAbs(config) || strings.ContainsAny(exe+config, "\x00\r\n") {
		return "", errors.New("absolute application and OAuth paths required")
	}
	if !strings.EqualFold(filepath.Ext(exe), ".exe") {
		return "", errors.New("invalid startup executable")
	}
	for _, p := range []string{exe, config} {
		if st, e := os.Stat(p); e != nil || !st.Mode().IsRegular() {
			return "", errors.New("startup file unavailable")
		}
	}
	cmd := syscall.EscapeArg(exe) + " " + action + " " + syscall.EscapeArg(config)
	if len(cmd) > 260 {
		return "", errors.New("startup command too long")
	}
	return cmd, nil
}
func startupState(key registry.Key, name, command string) (bool, error) {
	v, _, e := key.GetStringValue(name)
	if errors.Is(e, registry.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if v != command {
		return false, errors.New("existing startup entry belongs to another installation")
	}
	return true, nil
}
func startupSet(key registry.Key, name, command string, enable bool) error {
	enabled, e := startupState(key, name, command)
	if e != nil {
		return e
	}
	if enable && !enabled {
		return key.SetStringValue(name, command)
	}
	if !enable && enabled {
		return key.DeleteValue(name)
	}
	return nil
}
func (a *trayApp) startupEnabled() (bool, error) {
	k, e := registry.OpenKey(registry.CURRENT_USER, startupKeyPath, registry.QUERY_VALUE)
	if errors.Is(e, registry.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	defer k.Close()
	return startupState(k, a.startupName, a.command)
}
func (a *trayApp) toggleStartup() error {
	if a.test {
		return errors.New("startup not modified by tray test")
	}
	k, _, e := registry.CreateKey(registry.CURRENT_USER, startupKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if e != nil {
		return e
	}
	defer k.Close()
	enabled, e := startupState(k, a.startupName, a.command)
	if e != nil {
		return e
	}
	return startupSet(k, a.startupName, a.command, !enabled)
}
func trayAppend(menu uintptr, flags, id uintptr, label string) bool {
	p := trayUTF(label)
	ok, _, _ := trayUser.NewProc("AppendMenuW").Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
	return ok != 0
}
func (a *trayApp) menu() (uintptr, error) {
	menu, _, _ := trayUser.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return 0, errors.New("tray menu creation failed")
	}
	enabled, e := a.startupEnabled()
	flags := uintptr(0)
	if e != nil || a.test {
		flags |= 3
	}
	if enabled {
		flags |= 8
	}
	openLabel := "Mở thư mục thử nghiệm"
	if a.readonly {
		openLabel = "Mở Google Drive"
		if a.twoWay {
			openLabel = "Mở Google Drive (đồng bộ hai chiều)"
		}
	}
	if a.readonly && !a.twoWay {
		// Other Google accounts are still viewing-only. The primary Z:
		// two-way app may opt in to launch automatically at Windows login.
		flags |= 3
	}
	if !trayAppend(menu, 3, 0, a.current) || !trayAppend(menu, 0x800, 0, "") || !trayAppend(menu, 0, 1, openLabel) || !trayAppend(menu, flags, 2, "Khởi động cùng Windows") || !trayAppend(menu, 0x800, 0, "") || !trayAppend(menu, 0, 3, "Thoát") {
		trayUser.NewProc("DestroyMenu").Call(menu)
		return 0, errors.New("tray menu item failed")
	}
	if a.unified && !trayAppend(menu, 0, 4, "Thông tin đồng bộ và khôi phục") {
		trayUser.NewProc("DestroyMenu").Call(menu)
		return 0, errors.New("status menu creation failed")
	}
	if a.unified && !a.readonly && !trayAppend(menu, 0, 5, "Mở Google Drive (ổ Z:)") {
		trayUser.NewProc("DestroyMenu").Call(menu)
		return 0, errors.New("My Drive viewer menu creation failed")
	}
	if a.readonly && !trayAppend(menu, 0, 6, "Dung lượng tài khoản Google") {
		trayUser.NewProc("DestroyMenu").Call(menu)
		return 0, errors.New("Google account storage menu creation failed")
	}
	if !a.test && !trayAppend(menu, 0, 7, "Thêm tài khoản Google…") {
		trayUser.NewProc("DestroyMenu").Call(menu)
		return 0, errors.New("add Google account menu creation failed")
	}
	if a.readonly && !trayAppend(menu, 0, 8, "Xem báo cáo tệp chưa đồng bộ") {
		trayUser.NewProc("DestroyMenu").Call(menu)
		return 0, errors.New("personal local review menu creation failed")
	}
	needsRecovery := false
	if a.localReport != nil {
		if value, ok := a.localReport.Load().(string); ok && value != "" {
			needsRecovery = true
		}
	}
	if a.readonly && !a.test && needsRecovery && a.rescueLocal != nil && !trayAppend(menu, 0, 9, "Khôi phục tệp cục bộ cần xử lý…") {
		trayUser.NewProc("DestroyMenu").Call(menu)
		return 0, errors.New("local recovery command creation failed")
	}
	a.report.MenuBuilt = true
	return menu, nil
}
func (a *trayApp) openFolder() {
	if a.test {
		return
	}
	if a.validateFolder == nil {
		return
	}
	if e := a.validateFolder(); e != nil {
		a.showError("Thư mục chưa sẵn sàng. Dữ liệu được giữ nguyên.")
		return
	}
	if e := exec.Command("explorer.exe", a.workspace).Start(); e != nil {
		a.showError("Không thể mở thư mục Cloud Files.")
	}
}
func (a *trayApp) showError(message string) {
	msg, title := trayUTF(message), trayUTF("HND CloudDrive Preview")
	trayUser.NewProc("MessageBoxW").Call(a.hwnd, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x30)
	runtime.KeepAlive(msg)
	runtime.KeepAlive(title)
}
func (a *trayApp) showDetails(message string) {
	msg, title := trayUTF(message), trayUTF("HND CloudDrive")
	trayUser.NewProc("MessageBoxW").Call(a.hwnd, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x40)
	runtime.KeepAlive(msg)
	runtime.KeepAlive(title)
}
func (a *trayApp) showMenu(w uintptr) {
	menu, e := a.menu()
	if e != nil {
		return
	}
	defer trayUser.NewProc("DestroyMenu").Call(menu)
	x, y := int32(int16(w&0xffff)), int32(int16((w>>16)&0xffff))
	if x == -1 && y == -1 {
		var p trayPoint
		trayUser.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p)))
		x, y = p.X, p.Y
	}
	trayUser.NewProc("SetForegroundWindow").Call(a.hwnd)
	id, _, _ := trayUser.NewProc("TrackPopupMenu").Call(menu, 0x102, uintptr(x), uintptr(y), 0, a.hwnd, 0)
	trayPost.Call(a.hwnd, 0, 0, 0)
	switch id {
	case 1:
		a.openFolder()
	case 2:
		if e = a.toggleStartup(); e != nil {
			a.showError("Không thể đổi tùy chọn khởi động. Mục cũ được giữ nguyên.")
		}
	case 3:
		a.cancel()
	case 5:
		if !a.test && a.unified && !a.readonly {
			exe, e := os.Executable()
			if e != nil || exec.Command(exe, "--view-my-drive").Start() != nil {
				a.showError("Không thể mở ổ Google Drive. Tệp đã đồng bộ và tác vụ chờ được giữ nguyên.")
			}
		}
	case 9:
		if a.readonly && !a.test && a.rescueLocal != nil {
			msg := trayUTF("Bạn muốn sao lưu các tệp chưa đồng bộ ra thư mục KHÔI PHỤC RIÊNG rồi chuyển bản gốc ra khỏi ổ Google chỉ xem?\n\nỨng dụng sẽ giữ HAI bản trên máy và kiểm tra SHA-256. Không tải lên hoặc xóa tệp trên Google.\n\nChỉ thực hiện khi bạn muốn chuyển tệp cục bộ chưa được đồng bộ để My Drive có thể cập nhật lại.")
			title := trayUTF("HND CloudDrive — xác nhận sao lưu và chuyển bản gốc")
			result, _, _ := trayUser.NewProc("MessageBoxW").Call(a.hwnd, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x134)
			runtime.KeepAlive(msg)
			runtime.KeepAlive(title)
			if result == 6 && a.rescueActive != nil && a.rescueWait != nil {
				if !a.rescueActive.CompareAndSwap(false, true) {
					a.showError("Đang sao lưu tệp cục bộ, vui lòng kiểm tra thư mục Recovery.")
					break
				}
				a.rescueWait.Add(1) // begins before the worker can shut down
				go func() {
					defer a.rescueWait.Done()
					defer a.rescueActive.Store(false)
					where, count, e := a.rescueLocal()
					if e != nil {
						a.showError("Không thể hoàn tất khôi phục an toàn. Dữ liệu hiện tại được giữ nguyên. Xem báo cáo cục bộ và thư mục Recovery nếu đã được tạo.")
						return
					}
					if e = exec.Command("explorer.exe", where).Start(); e != nil {
						a.showError("Tệp đã sao lưu nhưng không mở được thư mục Recovery.")
						return
					}
					a.showDetails(fmt.Sprintf("Đã sao lưu và tách %d tệp cục bộ. Bản gốc và bản sao đã kiểm tra được giữ trong thư mục Recovery vừa mở. My Drive sẽ tự kiểm tra lại trước khi cập nhật.", count))
				}()
			}
		}
	case 8:
		if a.readonly && !a.test {
			var path string
			if a.localReport != nil {
				if v := a.localReport.Load(); v != nil {
					path, _ = v.(string)
				}
			}
			if path == "" {
				a.showDetails("Chưa phát hiện tệp cục bộ khác danh mục Google. Nếu vừa chỉnh sửa tệp, hãy xem lại trạng thái đồng bộ.")
			} else if e := exec.Command("notepad.exe", path).Start(); e != nil {
				a.showError("Không mở được báo cáo cục bộ. Không xóa dữ liệu để xử lý lỗi.")
			}
		}
	case 7:
		if !a.test {
			exe, appErr := os.Executable()
			if appErr != nil {
				a.showError("Không thể mở trình thêm tài khoản.")
			} else if appErr = exec.Command(exe, "--add-google-account").Start(); appErr != nil {
				a.showError("Không thể mở trình thêm tài khoản.")
			}
		}
	case 6:
		if a.readonly {
			st := a.latest.Load().(trayStatus)
			line := st.Report.CloudQuota
			if line == "" {
				line = "Chưa lấy được dung lượng Google Drive; xem lại kết nối mạng."
			}
			a.showDetails(st.Text + "\n\n" + line + "\n\nDung lượng của tài khoản Google, không phải dung lượng SSD Windows.")
		}
	case 4:
		st := a.latest.Load().(trayStatus)
		conflictInfo := st.Report.ConflictDetails
		if conflictInfo == "" {
			if st.Report.Conflicts == 0 {
				conflictInfo = "Không có xung đột"
			} else {
				conflictInfo = "Danh sách chi tiết chưa khả dụng"
			}
		}
		a.showDetails(fmt.Sprintf("HND CloudDrive — bản thử nghiệm\n\n%s\n\nThay đổi chờ: %d\nXung đột: %d\nMục tạm hoãn: %d\nGhim offline: %d tệp (%d sẵn sàng, %d chờ tải)\n\nTệp xung đột:\n%s\n\nCác bản chưa đồng bộ và xung đột được giữ nguyên. Không xóa dữ liệu để giải quyết lỗi.", st.Text, st.Report.Pending, st.Report.Conflicts, st.Report.Deferred, st.Report.Pinned, st.Report.PinnedReady, st.Report.PinnedWaiting, conflictInfo))
	}
}
func trayWindowProc(hwnd uintptr, msg uint32, w, l uintptr) uintptr {
	if v, ok := trayWindows.Load(hwnd); ok {
		a := v.(*trayApp)
		if uintptr(msg) == a.taskbarMessage && msg != 0 {
			_ = a.addIcon()
			return 0
		}
		switch msg {
		case trayMessage:
			switch l & 0xffff {
			case 0x7b:
				a.showMenu(w)
			case 0x400, 0x401:
				a.openFolder()
			}
			return 0
		case trayStatusMessage:
			a.update()
			return 0
		case trayDoneMessage:
			trayUser.NewProc("PostQuitMessage").Call(0)
			return 0
		case 0x10:
			a.cancel()
			return 0
		case 0x11:
			a.cancel()
			return 1 // WM_QUERYENDSESSION
		case 0x16:
			if w != 0 {
				a.cancel()
			}
			return 0
		}
	}
	r, _, _ := trayDef.Call(hwnd, uintptr(msg), w, l)
	return r
}
func statusText(r WorkerReport, phase string) string {
	switch phase {
	case "starting":
		return "HND CloudDrive Preview — Đang kết nối"
	case "working":
		return fmt.Sprintf("HND CloudDrive Preview — Đang đồng bộ (%d chờ)", r.Pending)
	case "deferred":
		return fmt.Sprintf("HND CloudDrive Preview — Tạm hoãn, %d chờ", r.Pending)
	}
	if r.Conflicts > 0 {
		return fmt.Sprintf("HND CloudDrive Preview — %d xung đột, %d chờ", r.Conflicts, r.Pending)
	}
	if r.Pending > 0 {
		return fmt.Sprintf("HND CloudDrive Preview — %d thay đổi chờ", r.Pending)
	}
	return "HND CloudDrive Preview — Đã đồng bộ file mẫu"
}

// Native GUI and worker share one process and one persistent queue owner.
// All shell operations are on the UI thread. The background worker reports
// immutable status snapshots; no network or filesystem sync on the UI thread.
func RunWorkerTray(ctx context.Context, c *drive.Client, s *auth.WindowsStore, dir, config string, test bool) (out TrayReport, err error) {
	lease, err := acquirePreview(dir)
	if err != nil {
		return out, err
	}
	defer lease.Close()
	w, err := openWorker(dir, c, s)
	if err != nil {
		return out, err
	}
	return runTray(ctx, w, config, test, "--worker-tray", startupValue, func() error { return privateDir(w.local.root) }, nil)
}

func runTray(ctx context.Context, w *previewWorker, config string, test bool, action, startName string, validate func() error, check func(context.Context) (bool, error)) (out TrayReport, err error) {
	exe, err := os.Executable()
	if err != nil {
		return out, err
	}
	config, err = filepath.Abs(config)
	if err != nil {
		return out, err
	}
	command, err := startupCommandFor(exe, config, action)
	if err != nil {
		return out, err
	}
	a := &trayApp{workspace: w.local.root, command: command, current: statusText(w.report, "starting"), test: test, startupName: startName, validateFolder: validate}
	return runTrayUI(ctx, a, trayStatus{a.current, w.report}, func(workCtx context.Context, publish func(trayStatus)) error {
		w.onStatus = func(r WorkerReport, phase string) { publish(trayStatus{statusText(r, phase), r}) }
		var stop func() (bool, error)
		if test {
			stop = func() (bool, error) {
				if w.report.Cycles == 0 {
					return false, nil
				}
				if check != nil {
					return check(workCtx)
				}
				return true, nil
			}
		}
		return w.run(workCtx, false, stop)
	})
}

func runTrayUI(ctx context.Context, a *trayApp, initial trayStatus, work func(context.Context, func(trayStatus)) error) (out TrayReport, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.cancel = cancel
	a.current = initial.Text
	a.latest.Store(initial)
	defer func() { out = a.report }()
	instance, _, _ := trayKernel.NewProc("GetModuleHandleW").Call(0)
	icon, _, _ := trayUser.NewProc("LoadIconW").Call(0, 32512)
	name := trayUTF("HNDCloudDrivePreview15")
	cls := trayClass{Size: uint32(unsafe.Sizeof(trayClass{})), Proc: trayWndProc, Instance: instance, Icon: icon, Name: name, SmallIcon: icon}
	atom, _, _ := trayUser.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&cls)))
	runtime.KeepAlive(name)
	if atom == 0 {
		return out, errors.New("tray window class registration failed")
	}
	defer trayUser.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(name)), instance)
	hwnd, _, _ := trayUser.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(name)), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	runtime.KeepAlive(name)
	if hwnd == 0 {
		return out, errors.New("tray window creation failed")
	}
	a.hwnd = hwnd
	trayWindows.Store(hwnd, a)
	defer func() { trayWindows.Delete(hwnd); trayUser.NewProc("DestroyWindow").Call(hwnd) }()
	taskbar := trayUTF("TaskbarCreated")
	a.taskbarMessage, _, _ = trayUser.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(taskbar)))
	runtime.KeepAlive(taskbar)
	a.notify = trayNotify{Size: uint32(unsafe.Sizeof(trayNotify{})), Window: hwnd, ID: 1, Callback: trayMessage, Icon: icon}
	if err = a.addIcon(); err != nil {
		return out, err
	}
	defer func() { a.report.IconRemoved = trayCallNotify(2, &a.notify) }()
	menu, err := a.menu()
	if err != nil {
		return out, err
	}
	trayUser.NewProc("DestroyMenu").Call(menu)
	done := make(chan error, 1)
	publish := func(st trayStatus) { a.latest.Store(st); trayPost.Call(hwnd, trayStatusMessage, 0, 0) }
	go func() {
		e := work(workCtx, publish)
		if errors.Is(e, context.Canceled) {
			e = nil
		}
		done <- e
		trayPost.Call(hwnd, trayDoneMessage, 0, 0)
	}()
	var message trayMsg
	for {
		v, _, _ := trayUser.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(v) == -1 {
			err = errors.New("tray message loop failed")
			break
		}
		if v == 0 {
			break
		}
		trayUser.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&message)))
		trayUser.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&message)))
	}
	cancel()
	err = errors.Join(err, <-done)
	a.update()
	a.report.WorkerStopped = true
	if a.test && (a.report.Worker.Cycles == 0 || !a.report.StatusUpdated) {
		err = errors.Join(err, errors.New("tray did not observe a successful worker cycle"))
	}
	return out, err
}
