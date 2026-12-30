//go:build windows && amd64

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
)

type localView struct {
	q        quickPaths
	root     string
	readOnly bool
	links    []viewLink
}

type viewLink struct{ path, src string }

func (v *localView) close() {
	if v == nil || !v.readOnly {
		return
	}
	for _, pair := range v.links {
		p := pair.path
		view, ve := os.Lstat(p)
		src, se := os.Lstat(pair.src)
		if ve != nil || se != nil || !view.Mode().IsRegular() || !os.SameFile(view, src) {
			continue
		}
		_ = os.Remove(p)
		for d := filepath.Dir(p); d != v.root && strings.HasPrefix(d, v.root+string(filepath.Separator)); d = filepath.Dir(d) {
			if os.Remove(d) != nil {
				break
			}
		}
	}
	_ = os.Remove(v.root)
}
func (v *localView) link(rel, src string) error {
	dst, e := quickPath(v.root, rel, true)
	if e != nil {
		return e
	}
	if _, e = os.Lstat(dst); e == nil {
		return nil
	}
	f, e := lockedRead(src)
	if e != nil {
		return e
	}
	defer f.Close()
	if e = os.Link(src, dst); e != nil {
		return e
	}
	v.links = append(v.links, viewLink{dst, src})
	return nil
}

