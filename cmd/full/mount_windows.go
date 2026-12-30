//go:build windows && amd64

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
)

const engineHash = "a85e45ea173c71fba29698c784a2af6173a3baafc522e67b409c3de6c4ad80c7"

var errMount = errors.New("drive not ready")

type mount struct {
	local           *localView
	probeCancel     context.CancelFunc
	probing         <-chan probeResult
	nextGoogleCheck time.Time
	nextProbe       time.Time
	failedProbes    int
	quickDue        time.Time
	initialQuota    wincloud.FullQuota

	iconMu         sync.Mutex
	removeIcon     func()
	ended          bool
	account        *auth.FullAccount
	addr, password string
	done           chan struct{}
	cmd            *exec.Cmd
}
type cacheStats struct {
	UploadsInProgress, UploadsQueued, ErroredFiles int
	OutOfSpace                                     bool
}

func (s cacheStats) busy() bool {
	return s.UploadsInProgress+s.UploadsQueued+s.ErroredFiles > 0 || s.OutOfSpace
}

func enginePath() (string, error) {
	app, e := os.Executable()
	if e != nil {
		return "", e
	}
	file := filepath.Join(filepath.Dir(app), "rclone.exe")
	f, e := os.Open(file)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil || hex.EncodeToString(h.Sum(nil)) != engineHash {
		return "", errMount
	}
	return file, nil
}
func childEnv(a *auth.FullAccount) ([]string, error) {
	if a.IsOneDrive() {
		raw, e := json.Marshal(a.Token)
		if e != nil {
			return nil, e
		}
		return append(isolatedEnv(), "RCLONE_CONFIG_HND_TYPE=onedrive", "RCLONE_CONFIG_HND_DRIVE_ID="+a.MSDrive, "RCLONE_CONFIG_HND_DRIVE_TYPE="+a.MSKind, "RCLONE_CONFIG_HND_ACCESS_SCOPES="+msScopes, "RCLONE_CONFIG_HND_HARD_DELETE=false", "RCLONE_CONFIG_HND_TOKEN="+string(raw)), nil
	}
	if a.IsDropbox() {
		raw, e := json.Marshal(a.Token)
		if e != nil {
			return nil, e
		}
		return append(isolatedEnv(), "RCLONE_CONFIG_HND_TYPE=dropbox", "RCLONE_CONFIG_HND_TOKEN="+string(raw), "RCLONE_CONFIG_HND_SKIP_EXPORTS=true"), nil
	}
	cfg, e := a.Config()
	if e != nil {
		return nil, e
	}
	raw, e := json.Marshal(a.Token)
	if e != nil {
		return nil, e
	}
	var env []string
	for _, key := range []string{"SYSTEMROOT", "WINDIR", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "SystemDrive", "USERNAME", "USERDOMAIN"} {
		if val := os.Getenv(key); val != "" {
			env = append(env, key+"="+val)
		}
	}
	return append(env, "PATH="+filepath.Join(os.Getenv("SystemRoot"), "System32"),
		"RCLONE_CONFIG_HND_TYPE=drive", "RCLONE_CONFIG_HND_SCOPE=drive",
		"RCLONE_CONFIG_HND_CLIENT_ID="+cfg.ClientID, "RCLONE_CONFIG_HND_CLIENT_SECRET="+cfg.ClientSecret,
		"RCLONE_CONFIG_HND_TOKEN="+string(raw)), nil
}
func occupied(letter string) bool {
	if len(letter) != 1 || letter[0] < 'E' || letter[0] > 'Z' {
		return true
	}
	mask, e := windows.GetLogicalDrives()
	if e != nil || mask&(1<<(letter[0]-'A')) != 0 {
		return true
	}
	n, _ := windows.UTF16PtrFromString(letter + ":")
	var buf [2048]uint16
	_, e = windows.QueryDosDevice(n, &buf[0], uint32(len(buf)))
	return !errors.Is(e, windows.ERROR_FILE_NOT_FOUND)
}

// All primary providers support change notifications. Keep the fallback
// shorter for shared views where notifications may be incomplete.
func browseCacheTime(root *sharedRoot) string {
	if root != nil {
		return "2m"
	}
	return "5m"
}

