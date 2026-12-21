//go:build windows && amd64

package wincloud

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

const fullExplorerMsg = 0x8053
const verbOwner = "HNDCloudDrive.Full"

var explorerTitles = [][5]string{
	{"Thêm tài khoản HND CloudDrive", "Add HND CloudDrive account", "添加 HND CloudDrive 账号", "HND CloudDrive アカウントを追加", "HND CloudDrive 계정 추가"},
	{"Sao chép liên kết đám mây", "Copy cloud link", "复制云端链接", "クラウドリンクをコピー", "클라우드 링크 복사"},
	{"Mở trên web để chia sẻ", "Open in browser to share", "在浏览器中打开并分享", "ブラウザーで開いて共有", "브라우저에서 열어 공유"},
}

func shellVerb(class, verb, filter, title string) {
	exe, e := os.Executable()
	if e != nil || !filepath.IsAbs(exe) || !strings.EqualFold(filepath.Base(exe), "HNDCloudDrive-Full.exe") {
		return
	}
	name := "Software\\Classes\\" + class + "\\shell\\HNDCloudDrive.Full." + verb
	const access = registry.QUERY_VALUE | registry.SET_VALUE
	if filter == "" {
		k, e := registry.OpenKey(registry.CURRENT_USER, name, registry.QUERY_VALUE)
		if e != nil {
			return
		}
		owner, _, _ := k.GetStringValue("Owner")
		k.Close()
		if owner == verbOwner {
			registry.DeleteKey(registry.CURRENT_USER, name+"\\command")
			registry.DeleteKey(registry.CURRENT_USER, name)
		}
		return
	}
	k, existing, e := registry.CreateKey(registry.CURRENT_USER, name, access)
	if e != nil {
		return
	}
	defer k.Close()
	if existing {
		owner, _, _ := k.GetStringValue("Owner")
		if owner != verbOwner {
			return
		}
	}
	if k.SetStringValue("Owner", verbOwner) != nil || k.SetStringValue("AppliesTo", filter) != nil {
		return
	}
	for key, value := range map[string]string{"MUIVerb": title, "Icon": exe + ",0", "MultiSelectModel": "Single", "NeverDefault": ""} {
		if k.SetStringValue(key, value) != nil {
			return
		}
	}
	c, _, e := registry.CreateKey(registry.CURRENT_USER, name+"\\command", access)
	if e == nil {
		defer c.Close()
		// Append a sentinel so a trailing drive backslash cannot escape the closing quote.
		c.SetStringValue("", fmt.Sprintf("\"%s\" --explorer-%s \"%%1#\"", exe, verb))
	}
}
func explorerFilters(drives []FullDrive) (string, string) {
	var roots, files []string
	for _, d := range drives {
		if !d.Ready || !d.Mounted || len(d.Letter) != 1 || d.Letter[0] < 'E' || d.Letter[0] > 'Z' {
			continue
		}
		roots = append(roots, fmt.Sprintf(`System.ItemPathDisplay:="%s:\"`, d.Letter))
		if !d.Shared {
			files = append(files, fmt.Sprintf(`System.ItemPathDisplay:~<"%s:\"`, d.Letter))
		}
	}
	return strings.Join(roots, " OR "), strings.Join(files, " OR ")
}
func (f *fullWindow) syncExplorer(drives []FullDrive) {
	root, files := explorerFilters(drives)
	key := fmt.Sprintf("%d|%s|%s", f.lang, root, files)
	if f.shellKey == key {
		return
	}
	f.shellKey = key
	shellVerb("Drive", "add", root, explorerTitles[0][f.lang])
	for _, class := range []string{"*", "Directory"} {
		shellVerb(class, "copy", files, explorerTitles[1][f.lang])
		shellVerb(class, "share", files, explorerTitles[2][f.lang])
	}
	hndNotifyAssociations.Call(0x08000000, 0, 0, 0)
}
func ExplorerAccount(email string) uintptr {
	sum := sha256.Sum256([]byte(email))
	return uintptr(binary.LittleEndian.Uint64(sum[:8])>>1) | 1
}
func (f *fullWindow) explorerAction(w, l uintptr) uintptr {
	for _, d := range f.view.Drives {
		if len(d.Letter) != 1 || uintptr(d.Letter[0]) != w || !d.Mounted || !d.Ready || d.MountDone == nil {
			continue
		}
		select {
		case <-d.MountDone:
			continue
		default:
		}
		if l == 1 {
			if f.about {
				return 0
			}
			f.menu = nil
			f.invalidate()
			trayUser.NewProc("ShowWindow").Call(f.h, 9)
			trayUser.NewProc("SetForegroundWindow").Call(f.h)
			if !f.busy || f.progress == "" && f.pending.Command == 0 {
				trayUser.NewProc("PostMessageW").Call(f.h, fullExplorerMsg+1, w, 0)
				return 1
			}
			return 0
		}
		if l == 0 && !d.Shared && d.Email != "" {
			return ExplorerAccount(d.Email)
		}
	}
	return 0
}

func ExplorerCheck(letter byte, add bool) uintptr {
	name := trayUTF(fullClass)
	h, _, _ := trayUser.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(name)), 0)
	runtime.KeepAlive(name)
	if h == 0 {
		return 0
	}
	var op, result uintptr
	if add {
		op = 1
	}
	r, _, _ := trayUser.NewProc("SendMessageTimeoutW").Call(h, fullExplorerMsg, uintptr(letter), op, 2, 2500, uintptr(unsafe.Pointer(&result)))
	if r == 0 {
		return 0
	}
	return result
}
func RemoveFullExplorerMenus() { (&fullWindow{}).syncExplorer(nil) }
func ExplorerError() {
	message := []string{"Không thể xác định đúng mục. Kiểm tra kết nối, chờ tải lên xong và kiểm tra tên trùng trên Drive.", "Cannot identify the item. Check connectivity, pending uploads and duplicate names on Drive.", "无法确定项目。请检查网络、上传状态和重名文件。", "項目を特定できません。接続、アップロード状況、同名ファイルを確認してください。", "항목을 찾을 수 없습니다. 연결, 업로드 상태 및 중복된 이름을 확인하세요."}[savedLanguage()]
	title, body := trayUTF("HND CloudDrive"), trayUTF(message)
	trayUser.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(title)), 0x30)
	runtime.KeepAlive(title)
	runtime.KeepAlive(body)
}
