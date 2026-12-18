//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/journal"
)

func previewNotice(owner uintptr, lang previewLanguage, text string, flags uintptr) uintptr {
	if stamp, err := NormalizeBuildStamp(BuildStamp); err == nil {
		text += "\n\n" + lang.pick("Ngày giờ build: ", "Build date and time: ") + stamp
	}
	msg, title := trayUTF(text), trayUTF("HND CloudDrive · "+AppVersion+" · "+AppAuthor)
	choice, _, _ := trayUser.NewProc("MessageBoxW").Call(owner, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), flags)
	runtime.KeepAlive(msg)
	runtime.KeepAlive(title)
	return choice
}

// ShowPreviewAbout describes the public sample without suggesting account access.
func ShowPreviewAbout() {
	lang := loadPreviewLanguage()
	previewNotice(0, lang, lang.pick("Google Drive · Chỉ xem thông tin tệp\nX: · Chỉ dùng tệp mẫu", "Google Drive · View file details only\nX: · Local sample only"), 0x40)
}

// Show only the finished sample. The data directory survives closing the UI.
// Do not map a user-supplied folder, adopt a previous alias or displace X:.
func RunLocalDemo(interactive bool) (err error) {
	var sessionDir string
	lang := previewVietnamese
	if interactive {
		lang = loadPreviewLanguage()
		defer func() {
			if err != nil {
				message := lang.pick(
					"Không thể hoàn tất phiên thử. Kiểm tra ổ X: và dung lượng trống. Một số thay đổi có thể chưa được lưu.",
					"Could not finish the demo. Check that X: is available and storage is not full. Some changes may not have been saved.",
				)
				if errors.Is(err, journal.ErrFull) {
					message = lang.pick(
						"Lịch sử đã đủ 64 phiên bản. Thay đổi mới nhất chưa được lưu vào History. Hãy sao chép tệp mẫu sang nơi khác trước khi mở phiên mới.",
						"History has reached 64 versions. The latest change was not saved to History. Copy the sample file somewhere safe before starting a new demo.",
					)
				} else if errors.Is(err, errDemoTooLarge) {
					message = lang.pick(
						"Tệp mẫu vượt quá 1 MiB. Phiên bản này chưa được lưu vào History.",
						"The sample file is larger than 1 MiB. This version was not saved to History.",
					)
				}
				if sessionDir != "" {
					message += "\n\n" + lang.pick("Thư mục chứa tệp mẫu của phiên này", "Sample files for this demo") + "\n" + sessionDir
				}
				previewNotice(0, lang, message, 0x30)
			}
		}()
	}
	target, taken, e := currentDosTarget('X')
	if e != nil || taken || target != "" {
		return errors.New("X: is not available")
	}
	r, e := checkLocal(true)
	if e != nil {
		return e
	}
	root := r.SampleDir
	if root == "" || !filepath.IsAbs(root) || len(filepath.VolumeName(root)) != 2 || privateDir(root) != nil {
		return errors.New("invalid sample folder")
	}
	sessionDir = root
	system, e := windows.GetSystemDirectory()
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	mount := exec.CommandContext(ctx, filepath.Join(system, "subst.exe"), "X:", root)
	mount.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	if e = mount.Run(); e != nil {
		return fmt.Errorf("map X: %w", e)
	}
	dev, _ := windows.UTF16PtrFromString("X:")
	raw, e := windows.UTF16PtrFromString("\\??\\" + root)
	if e != nil {
		return e
	}
	defer func() {
		// Never remove an unrelated mapping, even if another app replaced ours.
		flags := uint32(windows.DDD_REMOVE_DEFINITION | windows.DDD_EXACT_MATCH_ON_REMOVE | windows.DDD_RAW_TARGET_PATH)
		err = errors.Join(err, windows.DefineDosDevice(flags, dev, raw))
	}()
	target, taken, e = currentDosTarget('X')
	if e != nil || !taken || !isOwnSubstMapping(target, root) {
		return errors.New("sample mapping changed")
	}
	for _, name := range []string{"HND-test.txt", "HND-restored.txt"} {
		file := filepath.Join("X:\\", name)
		a, e := snapshotFileInfo(file)
		if e != nil {
			return e
		}
		b, e := snapshotFileInfo(filepath.Join(root, name))
		if e != nil || !os.SameFile(a, b) {
			return errors.New("sample identity mismatch")
		}
		data, e := os.ReadFile(file)
		if e != nil || !bytes.Equal(data, []byte("Edited and saved offline.\r\n")) {
			return errors.New("sample verification failed")
		}
	}
	if interactive {
		history, e := startDemoHistory(root)
		if e != nil {
			return e
		}
		// Leave the watcher running only while the dialog is open.
		dir, e := windows.GetWindowsDirectory()
		if e != nil {
			return errors.Join(e, history.stop())
		}
		open := exec.Command(filepath.Join(dir, "explorer.exe"), "X:\\")
		if e = open.Start(); e != nil {
			return errors.Join(e, history.stop())
		}
		_ = open.Process.Release()
		choice := previewNotice(0, lang, lang.pick(
			"1. Sửa X:\\HND-test.txt, lưu và đóng trình soạn thảo.\n2. Nhấn OK để xem History và đóng ổ X:. Nhấn Hủy chỉ để đóng ổ.\n\nChỉ dùng tệp mẫu. Không đồng bộ Google Drive. Tối đa 64 phiên bản, 1 MiB mỗi bản. Kiểm tra bản lưu trước khi thử xóa.",
			"1. Edit X:\\HND-test.txt, save, and close your editor.\n2. Select OK to open History and close X:. Cancel just closes X:.\n\nSample files only. Do not use personal files. No Google Drive sync. Up to 64 versions, 1 MiB per version. Check that History has a copy before trying deletion.",
		)+"\n\nHistory\n"+history.folder, 0x41)
		// Finish the final checkpoint before Explorer lists History.
		if e = history.stop(); e != nil {
			return e
		}
		if choice == 1 {
			if e = privateDir(history.folder); e != nil {
				return e
			}
			view := exec.Command(filepath.Join(dir, "explorer.exe"), history.folder)
			if e = view.Start(); e != nil {
				return e
			}
			_ = view.Process.Release()
		}
	} else {
		fmt.Printf("X: verified two sample files, %d bytes each. No Google connection.\n", r.RestoredBytes)
	}
	return nil
}
