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

func demoNotice(text string, flags uintptr) uintptr {
	if stamp, err := NormalizeBuildStamp(BuildStamp); err == nil {
		text += "\n\nBuild: " + stamp
	}
	msg, title := trayUTF(text), trayUTF("HND CloudDrive · "+AppVersion+" · "+AppAuthor)
	choice, _, _ := trayUser.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), flags)
	runtime.KeepAlive(msg)
	runtime.KeepAlive(title)
	return choice
}

// ShowPreviewAbout describes the public sample without suggesting account access.
func ShowPreviewAbout() {
	demoNotice("HND CloudDrive Preview · Local sample only\n\nChỉ dùng tệp mẫu trên ổ X:. Không đăng nhập hay đồng bộ Google Drive.\n\nThis preview uses generated files on X:. Google sign-in and sync are unavailable.", 0x40)
}

// Show only the finished sample. The data directory survives closing the UI.
// Do not map a user-supplied folder, adopt a previous alias or displace X:.
func RunLocalDemo(interactive bool) (err error) {
	var sessionDir string
	if interactive {
		defer func() {
			if err != nil {
				message := "Không thể hoàn tất phiên thử. Kiểm tra ổ X: và dung lượng trống. Một số thay đổi có thể chưa được lưu."
				if errors.Is(err, journal.ErrFull) {
					message = "Lịch sử đã đủ 64 phiên bản. Thay đổi mới nhất chưa được lưu vào History. Hãy sao chép tệp mẫu sang nơi khác trước khi mở phiên mới."
				} else if errors.Is(err, errDemoTooLarge) {
					message = "Tệp mẫu vượt quá 1 MiB. Phiên bản này chưa được lưu vào History."
				}
				if sessionDir != "" {
					message += "\n\nThư mục chứa tệp mẫu của phiên này\n" + sessionDir
				}
				message += "\n\nDemo incomplete. Check X: availability and free space. Keep the working file. History may be incomplete."
				demoNotice(message, 0x30)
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
		choice := demoNotice("1. Sửa X:\\HND-test.txt, lưu và đóng trình soạn thảo.\n2. Nhấn OK để xem History và đóng ổ X:. Cancel chỉ đóng ổ.\n\nChỉ dùng tệp mẫu. Không đồng bộ Google Drive. Tối đa 64 phiên bản, 1 MiB mỗi bản. Kiểm tra bản lưu trước khi thử xóa.\n\nEdit X:\\HND-test.txt, save and close the editor. OK opens History and closes X:. Cancel just closes X:.\n\nSample files only. No Google sync. Max 64 versions, 1 MiB each. Verify a copy before deleting the sample.\n\nHistory\n"+history.folder, 0x41)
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
