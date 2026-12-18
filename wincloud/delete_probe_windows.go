//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
)

// A successful CfExecute only confirms receipt. Test the resulting filesystem
// state before allowing a personal root, including after a same-size edit.
var errDeleteIgnored = errors.New("Windows did not preserve the generated file after a delete refusal")
var errDeleteUnverified = errors.New("could not verify Cloud Files delete protection")

// A path-based FileInfo on Windows can resolve its identity lazily, after
// the original was replaced. Snapshot the ID from an open metadata handle.
func snapshotFileInfo(path string) (os.FileInfo, error) {
	u, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	h, e := windows.CreateFile(u, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		windows.CloseHandle(h)
		return nil, errDeleteUnverified
	}
	defer f.Close()
	return f.Stat()
}
func verifyRefusal(before, after os.FileInfo, callbacks int64, want, got []byte) error {
	if before == nil || after == nil || !os.SameFile(before, after) || !bytes.Equal(want, got) {
		return errDeleteIgnored
	}
	if callbacks < 1 {
		return errDeleteUnverified
	}
	return nil
}

// Never accept paths, file names or commands from the caller. Only run DEL
// on a generated hex name in a new, private, non-UNC sync root. The provider
// process itself may bypass notifications, so use a separate Windows process.
func checkDeleteProtection() (err error) {
	base, e := os.UserCacheDir()
	if e != nil || !filepath.IsAbs(base) || len(filepath.VolumeName(base)) != 2 {
		return errDeleteUnverified
	}
	dir, e := os.MkdirTemp(base, "hnd-guard-")
	if e != nil {
		return e
	}
	var p *dynamicProjection
	defer func() {
		if p != nil {
			if e := p.fs.Close(); e != nil {
				err = errors.Join(err, e)
				return
			}
		}
		err = errors.Join(err, os.RemoveAll(dir))
	}()
	var nonce [16]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return e
	}
	id := hex.EncodeToString(nonce[:])
	name := "hnd-" + id + ".txt"
	payload := []byte("HND CloudDrive local guard sample")
	sum := sha256.Sum256(payload)
	size := int64(len(payload))
	file := drive.File{ID: id, Name: name, Size: &size, MimeType: "text/plain", Version: "1", SHA256: hex.EncodeToString(sum[:])}
	file.Capabilities.CanDownload = true
	node := drive.NamespaceNode{File: file, Parent: "guard-root", LocalName: name}
	desired := drive.NamespaceIndex{RootID: node.Parent, Cursor: "guard", Nodes: map[string]drive.NamespaceNode{id: node}, Departed: map[string]drive.NamespaceNode{}}
	p, e = openProjectionNamed(dir, "local-guard", desired, verifiedBytes{meta: file, data: payload}, true, "My Drive (Read Only)")
	if e != nil {
		return e
	}
	report, e := p.reconcile(desired, false)
	if e != nil || report.Created != 1 || !p.fs.provider.denyChanges.Load() {
		return errors.Join(errDeleteUnverified, e)
	}
	full := filepath.Join(p.fs.path, name)
	system, e := windows.GetSystemDirectory()
	if e != nil {
		return e
	}
	for _, edited := range []bool{false, true} {
		want := []byte(payload)
		if edited {
			want = bytes.Repeat([]byte("Q"), len(payload))
			if e = os.WriteFile(full, want, 0600); e != nil {
				return e
			}
		}
		info, e := p.inspect(full, node, !edited)
		if e != nil || info.dirty != edited {
			return errors.Join(errDeleteUnverified, e)
		}
		before, e := snapshotFileInfo(full)
		if e != nil {
			return e
		}
		calls := p.fs.provider.deniedChanges.Load()
		ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
		cmd := exec.CommandContext(ctx, filepath.Join(system, "cmd.exe"), "/d", "/c", "del", "/f", "/q", name)
		cmd.Dir = p.fs.path
		cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
		runErr := cmd.Run()
		expired := ctx.Err()
		cancel()
		var exitErr *exec.ExitError
		if expired != nil || (runErr != nil && !errors.As(runErr, &exitErr)) {
			return errors.Join(errDeleteUnverified, expired, runErr)
		}
		if e = p.fs.FetchError(); e != nil {
			return e
		}
		after, e := snapshotFileInfo(full)
		if errors.Is(e, os.ErrNotExist) {
			return errDeleteIgnored
		}
		if e != nil {
			return e
		}
		if _, e = p.inspect(full, node, !edited); e != nil {
			return e
		}
		got, e := os.ReadFile(full)
		if e != nil {
			return e
		}
		if e = verifyRefusal(before, after, p.fs.provider.deniedChanges.Load()-calls, want, got); e != nil {
			return e
		}
	}
	return nil
}

func platformPermission(p Platform, probe func() error) error {
	if !supportsPersonalDrive(p) {
		return errors.New("Windows 11 x64 Cloud Files (build 22000 or newer) required")
	}
	if e := probe(); e != nil {
		return fmt.Errorf("Cloud Files protection failed: %w", e)
	}
	return nil
}

// Run a local-only diagnostic even on Windows versions excluded from sync.
func RunLocalCheck(show bool) error {
	r, e := Check()
	msg := fmt.Sprintf("HND CloudDrive %s\nTác giả: %s\nCloud Files: %d.%d\n\n", AppVersion, AppAuthor, r.Platform.Build, r.Platform.Revision)
	if stamp, err := NormalizeBuildStamp(BuildStamp); err == nil {
		msg += "Ngày giờ build: " + stamp + "\n\n"
	}
	if e == nil {
		msg += fmt.Sprintf("Đọc tệp, lưu ngoại tuyến và khôi phục từ hàng đợi: Đạt (%d byte).\n", r.StagedBytes)
	} else {
		msg += "Đọc, lưu hoặc khôi phục dữ liệu mẫu: Chưa đạt.\n"
	}
	guard := checkDeleteProtection()
	switch {
	case guard == nil:
		msg += "Bảo vệ khi xóa: Đạt trên tệp mẫu.\n"
	case errors.Is(guard, errDeleteIgnored):
		msg += "Bảo vệ khi xóa: Windows không giữ được tệp mẫu.\n"
	default:
		msg += "Bảo vệ khi xóa: Chưa kiểm chứng được.\n"
	}
	result := errors.Join(e, guard)
	if !supportsPersonalDrive(r.Platform) {
		result = errors.Join(result, errors.New("Windows 11 x64 Cloud Files (build 22000 or newer) required"))
	}
	flags := uintptr(0x40)
	if result != nil {
		flags = 0x30
		msg += "\nChưa đủ điều kiện đồng bộ. Không dùng dữ liệu thật."
	}
	msg += "\n\nChỉ kiểm thử cục bộ. Không kết nối Google hoặc mở ổ Z:."
	if show {
		body, title := trayUTF(msg), trayUTF("HND CloudDrive · Kiểm thử cục bộ")
		trayUser.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(title)), flags)
		runtime.KeepAlive(body)
		runtime.KeepAlive(title)
	} else {
		fmt.Println(msg)
	}
	return result
}
