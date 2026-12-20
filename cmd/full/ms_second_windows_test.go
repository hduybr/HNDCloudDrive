//go:build windows && amd64

package main

import (
	"context"
	"hnd/clouddrive/auth"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSecondOneDriveAfterBackoff(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", root)
	if d, e := os.UserCacheDir(); e != nil || d != root {
		t.Fatal("cache")
	}
	first, e := auth.SaveOneDrive("first", "personal", "one@example.invalid", testMS().Token, nil)
	if e != nil {
		t.Fatal("first")
	}
	m := &mount{account: first, done: make(chan struct{})}
	second := testMS().Token
	second.AccessToken = "synthetic-second"
	second.RefreshToken = "second-refresh"
	p := &pendingMSLogin{token: second, until: time.Now().Add(time.Hour)}
	c := controller{pendingMS: p, mounts: map[string]*mount{first.Letter: m}}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	calls := 0
	http.DefaultTransport = mockDriveRead(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Bearer synthetic-second" || r.URL.Host != "graph.microsoft.com" {
			t.Fatal("wrong identity")
		}
		body := `{"mail":"two@example.invalid"}`
		if calls == 1 && r.URL.Path != "/v1.0/me" {
			t.Fatal("unexpected profile path")
		}
		if calls > 1 {
			if r.URL.Path != "/v1.0/me/drive" || r.URL.Query().Get("$select") != "id,driveType" {
				t.Fatal("unnecessary drive fields")
			}
			if calls == 2 || calls == 3 {
				status := 429
				if calls == 3 {
					status = 503
				}
				return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": {"300"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
			body = `{"id":"second","driveType":"personal"}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for i := 2; i <= 3; i++ {
		if _, e := c.resumeMS(context.Background()); e != errMSWaiting || time.Until(p.due) < 299*time.Second {
			t.Fatal("backoff")
		}
		if _, e := c.resumeMS(context.Background()); e != errMSWaiting || calls != i {
			t.Fatal("early retry")
		}
		p.due = time.Time{}
	}
	fresh, e := c.resumeMS(context.Background())
	if e != nil || fresh.Letter == first.Letter || fresh.MSDrive != "second" || c.pendingMS != nil || c.mounts[first.Letter] != m {
		t.Fatal("second account")
	}
	all, e := auth.FullAccounts()
	if e != nil || len(all) != 2 {
		t.Fatal("persistence")
	}
	matched := false
	for _, a := range all {
		if a.Letter == first.Letter {
			if sameEnrollment(a, fresh) || a.MSDrive != "first" || a.Token.RefreshToken != first.Token.RefreshToken {
				t.Fatal("first changed")
			}
			continue
		}
		matched = sameEnrollment(a, fresh)
		c.deferFirstQuota(a)
		c.accountQuota(a)
		if c.quotas[a.Key()].pending != nil {
			t.Fatal("quota requested too soon")
		}
		a.Token.AccessToken = "changed"
		if sameEnrollment(a, fresh) {
			t.Fatal("changed credentials")
		}
	}
	if !matched || calls != 4 {
		t.Fatal("redundant or missing request")
	}
}

func TestMSCooldownIsolated(t *testing.T) {
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	a, b := testMS(), testMS()
	a.ID = "isolated-a"
	b.ID = "isolated-b"
	defer func() {
		msPause.Lock()
		delete(msPause.until, a.Key())
		delete(msPause.until, b.Key())
		msPause.Unlock()
	}()
	calls := 0
	http.DefaultTransport = mockDriveRead(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"300"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"sample-id","driveType":"personal","quota":{"total":100}}`))}, nil
	})
	ctx := context.Background()
	if _, e := checkOne(ctx, a); e != errMSLimited {
		t.Fatal("retry-after")
	}
	pauseMS(a.Key(), time.Second)
	if msRemaining(a.Key()) < 299*time.Second {
		t.Fatal("cooldown shortened")
	}
	if oneQuota(ctx, a).Known || calls != 1 {
		t.Fatal("duplicate call while throttled")
	}
	if !oneQuota(ctx, b).Known || calls != 2 {
		t.Fatal("unrelated account blocked")
	}
}
