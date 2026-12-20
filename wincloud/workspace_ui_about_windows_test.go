//go:build windows && amd64

package wincloud

import (
	"context"
	"runtime"
	"strings"
	"testing"
)

func TestWorkspaceUIAboutLocalizedEmbeddedBuild(t *testing.T) {
	b := WorkspaceUIBuild{Version: "0.1.0-dev.66", BuildStamp: "2026-12-18T22:38:59Z", Author: "Hoàng Ngọc Duy"}
	for _, tc := range []struct {
		lang  previewLanguage
		title string
		in    []string
	}{
		{previewVietnamese, "Giới thiệu HND CloudDrive", []string{"Phiên bản: 0.1.0-dev.66", "Ngày giờ build (ICT, UTC+07:00): 19/12/2026 05:38:59", "Tác giả: Hoàng Ngọc Duy", "thư mục do HND CloudDrive tạo", "ngoại tuyến", "không đồng bộ thao tác xóa", "chỉ dùng ổ Z: khi còn trống", "tình trạng đồng bộ hiện tại"}},
		{previewEnglish, "About HND CloudDrive", []string{"Version: 0.1.0-dev.66", "Built (ICT, UTC+07:00): 19 Dec 2026 05:38:59", "Author: Hoàng Ngọc Duy", "folder HND CloudDrive creates", "while offline", "Deletions", "Z: is used only if available", "current sync status"}},
	} {
		title, msg := workspaceUIAbout(tc.lang, b)
		if title != tc.title {
			t.Fatalf("wrong title for %s: %q", tc.lang, title)
		}
		for _, v := range tc.in {
			if !strings.Contains(msg, v) {
				t.Errorf("%s About missing %q", tc.lang, v)
			}
		}
		if strings.Contains(msg, "dev.65") || strings.Contains(msg, "Two-way sync verified") || strings.Contains(msg, "Đã xác minh") {
			t.Errorf("About confused metadata or capabilities with verification: %q", msg)
		}
	}
}

func TestWorkspaceUIAboutDoesNotInventTimestamp(t *testing.T) {
	_, msg := workspaceUIAbout(previewEnglish, WorkspaceUIBuild{Version: "bad\nversion", BuildStamp: "unstamped"})
	for _, term := range []string{"Version: Unknown", "Built (ICT, UTC+07:00): Unknown", AppAuthor} {
		if !strings.Contains(msg, term) {
			t.Errorf("missing truthful fallback %q", term)
		}
	}
	if strings.Contains(msg, "unstamped") || strings.Contains(msg, "dev.65") {
		t.Fatal("raw or preview metadata leaked")
	}
}

func TestWorkspaceUIAboutVisibleButUnconfiguredEnableHidden(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	instance, _, _ := trayKernel.NewProc("GetModuleHandleW").Call(0)
	h := wuCreateWindow("STATIC", "", 0x80000000, 0, 0, 640, 280, 0, 0, instance)
	if h == 0 {
		t.Fatal("create hidden native parent")
	}
	defer trayUser.NewProc("DestroyWindow").Call(h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clicks := 0
	a := &workspaceUIWindow{
		ctx: ctx, cancel: cancel, h: h, backend: &mockWorkspaceUI{},
		lang: previewVietnamese, controls: make(map[int]uintptr),
		result: make(chan workspaceUIResult, 1),
		about: func(owner uintptr, lang previewLanguage) {
			if owner != h || lang != previewVietnamese {
				t.Errorf("About got incorrect owner or language: %x %s", owner, lang)
			}
			clicks++
		},
	}
	a.model = haveWUI(WorkspaceUIStatus{AuthUnavailable: true})
	if err := a.createControls(instance); err != nil {
		t.Fatal(err)
	}
	styleIndex := int32(-16)
	hasVisibleStyle := func(id int) bool {
		style, _, _ := trayUser.NewProc("GetWindowLongPtrW").Call(a.controls[id], uintptr(styleIndex))
		return style&0x10000000 != 0
	}
	if hasVisibleStyle(wuEnableID) || !hasVisibleStyle(wuAboutID) {
		t.Fatal("unconfigured launch must hide Enable and retain About")
	}
	a.command(wuEnableID)
	a.command(wuAboutID)
	if a.model.busy || clicks != 1 {
		t.Fatal("unconfigured UI dispatched work or About was not available")
	}
	a.model = haveWUI(WorkspaceUIStatus{})
	a.render()
	if !hasVisibleStyle(wuEnableID) {
		t.Fatal("a provisioned workspace should retain explicit Opt In")
	}
}
