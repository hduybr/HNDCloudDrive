//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wuClass      = "HNDCloudDriveScopedWorkspace"
	wuTimer      = 1
	wuTitleID    = 510
	wuScopeID    = 511
	wuStatusID   = 512
	wuEnableID   = 513
	wuOpenID     = 514
	wuSyncID     = 515
	wuAboutID    = 516
	wuLanguageID = 517
)

var ErrWorkspaceImport = errors.New("select a valid Google Desktop client JSON")

func PickWorkspaceClient() string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name := trayUTF(wuClass)
	owner, _, _ := trayUser.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(name)), 0)
	runtime.KeepAlive(name)
	return chooseViewerJSON(owner, loadWorkspaceLanguage())
}

var wuWindows sync.Map
var wuProc = syscall.NewCallback(workspaceUIProc)

type workspaceUIResult struct {
	status         WorkspaceUIStatus
	statusErr      error
	operationError bool
	importError    bool
}

type workspaceUIWindow struct {
	ctx           context.Context
	cancel        context.CancelFunc
	backend       WorkspaceUIBackend
	lang          previewLanguage
	h             uintptr
	controls      map[int]uintptr
	result        chan workspaceUIResult
	model         workspaceUIModel
	nextRefresh   time.Time
	caption       string
	about         func(uintptr, previewLanguage)
	languageMenu  func(uintptr, uintptr, previewLanguage) previewLanguage
	saveLanguage  func(previewLanguage) error
	languageError func(uintptr, previewLanguage)
}

func (a *workspaceUIWindow) start(action workspaceUIAction) {
	if a.model.busy || a.ctx.Err() != nil {
		return
	}
	a.model.busy, a.model.action = true, action
	if action != wuRefresh {
		a.model.importError = false
		a.model.failure = false
	}
	a.render()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 7*time.Minute)
		defer cancel()
		var e error
		switch action {
		case wuEnable:
			e = a.backend.Enable(ctx)
		case wuOpen:
			e = a.backend.OpenFolder(ctx)
		case wuSync:
			e = a.backend.Sync(ctx)
		}
		check, done := context.WithTimeout(a.ctx, 3*time.Second)
		defer done()
		s, statusErr := a.backend.Status(check)
		if statusErr == nil {
			statusErr = check.Err()
		}
		select {
		case a.result <- workspaceUIResult{s, statusErr, e != nil && !errors.Is(e, context.Canceled), errors.Is(e, ErrWorkspaceImport)}:
		case <-a.ctx.Done():
		}
	}()
}

func (a *workspaceUIWindow) tick() {
	if a.ctx.Err() != nil {
		trayUser.NewProc("DestroyWindow").Call(a.h)
		return
	}
	select {
	case r := <-a.result:
		a.model.busy = false
		a.model.status, a.model.hasStatus = r.status, r.statusErr == nil
		// Keep an action failure visible until the next explicit action. Idle
		// polls must not briefly replace it with a previous successful status.
		a.model.importError = a.model.importError || r.importError
		a.model.failure = a.model.failure || r.operationError
		a.nextRefresh = time.Now().Add(3 * time.Second)
		a.render()
	default:
		if !a.model.busy && !time.Now().Before(a.nextRefresh) {
			a.start(wuRefresh)
		}
	}
}

func (a *workspaceUIWindow) render() {
	p := a.model.view(a.lang)
	viewText(a.h, p.title+a.caption)
	viewText(a.controls[wuTitleID], p.title)
	viewText(a.controls[wuScopeID], p.description)
	viewText(a.controls[wuStatusID], p.status)
	viewText(a.controls[wuEnableID], p.enableLabel)
	viewText(a.controls[wuOpenID], a.lang.pick("Mở thư mục", "Open folder"))
	viewText(a.controls[wuSyncID], a.lang.pick("Kiểm tra ngay", "Check now"))
	viewText(a.controls[wuAboutID], a.lang.pick("Giới thiệu", "About"))
	viewText(a.controls[wuLanguageID], a.lang.pick("Ngôn ngữ", "Language"))
	visibility := uintptr(5)
	if a.model.hasStatus && a.model.status.AuthUnavailable {
		visibility = 0
	}
	trayUser.NewProc("ShowWindow").Call(a.controls[wuEnableID], visibility)
	enable := trayUser.NewProc("EnableWindow")
	for id, on := range map[int]bool{wuEnableID: p.enable, wuOpenID: p.open, wuSyncID: p.sync} {
		var flag uintptr
		if on {
			flag = 1
		}
		enable.Call(a.controls[id], flag)
	}
}

