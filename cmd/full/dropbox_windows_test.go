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
	"strings"

	"os"
	"path/filepath"

	"testing"
	"time"
)

func testDB() *auth.FullAccount {
	return &auth.FullAccount{DropboxID: "dbid:sample", Token: &oauth2.Token{TokenType: "Bearer", AccessToken: "synthetic-token", RefreshToken: "synthetic-refresh", Expiry: time.Now().Add(time.Hour)}}
}
func TestDropboxConfig(t *testing.T) {
	engine := os.Getenv("HND_TEST_RCLONE")
	if engine == "" {
		t.Skip("requires pinned engine")
	}
	a := testDB()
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

func TestDropboxIdentityAndLinks(t *testing.T) {
	a := testDB()
	a.Letter = "W"
	env, e := childEnv(a)
	if e != nil || !strings.Contains(strings.Join(env, "\n"), "HND_TYPE=dropbox") || strings.Contains(strings.Join(env, "\n"), "HND_DRIVE_ID=") {
		t.Fatal("mixed environment")
	}
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	target := "https://www.dropbox.com/scl/fi/example/a"
	id := "id:ok"
	http.DefaultTransport = mockDriveRead(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.Host != "api.dropboxapi.com" || r.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Fatal("wrong endpoint")
		}
		var body string
		switch r.URL.Path {
		case "/2/users/get_current_account":
			body = `{"account_id":"dbid:other","email":"demo@example.org","email_verified":true}`
		case "/2/users/get_space_usage":
			body = `{"used":1,"allocation":{".tag":"individual","allocated":5}}`
		case "/2/files/get_metadata":
			body = `{"id":"id:ok",".tag":"file","path_display":"/Test #1.txt"}`
		case "/2/sharing/list_shared_links":
			body = `{"links":[{"id":"` + id + `","url":"` + target + `"}]}`
		default:
			t.Fatal("unexpected write")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	ctx := context.Background()
	if refreshDropbox(ctx, a) == nil {
		t.Fatal("wrong owner")
	}
	if q := dbQuota(ctx, a); !q.Known || q.Limit != 5 {
		t.Fatal("quota")
	}
	path := "W:\\Test #1.txt"
	if l, e := dropboxLink(ctx, a, path, true); e != nil || l != target {
		t.Fatal("copy")
	}
	if l, e := dropboxLink(ctx, a, path, false); e != nil || !strings.HasSuffix(l, "/Test%20%231.txt") {
		t.Fatal("web")
	}
	id = "id:other"
	if _, e := dropboxLink(ctx, a, path, true); e == nil {
		t.Fatal("wrong object")
	}
	id = "id:ok"
	target = "https://www.dropbox.com.evil.invalid/s/test"
	if _, e := dropboxLink(ctx, a, path, true); e == nil {
		t.Fatal("host")
	}
}
