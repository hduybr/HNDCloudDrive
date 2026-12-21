//go:build windows && amd64

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
)

var errDisk = errors.New("not enough space")
var errUnsafe = errors.New("unsafe path or incomplete initial copy")

func safeLocal(path string) bool {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return false
	}
	attr, e := windows.GetFileAttributes(p)
	return e == nil && attr&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

func offlineBase(a *auth.FullAccount) (string, error) {
	base, e := os.UserCacheDir()
	if e != nil || !filepath.IsAbs(base) {
		return "", errUnsafe
	}
	for _, n := range []string{"HNDCloudDrive-Full", "offline", a.Key()} {
		base = filepath.Join(base, n)
		if e = os.Mkdir(base, 0700); e != nil && !os.IsExist(e) {
			return "", e
		}
		if !safeLocal(base) {
			return "", errUnsafe
		}
	}
	return base, nil
}

func validTree(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, e error) error {
		if e != nil || invalidComponent(d.Name()) || !safeLocal(path) || !(d.Type().IsRegular() || d.IsDir()) {
			return errUnsafe
		}
		return nil
	})
}

// filepath.IsLocal may delegate DOS device names with extensions to
// different Windows versions. Keep one conservative policy on all hosts.
func invalidComponent(name string) bool {
	if name == "" || strings.TrimRight(name, ". ") != name || strings.ContainsAny(name, "<>:\"/\\|?*") {
		return true
	}
	for _, ch := range name {
		if ch < 32 {
			return true
		}
	}
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "NUL", "PRN", "AUX", "CONIN$", "CONOUT$":
		return true
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		switch stem[3:] {
		case "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
			return true
		}
	}
	return false
}

func planSize(r io.Reader, free uint64) error {
	return planCopy(r, free, "")
}

// lsjson may list children before a directory. Reject a case alias or a
// file in place of a directory regardless of listing order on Drive.
func planCopy(r io.Reader, free uint64, local string) error {
	d := json.NewDecoder(r)
	if tok, e := d.Token(); e != nil || tok != json.Delim('[') {
		return errMount
	}
	type entry struct {
		path          string
		dir, explicit bool
	}
	seen := map[string]entry{}
	missingSize := false
	for d.More() {
		var f struct {
			Path    string
			Size    *int64
			IsDir   bool
			ModTime time.Time
		}
		if d.Decode(&f) != nil {
			return errMount
		}
		path := filepath.FromSlash(f.Path)
		if !filepath.IsLocal(path) || filepath.Clean(path) != path {
			return errUnsafe
		}
		for _, part := range strings.Split(f.Path, "/") {
			if invalidComponent(part) {
				return errUnsafe
			}
		}
		for p := path; p != "."; p = filepath.Dir(p) {
			key := strings.ToUpper(p)
			explicit := p == path
			dir := !explicit || f.IsDir
			prev, ok := seen[key]
			if ok && (prev.path != p || prev.dir != dir || (explicit && prev.explicit)) {
				return errUnsafe
			}
			if ok && !explicit {
				break
			}
			seen[key] = entry{p, dir, explicit}
		}
		if f.IsDir {
			continue
		}
		if f.Size == nil {
			missingSize = true
			continue
		}
		if *f.Size < 0 {
			return errDisk
		}
		// Never treat unrelated local data as available disk space. Retain
		// room for the previous version when a download will replace a file.
		if local != "" && !f.ModTime.IsZero() {
			name := filepath.Join(local, path)
			fi, e := os.Lstat(name)
			if e == nil {
				if !fi.Mode().IsRegular() || !safeLocal(name) {
					return errUnsafe
				}
				if fi.Size() == *f.Size && fi.ModTime().Equal(f.ModTime) {
					continue
				}
			} else if !os.IsNotExist(e) {
				return errUnsafe
			}
		}
		if uint64(*f.Size) > free {
			return errDisk
		}
		free -= uint64(*f.Size)
	}
	if tok, e := d.Token(); e != nil || tok != json.Delim(']') || missingSize {
		return errMount
	}
	if _, e := d.Token(); e != io.EOF {
		return errMount
	}
	return nil
}

var (
	errAllChanged     = errors.New("all prior files changed")
	errDeleted        = errors.New("deletion blocked")
	errOfflineAccount = errors.New("offline identity check failed")
)

// Output captures a bounded prefix/suffix of stderr on failure. Never
// persist raw engine output or expose filenames and account details.
func syncFailure(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		msg := string(exit.Stderr)
		switch {
		case strings.Contains(msg, "Safety abort: all files were changed"):
			return errAllChanged
		case strings.Contains(msg, "Safety abort: too many deletes"):
			return errDeleted
		}
	}
	return errMount
}

