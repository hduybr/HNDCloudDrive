//go:build windows && amd64

package wincloud

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

type previewLanguage string

const (
	previewVietnamese previewLanguage = "vi"
	previewEnglish    previewLanguage = "en"
)

type previewText struct{ vi, en string }

func (l previewLanguage) pick(vi, en string) string {
	if l == previewEnglish {
		return en
	}
	return vi
}

func previewLanguagePath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil || !filepath.IsAbs(dir) {
		return "", errors.New("preview preferences directory unavailable")
	}
	return filepath.Join(dir, "HNDCloudDrive-Preview", "ui-language.txt"), nil
}

func loadPreviewLanguage() previewLanguage {
	path, err := previewLanguagePath()
	if err != nil {
		return previewVietnamese
	}
	file, err := os.Open(path)
	if err != nil {
		return previewVietnamese
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 4))
	if err == nil && (string(data) == "en\n" || string(data) == "en") {
		return previewEnglish
	}
	return previewVietnamese
}

func savePreviewLanguage(lang previewLanguage) error {
	if lang != previewVietnamese && lang != previewEnglish {
		return errors.New("unsupported preview language")
	}
	path, err := previewLanguagePath()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".ui-language-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString(string(lang) + "\n")
	if writeErr == nil {
		writeErr = file.Sync()
	}
	if err = errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	from, err := windows.UTF16PtrFromString(file.Name())
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func previewLanguageMenu(owner, button uintptr, current previewLanguage) previewLanguage {
	const (
		grayed       = 0x1
		checked      = 0x8
		separator    = 0x800
		viCommand    = 1
		enCommand    = 2
		returnChoice = 0x100
		noNotify     = 0x80
	)
	menu, _, _ := trayUser.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return current
	}
	defer trayUser.NewProc("DestroyMenu").Call(menu)
	viFlags, enFlags := uintptr(0), uintptr(0)
	if current == previewEnglish {
		enFlags = checked
	} else {
		viFlags = checked
	}
	if !trayAppend(menu, grayed, 0, current.pick("Ngôn ngữ", "Language")) ||
		!trayAppend(menu, separator, 0, "") ||
		!trayAppend(menu, viFlags, viCommand, "Tiếng Việt") ||
		!trayAppend(menu, enFlags, enCommand, "English") {
		return current
	}
	var bounds struct{ left, top, right, bottom int32 }
	ok, _, _ := trayUser.NewProc("GetWindowRect").Call(button, uintptr(unsafe.Pointer(&bounds)))
	runtime.KeepAlive(&bounds)
	if ok == 0 {
		return current
	}
	id, _, _ := trayUser.NewProc("TrackPopupMenu").Call(menu, returnChoice|noNotify, uintptr(bounds.left), uintptr(bounds.bottom), 0, owner, 0)
	switch id {
	case viCommand:
		return previewVietnamese
	case enCommand:
		return previewEnglish
	default:
		return current
	}
}
