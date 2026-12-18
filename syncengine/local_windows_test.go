//go:build windows

package syncengine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsLocalApplyAndRecovery(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	if e := os.Mkdir(root, 0700); e != nil {
		t.Fatal(e)
	}
	recovery := filepath.Join(dir, "recovery")
	l, e := NewPreviewLocal(root, recovery)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(root, "a.txt")
	if e = os.WriteFile(path, []byte("original"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = l.Apply(context.Background(), "a.txt", digest("original"), digest("remote"), strings.NewReader("remote")); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(path)
	if e != nil || string(b) != "remote" {
		t.Fatal("remote apply failed", e)
	}
	backups, e := filepath.Glob(filepath.Join(recovery, "*", "previous"))
	if e != nil || len(backups) != 1 {
		t.Fatal("recovery backup missing", e)
	}
	b, e = os.ReadFile(backups[0])
	if e != nil || string(b) != "original" {
		t.Fatal("original not preserved", e)
	}
	l, e = NewPreviewLocal(root, recovery)
	if e != nil {
		t.Fatal(e)
	}
	if e = l.Apply(context.Background(), "a.txt", digest("original"), digest("remote"), strings.NewReader("remote")); e != nil {
		t.Fatal("replay failed", e)
	}
	if e = os.WriteFile(path, []byte("local edit"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = l.Apply(context.Background(), "a.txt", digest("remote"), digest("new remote"), strings.NewReader("new remote")); !errors.Is(e, ErrLocalChanged) {
		t.Fatal("local edit not protected", e)
	}
	b, e = os.ReadFile(path)
	if e != nil || string(b) != "local edit" {
		t.Fatal("local edit lost", e)
	}
}
func TestWindowsLocalRejectsBadDownload(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "workspace")
	os.Mkdir(root, 0700)
	l, e := NewPreviewLocal(root, filepath.Join(dir, "recovery"))
	if e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(root, "x.txt")
	if e = os.WriteFile(p, []byte("base"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = l.Apply(context.Background(), "x.txt", digest("base"), digest("wanted"), strings.NewReader("bad")); e == nil {
		t.Fatal("bad content accepted")
	}
	b, e := os.ReadFile(p)
	if e != nil || string(b) != "base" {
		t.Fatal("bad download modified original", e)
	}
}
