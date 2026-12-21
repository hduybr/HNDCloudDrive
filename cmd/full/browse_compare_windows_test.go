//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestBrowseWinFspComparison(t *testing.T) {
	if os.Getenv("HND_BROWSE_COMPARE") != "1" {
		t.Skip("manual timing comparison")
	}
	engine := os.Getenv("HND_TEST_RCLONE")
	for _, ttl := range []string{"2m", browseCacheTime(nil)} {
		t.Run(ttl, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			data := bytes.Repeat([]byte("HND-QA94"), 16384)
			if err := os.Mkdir(filepath.Join(dir, "folder"), 0700); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"fixture.bin", "folder/fixture.bin"} {
				if err := os.WriteFile(filepath.Join(dir, f), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			var lists atomic.Int32
			source := http.FileServer(http.Dir(dir))
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/") {
					lists.Add(1)
					time.Sleep(80 * time.Millisecond)
				}
				source.ServeHTTP(w, r)
			}))
			defer origin.Close()
			base, err := os.MkdirTemp("", "HND-QA94-")
			if err != nil {
				t.Fatal("create sandbox")
			}
			dest := filepath.Join(base, "mnt")
			defer func() {
				for range 50 {
					if _, err := os.Lstat(dest); os.IsNotExist(err) {
						break
					}
					time.Sleep(100 * time.Millisecond)
				}
				if e := os.Remove(base); e != nil {
					t.Error("mount cleanup pending")
				}
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, engine, "mount", "qa:", dest, "--config", "NUL", "--cache-dir", t.TempDir(), "--vfs-cache-mode", "full", "--dir-cache-time", ttl, "--poll-interval", "0", "--buffer-size", "8Mi", "--vfs-read-ahead", "4Mi", "--read-only", "--no-console")
			cmd.Env = append(isolatedEnv(), "RCLONE_CONFIG_QA_TYPE=http", "RCLONE_CONFIG_QA_URL="+origin.URL+"/")
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { cancel(); cmd.Wait() }()
			for i := 0; i < 100; i++ {
				if fi, err := os.Stat(dest); err == nil && fi.IsDir() {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			read := func(path string) time.Duration {
				start := time.Now()
				if path == "/folder/" {
					entries, e := os.ReadDir(filepath.Join(dest, "folder"))
					if e != nil || len(entries) != 1 || entries[0].Name() != "fixture.bin" {
						t.Fatal("fixture check failed: folder")
					}
				} else {
					b, e := os.ReadFile(filepath.Join(dest, "fixture.bin"))
					if e != nil || !bytes.Equal(b, data) {
						t.Fatal("fixture check failed: file")
					}
				}
				return time.Since(start)
			}
			for _, pause := range []time.Duration{0, 500 * time.Millisecond, 122 * time.Second} {
				time.Sleep(pause)
				n := lists.Load()
				file := read("/fixture.bin")
				folder := read("/folder/")
				t.Logf("cache=%s pause=%s file=%v folder=%v listings=%d", ttl, pause, file, folder, lists.Load()-n)
				if pause > time.Minute {
					if ttl == "5m" && lists.Load() != n {
						t.Error("unexpected re-list")
					}
					if ttl == "2m" && lists.Load() == n {
						t.Error("old cache was not exercised")
					}
				}
			}
			for _, p := range []string{"/folder/", "/fixture.bin"} {
				samples := make([]time.Duration, 30)
				for i := range samples {
					samples[i] = read(p)
				}
				sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
				t.Logf("cache=%s operation=%s median=%v p95=%v", ttl, p, samples[15], samples[28])
			}
		})
	}
}