func startMount(a *auth.FullAccount, root *sharedRoot) (*mount, error) {
	if root != nil && (a.IsOneDrive() || a.IsDropbox()) {
		return nil, errMount
	}
	path, e := enginePath()
	if e != nil {
		return nil, e
	}
	env, e := childEnv(a)
	if e != nil {
		return nil, e
	}
	base, e := os.UserCacheDir()
	if e != nil {
		return nil, e
	}
	key := a.Key()
	if root != nil {
		key += fmt.Sprintf("-shared-%x", sha256.Sum256([]byte(root.ID)))
	}
	cache := filepath.Join(base, "HNDCloudDrive-Full", "cache", key)
	if e = os.MkdirAll(cache, 0700); e != nil {
		return nil, e
	}
	for _, dir := range []string{cache, filepath.Dir(cache)} {
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errMount
		}
	}
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	m := &mount{account: a, addr: listener.Addr().String(), password: rand.Text() + rand.Text(), done: make(chan struct{})}
	listener.Close()
	if occupied(a.Letter) {
		return nil, errMount
	}
	args := []string{"mount", "hnd:", a.Letter + ":", "--config", "NUL", "--cache-dir", cache,
		"--vfs-cache-max-age", "168h", "--vfs-cache-poll-interval", "30s",
		"--vfs-write-back", "2s", "--dir-cache-time", browseCacheTime(root), "--poll-interval", "10s", "--drive-use-trash=true", "--drive-export-formats", "url",
		"--vfs-read-ahead", "4Mi", "--buffer-size", "8Mi", "--transfers", "4", "--rc", "--rc-addr", m.addr, "--no-console"}
	args = append(args, cacheOptions(cache, root != nil)...)
	args = transferArgs(args, false)
	if root != nil {
		args = append(args, "--read-only")
		if root.ID == "" {
			args = append(args, "--drive-shared-with-me")
		} else {
			args = append(args, "--drive-team-drive", root.ID)
		}
	}
	cmd := exec.Command(path, args...)
	cmd.Env = append(env, "RCLONE_VOLNAME="+diskLabel(a.Email, root != nil), "RCLONE_RC_USER=hnd", "RCLONE_RC_PASS="+m.password)
	if e = m.spawn(cmd, path); e != nil {
		return nil, e
	}
	return m, nil
}
func (m *mount) alive() bool {
	select {
	case <-m.done:
		return false
	default:
		return true
	}
}
func (m *mount) call(method string, out any) error {
	if !m.alive() {
		return errMount
	}
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errMount }}
	req, e := http.NewRequest("POST", "http://"+m.addr+"/"+method, strings.NewReader("{}"))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth("hnd", m.password)
	res, e := client.Do(req)
	if e != nil {
		return e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return errMount
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
}
func (m *mount) stats() (cacheStats, error) {
	var reply struct{ DiskCache *cacheStats }
	if m.call("vfs/stats", &reply) != nil || reply.DiskCache == nil {
		return cacheStats{}, errMount
	}
	return *reply.DiskCache, nil
}

// Check all mounts before disconnecting any, then check each again just
// before quit. Both counters and open handles must come from one snapshot.
func (m *mount) canStop() bool {
	if !m.alive() {
		return true
	}
	var v struct {
		InUse     *int
		DiskCache *struct {
			UploadsQueued, UploadsInProgress, ErroredFiles *int
			OutOfSpace                                     *bool
		}
	}
	if m.call("vfs/stats", &v) != nil || v.InUse == nil || *v.InUse < 0 || *v.InUse > 1 || v.DiskCache == nil {
		return false
	}
	d := v.DiskCache
	return d.UploadsQueued != nil && *d.UploadsQueued == 0 && d.UploadsInProgress != nil && *d.UploadsInProgress == 0 && d.ErroredFiles != nil && *d.ErroredFiles == 0 && d.OutOfSpace != nil && !*d.OutOfSpace
}
func (c *controller) canExit() bool {
	for _, m := range c.mounts {
		if !m.canStop() {
			return false
		}
	}
	return true
}
func (m *mount) stop() error {
	if !m.alive() {
		return nil
	}
	if !m.canStop() {
		return errMount
	}
	m.cancelProbe()
	_ = m.call("core/quit", nil)
	select {
	case <-m.done:
		return nil
	case <-time.After(6 * time.Second):
		return errMount
	}
}
func connect(ctx context.Context, a *auth.FullAccount) (*mount, string, error) {
	if occupied(a.Letter) {
		return nil, "Ổ " + a.Letter + ": đang bận. Đóng ứng dụng đang dùng ổ rồi kết nối lại.", errMount
	}
	var info oneDriveInfo
	var e error
	if a.IsOneDrive() {
		info, e = checkOne(ctx, a)
	} else {
		e = refreshAccount(ctx, a)
	}
	if e != nil {
		if errors.Is(e, errMSLimited) {
			return nil, "OneDrive đang chờ Microsoft. Ứng dụng sẽ tự thử lại.", e
		}
		if googleProfile(a) && errors.Is(e, auth.ErrFullOAuthClient) {
			return nil, googleClientSetup, e
		}
		if errors.Is(e, auth.ErrReauthorize) {
			return nil, "Cần đăng nhập lại đúng tài khoản.", e
		}
		return nil, "Chưa xác minh được tài khoản. Kiểm tra kết nối mạng.", e
	}
	m, note := mountChecked(a, info)
	return m, note, nil
}
func mountChecked(a *auth.FullAccount, info oneDriveInfo) (*mount, string) {
	if occupied(a.Letter) {
		return nil, "Ổ đang bận."
	}
	m, e := startMount(a, nil)
	if e != nil {
		return nil, "Không khởi động được ổ. Kiểm tra WinFsp và bộ cài."
	}
	if info.Quota.Total > 0 {
		m.initialQuota = wincloud.FullQuota{Known: true, Used: info.Quota.Used, Limit: info.Quota.Total}
	}
	return m, fmt.Sprintf("Đang gắn ổ %s: …", a.Letter)
}

func (m *mount) decorate() {
	m.iconMu.Lock()
	defer m.iconMu.Unlock()
	if !m.ended && m.removeIcon == nil {
		m.removeIcon = wincloud.FullDiskIcon(m.account.Letter, m.account.IsOneDrive(), m.account.IsDropbox())
	}
}

func diskLabel(email string, shared bool) string {
	label := strings.TrimSpace(email)
	if !strings.Contains(label, "@") || strings.ContainsAny(label, "\x00\r\n/\\:") {
		label = "Google Drive"
	}
	if shared {
		label = "RO · " + label
	}
	// WinFsp stores up to 32 UTF-16 code units per volume label.
	if len(utf16.Encode([]rune(label))) > 32 {
		r := []rune(label)
		for len(utf16.Encode(r)) > 31 {
			r = r[:len(r)-1]
		}
		return string(r) + "…"
	}
	return label
}
