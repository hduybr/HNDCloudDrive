//go:build windows && amd64

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
)

func TestGoogleSharedReopenClearsOnlyRetiredChild(t *testing.T) {
	a, b := &auth.FullAccount{ID: "owner-a", Letter: "S"}, &auth.FullAccount{ID: "owner-b", Letter: "T"}
	c := controller{mounts: map[string]*mount{}, shares: map[string]shareView{}}
	old := &mount{account: a, done: make(chan struct{})}
	c.attachShared(shareView{owner: a.ID, letter: "S"}, old)
	c.attachShared(shareView{owner: b.ID, letter: "T"}, &mount{account: b, done: make(chan struct{})})
	c.markGoogleShares(a)
	c.markGoogleShares(b)
	close(old.done)
	var v wincloud.FullView
	c.showShares(wincloud.FullAction{}, &v)
	if c.googleShareStale["S"] != "" || c.googleShareStale["T"] != b.ID || len(v.Drives) != 1 || v.Drives[0].Letter != "T" || !v.Drives[0].SharedNeedsReopen {
		t.Fatal("dead child state leaked or sibling was cleared")
	}
	// Same owner and letter can now be used again, with a fresh mounted grant.
	next := &mount{account: a, done: make(chan struct{})}
	c.attachShared(shareView{owner: a.ID, letter: "S"}, next)
	v = wincloud.FullView{}
	c.showShares(wincloud.FullAction{}, &v)
	if c.googleShareStale["S"] != "" || c.googleShareStale["T"] != b.ID || v.Drives[1].Letter != "S" || v.Drives[1].SharedNeedsReopen {
		t.Fatal("fresh child retains retired status")
	}
	// Exercise actual disconnect action and fake rclone RC. Never real disk.
	c.markGoogleShares(a)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/vfs/stats":
			io.WriteString(w, `{"inUse":0,"diskCache":{"uploadsQueued":0,"uploadsInProgress":0,"erroredFiles":0,"outOfSpace":false}}`)
		case "/core/quit":
			close(next.done)
			io.WriteString(w, "{}")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	next.addr = strings.TrimPrefix(srv.URL, "http://")
	v = wincloud.FullView{}
	c.showShares(wincloud.FullAction{Letter: "S", Command: 606}, &v)
	if c.mounts["S"] != nil || c.googleShareStale["S"] != "" || c.googleShareStale["T"] != b.ID {
		t.Fatal("successful close left stale flag or cleared sibling")
	}
}
