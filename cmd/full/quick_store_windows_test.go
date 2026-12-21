//go:build windows && amd64

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hnd/clouddrive/auth"
)

func testQuickStore(t *testing.T) quickPaths {
	t.Helper()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	q, e := quickRoot(&auth.FullAccount{ID: "Synthetic-docs"})
	if e != nil {
		t.Fatal("synthetic workspace")
	}
	return q
}
func putTest(t *testing.T, p, data string) {
	t.Helper()
	if os.MkdirAll(filepath.Dir(p), 0700) != nil || os.WriteFile(p, []byte(data), 0600) != nil {
		t.Fatal("write fixture")
	}
}
func equalTest(t *testing.T, p, data string) {
	t.Helper()
	got, e := os.ReadFile(p)
	if e != nil || string(got) != data {
		t.Fatal("fixture changed")
	}
}
func TestQuickBudgetsAndPaths(t *testing.T) {
	for _, tc := range []struct{ gb, expected int64 }{{0, 0}, {4, 0}, {5, 1}, {19, 1}, {20, 3}, {49, 3}, {50, 5}, {99, 5}, {100, 10}} {
		if cacheBudget(uint64(tc.gb)*gib) != tc.expected*gib {
			t.Error("budget", tc.gb)
		}
	}
	for _, p := range []string{"", ".", "..", "a\\..\\file", "x/y", "x:y", "a\\AUX.txt", "a\\file. ", "a.lnk", "k.GDOC", "~$busy", "desktop.ini", "\\server\\share"} {
		if validQuick(p) {
			t.Fatal("unsafe path")
		}
	}
	for _, cmd := range []string{"--explorer-pin", "--explorer-release"} {
		if _, e := explorerPath(cmd, "Z:\\#"); e == nil {
			t.Fatal("root accepted")
		}
		if _, e := explorerPath(cmd, "Z:\\abc#"); e != nil {
			t.Fatal("valid item")
		}
	}
}
func TestQuickOnlyNewestFullyCached(t *testing.T) {
	q := testQuickStore(t)
	now := time.Now()
	add := func(root, rel, meta string, at time.Time) {
		p := filepath.Join(q.cache, "vfsMeta", root, rel)
		putTest(t, p, meta)
		if os.Chtimes(p, at, at) != nil {
			t.Fatal("stamp")
		}
		putTest(t, filepath.Join(q.cache, "vfs", root, rel), "test")
	}
	ok := "{\"Size\":4,\"Dirty\":false,\"Fingerprint\":\"v1\",\"Rs\":[{\"Pos\":0,\"Size\":4}]}"
	for i, bad := range []string{"{}", strings.Replace(ok, "false", "true", 1), strings.Replace(ok, "\"Pos\":0", "\"Pos\":1", 1), strings.Replace(ok, "4}]", "2}]", 1), strings.Replace(ok, "4}]", "5}]", 1), strings.Replace(ok, "v1", "", 1)} {
		name := fmt.Sprintf("a%d.bin", i)
		add("hnd", name, ok, now.Add(-time.Minute))
		add("hnd{33bd0}", name, bad, now)
	}
	add("hnd", "same.bin", ok, now)
	add("hnd{33bd0}", "same.bin", ok, now)
	add("other", "cross.bin", ok, now)
	add("hnd", "valid.bin", ok, now)
	found := 0
	if q.cached(func(rel, src string, n int64) error {
		if rel != "valid.bin" || n != 4 {
			t.Fatal("unsafe coverage")
		}
		found++
		return nil
	}) != nil || found != 1 {
		t.Fatal("coverage count", found)
	}
}
func TestQuickGuards(t *testing.T) {
	q := testQuickStore(t)
	src := filepath.Join(t.TempDir(), "item")
	putTest(t, src, "1")
	checks := 0
	if q.copyChecked("sample", src, true, func() bool { checks++; return checks == 1 }) == nil {
		t.Fatal("identity changed")
	}
	if _, e := os.Stat(filepath.Join(q.files, "sample")); !os.IsNotExist(e) {
		t.Fatal("partial")
	}
	if q.keep("sample", src, true) != nil {
		t.Fatal("pin")
	}
	p := filepath.Join(q.files, "sample")
	f, e := os.Open(p)
	if e != nil {
		t.Fatal("file open")
	}
	if quietCache(q.files) || q.release("sample") == nil {
		t.Fatal("released open item")
	}
	f.Close()
	if os.Link(p, p+"-link") != nil {
		t.Fatal("test link")
	}
	if q.release("sample") == nil {
		t.Fatal("released hardlink")
	}
	if os.Remove(p+"-link") != nil {
		t.Fatal("unlink")
	}
	x, _ := q.readEntry("sample")
	x.Owner = "other"
	if q.save(x) == nil {
		t.Fatal("account mix")
	}
	b, _ := json.Marshal(x)
	putTest(t, q.index("sample"), string(b))
	if _, e = q.entries(); e == nil {
		t.Fatal("tampered index")
	}
	equalTest(t, p, "1")
}
func TestQuickWritableWinFspReconnect(t *testing.T) {
	engine := os.Getenv("HND_TEST_RCLONE")
	if engine == "" {
		t.Skip("requires pinned engine")
	}
	q := testQuickStore(t)
	cloud := t.TempDir()
	src := filepath.Join(cloud, "doc.txt")
	putTest(t, src, "before outage")
	if q.keep("doc.txt", src, true) != nil {
		t.Fatal("prepare pin")
	}
	v, e := makeLocalView(q, gib)
	if e != nil || v.readOnly {
		t.Fatal("local mode")
	}
	offline, path := testQuickMount(t, engine, v, "", "")
	equalTest(t, filepath.Join(path, "doc.txt"), "before outage")
	putTest(t, filepath.Join(path, "doc.txt"), "changed offline")
	putTest(t, src, "independent cloud edit")
	local := filepath.Join(q.files, "doc.txt")
	for i := 0; i < 100; i++ {
		data, _ := os.ReadFile(local)
		if string(data) == "changed offline" && offline.canStop() {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if offline.stop() != nil {
		t.Fatal("close mount")
	}
	equalTest(t, local, "changed offline")
	if q.release("doc.txt") == nil {
		t.Fatal("lost pending edit")
	}
	putTest(t, filepath.Join(q.files, "untracked.txt"), "never send")
	var called int
	var version string
	send := func(path, name, sum string) error {
		if path != local || !validQuick(name) || !strings.Contains(name, "HND offline") {
			t.Fatal("unexpected source or destination")
		}
		version = filepath.Join(cloud, name)
		called++
		if called == 1 {
			return context.DeadlineExceeded
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		e := publishQuick(ctx, engine, isolatedEnv(), path, version, sum)
		if called == 2 && e != nil {
			t.Errorf("publish: %v", e)
		}
		return e
	}
	if q.recover("different", send) != quickWaiting || called != 0 {
		t.Fatal("other account")
	}
	if q.recover(q.owner, send) != quickWaiting || called != 1 {
		t.Fatal("interrupted")
	}
	if q.recover(q.owner, send) != quickSent || called != 2 {
		t.Fatal("resume")
	}
	equalTest(t, version, "changed offline")
	equalTest(t, src, "independent cloud edit")
	if q.arm() != nil || q.recover(q.owner, send) != quickClean || called != 2 {
		t.Fatal("duplicate")
	}
	putTest(t, version, "independent change")
	x, _ := q.readEntry("doc.txt")
	x.Sent = ""
	if q.save(x) != nil || q.arm() != nil || q.recover(q.owner, send) != quickWaiting || called != 3 {
		t.Fatal("conflicting destination")
	}
	equalTest(t, version, "independent change")
	equalTest(t, local, "changed offline")
	equalTest(t, src, "independent cloud edit")
	if q.release("doc.txt") == nil {
		t.Fatal("released pending edit")
	}
	files, _ := os.ReadDir(cloud)
	if len(files) != 2 {
		t.Fatal("untracked upload")
	}
}

func TestQuickPendingAndEviction(t *testing.T) {
	q := testQuickStore(t)
	src := filepath.Join(t.TempDir(), "seed")
	putTest(t, src, "v1")
	for _, p := range []string{"clean", "pinned", "modified"} {
		if q.keep(p, src, true) != nil {
			t.Fatal("seed")
		}
		x, e := q.readEntry(p)
		x.Pin = p == "pinned"
		if e != nil || q.save(x) != nil {
			t.Fatal("record")
		}
	}
	putTest(t, filepath.Join(q.files, "modified"), "v2")
	if q.arm() != nil {
		t.Fatal("arm")
	}
	block := filepath.Join(q.home, "write-cache", "vfsMeta", "local", "dirty")
	putTest(t, block, "{\"Dirty\":true}")
	calls := 0
	send := func(p, dst, sum string) error { calls++; return context.DeadlineExceeded }
	if q.recover(q.owner, send) != quickWaiting || calls != 0 {
		t.Fatal("buffered upload")
	}
	equalTest(t, filepath.Join(q.files, "clean"), "v1")
	putTest(t, block, "{\"Dirty\":false}")
	if q.recover(q.owner, send) != quickWaiting || calls != 1 {
		t.Fatal("pending")
	}
	if _, e := os.Stat(filepath.Join(q.files, "clean")); !os.IsNotExist(e) {
		t.Fatal("eviction")
	}
	equalTest(t, filepath.Join(q.files, "pinned"), "v1")
	equalTest(t, filepath.Join(q.files, "modified"), "v2")
	equalTest(t, src, "v1")
}
