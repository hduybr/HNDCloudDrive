//go:build windows && amd64

package wincloud

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var ErrSetupCanceled = errors.New("setup canceled")

func IsSetupExecutable() bool {
	exe, e := os.Executable()
	return e == nil && strings.EqualFold(filepath.Base(exe), "HNDCloudDriveSetup.exe")
}
func setupMessage(message string, flags uintptr) uintptr {
	msg, title := trayUTF(message), trayUTF("Cài đặt HND CloudDrive")
	result, _, _ := trayUser.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), flags)
	runtime.KeepAlive(msg)
	runtime.KeepAlive(title)
	return result
}
func setupConfig(interactive bool) (string, error) {
	if cfg, e := InstalledConfig(); e == nil {
		return cfg, nil
	}
	exe, e := os.Executable()
	if e != nil {
		return "", e
	}
	adjacent := filepath.Join(filepath.Dir(exe), "oauth-client.json")
	if st, e := os.Lstat(adjacent); e == nil && st.Mode().IsRegular() {
		return adjacent, nil
	}
	if !interactive {
		return "", errors.New("local OAuth desktop configuration required")
	}
	// Standard Windows file chooser; the chosen path is captured locally.
	// No OAuth credentials, token or configuration contents enter the log.
	script := `$ErrorActionPreference='Stop'; [Console]::OutputEncoding=[Text.UTF8Encoding]::new($false); Add-Type -AssemblyName System.Windows.Forms; $d=New-Object System.Windows.Forms.OpenFileDialog; $d.Title='Chon cau hinh Google (oauth-client.json)'; $d.Filter='JSON (*.json)|*.json'; $d.CheckFileExists=$true; $d.Multiselect=$false; try { if($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK){[Console]::WriteLine($d.FileName)} } finally {$d.Dispose()}`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-STA", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	raw, e := cmd.Output()
	if e != nil {
		return "", errors.New("Windows file chooser unavailable")
	}
	path := strings.TrimSpace(string(raw))
	if path == "" {
		return "", ErrSetupCanceled
	}
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\r\n\x00") {
		return "", errors.New("invalid chosen configuration path")
	}
	return path, nil
}
func SetupAppPreview(interactive bool) (out AppInstallation, err error) {
	if interactive {
		if setupMessage("Cài HND CloudDrive (bản thử nghiệm) cho tài khoản Windows hiện tại?\n\nPhiên Google và dữ liệu đã có sẽ được giữ nguyên. Không cần quyền quản trị.", 0x24) != 6 {
			return out, ErrSetupCanceled
		}
	}
	config, err := setupConfig(interactive)
	if err != nil {
		return
	}
	out, err = InstallAppPreview(config)
	if err != nil {
		return
	}
	if interactive {
		if setupMessage("Đã cài đặt HND CloudDrive.\n\nCó thể mở từ Start Menu. Bạn muốn mở ngay không?", 0x24) == 6 {
			if err = exec.Command(out.Executable, "--app").Start(); err != nil {
				return out, errors.New("installed app launch failed")
			}
		}
	}
	return
}
func ShowSetupError() {
	setupMessage("Chưa thể hoàn tất cài đặt. Hãy đóng HND CloudDrive nếu đang chạy, kiểm tra cấu hình Google và mở lại Setup. Các dữ liệu đã có được giữ nguyên.", 0x30)
}
