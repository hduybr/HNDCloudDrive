//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWorkspaceLanguageIndependentPersistence(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	viewer, err := previewLanguagePath()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(viewer), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(viewer, []byte("en\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := loadWorkspaceLanguage(); got != previewVietnamese {
		t.Fatalf("default is %q; must not inherit or change Viewer language", got)
	}
	for _, lang := range []previewLanguage{previewEnglish, previewVietnamese} {
		if err = saveWorkspaceLanguage(lang); err != nil {
			t.Fatal(err)
		}
		if got := loadWorkspaceLanguage(); got != lang {
			t.Fatalf("reload %q, want %q", got, lang)
		}
	}
	if err = saveWorkspaceLanguage("bad"); err == nil || loadWorkspaceLanguage() != previewVietnamese {
		t.Fatal("an invalid choice affected the existing language")
	}
	if got, err := os.ReadFile(viewer); err != nil || string(got) != "en\n" {
		t.Fatal("Viewer language changed")
	}
	dir, err := workspaceLanguageDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, workspaceLanguageFilename), []byte("en\nEXTRA"), 0600); err != nil {
		t.Fatal(err)
	}
	if loadWorkspaceLanguage() != previewVietnamese {
		t.Fatal("malformed record must default to Vietnamese")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != workspaceLanguageFilename {
		t.Fatal("unexpected temporary or foreign sync preferences")
	}
}

func TestWorkspaceLanguageIgnoresHardLinkToViewer(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	viewer, err := previewLanguagePath()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := workspaceLanguageDirectory()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Dir(viewer), dir} {
		if err = os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.WriteFile(viewer, []byte("en\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Link(viewer, filepath.Join(dir, workspaceLanguageFilename)); err != nil {
		t.Skipf("test filesystem has no hard link support: %v", err)
	}
	if loadWorkspaceLanguage() != previewVietnamese {
		t.Fatal("language must not read a hard-linked Viewer file")
	}
	if err = saveWorkspaceLanguage(previewVietnamese); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(viewer); err != nil || string(got) != "en\n" {
		t.Fatal("saving language modified a restriction-external file")
	}
}

func TestWorkspaceLanguageNativeControlIsOfflineAndReversible(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	t.Setenv("APPDATA", t.TempDir())
	instance, _, _ := trayKernel.NewProc("GetModuleHandleW").Call(0)
	h := wuCreateWindow("STATIC", "", 0x80000000, 0, 0, 640, 280, 0, 0, instance)
	if h == 0 {
		t.Fatal("create hidden native parent")
	}
	defer trayUser.NewProc("DestroyWindow").Call(h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	next := previewEnglish
	var saved []previewLanguage
	var reported []previewLanguage
	var about []previewLanguage
	var persistenceError error
	a := &workspaceUIWindow{
		ctx: ctx, cancel: cancel, h: h, lang: loadWorkspaceLanguage(),
		controls: make(map[int]uintptr),
		// There is intentionally no backend. Toggling language must not launch
		// an auth/sync action, even when the build lacks Google configuration.
		languageMenu: func(owner, button uintptr, _ previewLanguage) previewLanguage {
			if owner != h || button == 0 {
				t.Error("language menu did not receive its native handles")
			}
			return next
		},
		saveLanguage: func(lang previewLanguage) error {
			saved = append(saved, lang)
			if persistenceError != nil {
				return persistenceError
			}
			return saveWorkspaceLanguage(lang)
		},
		languageError: func(owner uintptr, lang previewLanguage) {
			if owner != h {
				t.Error("incorrect error owner")
			}
			reported = append(reported, lang)
		},
		about: func(_ uintptr, lang previewLanguage) { about = append(about, lang) },
	}
	a.model = haveWUI(WorkspaceUIStatus{AuthUnavailable: true})
	if err := a.createControls(instance); err != nil {
		t.Fatal(err)
	}
	id := a.controls[wuLanguageID]
	wuWindows.Store(h, a)
	defer wuWindows.Delete(h)
	click := func() { workspaceUIProc(h, 0x111, wuLanguageID, id) }
	styleIndex := int32(-16)
	style, _, _ := trayUser.NewProc("GetWindowLongPtrW").Call(id, uintptr(styleIndex))
	if id == 0 || style&0x10000000 == 0 {
		t.Fatal("language control must be available offline")
	}

	readText := func(hwnd uintptr) string {
		var buf [128]uint16
		trayUser.NewProc("GetWindowTextW").Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		runtime.KeepAlive(&buf)
		return windows.UTF16ToString(buf[:])
	}
	if got := readText(id); got != "Ngôn ngữ" {
		t.Fatalf("first language button caption: %q", got)
	}
	click()
	if got := readText(id); got != "Language" {
		t.Fatalf("new language button caption: %q", got)
	}
	if got := readText(h); got != "HND CloudDrive · Sync folder" {
		t.Fatalf("language switch did not update the native title: %q", got)
	}
	a.command(wuAboutID)
	if a.lang != previewEnglish || a.model.busy || len(about) != 1 || about[0] != previewEnglish ||
		len(saved) != 1 || loadWorkspaceLanguage() != previewEnglish {
		t.Fatal("click did not change current controls, About, and saved language together")
	}
	click() // selection unchanged (or menu dismissed)
	if len(saved) != 1 {
		t.Fatal("unchanged selection should not write")
	}
	next = previewVietnamese
	persistenceError = errors.New("test write failure")
	click()
	if a.lang != previewEnglish || len(reported) != 1 || reported[0] != previewEnglish {
		t.Fatal("write failure should keep the current language and show a localized error")
	}
	persistenceError = nil
	click()
	if a.lang != previewVietnamese || a.model.busy || loadWorkspaceLanguage() != previewVietnamese {
		t.Fatal("switch back to Vietnamese did not persist")
	}
}