func (a *workspaceUIWindow) command(id int) {
	p := a.model.view(a.lang)
	switch {
	case id == wuAboutID && a.about != nil:
		a.about(a.h, a.lang)
	case id == wuLanguageID && a.languageMenu != nil && a.saveLanguage != nil:
		next := a.languageMenu(a.h, a.controls[wuLanguageID], a.lang)
		if next != a.lang {
			if err := a.saveLanguage(next); err != nil {
				if a.languageError != nil {
					a.languageError(a.h, a.lang)
				}
				return
			}
			a.lang = next
			a.render()
		}
	case id == wuEnableID && p.enable:
		a.start(wuEnable)
	case id == wuOpenID && p.open:
		a.start(wuOpen)
	case id == wuSyncID && p.sync:
		if !a.model.hasStatus || !a.model.status.FolderReady {
			a.model.importError = false
			a.model.failure = false
			a.start(wuRefresh)
		} else {
			a.start(wuSync)
		}
	}
}

func workspaceUIProc(h uintptr, msg uint32, w, l uintptr) uintptr {
	if x, ok := wuWindows.Load(h); ok {
		a := x.(*workspaceUIWindow)
		switch msg {
		case 0x111: // WM_COMMAND
			id := int(w & 0xffff)
			if l != 0 && l == a.controls[id] && w>>16 == 0 { // BN_CLICKED from this control
				a.command(id)
			}
			return 0
		case 0x113: // WM_TIMER
			if w == wuTimer {
				a.tick()
			}
			return 0
		case 2: // WM_DESTROY
			trayUser.NewProc("KillTimer").Call(h, wuTimer)
			a.cancel()
			trayUser.NewProc("PostQuitMessage").Call(0)
			return 0
		}
	}
	r, _, _ := trayDef.Call(h, uintptr(msg), w, l)
	return r
}

func wuCreateWindow(class, text string, style uintptr, x, y, width, height int, parent, id, instance uintptr) uintptr {
	c, t := trayUTF(class), trayUTF(text)
	h, _, _ := trayUser.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(t)), style, uintptr(x), uintptr(y), uintptr(width), uintptr(height), parent, id, instance, 0)
	runtime.KeepAlive(c)
	runtime.KeepAlive(t)
	return h
}

func (a *workspaceUIWindow) createControls(instance uintptr) error {
	font, _, _ := windows.NewLazySystemDLL("gdi32.dll").NewProc("GetStockObject").Call(17)
	for _, c := range []struct {
		id         int
		class      string
		x, y, w, h int
		style      uintptr
	}{
		{wuTitleID, "STATIC", 18, 16, 448, 24, 0},
		{wuLanguageID, "BUTTON", 485, 11, 118, 30, 0x10000},
		{wuScopeID, "STATIC", 18, 49, 584, 48, 0},
		{wuStatusID, "STATIC", 18, 105, 584, 52, 0},
		{wuEnableID, "BUTTON", 18, 170, 170, 35, 0x10000},
		{wuOpenID, "BUTTON", 198, 170, 135, 35, 0x10000},
		{wuSyncID, "BUTTON", 343, 170, 132, 35, 0x10000},
		{wuAboutID, "BUTTON", 485, 170, 118, 35, 0x10000},
	} {
		h := wuCreateWindow(c.class, "", 0x50000000|c.style, c.x, c.y, c.w, c.h, a.h, uintptr(c.id), instance)
		if h == 0 {
			return errors.New("workspace UI control unavailable")
		}
		a.controls[c.id] = h
		trayUser.NewProc("SendMessageW").Call(h, 0x30, font, 1)
	}
	a.render()
	return nil
}

