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
)

func demoNotice(text string, flags uintptr) uintptr {
	if stamp, err := NormalizeBuildStamp(BuildStamp); err == nil {
		text += "\n\nNgày giờ build: " + stamp
	}
	msg, title := trayUTF(text), trayUTF("HND CloudDrive · "+AppVersion+" · "+AppAuthor)
	choice, _, _ := trayUser.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), flags)
	runtime.KeepAlive(msg)
	runtime.KeepAlive(title)
	return choice
}

// Show only the finished sample. The data directory survives closing the UI.
// Do not map a user-supplied folder, adopt a previous alias or displace X:.
func RunLocalDemo(interactive bool) (err error) {
	if interactive {
		defer func() {
			if err != nil {
				demoNotice("Không thể hoàn tất phiên thử. Kiểm tra ổ X:, dung lượng và giới hạn lưu phiên bản. Một số thay đổi có thể chưa được lưu. Dữ liệu mẫu được giữ trong %LOCALAPPDATA%\\HNDCloudDrive-Samples.", 0x30)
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
		defer func() { err = errors.Join(err, history.stop()) }()
		dir, e := windows.GetWindowsDirectory()
		if e != nil {
			return e
		}
		open := exec.Command(filepath.Join(dir, "explorer.exe"), "X:\\")
		if e = open.Start(); e != nil {
			return e
		}
		_ = open.Process.Release()
		choice := demoNotice("Hãy sửa và lưu X:\\HND-test.txt. Ứng dụng chỉ theo dõi tệp mẫu này khi cửa sổ đang mở.\n\nBản lưu mới xuất hiện trong thư mục History sau khi tệp đóng. Kiểm tra bản lưu trước khi thử xóa. Tối đa 1 MiB mỗi tệp và 64 phiên bản, kể cả bản đầu.\n\nKhông kết nối Google. Không dùng dữ liệu thật. Nhấn OK để mở lịch sử và đóng ổ X:. Nhấn Cancel để chỉ đóng ổ.\n\nLịch sử lưu tại\n"+history.folder, 0x41)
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
