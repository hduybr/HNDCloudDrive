//go:build windows && amd64

package main

import (
	"context"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFirstUsableDrive(t *testing.T) {
	c := controller{mounts: map[string]*mount{}, notes: map[string]string{}, retry: map[string]time.Time{}}
	accounts := []*auth.FullAccount{{Letter: "Z"}, {Letter: "W", DropboxID: "dbid:qa"}}
	slow := make(chan struct{})
	start := time.Now()
	timed := time.AfterFunc(2*time.Second, func() { close(slow) })
	defer timed.Stop()
	seen := false
	c.startBatch(context.Background(), accounts, func(_ context.Context, a *auth.FullAccount) (*mount, string, error) {
		if a.Letter == "Z" {
			<-slow
			return nil, "offline", nil
		}
		return &mount{account: a, done: make(chan struct{})}, "", nil
	}, func(v wincloud.FullView) {
		if !timed.Stop() {
			t.Fatal("waited for slow account")
		}
		if !v.Partial || len(v.Drives) != 2 || v.Drives[0].Ready || !v.Drives[1].Ready || !v.Drives[1].Dropbox || v.Drives[1].Letter != "W" {
			t.Fatal("wrong early view")
		}
		t.Log("first usable drive", time.Since(start))
		seen = true
		close(slow)
	}, func(l string, m *mount) bool { return l == "W" })
	if !seen || len(c.retry) != 1 || c.mounts["W"] == nil {
		t.Fatal("missing ready drive")
	}
}
func TestExitPreflight(t *testing.T) {
	for _, row := range []struct {
		json string
		ok   bool
	}{
		{`{"inUse":1,"diskCache":{"uploadsQueued":0,"uploadsInProgress":0,"erroredFiles":0,"outOfSpace":false}}`, true},
		{`{"inUse":2,"diskCache":{"uploadsQueued":0,"uploadsInProgress":0,"erroredFiles":0,"outOfSpace":false}}`, false},
		{`{"inUse":1,"diskCache":{"uploadsQueued":1,"uploadsInProgress":0,"erroredFiles":0,"outOfSpace":false}}`, false},
		{`{"inUse":1,"diskCache":{}}`, false}, {`{}`, false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/vfs/stats" {
				t.Error("unexpected shutdown")
			}
			io.WriteString(w, row.json)
		}))
		m := &mount{addr: strings.TrimPrefix(srv.URL, "http://"), done: make(chan struct{})}
		c := controller{mounts: map[string]*mount{"W": m}}
		if c.canExit() != row.ok {
			t.Error("invalid preflight")
		}
		srv.Close()
	}
}
