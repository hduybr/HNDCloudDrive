//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"hnd/clouddrive/auth"
)

var sensitiveDiagnosticField = regexp.MustCompile(`(?i)(?:access_token|refresh_token|client_secret|authorization|password|oauth_code|code)=\S+`)
var sensitiveDiagnosticURL = regexp.MustCompile(`https?://\S+`)
var sensitiveBearer = regexp.MustCompile(`(?i)bearer\s+\S+`)

func startupFailureCode(err error) string {
	switch {
	case errors.Is(err, ErrPreviewAlreadyRunning):
		return "ALREADY_RUNNING"
	case errors.Is(err, ErrPersonalLocalUnsynced):
		return "PERSONAL_VIEW_UNSYNCED"
	case errors.Is(err, auth.ErrNoSession):
		return "GOOGLE_SIGNIN_REQUIRED"
	case errors.Is(err, context.DeadlineExceeded):
		return "CONNECTION_TIMEOUT"
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return "NETWORK_ERROR"
	}
	reason := strings.ToLower(err.Error())
	switch {
	case strings.Contains(reason, "invalid_grant"), strings.Contains(reason, "unauthorized"), strings.Contains(reason, "oauth"):
		return "GOOGLE_AUTH"
	case strings.Contains(reason, "queue"), strings.Contains(reason, "projection"), strings.Contains(reason, "ledger"), strings.Contains(reason, "workspace"):
		return "LOCAL_RECOVERY"
	case strings.Contains(reason, "install"), strings.Contains(reason, "executable"), strings.Contains(reason, "config"):
		return "INSTALLATION"
	default:
		return "APP_START"
	}
}

func safeDiagnosticReason(err error) string {
	if err == nil {
		return ""
	}
	value := err.Error()
	value = sensitiveDiagnosticURL.ReplaceAllString(value, "[redacted-url]")
	value = sensitiveDiagnosticField.ReplaceAllString(value, "[redacted-secret]")
	value = sensitiveBearer.ReplaceAllString(value, "[redacted-bearer]")
	value = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return ' '
		}
		return r
	}, value)
	chars := []rune(value)
	if len(chars) > 500 {
		value = string(chars[:500])
	}
	return value
}

// Errors are recorded in a small, per-user LOCAL log only, outside AppPreview
// so initial setup never sees a diagnostics file as an incomplete enrollment.
// No Google tokens or file bodies are written. Failure to log cannot prevent
// recovery or modify the queue, the workspace or the DPAPI-protected session.
func RecordAppStartupFailure(err error) (code, location string) {
	if err == nil {
		return "", ""
	}
	code = startupFailureCode(err)
	parent, e := os.UserCacheDir()
	if e != nil {
		return code, ""
	}
	folder := filepath.Join(parent, "HNDCloudDrive", "diagnostics")
	if e = os.MkdirAll(folder, 0700); e != nil {
		return code, ""
	}
	if e = privateDir(folder); e != nil {
		return code, ""
	}
	location = filepath.Join(folder, "startup.log")
	if st, statErr := os.Lstat(location); statErr == nil {
		if !st.Mode().IsRegular() || st.Size() > 128<<10 {
			return code, location
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return code, ""
	}
	file, e := os.OpenFile(location, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if e != nil {
		return code, ""
	}
	_, _ = fmt.Fprintf(file, "%s code=%s error=%s\n", time.Now().Format(time.RFC3339), code, safeDiagnosticReason(err))
	_ = file.Close()
	return code, location
}

func ShowAppFailure(err error) {
	code, path := RecordAppStartupFailure(err)
	message := "HND CloudDrive chưa thể mở. Dữ liệu và các tác vụ chờ vẫn được giữ nguyên.\n\n"
	switch code {
	case "GOOGLE_SIGNIN_REQUIRED", "GOOGLE_AUTH":
		message += "Google cần xác thực lại quyền truy cập. Hãy kiểm tra đăng nhập Google.\n"
	case "NETWORK_ERROR", "CONNECTION_TIMEOUT":
		message += "Đang có lỗi kết nối; dữ liệu đã tải vẫn có thể dùng offline.\n"
	case "PERSONAL_VIEW_UNSYNCED":
		message += "Phát hiện tệp chưa đồng bộ hoặc xung đột. HND CloudDrive đang giữ tệp trên máy, bảo vệ hàng đợi và các bản sao trên C:. Chỉ cần kiểm tra báo cáo nếu ứng dụng yêu cầu; không xóa cache hay cài đặt lại.\n"
	case "LOCAL_RECOVERY":
		message += "Trạng thái ổ cần khôi phục. Không xóa cache, hàng đợi hoặc cài lại.\n"
	case "INSTALLATION":
		message += "Cấu hình cài đặt không hợp lệ; kiểm tra bộ cài và cấu hình OAuth.\n"
	default:
		message += "Không thể hoàn tất khởi động. Vui lòng kiểm tra nhật ký lỗi.\n"
	}
	if code != "" {
		message += "\nMã lỗi: " + code
	}
	if path != "" {
		message += "\nNhật ký: " + path
	}
	msg, title := trayUTF(message), trayUTF("HND CloudDrive")
	trayUser.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x30)
	runtime.KeepAlive(msg)
	runtime.KeepAlive(title)
}
func ShowAlreadyRunningNotice() {
	msg, title := trayUTF("HND CloudDrive vẫn đang chạy. Hãy mở từ biểu tượng gần đồng hồ. Không tạo phiên đồng bộ thứ hai."), trayUTF("HND CloudDrive")
	trayUser.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x40)
	runtime.KeepAlive(msg)
	runtime.KeepAlive(title)
}
