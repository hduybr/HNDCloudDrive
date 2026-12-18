//go:build windows && amd64

package wincloud

import (
	"fmt"
	"runtime"
	"strings"
	"time"
	"unsafe"
)

// BuildStamp is embedded by the release build, never taken from a downloaded
// file timestamp or mutable installation registry field.
var BuildStamp = "chưa xác định"

const AppAuthor = "Hoàng Ngọc Duy"

func AboutMessage() string {
	stamp := BuildStamp
	if formatted, err := NormalizeBuildStamp(BuildStamp); err == nil {
		stamp = formatted
	}
	if strings.TrimSpace(stamp) == "" {
		stamp = "chưa xác định"
	}
	return fmt.Sprintf("HND CloudDrive\n\nPhiên bản: %s\nNgày giờ build: %s\nTác giả: %s\n\nGoogle Drive trên Windows · đồng bộ nền.", AppVersion, stamp, AppAuthor)
}

func ShowAppAbout() {
	msg, title := trayUTF(AboutMessage()), trayUTF("Giới thiệu HND CloudDrive")
	trayUser.NewProc("MessageBoxW").Call(0,
		uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x40)
	runtime.KeepAlive(msg)
	runtime.KeepAlive(title)
}

func NormalizeBuildStamp(s string) (string, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return "", fmt.Errorf("invalid release build timestamp: %w", err)
	}
	return t.Format("02/01/2006 15:04:05 -07:00"), nil
}
