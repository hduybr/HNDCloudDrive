//go:build windows && amd64

package main

import (
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
	"os"
	"testing"
	"time"
)

// Use an isolated Windows cache with a synthetic mount. The disabled-on-disk
// guard must run on a due tick even while another login is throttled.
func TestOtherDriveTickDuringThrottle(t *testing.T) {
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
	p := &pendingMSLogin{token: testMS().Token, until: time.Now().Add(time.Hour), due: time.Now().Add(5 * time.Minute)}
	c.pendingMS = p
	s := c.auto[a.Key()]
	s.enabled = true
	s.due = time.Now().Add(-time.Minute)
	c.run(wincloud.FullAction{})
	if s.enabled || s.due.Before(time.Now()) {
		t.Error("scheduled safety check was starved")
	}
	if c.pendingMS != p || c.mounts[a.Letter] != m || len(c.jobs) != 0 {
		t.Error("unexpected login, mount or sync change")
	}
}
