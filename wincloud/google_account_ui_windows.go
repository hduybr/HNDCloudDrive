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
)

func OpenExistingAdditionalGoogleWorkspace(accountID string) error {
	root, e := additionalGoogleRoot(accountID)
	if e != nil {
		return e
	}
	id, e := rootIdentity(root)
	if e != nil {
		return e
	}
	if e = validateAdditionalRoot(root, accountID, id); e != nil {
		return e
	}
	mapped, e := AssignAdditionalGoogleLetter(root, id, accountID)
	if e != nil {
		return e
	}
	where := root
	if mapped.Letter != "" {
		where = mapped.Letter + string(filepath.Separator)
	}
	return exec.Command("explorer.exe", where).Start()
}
func ShowGoogleAccountAdded(email string) {
	if len(email) > 180 || strings.ContainsAny(email, "\r\n\x00") {
		email = "Tài khoản Google mới"
	}
	if email == "" {
		email = "Tài khoản Google mới"
	}
	msg := trayUTF("Đã thêm " + email + ".\n\nHND CloudDrive sẽ tạo một ổ riêng trong This PC (V:, T:…). Các tệp Google chỉ đồng bộ đọc trong bản thử nghiệm; không chỉnh sửa hay xóa dữ liệu quan trọng tại đây.")
	title := trayUTF("HND CloudDrive — Đã thêm tài khoản Google")
	trayUser.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 0x40)
	runtime.KeepAlive(msg)
	runtime.KeepAlive(title)
}

// Reuse only a verified additional Cloud Files root; no new viewer, writer,
// token refresh or network access is required by this local path operation.
func RegisteredAdditionalRoot(accountID string) (string, uint64, error) {
	root, e := additionalGoogleRoot(accountID)
	if e != nil {
		return "", 0, e
	}
	stat, e := os.Lstat(filepath.Join(filepath.Dir(root), "applied.json"))
	if e != nil {
		return "", 0, e
	}
	if !stat.Mode().IsRegular() || stat.Size() < 1 || stat.Size() > projectionLimit {
		return "", 0, errors.New("invalid additional account ledger")
	}
	id, e := rootIdentity(root)
	if e != nil {
		return "", 0, e
	}
	if e = validateAdditionalRoot(root, accountID, id); e != nil {
		return "", 0, e
	}
	return root, id, nil
}
