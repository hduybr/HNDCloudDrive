//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"hnd/clouddrive/auth"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func testQuickMount(t *testing.T, engine string, v *localView, cache, origin string, space ...uint64) (*mount, string) {
	t.Helper()
	parent, e := os.MkdirTemp("", "HND-QuickQA-")
	if e != nil {
		t.Fatal("temp")
	}
	dest := filepath.Join(parent, "volume")
	t.Cleanup(func() {
		for range 60 {
			if os.Remove(parent) == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Error("WinFsp did not remove mount point")
	})
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	m := &mount{local: v, addr: l.Addr().String(), password: rand.Text(), done: make(chan struct{})}
	l.Close()
	env := append(isolatedEnv(), "RCLONE_RC_USER=hnd", "RCLONE_RC_PASS="+m.password)
	var args []string
	if v == nil {
		env = append(env, "RCLONE_CONFIG_HND_TYPE=http", "RCLONE_CONFIG_HND_URL="+origin+"/")
		args = []string{"mount", "hnd:", dest, "--config", "NUL", "--cache-dir", cache, "--poll-interval", "0", "--rc", "--rc-addr", m.addr, "--read-only", "--no-console"}
		free := uint64(10 * gib)
		if len(space) > 0 {
			free = space[0]
		}
		args = append(args, cacheLimits(free, 4, false)...)
	} else {
		args = v.args(dest, m.addr)
	}
	cmd := exec.CommandContext(context.Background(), engine, args...)
	cmd.Env = env
	var log bytes.Buffer
	cmd.Stderr = &log
	if e = m.spawn(cmd, engine); e != nil {
		t.Fatal("start")
	}
	t.Cleanup(func() {
		if m.alive() {
			if m.stop() != nil {
				cmd.Process.Kill()
				<-m.done
				t.Error("cleanup")
			}
		}
	})
	for range 100 {
		if !m.alive() {
			t.Fatalf("engine stopped: %.120s", log.String())
		}
		if _, e := os.Stat(dest); e == nil {
			if _, e := m.stats(); e == nil {
				return m, dest
			}
		}
		time.Sleep(75 * time.Millisecond)
	}
	t.Fatal("not mounted")
	return nil, ""
}
func TestQuickCacheToOfflineWinFsp(t *testing.T) {
	engine := os.Getenv("HND_TEST_RCLONE")
	if engine == "" {
		t.Skip("requires pinned engine")
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := &auth.FullAccount{ID: "Synthetic-A"}
	q, e := quickRoot(a)
	if e != nil {
		t.Fatal("root")
	}
	origin := t.TempDir()
	data := bytes.Repeat([]byte("HND-Quick-QA"), 32768)
	os.Mkdir(filepath.Join(origin, "docs"), 0700)
	os.WriteFile(filepath.Join(origin, "docs", "fixture.bin"), data, 0600)
	os.WriteFile(filepath.Join(origin, "unread.bin"), data, 0600)
	srv := httptest.NewServer(http.FileServer(http.Dir(origin)))
	defer srv.Close()
	live, path := testQuickMount(t, engine, nil, q.cache, srv.URL)
	read := func(root string) {
		b, e := os.ReadFile(filepath.Join(root, "docs", "fixture.bin"))
		if e != nil || !bytes.Equal(b, data) {
			t.Fatalf("wrong offline bytes %d", len(b))
		}
	}
	read(path)
	rel := filepath.Join("docs", "fixture.bin")
	if e = q.keep(rel, filepath.Join(path, rel), true); e != nil {
		t.Fatalf("pin: %v", e)
	}
	if e = q.release(rel); e != nil {
		t.Fatalf("release: %v", e)
	}
	time.Sleep(5500 * time.Millisecond)
	if e = live.stop(); e != nil {
		t.Fatal("live close")
	}
	srv.Close()
	n := 0
	if e = q.cached(func(rel, src string, size int64) error { n++; return nil }); e != nil || n != 1 {
		t.Fatal("coverage", n)
	}
	other, _ := quickRoot(&auth.FullAccount{ID: "Synthetic-B"})
	other.cached(func(string, string, int64) error { t.Fatal("account mix"); return nil })
	for i := 0; i < 2; i++ {
		t.Run(fmt.Sprint("offline", i), func(t *testing.T) {
			v, e := makeLocalView(q, 0)
			if e != nil {
				t.Fatal("readonly view")
			}
			offline, path := testQuickMount(t, engine, v, "", "")
			read(path)
			if _, e = os.Stat(filepath.Join(path, "unread.bin")); !os.IsNotExist(e) {
				t.Fatal("unread file exposed")
			}
			if os.WriteFile(filepath.Join(path, "docs", "fixture.bin"), []byte("change"), 0600) == nil {
				t.Fatal("writable link")
			}
			if offline.stop() != nil {
				t.Fatal("offline stop")
			}
		})
	}
}

func TestQuickReplayGuard(t *testing.T) {
	q := testQuickStore(t)
	if q.arm() != nil {
		t.Fatal("marker")
	}
	meta := filepath.Join(q.home, "write-cache", "vfsMeta", "local", "doc")
	for _, row := range []struct {
		json string
		busy bool
	}{{"{\"Dirty\":true}", true}, {"{}", true}, {"{", true}, {"{\"Dirty\":false}", false}} {
		putTest(t, meta, row.json)
		if q.bufferedEdits() != row.busy {
			t.Fatal("unsafe replay")
		}
	}
}

func TestQuickAutomaticHandoffWinFsp(t *testing.T) {
	engine := os.Getenv("HND_TEST_RCLONE")
	if engine == "" {
		t.Skip("requires pinned engine")
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := &auth.FullAccount{ID: "QA-only-Handoff", Letter: "Q"}
	q, e := quickRoot(a)
	if e != nil {
		t.Fatal("root")
	}
	origin := t.TempDir()
	putTest(t, filepath.Join(origin, "read.bin"), "ready")
	srv := httptest.NewServer(http.FileServer(http.Dir(origin)))
	defer srv.Close()
	live, path := testQuickMount(t, engine, nil, q.cache, srv.URL)
	live.account = a
	equalTest(t, filepath.Join(path, "read.bin"), "ready")
	time.Sleep(5300 * time.Millisecond)
	srv.Close()
	c := controller{mounts: map[string]*mount{a.Letter: live}, notes: map[string]string{}, retry: map[string]time.Time{}, jobs: map[string]chan error{}}
	outage := probeResult{down: true, account: a}
	var localRoot, onlineRoot string
	offline := func(a *auth.FullAccount) (*mount, error) {
		v, e := makeLocalView(q, 0)
		if e != nil {
			t.Fatal("view")
		}
		local, p := testQuickMount(t, engine, v, "", "")
		local.account = a
		localRoot = p
		return local, nil
	}
	online := func(a *auth.FullAccount) (*mount, string) {
		restored := httptest.NewServer(http.FileServer(http.Dir(origin)))
		t.Cleanup(restored.Close)
		m, p := testQuickMount(t, engine, nil, q.cache, restored.URL)
		m.account = a
		onlineRoot = p
		return m, "restored"
	}
	tick := func(m *mount, r probeResult, down bool) *mount { return c.applyProbe(a, m, r, down, offline, online) }
	if tick(live, outage, true) != live || tick(live, outage, false) != live || tick(live, outage, true) != live {
		t.Fatal("brief outage")
	}
	c.jobs["Q"] = make(chan error)
	if tick(live, outage, true) != live {
		t.Fatal("switched during sync")
	}
	delete(c.jobs, "Q")
	m := tick(live, outage, true)
	if m == nil || m == live || m.local == nil || live.alive() {
		t.Fatal("expected offline")
	}
	equalTest(t, filepath.Join(localRoot, "read.bin"), "ready")
	if tick(m, probeResult{account: a}, false) != m {
		t.Fatal("unverified")
	}
	if tick(m, probeResult{account: &auth.FullAccount{ID: "other", Letter: a.Letter}, verified: true}, false) != m {
		t.Fatal("swapped owner")
	}
	valid := probeResult{account: a, verified: true}
	next := tick(m, valid, false)
	if next == nil || next == m || next.local != nil || m.alive() {
		t.Fatal("expected online")
	}
	equalTest(t, filepath.Join(onlineRoot, "read.bin"), "ready")
}

func TestQuickLowSpacePinWinFsp(t *testing.T) {
	engine := os.Getenv("HND_TEST_RCLONE")
	if engine == "" {
		t.Skip("requires pinned engine")
	}
	q := testQuickStore(t)
	dir := t.TempDir()
	putTest(t, filepath.Join(dir, "pin.bin"), "low disk")
	putTest(t, filepath.Join(dir, "read.bin"), "ordinary read")
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	m, p := testQuickMount(t, engine, nil, q.cache, srv.URL, 2*gib)
	equalTest(t, filepath.Join(p, "read.bin"), "ordinary read")
	if e := q.keep("pin.bin", filepath.Join(p, "pin.bin"), true); e != nil {
		t.Fatal("manual pin failed", e)
	}
	if m.stop() != nil {
		t.Fatal("live stop")
	}
	srv.Close()
	v, e := makeLocalView(q, 0)
	if e != nil {
		t.Fatal("low space view")
	}
	offline, path := testQuickMount(t, engine, v, "", "")
	equalTest(t, filepath.Join(path, "pin.bin"), "low disk")
	if _, e := os.Stat(filepath.Join(path, "read.bin")); !os.IsNotExist(e) {
		t.Fatal("unexpected automatic copy")
	}
	if offline.stop() != nil || q.release("pin.bin") != nil {
		t.Fatal("release")
	}
	equalTest(t, filepath.Join(dir, "pin.bin"), "low disk")
	if _, e := os.Lstat(v.root); !os.IsNotExist(e) {
		t.Fatal("leftover view")
	}
}

func TestQuickShares(t *testing.T) {
	for _, row := range []struct {
		gb, count int64
		shared    bool
		mode, cap string
	}{
		{2, 4, false, "writes", "268435456B"}, {10, 4, false, "full", "268435456B"},
		{50, 1, true, "full", "1342177280B"}, {101, 0, false, "full", "10737418240B"},
	} {
		args := cacheLimits(uint64(row.gb)*gib, row.count, row.shared)
		if args[1] != row.mode || args[3] != row.cap {
			t.Fatal("share limit")
		}
	}
}
