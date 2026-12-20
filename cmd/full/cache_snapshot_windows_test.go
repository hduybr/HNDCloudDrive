//go:build windows && amd64

package main

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestPinnedCacheSnapshot(t *testing.T) {
	engine := os.Getenv("HND_TEST_RCLONE")
	if engine == "" {
		t.Skip("requires pinned engine")
	}
	data, err := os.ReadFile(engine)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != engineHash {
		t.Fatal("wrong engine")
	}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal("listener")
	}
	m := &mount{addr: l.Addr().String(), password: rand.Text() + rand.Text(), done: make(chan struct{})}
	l.Close()
	cmd := exec.Command(engine, "serve", "http", t.TempDir(), "--config", "NUL", "--rc", "--rc-addr", m.addr, "--addr", "127.0.0.1:0", "--cache-dir", t.TempDir(), "--vfs-cache-mode", "full")
	cmd.Env = append(isolatedEnv(), "RCLONE_RC_USER=hnd", "RCLONE_RC_PASS="+m.password)
	if cmd.Start() != nil {
		t.Fatal("start")
	}
	go func() { cmd.Wait(); close(m.done) }()
	defer func() {
		if m.alive() {
			cmd.Process.Kill()
			<-m.done
		}
	}()
	for i := 0; i < 50; i++ {
		if _, e := m.stats(); e == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !m.canStop() {
		t.Fatal("unexpected snapshot")
	}
	if m.stop() != nil {
		t.Fatal("shutdown")
	}
}