// On a nearly full NTFS volume expose a read-only view of complete files
// through temporary hard links. Never create writable links into the VFS.
func makeLocalView(q quickPaths, budget int64) (*localView, error) {
	v := &localView{q: q, root: q.files, readOnly: budget == 0}
	if v.readOnly {
		dir, e := os.MkdirTemp(q.home, "view-")
		if e != nil {
			return nil, e
		}
		v.root = dir
	}
	success := false
	defer func() {
		if !success {
			v.close()
		}
	}()
	if w := filepath.Join(q.home, "write-cache"); !safeLocal(w) {
		if e := os.Mkdir(w, 0700); e != nil || !safeLocal(w) {
			return nil, errUnsafe
		}
	}
	if validTree(q.files) != nil {
		return nil, errUnsafe
	}
	entries, e := q.entries()
	if e != nil {
		return nil, e
	}
	for _, x := range entries {
		p, e := quickPath(q.files, x.Path, false)
		if e != nil {
			continue
		}
		st, e := os.Lstat(p)
		if e != nil {
			continue
		}
		if v.readOnly {
			if e = v.link(x.Path, p); e != nil {
				return nil, e
			}
		} else if !x.Pin {
			budget -= st.Size()
		}
	}
	e = q.cached(func(rel, src string, n int64) error {
		if v.readOnly {
			return v.link(rel, src)
		}
		if n <= budget {
			if e := q.keep(rel, src, false); e == nil {
				budget -= n
			}
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	if !v.readOnly {
		if e := q.arm(); e != nil {
			return nil, e
		}
	}
	success = true
	return v, nil
}

func (v *localView) args(target, addr string) []string {
	args := []string{"mount", v.root, target, "--config", "NUL", "--cache-dir", filepath.Join(v.q.home, "write-cache"),
		"--vfs-cache-mode", "writes", "--vfs-write-back", "0s", "--vfs-cache-max-age", "1m", "--dir-cache-time", "10s", "--poll-interval", "0", "--rc", "--rc-addr", addr, "--no-console", "--skip-links"}
	if v.readOnly {
		args = append(args, "--read-only")
	}
	return args
}

func startLocal(a *auth.FullAccount) (*mount, error) {
	if occupied(a.Letter) {
		return nil, errMount
	}
	path, e := enginePath()
	if e != nil {
		return nil, e
	}
	q, e := quickRoot(a)
	if e != nil {
		return nil, e
	}
	budget := shareBudget(q.home) / 2
	if q.bufferedEdits() {
		// Reuse the same absolute local backend even after disk space drops.
		budget = 1
	}
	v, e := makeLocalView(q, budget)
	if e != nil {
		return nil, e
	}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		v.close()
		return nil, e
	}
	m := &mount{account: a, addr: l.Addr().String(), password: rand.Text() + rand.Text(), done: make(chan struct{}), local: v}
	l.Close()
	cmd := exec.Command(path, v.args(a.Letter+":", m.addr)...)
	cmd.Env = append(isolatedEnv(), "RCLONE_VOLNAME=Offline - "+a.Letter, "RCLONE_RC_USER=hnd", "RCLONE_RC_PASS="+m.password)
	if occupied(a.Letter) || m.spawn(cmd, path) != nil {
		v.close()
		return nil, errMount
	}
	return m, nil
}

func (m *mount) spawn(cmd *exec.Cmd, path string) error {
	cmd.Dir = filepath.Dir(path)
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	if e := cmd.Start(); e != nil {
		return e
	}
	cmd.Env = nil
	m.cmd = cmd
	go func() {
		_ = cmd.Wait()
		m.iconMu.Lock()
		m.ended = true
		if m.removeIcon != nil {
			m.removeIcon()
		}
		m.iconMu.Unlock()
		m.local.close()
		close(m.done)
	}()
	return nil
}

// A failed login or rate limit never counts as an outage. Check Windows'
// network hint first and independently probe a provider TCP endpoint before
// switching. A local mount never receives provider credentials.
var hintProc = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetNetworkConnectivityHint")

func networkDown() bool {
	if hintProc.Find() != nil {
		return false
	}
	var hint [4]uint32
	code, _, _ := hintProc.Call(uintptr(unsafe.Pointer(&hint)))
	return code == 0 && (hint[0] == 0 || hint[0] == 1 || hint[0] == 2 || hint[0] == 4)
}
func providerReachable(a *auth.FullAccount) bool {
	host := "www.googleapis.com:443"
	if a.IsOneDrive() {
		host = "graph.microsoft.com:443"
	} else if a.IsDropbox() {
		host = "api.dropboxapi.com:443"
	}
	conn, e := net.DialTimeout("tcp", host, 2*time.Second)
	if e != nil {
		return false
	}
	conn.Close()
	return true
}

// A crash can leave a write in the local mount's own VFS. Let that
// exact workspace replay it before reconciling against the cloud.
func (q quickPaths) bufferedEdits() bool {
	if !safeLocal(q.pending()) {
		return false
	}
	root := filepath.Join(q.home, "write-cache")
	if _, e := os.Lstat(root); os.IsNotExist(e) {
		return false
	}
	if !safeLocal(root) {
		return true
	}
	meta := filepath.Join(root, "vfsMeta")
	if _, e := os.Lstat(meta); os.IsNotExist(e) {
		return false
	}
	return filepath.WalkDir(meta, func(p string, d fs.DirEntry, e error) error {
		if e != nil || !safeLocal(p) {
			return errUnsafe
		}
		if d.IsDir() {
			return nil
		}
		var x struct{ Dirty *bool }
		if quickJSON(p, &x) != nil || x.Dirty == nil || *x.Dirty {
			return errEditing
		}
		return nil
	}) != nil
}

func initialConnect(ctx context.Context, a *auth.FullAccount) (*mount, string, error) {
	q, e := quickRoot(a)
	if (e == nil && q.bufferedEdits()) || (networkDown() && !providerReachable(a)) {
		if m, e := startLocal(a); e == nil {
			return m, localLabel(m), nil
		}
	}
	return connect(ctx, a)
}
func localLabel(m *mount) string {
	if m.local.readOnly {
		return "Ngoại tuyến · Chỉ đọc"
	}
	return "Ngoại tuyến · Bản trên máy"
}

func quietCache(base string) bool {
	if _, e := os.Lstat(base); os.IsNotExist(e) {
		return true
	}
	return filepath.WalkDir(base, func(path string, d fs.DirEntry, e error) error {
		if e != nil || !safeLocal(path) {
			return errUnsafe
		}
		if d.IsDir() {
			return nil
		}
		ptr, e := windows.UTF16PtrFromString(path)
		if e != nil {
			return e
		}
		h, e := windows.CreateFile(ptr, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if e != nil {
			return errEditing
		}
		windows.CloseHandle(h)
		return nil
	}) == nil
}

type probeResult struct {
	down, verified, revoked, clientRejected bool
	epoch                                   uint64
	basis                                   *auth.FullAccount
	account                                 *auth.FullAccount
}

func (m *mount) cancelProbe() {
	if m.probeCancel != nil {
		m.probeCancel()
		m.probeCancel = nil
	}
	m.probing = nil
}
func (m *mount) probe(a *auth.FullAccount, down bool, epoch uint64) {
	ch := make(chan probeResult, 1)
	m.probing = ch
	local := m.local != nil
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	m.probeCancel = cancel
	ownerKey := m.account.Key()
	go func(copy auth.FullAccount) {
		defer cancel()
		basis := copy
		r := probeResult{account: &copy, basis: &basis, epoch: epoch}
		if !providerReachable(&copy) {
			r.down = down && networkDown()
		} else if local || (!down && googleProfile(&copy)) {
			e := refreshAccount(ctx, &copy)
			r.verified = e == nil && copy.Key() == ownerKey
			r.revoked = errors.Is(e, auth.ErrReauthorize)
			r.clientRejected = errors.Is(e, auth.ErrFullOAuthClient)
		}
		ch <- r
	}(*a)
}

func (c *controller) networkTick(a *auth.FullAccount, m *mount) *mount {
	if m == nil || !m.alive() || m.account == nil || m.account.Key() != a.Key() || len(c.jobs) > 0 {
		return m
	}
	now := time.Now()
	if c.googlePaused(a) || (c.awaitingRebind(a) && m.local == nil) {
		return m
	}
	if m.probing == nil {
		if now.Before(m.nextProbe) {
			return m
		}
		down := networkDown()
		if !down && m.local == nil {
			m.failedProbes = 0
			// rclone receives a token snapshot. Renew the saved Google grant separately.
			if !googleProfile(a) || now.Before(m.nextGoogleCheck) {
				return m
			}
			m.nextGoogleCheck = now.Add(10 * time.Minute)
		}
		m.nextProbe = now.Add(12 * time.Second)
		m.probe(a, down, c.googleEpoch[a.Letter])
		return m
	}
	var r probeResult
	select {
	case r = <-m.probing:
		m.cancelProbe()
	default:
		return m
	}
	return c.applyProbe(a, m, r, networkDown(), startLocal, func(a *auth.FullAccount) (*mount, string) { return mountChecked(a, oneDriveInfo{}) })
}

func (c *controller) applyProbe(a *auth.FullAccount, m *mount, r probeResult, down bool, local func(*auth.FullAccount) (*mount, error), online func(*auth.FullAccount) (*mount, string)) *mount {
	if r.account == nil || r.account.Key() != a.Key() || r.account.Letter != a.Letter || m.account.Key() != a.Key() || len(c.jobs) != 0 {
		return m
	}
	if googleProfile(a) && (c.mounts[a.Letter] != m || r.epoch != c.googleEpoch[a.Letter] || r.basis != nil && !sameRejectionGrant(a, r.basis) && !(r.verified && sameRejectionGrant(a, r.account))) {
		return m
	}
	if (r.revoked || r.clientRejected) && googleProfile(a) {
		// A dead or disconnected mount can report an old grant after sign-in.
		if !sameRejectionGrant(a, r.account) {
			return m
		}
		if r.clientRejected {
			c.noteGoogleFailure(a, auth.ErrFullOAuthClient)
			return m
		}
		// Keep an existing mount and all outstanding edits intact, including offline data.
		c.noteGoogleFailure(a, auth.ErrReauthorize)
		return m
	}
	if m.local == nil {
		if !r.down || !down {
			m.failedProbes = 0
			return m
		}
		m.failedProbes++
		if m.failedProbes < 2 {
			return m
		}
	} else if !r.verified && !r.revoked {
		if !r.down {
			m.nextProbe = time.Now().Add(time.Minute)
		}
		return m
	}
	if !m.canStop() {
		return m
	}
	q, e := quickRoot(a)
	if e != nil {
		return m
	}
	if m.local == nil {
		if !safeLocal(q.cache) || !safeLocal(filepath.Dir(q.cache)) || !quietCache(filepath.Join(q.cache, "vfs")) {
			return m
		}
	} else if q.bufferedEdits() || !quietCache(filepath.Join(q.home, "write-cache", "vfs")) || !quietCache(q.files) {
		return m
	}
	if m.stop() != nil {
		return m
	}
	delete(c.mounts, a.Letter)
	var next *mount
	if r.revoked {
		c.notes[a.Letter] = "Cần đăng nhập lại đúng tài khoản."
	} else if m.local != nil {
		*a = *r.account
		next, c.notes[a.Letter] = online(a)
	} else {
		next, e = local(a)
		if e != nil {
			c.notes[a.Letter] = "Không khởi động được ổ. Kiểm tra WinFsp và bộ cài."
		}
	}
	if next == nil {
		c.retry[a.Letter] = time.Now().Add(15 * time.Second)
	} else {
		c.mounts[a.Letter] = next
		if next.local == nil {
			delete(c.googleRebind, a.Letter)
		}
		delete(c.retry, a.Letter)
	}
	return next
}
