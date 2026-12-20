//go:build windows && amd64

package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Test with the pinned production engine, two private temp trees and no Google credentials.
func TestFullOfflineEngine(t *testing.T) {
	engine := os.Getenv("HND_TEST_RCLONE")
	if engine == "" {
		t.Skip("set HND_TEST_RCLONE to the pinned binary")
	}
	data, err := os.ReadFile(engine)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != engineHash {
		t.Fatal("wrong test engine")
	}
	remote, base := t.TempDir(), t.TempDir()
	local := filepath.Join(base, "My Drive")
	env := []string{"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "TEMP=" + t.TempDir(), "TMP=" + t.TempDir(), "PATH=" + filepath.Join(os.Getenv("SystemRoot"), "System32")}
	sync := func() {
		t.Helper()
		if e := runOffline(engine, env, remote, base); e != nil {
			t.Fatal(e)
		}
	}
	put := func(dir, name, value string, offset int) {
		t.Helper()
		f := filepath.Join(dir, name)
		if e := os.MkdirAll(filepath.Dir(f), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(f, []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
		tm := time.Unix(1700000000+int64(offset), 0)
		if e := os.Chtimes(f, tm, tm); e != nil {
			t.Fatal(e)
		}
	}
	check := func(dir, name, value string) {
		t.Helper()
		b, e := os.ReadFile(filepath.Join(dir, name))
		if e != nil || !bytes.Equal(b, []byte(value)) {
			t.Fatalf("unexpected content %q: %q, %v", name, b, e)
		}
	}
	const name = "Tài liệu/Học kỳ I.txt"
	put(remote, name, "first", 0)
	put(remote, "keep.txt", "keep", 0)
	for i := 0; i < 205; i++ {
		put(remote, fmt.Sprintf("sub/%d.txt", i), "small", 0)
	}
	sync()
	check(local, name, "first")
	put(local, name, "local", 10)
	put(remote, "more.txt", "new", 10)
	if e := reconcile(engine, env, remote, base, true); e != nil {
		t.Fatal(e)
	}
	check(remote, name, "local")
	check(local, "more.txt", "new")
	put(local, name, "local-change", 20)
	put(remote, name, "remote-change", 30)
	sync()
	for _, dir := range []string{local, remote} {
		matches, _ := filepath.Glob(filepath.Join(dir, "Tài liệu", "*conflict*"))
		if len(matches) != 2 {
			t.Fatalf("conflict copies: %v", matches)
		}
		seen := map[string]bool{}
		for _, p := range matches {
			b, _ := os.ReadFile(p)
			seen[string(b)] = true
		}
		if !seen["local-change"] || !seen["remote-change"] {
			t.Fatal("conflict data lost")
		}
	}
	if e := reconcile(engine, env, remote, base, true); e != nil {
		t.Fatalf("repeat sync: %v", e)
	}
	if e := os.Remove(filepath.Join(local, "keep.txt")); e != nil {
		t.Fatal(e)
	}
	if e := reconcile(engine, env, remote, base, true); e == nil {
		t.Fatal("deletion was accepted")
	}
	check(remote, "keep.txt", "keep")
	put(local, "keep.txt", "keep", 0)
	sync()
	if e := os.Remove(filepath.Join(remote, "more.txt")); e != nil {
		t.Fatal(e)
	}
	if e := reconcile(engine, env, remote, base, true); e == nil {
		t.Fatal("remote deletion was accepted")
	}
	check(local, "more.txt", "new")

	// The production engine rejects a change to every existing file.
	// Keep that protection even in the one-file case, and explain it.
	remote, base = t.TempDir(), t.TempDir()
	local = filepath.Join(base, "My Drive")
	put(remote, "only.txt", "first", 0)
	sync()
	put(local, "only.txt", "other", 10)
	if e := runOffline(engine, env, remote, base); e != errAllChanged {
		t.Fatalf("all-changed guard: %v", e)
	}
	check(local, "only.txt", "other")
	check(remote, "only.txt", "first")
}