// Keep the four-transfer default. Larger blocks reduce upload requests;
// each active upload can buffer one block. Only offline Drive copies
// use a lower parallel-read threshold, never interactive VFS reads.
func transferArgs(args []string, offlineGoogle bool) []string {
	args = append(args, "--drive-chunk-size", "32Mi", "--onedrive-chunk-size", "20Mi")
	if offlineGoogle {
		args = append(args, "--multi-thread-cutoff", "128Mi")
	}
	return args
}

func bisyncArgs(remote, dir, state, backup string, initial bool) []string {
	args := []string{"bisync", remote, dir, "--workdir", state, "--backup-dir2", backup,
		"--max-delete", "0", "--conflict-resolve", "none", "--conflict-loser", "num", "--compare", "size,modtime,checksum",
		"--resilient", "--recover", "--create-empty-src-dirs", "--exclude", "desktop.ini", "--exclude", "Thumbs.db", "--exclude", "~$*"}
	if initial {
		args = append(args, "--resync")
	}
	return args
}

func runOffline(engine string, env []string, remote, base string) error {
	return reconcile(engine, env, remote, base, false)
}

func reconcile(engine string, env []string, remote, base string, automatic bool) error {
	if automatic && !readyPair(base) {
		return errUnsafe
	}
	if validTree(base) != nil {
		return errUnsafe
	}
	dir := filepath.Join(base, "My Drive")
	state := filepath.Join(base, "state")
	ready := filepath.Join(base, "ready")
	_, e := os.Stat(ready)
	first := os.IsNotExist(e)
	if e != nil && !first {
		return e
	}
	if !first && !readyPair(base) {
		return errUnsafe
	}
	if first && automatic {
		return errUnsafe
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	command := func(args ...string) *exec.Cmd {
		args = append(args, "--config", "NUL", "--drive-skip-gdocs", "--drive-skip-shortcuts", "--drive-use-trash=true", "--no-console", "--retries", "1", "--skip-links")
		cmd := exec.CommandContext(ctx, engine, args...)
		cmd.Env = env
		cmd.Dir = filepath.Dir(engine)
		cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
		return cmd
	}
	var free uint64
	p, _ := windows.UTF16PtrFromString(base)
	if windows.GetDiskFreeSpaceEx(p, &free, nil, nil) != nil || free <= 1<<30 {
		return errDisk
	}
	budget := free - (1 << 30)
	local := ""
	if !first {
		local = dir
	}
	scan := command("lsjson", remote, "-R", "--no-mimetype")
	pipe, e := scan.StdoutPipe()
	if e != nil || scan.Start() != nil {
		return errMount
	}
	e = planCopy(pipe, budget, local)
	if e != nil {
		cancel()
		_ = scan.Wait()
		return e
	}
	if scan.Wait() != nil {
		return errMount
	}
	if first {
		if e = os.Mkdir(dir, 0700); e != nil {
			return errUnsafe
		}
		if e = os.Mkdir(state, 0700); e != nil {
			_ = os.Remove(dir)
			return errUnsafe
		}
		// Never resync over an existing copy. Preserve interrupted first copies outside the next pair.
		defer func() {
			if _, err := os.Stat(ready); !os.IsNotExist(err) {
				return
			}
			recovery, err := os.MkdirTemp(base, "incomplete-")
			if err != nil {
				return
			}
			_ = os.Rename(dir, filepath.Join(recovery, "My Drive"))
			_ = os.Rename(state, filepath.Join(recovery, "state"))
		}()
		if entries, e := os.ReadDir(dir); e != nil || len(entries) != 0 {
			return errUnsafe
		}
	}
	if !first {
		if !readyPair(base) {
			return errUnsafe
		}
		if e := checkWriters(dir, time.Now(), automatic); e != nil {
			return e
		}
	}
	backup, e := os.MkdirTemp(base, "history-")
	if e != nil {
		return e
	}
	defer os.Remove(backup) // Only succeeds for an empty history directory.
	args := transferArgs(bisyncArgs(remote, dir, state, backup, first), slices.Contains(env, "RCLONE_CONFIG_HND_TYPE=drive"))
	if _, err := command(args...).Output(); err != nil {
		return syncFailure(err)
	}

	if first {
		return os.WriteFile(ready, []byte("1"), 0600)
	}
	return nil
}

func (c *controller) offline(ctx context.Context, a *auth.FullAccount, cmd int, m *mount, tick bool) string {
	l := a.Letter
	key := a.Key()
	s := c.auto[key]
	if s == nil {
		s = &autoSchedule{due: time.Now().Add(time.Minute)}
		c.auto[key] = s
		if root, e := os.UserCacheDir(); e == nil && filepath.IsAbs(root) {
			base := filepath.Join(root, "HNDCloudDrive-Full", "offline", key)
			if safeLocal(base) && safeLocal(filepath.Dir(base)) && safeLocal(filepath.Dir(filepath.Dir(base))) {
				s.enabled = autoEnabled(base, key)
			}
		}
	}
	if ch := c.jobs[l]; ch != nil {
		select {
		case e := <-ch:
			delete(c.jobs, l)
			previousDue := s.due
			s.due = time.Now().Add(autoInterval)
			switch e {
			case quickClean, quickSent, quickWaiting:
				s.due = previousDue
				if e == quickSent {
					c.results[l] = "Đã lưu bản sửa riêng trên đám mây (HND offline)."
				}
				if e == quickWaiting {
					c.results[l] = "Còn bản sửa trên máy. Sẽ thử lại sau."
				}
				if e == quickClean && c.results[l] == "Còn bản sửa trên máy. Sẽ thử lại sau." {
					c.results[l] = ""
				}
			case nil:
				c.results[l] = "Đã đồng bộ ngoại tuyến. Xem các tệp .conflict nếu hai bên cùng sửa."
			case errEditing:
				s.due = time.Now().Add(time.Minute)
				c.results[l] = "Hãy đóng tệp đang sửa và đồng bộ lại."
				if s.enabled {
					c.results[l] = "Tệp đang mở hoặc vừa sửa. Sẽ kiểm tra lại sau một phút."
				}
			case errOfflineAccount:
				c.results[l] = "Chưa xác minh được tài khoản. Kiểm tra mạng và phiên đăng nhập."
			case errAllChanged:
				c.results[l] = "Đã dừng vì tất cả tệp cũ đều thay đổi. Sao lưu và đối chiếu hai bên trước khi tiếp tục."
			case errDeleted:
				c.results[l] = "Đã chặn xóa hoặc đổi tên ngoại tuyến. Khôi phục đường dẫn bị thiếu trước khi thử lại."
			case errDisk:
				c.results[l] = "Thiếu chỗ trống cho bản ngoại tuyến."
			case errUnsafe:
				c.results[l] = "Đã dừng vì đường dẫn trùng, không an toàn hoặc bản đầu còn dở."
			default:
				c.results[l] = "Đồng bộ chưa xong. Kiểm tra mạng, dung lượng, tệp bị xóa và bản sao trước khi thử lại."
			}
		default:
			return "Đang đồng bộ ngoại tuyến… Hãy chờ trước khi sửa tệp hoặc thoát."
		}
	}
	automatic := tick && cmd == 0 && s.canStart(time.Now(), len(c.jobs) == 0, m != nil)
	if !automatic && cmd != 610 && cmd != 611 && cmd != 614 && cmd != 615 {
		return c.results[l]
	}
	if automatic {
		s.due = time.Now().Add(time.Minute)
	}
	base, e := offlineBase(a)
	if e != nil {
		return "Không mở được vùng ngoại tuyến."
	}
	if cmd == 614 || cmd == 615 {
		on := cmd == 614
		if e := setAuto(base, key, on); e != nil {
			if e == errUnsafe {
				return "Hãy hoàn tất Đồng bộ ngoại tuyến trước khi bật tự động."
			}
			return "Không lưu được tùy chọn tự đồng bộ."
		}
		s.enabled = on
		s.due = time.Now().Add(autoInterval)
		c.results[l] = "Đã tắt tự đồng bộ cho ổ " + l + ":."
		if on {
			c.results[l] = "Đã bật tự đồng bộ mỗi 5 phút cho ổ " + l + ": khi ứng dụng đang chạy."
		}
		return c.results[l]
	}
	if automatic && (!autoEnabled(base, key) || !readyPair(base)) {
		s.enabled = false
		c.results[l] = "Đã tạm dừng tự đồng bộ. Kiểm tra bản ngoại tuyến và bật lại."
		return c.results[l]
	}
	if cmd == 611 {
		path := filepath.Join(base, "My Drive")
		if fi, err := os.Stat(path); err != nil || !fi.IsDir() || !safeLocal(path) || launch(path) != nil {
			return "Hãy đồng bộ ngoại tuyến trước."
		}
		return c.results[l]
	}
	if len(c.jobs) > 0 {
		return "Chờ tài khoản khác đồng bộ ngoại tuyến xong."
	}
	if m == nil {
		return "Kết nối ổ trước khi đồng bộ."
	}
	stats, e := m.stats()
	if e != nil || stats.busy() || !occupied(l) {
		return "Chờ ổ trực tuyến tải lên xong."
	}
	ch := make(chan error, 1)
	c.jobs[l] = ch
	// Use this job's own account snapshot. A network timeout must not
	// prevent the user opening the other account's local copy.
	go func(account auth.FullAccount) {
		if refreshAccount(ctx, &account) != nil {
			ch <- errOfflineAccount
			return
		}
		engine, e := enginePath()
		if e != nil {
			ch <- errMount
			return
		}
		env, e := childEnv(&account)
		if e != nil {
			ch <- errOfflineAccount
			return
		}
		ch <- reconcile(engine, env, "hnd:", base, automatic)
	}(*a)
	return "Đang đồng bộ ngoại tuyến… Hãy chờ trước khi sửa tệp hoặc thoát."
}
