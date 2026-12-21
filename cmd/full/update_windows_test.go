//go:build windows && amd64

package main

import (
	"hnd/clouddrive/wincloud"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestUpdateControllerGate(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := wincloud.FullAction{Command: 607, Upgrade: true}
	for _, mode := range []string{"sync", "login", "pending", "open", "upload", "unknown", "idle"} {
		t.Run(mode, func(t *testing.T) {
			c := controller{mounts: map[string]*mount{}, retry: map[string]time.Time{}, notes: map[string]string{}, jobs: map[string]chan error{}, shares: map[string]shareView{}}
			switch mode {
			case "sync":
				c.jobs["Z"] = make(chan error)
			case "login":
				c.msFlight = &msFlight{done: make(chan struct{})}
			case "pending":
				c.pendingMS = &pendingMSLogin{until: time.Now().Add(time.Hour)}
			case "open", "upload", "unknown":
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/vfs/stats" {
						t.Error("attempted to stop busy mount")
					}
					switch mode {
					case "open":
						io.WriteString(w, `{"inUse":2,"diskCache":{"uploadsQueued":0,"uploadsInProgress":0,"erroredFiles":0,"outOfSpace":false}}`)
					case "upload":
						io.WriteString(w, `{"inUse":1,"diskCache":{"uploadsQueued":0,"uploadsInProgress":1,"erroredFiles":0,"outOfSpace":false}}`)
					default:
						io.WriteString(w, "{}")
					}
				}))
				defer srv.Close()
				c.mounts["Z"] = &mount{addr: strings.TrimPrefix(srv.URL, "http://"), done: make(chan struct{})}
			}
			if c.run(a).Exit != (mode == "idle") {
				t.Fatal("unexpected shutdown decision")
			}
		})
	}
}
