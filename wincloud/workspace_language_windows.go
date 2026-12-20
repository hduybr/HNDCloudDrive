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

const workspaceLanguageFilename = "ui-language.txt"

func workspaceLanguageDirectory() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil || !filepath.IsAbs(base) {
		return "", errors.New("sync preferences directory unavailable")
	}
	// Intentionally independent of the Viewer, the sync session store, and the
	// synced files. No migration or read of the Viewer's preferences is needed.
	return filepath.Join(base, "HNDCloudDrive-Workspace-UI"), nil
}

func pinWorkspaceLanguageDirectory(path string) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	// Leave DELETE sharing off: while holding this handle, do not allow the
	// application-owned directory to be renamed and replaced with a junction.
	h, err := windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, err
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		windows.CloseHandle(h)
		return 0, errors.New("unsafe sync preferences directory")
	}
	return h, nil
}

func loadWorkspaceLanguage() previewLanguage {
	dir, err := workspaceLanguageDirectory()
	if err != nil {
		return previewVietnamese
	}
	dirHandle, err := pinWorkspaceLanguageDirectory(dir)
	if err != nil {
		return previewVietnamese
	}
	defer windows.CloseHandle(dirHandle)

	path := filepath.Join(dir, workspaceLanguageFilename)
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return previewVietnamese
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return previewVietnamese
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil ||
		info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		windows.CloseHandle(h)
		return previewVietnamese
	}
	file := os.NewFile(uintptr(h), path)
	if file == nil {
		windows.CloseHandle(h)
		return previewVietnamese
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 4))
	if err == nil && (string(data) == "en\n" || string(data) == "en") {
		return previewEnglish
	}
	return previewVietnamese
}

func saveWorkspaceLanguage(lang previewLanguage) error {
	if lang != previewVietnamese && lang != previewEnglish {
		return errors.New("unsupported sync language")
	}
	dir, err := workspaceLanguageDirectory()
	if err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	dirHandle, err := pinWorkspaceLanguageDirectory(dir)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(dirHandle)

	dst, err := windows.UTF16PtrFromString(filepath.Join(dir, workspaceLanguageFilename))
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(dst)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil && attrs&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return errors.New("unsafe sync language file")
	}

	tmp, err := os.CreateTemp(dir, ".ui-language-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	_, err = tmp.WriteString(string(lang) + "\n")
	if err == nil {
		err = tmp.Sync()
	}
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	src, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(src, dst, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func showWorkspaceLanguageError(owner uintptr, lang previewLanguage) {
	caption := trayUTF(lang.pick("Ngôn ngữ", "Language"))
	body := trayUTF(lang.pick("Không lưu được ngôn ngữ. Cài đặt hiện tại chưa thay đổi.",
		"Couldn't save the language. The current setting hasn't changed."))
	trayUser.NewProc("MessageBoxW").Call(owner, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(caption)), 0x30)
	runtime.KeepAlive(body)
	runtime.KeepAlive(caption)
}
