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
	"strings"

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
	d := json.NewDecoder(r)
	if tok, e := d.Token(); e != nil || tok != json.Delim('[') {
		return errMount
	}
	seen := map[string]bool{}
	for d.More() {
		var f struct {
			Path  string
			Size  int64
			IsDir bool
		}
		if d.Decode(&f) != nil {
			return errMount
		}
		path := filepath.FromSlash(f.Path)
		key := strings.ToUpper(path)
		if !filepath.IsLocal(path) || filepath.Clean(path) != path || seen[key] {
			return errUnsafe
		}
		for _, part := range strings.Split(f.Path, "/") {
			if invalidComponent(part) {
				return errUnsafe
			}
		}
		seen[key] = true
		if f.IsDir {
			continue
		}
		if f.Size < 0 || uint64(f.Size) > free {
			return errDisk
		}
		free -= uint64(f.Size)
	}
	if tok, e := d.Token(); e != nil || tok != json.Delim(']') {
		return errMount
	}
	return nil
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
	if !first {
		for _, p := range []string{dir, state} {
			if f, e := os.Stat(p); e != nil || !f.IsDir() {
				return errUnsafe
			}
		}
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
	if !first {
		// Files already present need no extra space unless modified. Allow room for their cumulative size.
		e = filepath.WalkDir(dir, func(p string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.Type().IsRegular() {
				f, e := d.Info()
				if e != nil {
					return e
				}
				budget += uint64(f.Size())
			}
			return nil
		})
		if e != nil {
			return errUnsafe
		}
	}
	scan := command("lsjson", remote, "-R", "--no-mimetype", "--no-modtime")
	pipe, e := scan.StdoutPipe()
	if e != nil || scan.Start() != nil {
		return errMount
	}
	e = planSize(pipe, budget)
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
	backup, e := os.MkdirTemp(base, "history-")
	if e != nil {
		return e
	}
	if command(bisyncArgs(remote, dir, state, backup, first)...).Run() != nil {
		return errMount
	}
	_ = os.Remove(backup)
	if first {
		return os.WriteFile(ready, []byte("1"), 0600)
	}
	return nil
}

func (c *controller) offline(ctx context.Context, a *auth.FullAccount, cmd int, m *mount) string {
	l := a.Letter
	if ch := c.jobs[l]; ch != nil {
		select {
		case e := <-ch:
			delete(c.jobs, l)
			switch e {
			case nil:
				c.results[l] = "Đã đồng bộ ngoại tuyến. Xem các tệp .conflict nếu hai bên cùng sửa."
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
	if cmd != 610 && cmd != 611 {
		return c.results[l]
	}
	base, e := offlineBase(a)
	if e != nil {
		return "Không mở được vùng ngoại tuyến."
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
	s, e := m.stats()
	if e != nil || s.busy() {
		return "Chờ ổ trực tuyến tải lên xong."
	}
	if a.Refresh(ctx) != nil {
		return "Kiểm tra lại kết nối tài khoản."
	}
	engine, e := enginePath()
	if e != nil {
		return "Kiểm tra bộ cài."
	}
	env, e := childEnv(a)
	if e != nil {
		return "Kiểm tra tài khoản."
	}
	ch := make(chan error, 1)
	c.jobs[l] = ch
	go func() { ch <- runOffline(engine, env, "hnd:", base) }()
	return "Đang đồng bộ ngoại tuyến… Hãy chờ trước khi sửa tệp hoặc thoát."
}
