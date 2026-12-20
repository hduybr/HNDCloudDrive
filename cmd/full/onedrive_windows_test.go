//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"golang.org/x/oauth2"
	"hnd/clouddrive/auth"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testMS() *auth.FullAccount {
	return &auth.FullAccount{MSDrive: "sample-id", MSKind: "personal", Token: &oauth2.Token{TokenType: "Bearer", AccessToken: "synthetic-token", RefreshToken: "synthetic-refresh", Expiry: time.Now().Add(time.Hour)}}
}
func TestMicrosoftConfig(t *testing.T) {
	engine := os.Getenv("HND_TEST_RCLONE")
	if engine == "" {
		t.Skip("requires pinned engine")
	}
	a := testMS()
	pass := rand.Text() + rand.Text()
	data, e := msSealed(a, pass)
	if e != nil || bytes.Contains(data, []byte(a.Token.AccessToken)) {
		t.Fatal("expected sealed data")
	}
	file := filepath.Join(t.TempDir(), "profile.conf")
	if os.WriteFile(file, data, 0600) != nil {
		t.Fatal("write")
	}
	env := append(isolatedEnv(), "RCLONE_CONFIG_PASS="+pass)
	raw, e := runMS(context.Background(), engine, env, "config", "show", "hnd", "--config", file, "--ask-password=false")
	if e != nil {
		t.Fatal("rclone cannot read profile")
	}
	got, e := msToken(raw)
	if e != nil || got.RefreshToken != a.Token.RefreshToken || got.AccessToken != a.Token.AccessToken {
		t.Fatal("token not retained")
	}
}
func TestMicrosoftEnvironment(t *testing.T) {
	t.Setenv("RCLONE_CONFIG_HND_CLIENT_SECRET", "other")
	env, e := childEnv(testMS())
	s := strings.Join(env, "\n")
	if e != nil || strings.Contains(s, "CLIENT_SECRET") || !strings.Contains(s, "HND_TYPE=onedrive") || !strings.Contains(s, "DRIVE_ID=sample-id") || strings.Contains(s, "Sites.Read") || !strings.Contains(s, "HARD_DELETE=false") {
		t.Fatal("unsafe backend")
	}
	if !validOneLink("https://onedrive.live.com/something") || !validOneLink("https://example-my.sharepoint.com/file") || validOneLink("https://example.sharepoint.com.evil.net/") || validOneLink("https://docs.google.com/document/") {
		t.Fatal("provider link check")
	}
}
func TestOneGraphBoundToDrive(t *testing.T) {
	a := testMS()
	a.Letter = "X"
	id := a.MSDrive
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	http.DefaultTransport = mockDriveRead(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Host != "graph.microsoft.com" || r.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Fatal("unexpected request")
		}
		var body string
		switch r.URL.Path {
		case "/v1.0/me/drive":
			body = `{"id":"` + id + `","driveType":"personal","quota":{"used":200,"total":500}}`
		case "/v1.0/me/drive/root:/Thư mục/中文 #100%.txt":
			body = `{"webUrl":"https://onedrive.live.com/view?id=test","parentReference":{"driveId":"` + id + `"}}`
		default:
			t.Fatal("wrong path")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	ctx := context.Background()
	q := oneQuota(ctx, a)
	if !q.Known || q.Used != 200 || q.Limit != 500 {
		t.Fatal("quota")
	}
	path := "X:\\Thư mục\\中文 #100%.txt"
	if _, e := oneLink(ctx, a, path); e != nil {
		t.Fatal("unicode link")
	}
	id = "another-drive"
	if _, e := oneLink(ctx, a, path); e == nil {
		t.Fatal("cross drive link")
	}
	if _, e := checkOne(ctx, a); e == nil {
		t.Fatal("cross drive session")
	}
}

func TestOneDriveAccountChooser(t *testing.T) {
	u, e := url.Parse(msChooser)
	if e != nil || u.Scheme != "https" || u.Host != "login.microsoftonline.com" || u.Path != "/common/oauth2/v2.0/authorize" || u.Query().Get("prompt") != "select_account" {
		t.Fatal("account picker missing")
	}
	a := testMS()
	a.Letter = "X"
	done := make(chan struct{})
	c := controller{mounts: map[string]*mount{"X": {account: a, done: done}, "Z": {account: &auth.FullAccount{Letter: "Z"}, done: make(chan struct{})}}}
	if c.activeOneDrive(a.MSDrive) != a || c.activeOneDrive("second") != nil || c.activeOneDrive("") != nil {
		t.Fatal("duplicate detection")
	}
	close(done)
	if c.activeOneDrive(a.MSDrive) != nil {
		t.Fatal("must allow reconnect")
	}
}

func TestMSRetryAfter(t *testing.T) {
	if msDelay("32", 0) != 32*time.Second || msDelay("", 2) != 20*time.Second {
		t.Fatal("delay")
	}
	orig := http.DefaultTransport
	defer func() { http.DefaultTransport = orig }()
	calls := 0
	http.DefaultTransport = mockDriveRead(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 2 {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"new","driveType":"personal"}`))}, nil
		}
		return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"1"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if d, e := msInfo(ctx, testMS().Token); e != nil || d.ID != "new" || calls != 2 || time.Since(start) < time.Second {
		t.Fatal("recovery")
	}
	short, stop := context.WithTimeout(ctx, time.Millisecond)
	defer stop()
	if _, e := msInfo(short, testMS().Token); e != errMSLimited || calls != 3 {
		t.Fatal("deadline")
	}
}

func TestMSPendingLogin(t *testing.T) {
	orig := http.DefaultTransport
	defer func() { http.DefaultTransport = orig }()
	a := testMS()
	a.Letter = "X"
	p := &pendingMSLogin{token: a.Token, until: time.Now().Add(time.Hour)}
	c := controller{pendingMS: p, mounts: map[string]*mount{"X": {account: a, done: make(chan struct{})}}}
	calls := 0
	http.DefaultTransport = mockDriveRead(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Fatal("token changed")
		}
		if calls == 2 || calls == 3 {
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"300"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		body := `{"mail":"test@example.invalid"}`
		if calls > 1 {
			body = `{"id":"sample-id","driveType":"personal"}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for i := 2; i <= 3; i++ {
		if _, e := c.resumeMS(context.Background()); e != errMSWaiting || time.Until(p.due) < 299*time.Second {
			t.Fatal("not deferred")
		}
		if _, e := c.resumeMS(context.Background()); e != errMSWaiting || calls != i {
			t.Fatal("early request")
		}
		p.due = time.Time{}
	}
	if old, e := c.resumeMS(context.Background()); e != errOneMounted || old != a || c.pendingMS != nil || calls != 4 {
		t.Fatal("duplicate")
	}
	c.pendingMS = p
	p.until = time.Now().Add(-time.Minute)
	if _, e := c.resumeMS(context.Background()); e == nil || c.pendingMS != nil || calls != 4 {
		t.Fatal("stale session")
	}
}
