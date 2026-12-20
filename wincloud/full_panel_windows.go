//go:build windows && amd64

package wincloud

import (
	"errors"
	"golang.org/x/sys/windows"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

const fullClass = "HNDCloudDriveFull"

type FullAction struct {
	Command      int
	Letter, Path string
}
type FullView struct {
	Rows   []string
	Status string
	Exit   bool
}
type fullWindow struct {
	h        uintptr
	controls map[int]uintptr
	run      func(FullAction) FullView
	rows     []string
	result   chan FullView
	busy     bool
	next     time.Time
}

var fullActive *fullWindow
var fullProc = syscall.NewCallback(fullWindowProc)

func (f *fullWindow) send(id, msg int, w, l uintptr) uintptr {
	n, _, _ := trayUser.NewProc("SendMessageW").Call(f.controls[id], uintptr(msg), w, l)
	return n
}
func (f *fullWindow) start(id int) {
	if f.busy {
		return
	}
	act := FullAction{Command: id}
	i := int(f.send(601, 0x188, 0, 0))
	if i >= 0 && i < len(f.rows) {
		act.Letter = f.rows[i][:1]
	}
	if id == 603 && len(f.rows) == 0 {
		act.Path = chooseViewerJSON(f.h, previewVietnamese)
		if act.Path == "" {
			return
		}
	}
	if id == 603 {
		viewText(f.controls[602], "Hãy chọn tài khoản và xác nhận quyền trong trình duyệt Google.")
	}
	if id == 607 {
		viewText(f.controls[602], "Đang kiểm tra hàng đợi trước khi thoát…")
	}
	f.busy = true
	go func() { f.result <- f.run(act) }()
}
func (f *fullWindow) tick() {
	select {
	case v := <-f.result:
		f.busy = false
		f.next = time.Now().Add(3 * time.Second)
		if v.Exit {
			trayUser.NewProc("DestroyWindow").Call(f.h)
			return
		}
		i := int(f.send(601, 0x188, 0, 0))
		if i < 0 || i >= len(v.Rows) {
			i = 0
		}
		f.send(601, 0x184, 0, 0)
		for _, row := range v.Rows {
			p := trayUTF(row)
			f.send(601, 0x180, 0, uintptr(unsafe.Pointer(p)))
			runtime.KeepAlive(p)
		}
		f.rows = v.Rows
		f.send(601, 0x186, uintptr(i), 0)
		viewText(f.controls[602], v.Status)
		if len(f.rows) > 0 {
			viewText(f.controls[603], "+ Thêm tài khoản")
		}
	default:
		if !f.busy && time.Now().After(f.next) {
			f.start(0)
		}
	}
}
func fullWindowProc(h uintptr, msg uint32, w, l uintptr) uintptr {
	if f := fullActive; f != nil && f.h == h {
		switch msg {
		case 0x111:
			id := int(w & 65535)
			if l != 0 && l == f.controls[id] {
				if id >= 603 && id <= 607 && w>>16 == 0 {
					f.start(id)
				}
				if id == 601 && w>>16 == 2 {
					f.start(604)
				}
			}
			return 0
		case 0x113:
			f.tick()
			return 0
		case 0x10:
			trayUser.NewProc("ShowWindow").Call(h, 6)
			return 0
		case 2:
			trayUser.NewProc("PostQuitMessage").Call(0)
			return 0
		}
	}
	r, _, _ := trayDef.Call(h, uintptr(msg), w, l)
	return r
}
func RunFullPanel(title string, run func(FullAction) FullView) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mutex, e := windows.CreateMutex(nil, false, trayUTF("Local\\"+fullClass))
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	name := trayUTF(fullClass)
	if errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
		h, _, _ := trayUser.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(name)), 0)
		runtime.KeepAlive(name)
		if h != 0 {
			trayUser.NewProc("ShowWindow").Call(h, 9)
			trayUser.NewProc("SetForegroundWindow").Call(h)
		}
		return nil
	}
	if e != nil {
		return e
	}
	instance, _, _ := trayKernel.NewProc("GetModuleHandleW").Call(0)
	cursor, _, _ := trayUser.NewProc("LoadCursorW").Call(0, 32512)
	class := trayClass{Size: uint32(unsafe.Sizeof(trayClass{})), Proc: fullProc, Instance: instance, Name: name, Cursor: cursor, Brush: 16}
	if atom, _, _ := trayUser.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return errors.New("class")
	}
	defer runtime.KeepAlive(name)
	h := wuCreateWindow(fullClass, title, 0xca0000, -2147483648, 0, 730, 368, 0, 0, instance)
	if h == 0 {
		return errors.New("window")
	}
	f := &fullWindow{h: h, run: run, result: make(chan FullView, 1), controls: map[int]uintptr{}}
	font, _, _ := windows.NewLazySystemDLL("gdi32.dll").NewProc("GetStockObject").Call(17)
	for _, c := range []struct {
		id                  int
		class, text         string
		x, y, width, height int
		style               uintptr
	}{
		{600, "STATIC", "Google Drive    ·    Chọn tài khoản rồi bấm Mở ổ đĩa, hoặc nhấp đúp vào dòng bên dưới.", 18, 14, 677, 26, 0},
		{601, "LISTBOX", "", 18, 45, 676, 108, 0x00a10101},
		{602, "STATIC", "Đang kiểm tra phiên đăng nhập…", 18, 161, 676, 42, 0},
		{603, "BUTTON", "Đăng nhập Google", 18, 208, 159, 35, 0x10000},
		{604, "BUTTON", "Mở ổ đĩa", 186, 208, 115, 35, 0x10000},
		{605, "BUTTON", "Kết nối lại", 310, 208, 125, 35, 0x10000},
		{606, "BUTTON", "Ngắt ổ", 444, 208, 112, 35, 0x10000},
		{607, "BUTTON", "Thoát ứng dụng", 565, 208, 129, 35, 0x10000},
		{608, "STATIC", "Thay đổi trong ổ đĩa sẽ cập nhật Google Drive, kể cả thao tác xóa. Nút × thu nhỏ cửa sổ.\r\nĐóng tệp đang sửa trước khi ngắt ổ. Dùng nút Thoát ứng dụng để dừng các ổ đĩa.", 18, 260, 678, 55, 0},
	} {
		ctrl := wuCreateWindow(c.class, c.text, 0x50000000|c.style, c.x, c.y, c.width, c.height, h, uintptr(c.id), instance)
		if ctrl == 0 {
			return errors.New("control")
		}
		f.controls[c.id] = ctrl
		f.send(c.id, 0x30, font, 1)
	}
	fullActive = f
	defer func() { fullActive = nil }()
	trayUser.NewProc("SetTimer").Call(h, 1, 250, 0)
	trayUser.NewProc("ShowWindow").Call(h, 5)
	f.start(1)
	var m trayMsg
	for {
		n, _, _ := trayUser.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(n) <= 0 {
			return nil
		}
		if n, _, _ := trayUser.NewProc("IsDialogMessageW").Call(h, uintptr(unsafe.Pointer(&m))); n == 0 {
			trayUser.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&m)))
			trayUser.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
		}
	}
}
