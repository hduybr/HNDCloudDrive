//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFullAutoPerAccount(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := &auth.FullAccount{Letter: "Z", ID: "sample-one"}
	b := &auth.FullAccount{Letter: "Y", ID: "sample-two"}
	base, err := offlineBase(a)
	if err != nil {
		t.Fatal(err)
	}
	if autoEnabled(base, a.Key()) || !errors.Is(setAuto(base, a.Key(), true), errUnsafe) {
		t.Fatal("enabled before first copy")
	}
	for _, part := range []string{"My Drive", "state"} {
		if e := os.Mkdir(filepath.Join(base, part), 0700); e != nil {
			t.Fatal(e)
		}
	}
	mark := filepath.Join(base, "ready")
	if e := os.WriteFile(mark, []byte("1"), 0600); e != nil {
		t.Fatal(e)
	}
	fresh := func() *controller {
		return &controller{auto: map[string]*autoSchedule{}, jobs: map[string]chan error{}, results: map[string]string{}}
	}
	c := fresh()
	ctx := context.Background()
	c.offline(ctx, a, 614, nil, false)
	if !autoEnabled(base, a.Key()) || autoEnabled(base, b.Key()) {
		t.Fatal("invalid preference scope")
	}
	c = fresh()
	c.offline(ctx, b, 0, nil, true)
	c.offline(ctx, a, 0, nil, true)
	if c.auto[b.Key()].enabled || !c.auto[a.Key()].enabled || len(c.jobs) != 0 {
		t.Fatal("unexpected restore")
	}
	c.offline(ctx, a, 615, nil, false)
	if autoEnabled(base, a.Key()) || c.auto[a.Key()].enabled {
		t.Fatal("disable failed")
	}
	if e := os.WriteFile(mark, nil, 0600); e != nil {
		t.Fatal(e)
	}
	if readyPair(base) || setAuto(base, a.Key(), true) == nil {
		t.Fatal("invalid readiness marker")
	}
	if e := os.Remove(mark); e != nil {
		t.Fatal(e)
	}
	if !errors.Is(reconcile("absent", nil, "unused", base, true), errUnsafe) {
		t.Fatal("automatic resync allowed")
	}
}
func TestFullAutoSchedule(t *testing.T) {
	now := time.Now()
	s := autoSchedule{true, now}
	if s.canStart(now, false, true) || s.canStart(now, true, false) || s.canStart(now.Add(-time.Second), true, true) || !s.canStart(now, true, true) {
		t.Fatal("timing or mount gate")
	}
	s.enabled = false
	if s.canStart(now, true, true) {
		t.Fatal("started while disabled")
	}
}
func TestFullAutoQuietTree(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "văn bản.txt")
	if e := os.WriteFile(p, []byte("example"), 0600); e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	if !errors.Is(quietTree(d, now), errEditing) {
		t.Fatal("file just saved")
	}
	later := now.Add(time.Minute)
	f, e := os.OpenFile(p, os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	got := quietTree(d, later)
	f.Close()
	if !errors.Is(got, errEditing) {
		t.Fatal("file open for write")
	}
	if e := quietTree(d, later); e != nil {
		t.Fatal(e)
	}
}

func TestFullAutoSurvivesPanelRefresh(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	c := new(controller)
	c.run(wincloud.FullAction{})
	due := &autoSchedule{enabled: true, due: time.Now().Add(time.Minute)}
	c.auto["test"] = due
	c.run(wincloud.FullAction{})
	if c.auto["test"] != due {
		t.Fatal("panel reset the deadline")
	}
}
