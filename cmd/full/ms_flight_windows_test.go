//go:build windows && amd64

package main

import (
	"context"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
	"net/http"
	"os"
	"testing"
	"time"
)

func TestMSRetryDoesNotBlockController(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", root)
	if d, e := os.UserCacheDir(); e != nil || d != root {
		t.Fatal("unisolated cache")
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	started := make(chan struct{})
	finished := make(chan struct{})
	http.DefaultTransport = mockDriveRead(func(r *http.Request) (*http.Response, error) {
		close(started)
		defer close(finished)
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(1500 * time.Millisecond):
			return nil, errMount
		}
	})
	p := &pendingMSLogin{token: testMS().Token, until: time.Now().Add(time.Hour)}
	c := controller{pendingMS: p}
	now := time.Now()
	c.run(wincloud.FullAction{})
	elapsed := time.Since(now)
	t.Log("elapsed", elapsed)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request not started")
	}
	if elapsed >= time.Second {
		t.Fatal("blocked while Microsoft was unavailable")
	}
	c.run(wincloud.FullAction{Command: 616})
	c.run(wincloud.FullAction{})
	if !c.run(wincloud.FullAction{Command: 607}).Exit {
		t.Fatal("exit failed")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("request not canceled on exit")
	}
}

// Exercise the same asynchronous path as the panel, without a browser.
func (c *controller) resumeMS(ctx context.Context) (*auth.FullAccount, error) {
	if c.pendingMS == nil {
		return nil, errMount
	}
	a, e := c.stepMS(ctx)
	if f := c.msFlight; f != nil {
		select {
		case <-f.done:
			return c.stepMS(ctx)
		case <-time.After(3 * time.Second):
			c.cancelMS()
			return nil, errMount
		}
	}
	return a, e
}

func TestMSBrowserExclusiveAndStale(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", root)
	if d, e := os.UserCacheDir(); e != nil || d != root {
		t.Fatal("unisolated cache")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &msFlight{done: make(chan struct{}), browser: true, cancel: cancel}
	c := controller{msFlight: f}
	for _, id := range []int{0, 616, 618, 603, 0} {
		v := c.run(wincloud.FullAction{Command: id, Letter: "X"})
		if v.Refresh != f.done || v.Status == "" || c.msFlight != f || c.pendingMS != nil {
			t.Fatal("competing authorization")
		}
	}
	f.pending = &pendingMSLogin{token: testMS().Token, until: time.Now().Add(-time.Second), email: "test@example.invalid"}
	f.drive = oneDriveInfo{ID: "test-drive", DriveType: "personal"}
	close(f.done)
	v := c.run(wincloud.FullAction{})
	if ctx.Err() == nil || c.msFlight != nil || c.pendingMS != nil || v.Refresh != nil || len(v.Drives) > 0 || v.Status == "" {
		t.Fatal("expired grant was not safely discarded")
	}
}

func TestMSRetryWithSelectedDrive(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", root)
	if d, e := os.UserCacheDir(); e != nil || d != root {
		t.Fatal("unisolated cache")
	}
	a, e := auth.SaveOneDrive("synthetic-test", "personal", "test@example.invalid", testMS().Token, nil)
	if e != nil {
		t.Fatal("fixture")
	}
	m := &mount{account: a, done: make(chan struct{}), addr: "invalid address"}
	c := controller{mounts: map[string]*mount{a.Letter: m}, notes: map[string]string{}, retry: map[string]time.Time{}}
	c.run(wincloud.FullAction{})
	s := c.auto[a.Key()]
	s.enabled = true
	s.due = time.Now().Add(-time.Minute)
	f := &msFlight{done: make(chan struct{}), cancel: func() {}}
	c.msFlight = f
	c.run(wincloud.FullAction{Letter: a.Letter})
	if s.enabled || s.due.Before(time.Now()) || c.msFlight != f {
		t.Fatal("selected drive missed scheduled check")
	}
}
