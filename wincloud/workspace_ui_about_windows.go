//go:build windows && amd64

package wincloud

import (
	"fmt"
	"runtime"
	"strings"
	"time"
	"unsafe"
)

// WorkspaceUIBuild is embedded at build time by the standalone workspace
// executable. It must not be populated from the independent Viewer's build.
type WorkspaceUIBuild struct {
	Version, BuildStamp, Author string
	OnReady                     func()
}

func workspaceUIAbout(lang previewLanguage, build WorkspaceUIBuild) (title, message string) {
	pick := lang.pick
	unknown := pick("Chưa xác định", "Unknown")
	clean := func(s, fallback string) string {
		s = strings.TrimSpace(s)
		if s == "" || len(s) > 200 || strings.ContainsAny(s, "\x00\r\n") {
			return fallback
		}
		return s
	}
	version, author := clean(build.Version, unknown), clean(build.Author, AppAuthor)
	date := unknown
	if t, err := time.Parse(time.RFC3339, build.BuildStamp); err == nil {
		ict := time.FixedZone("ICT", 7*60*60)
		date = t.In(ict).Format(pick("02/01/2006 15:04:05", "02 Jan 2006 15:04:05"))
	}
	title = pick("Giới thiệu HND CloudDrive", "About HND CloudDrive")
	message = fmt.Sprintf("%s\n\n%s: %s\n%s: %s\n%s: %s\n\n%s\n%s\n%s",
		pick("HND CloudDrive · Thư mục đồng bộ", "HND CloudDrive · Sync folder"),
		pick("Phiên bản", "Version"), version,
		pick("Ngày giờ build (ICT, UTC+07:00)", "Built (ICT, UTC+07:00)"), date,
		pick("Tác giả", "Author"), author,
		pick("Đồng bộ hai chiều chỉ dành cho thư mục do HND CloudDrive tạo và yêu cầu đăng nhập Google.",
			"Two-way sync applies only to the folder HND CloudDrive creates and requires Google sign-in."),
		pick("Có thể mở thư mục cục bộ khi ngoại tuyến. Ứng dụng không đồng bộ thao tác xóa, không đồng bộ toàn bộ Drive và chỉ dùng ổ Z: khi còn trống.",
			"Open the local folder while offline. Deletions and the rest of Google Drive are not synced, and Z: is used only if available."),
		pick("Xem tình trạng đồng bộ hiện tại ở cửa sổ chính.", "See the main window for current sync status."))
	return title, message
}

func showWorkspaceUIAbout(owner uintptr, lang previewLanguage, build WorkspaceUIBuild) {
	title, message := workspaceUIAbout(lang, build)
	caption, contents := trayUTF(title), trayUTF(message)
	trayUser.NewProc("MessageBoxW").Call(owner, uintptr(unsafe.Pointer(contents)), uintptr(unsafe.Pointer(caption)), 0x40)
	runtime.KeepAlive(caption)
	runtime.KeepAlive(contents)
}
