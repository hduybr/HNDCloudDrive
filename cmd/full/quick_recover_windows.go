//go:build windows && amd64

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
)

var (
	quickClean   = errors.New("local snapshots checked")
	quickSent    = errors.New("local edit preserved separately")
	quickWaiting = errors.New("local copy still pending")
)

func (q quickPaths) pending() string { return filepath.Join(q.home, "resume") }
func (q quickPaths) arm() error {
	f, e := os.OpenFile(q.pending(), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if os.IsExist(e) {
		if safeLocal(q.pending()) {
			return nil
		}
		return errUnsafe
	}
	if e != nil {
		return e
	}
	return f.Close()
}

// Never publish a rename, deletion or untracked file. Cloud providers differ
// in conditional write support, so publish a stable, per-edit recovery copy
// at the account root instead of modifying a potentially changed original.
func recoveryName(x quickEntry, sum string) string {
	base := filepath.Base(x.Path)
	ext := filepath.Ext(base)
	if len(ext) > 24 {
		ext = ""
	}
	stem := strings.TrimSuffix(base, ext)
	if len(stem) > 80 {
		stem = "Document"
	}
	return fmt.Sprintf("%s (HND offline %.12x)%s", stem, sha256.Sum256([]byte(x.Owner+"\x00"+x.Path+"\x00"+sum)), ext)
}

type quickUpload func(path, destination, sum string) error

func (q quickPaths) recoverEntry(x quickEntry, send quickUpload) (bool, error) {
	p, e := quickPath(q.files, x.Path, false)
	if e != nil {
		return false, e
	}
	// The common case is an unmodified temporary copy. Verify and
	// discard it with one read instead of hashing it twice.
	if !x.Pin && x.Sent == "" && q.releaseChecked(x.Path, true) == nil {
		return false, nil
	}
	f, e := lockedRead(p)
	if e != nil {
		return false, e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return false, e
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if sum == x.Base {
		if !x.Pin && x.Sent == "" {
			return false, errEditing
		}
		return false, nil
	}
	if sum == x.Sent {
		return false, nil
	}
	if e = send(p, recoveryName(x, sum), sum); e != nil {
		return false, e
	}
	now, e := q.readEntry(x.Path)
	if e != nil || now != x {
		return false, errUnsafe
	}
	x.Sent = sum
	return true, q.save(x)
}

func (q quickPaths) recover(owner string, send quickUpload) error {
	if q.owner == "" || q.owner != owner || !safeLocal(q.pending()) || !safeLocal(q.records) || !safeLocal(q.files) || q.bufferedEdits() {
		return quickWaiting
	}
	entries, e := q.entries()
	if e != nil {
		return quickWaiting
	}
	result := quickClean
	for _, x := range entries {
		sent, e := q.recoverEntry(x, send)
		if e != nil {
			result = quickWaiting
			continue
		}
		if sent && result == quickClean {
			result = quickSent
		}
	}
	if result != quickWaiting && os.Remove(q.pending()) != nil {
		return quickWaiting
	}
	return result
}

func publishQuick(ctx context.Context, engine string, env []string, local, dst, sum string) error {
	run := func(out io.Writer, args ...string) error {
		args = append(args, "--config", "NUL", "--no-console", "--retries", "1", "--skip-links", "--drive-skip-shortcuts", "--drive-skip-gdocs")
		cmd := exec.CommandContext(ctx, engine, args...)
		cmd.Dir = filepath.Dir(engine)
		cmd.Env = env
		cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
		cmd.Stdout = out
		return cmd.Run()
	}
	if e := run(nil, "copyto", local, dst, "--immutable", "--ignore-existing", "--no-traverse", "--no-update-modtime"); e != nil {
		return e
	}
	h := sha256.New()
	if e := run(h, "cat", dst); e != nil || hex.EncodeToString(h.Sum(nil)) != sum {
		return errUnsafe
	}
	return nil
}

func (c *controller) resumeQuick(a *auth.FullAccount, m *mount) {
	if m == nil || m.local != nil || len(c.jobs) > 0 || m.account == nil || m.account.Key() != a.Key() || time.Now().Before(m.quickDue) {
		return
	}
	m.quickDue = time.Now().Add(time.Minute)
	q, e := quickRoot(a)
	if e != nil || !safeLocal(q.pending()) || q.bufferedEdits() {
		return
	}
	ch := make(chan error, 1)
	c.jobs[a.Letter] = ch
	go func(account auth.FullAccount) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		var engine string
		var env []string
		var checked bool
		ch <- q.recover(account.Key(), func(src, name, sum string) error {
			if !checked {
				checked = true
				if refreshAccount(ctx, &account) != nil || account.Key() != q.owner {
					return errOfflineAccount
				}
				path, e := enginePath()
				if e != nil {
					return e
				}
				engine = path
				env, e = childEnv(&account)
				if e != nil {
					return e
				}
			}
			if len(env) == 0 || !m.alive() || ctx.Err() != nil {
				return errMount
			}
			return publishQuick(ctx, engine, env, src, "hnd:"+name, sum)
		})
	}(*a)
}
