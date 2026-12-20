//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"golang.org/x/oauth2"
	"hnd/clouddrive/auth"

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
