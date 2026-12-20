//go:build windows && amd64

package wincloud

import "errors"

// The delete veto was acknowledged but did not retain fixture files on
// Cloud Files build 19041.1081. Require a Windows 11 generation platform.
// The compatibility guard covers files in isolated tests only. Keep the platform gate.
func supportsPersonalDrive(p Platform) bool { return p.Build >= 22000 }

func CheckSupportedPlatform() error {
	p, e := PlatformInfo()
	if e != nil {
		return errors.New("HND CloudDrive requires Windows 11 x64 Cloud Files (build 22000 or newer). Sync and setup were not started")
	}
	return platformPermission(p, checkDeleteProtection)
}

func ShowUnsupportedPlatform() {
	setupMessage("HND CloudDrive cần Windows 11 x64 và khả năng chặn xóa tệp. Ứng dụng đã dừng cài đặt và đồng bộ để bảo vệ dữ liệu.", 0x30)
}