// RunWorkspaceUI is a separate, opt-in workspace window. The public preview
// entry point does not call it; a scoped backend must be wired explicitly.
// Start it on a desktop UI thread that does not already run another message loop.
func RunWorkspaceUI(ctx context.Context, backend WorkspaceUIBackend) error {
	return RunWorkspaceUIWithBuild(ctx, backend, WorkspaceUIBuild{})
}

// RunWorkspaceUIWithBuild opens the scoped workspace window and uses the
// launching executable's build metadata rather than the Preview's version.
func RunWorkspaceUIWithBuild(ctx context.Context, backend WorkspaceUIBackend, build WorkspaceUIBuild) error {
	if ctx == nil || backend == nil {
		return errors.New("workspace UI requires a scoped backend and context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mutex, err := windows.CreateMutex(nil, false, trayUTF("Local\\"+wuClass))
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		name := trayUTF(wuClass)
		h, _, _ := trayUser.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(name)), 0)
		runtime.KeepAlive(name)
		if h != 0 {
			trayUser.NewProc("ShowWindow").Call(h, 9)
			trayUser.NewProc("SetForegroundWindow").Call(h)
		}
		return nil
	}
	if err != nil {
		return err
	}
	instance, _, _ := trayKernel.NewProc("GetModuleHandleW").Call(0)
	className := trayUTF(wuClass)
	cursor, _, _ := trayUser.NewProc("LoadCursorW").Call(0, 32512)
	class := trayClass{Size: uint32(unsafe.Sizeof(trayClass{})), Proc: wuProc, Instance: instance, Name: className, Cursor: cursor, Brush: 16}
	if atom, _, _ := trayUser.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return errors.New("workspace UI class unavailable")
	}
	defer func() {
		trayUser.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(className)), instance)
		runtime.KeepAlive(className)
	}()
	lang := loadWorkspaceLanguage()
	title := (workspaceUIModel{}).view(lang).title
	h := wuCreateWindow(wuClass, title, 0xca0000, -2147483648, 0, 638, 278, 0, 0, instance)
	if h == 0 {
		return errors.New("workspace UI window unavailable")
	}
	defer trayUser.NewProc("DestroyWindow").Call(h)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a := &workspaceUIWindow{ctx: ctx, cancel: cancel, lang: lang, backend: backend, h: h, controls: make(map[int]uintptr), result: make(chan workspaceUIResult, 1)}
	if t, e := time.Parse(time.RFC3339, build.BuildStamp); e == nil {
		a.caption = " · " + build.Version + " · " + t.In(time.FixedZone("ICT", 7*3600)).Format("02/01/2006 15:04:05")
	}
	a.about = func(owner uintptr, lang previewLanguage) { showWorkspaceUIAbout(owner, lang, build) }
	a.languageMenu, a.saveLanguage, a.languageError = previewLanguageMenu, saveWorkspaceLanguage, showWorkspaceLanguageError
	if err = a.createControls(instance); err != nil {
		return err
	}
	if timer, _, _ := trayUser.NewProc("SetTimer").Call(h, wuTimer, 250, 0); timer == 0 {
		return errors.New("workspace UI timer unavailable")
	}
	wuWindows.Store(h, a)
	if build.OnReady != nil {
		build.OnReady()
	}
	defer wuWindows.Delete(h)
	a.start(wuRefresh)
	trayUser.NewProc("ShowWindow").Call(h, 5)
	var msg trayMsg
	for {
		n, _, _ := trayUser.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(n) == -1 {
			return errors.New("workspace UI message loop unavailable")
		}
		if n == 0 {
			return nil
		}
		if n, _, _ := trayUser.NewProc("IsDialogMessageW").Call(h, uintptr(unsafe.Pointer(&msg))); n == 0 {
			trayUser.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&msg)))
			trayUser.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&msg)))
		}
		runtime.KeepAlive(&msg)
	}
}
