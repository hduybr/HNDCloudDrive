//go:build windows && amd64

package auth

import (
	"context"
	"errors"
	"net/url"
	"testing"
)

func TestFullIntegratedFirstLaunch(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	old := releaseDesktop
	defer func() { releaseDesktop = old }()
	releaseDesktop = `{"installed":{"client_id":"example.apps.googleusercontent.com","client_secret":"test-only"}}`
	called := false
	_, err := AuthorizeFull(context.Background(), "", func(s string) error {
		called = true
		u, e := url.Parse(s)
		if e != nil || u.Scheme != "https" || u.Host != "accounts.google.com" {
			t.Fatal("browser destination")
		}
		q := u.Query()
		cb, e := url.Parse(q.Get("redirect_uri"))
		if e != nil || cb.Hostname() != "127.0.0.1" || cb.Port() == "" || q.Get("client_id") != "example.apps.googleusercontent.com" || q.Get("scope") != DriveScope || q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" || q.Has("client_secret") || q.Get("access_type") != "offline" {
			t.Fatal("unexpected parameters")
		}
		return errors.New("simulate browser cancellation")
	})
	if !called || err == nil {
		t.Fatal("fresh profile did not start OAuth directly")
	}
	list, e := FullAccounts()
	if e != nil || len(list) > 0 {
		t.Fatal("unexpected session")
	}
	releaseDesktop = ""
	if HasDesktopClient() {
		t.Fatal("source build client")
	}
	_, err = AuthorizeFull(context.Background(), "", func(string) error { t.Fatal("missing client"); return nil })
	if err == nil {
		t.Fatal("empty source build")
	}
}
