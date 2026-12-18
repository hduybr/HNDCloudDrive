//go:build windows

package auth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"golang.org/x/oauth2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestViewerDPAPIIsolationAndForget(t *testing.T) {
	base := t.TempDir()
	t.Setenv("LOCALAPPDATA", base)
	t.Setenv("APPDATA", base)
	config, session, err := viewerFiles()
	if err != nil || filepath.Dir(config) != filepath.Join(base, "HNDCloudDrive-Preview") {
		t.Fatal("temp namespace unavailable")
	}
	path := filepath.Join(base, "desktop.json")
	if err = os.WriteFile(path, []byte(`{"installed":{"client_id":"sample.apps.googleusercontent.com","client_secret":"sample-fixture-only"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err = ImportViewerConfig(path); err != nil {
		t.Fatal(err)
	}
	if ImportViewerConfig(path) == nil {
		t.Fatal("configuration replaced without forget")
	}
	cfg, s, err := ViewerConfig()
	if err != nil || len(cfg.Scopes) != 1 || cfg.Scopes[0] != MetadataScope {
		t.Fatal("unexpected scope")
	}
	primary, err := NewWindowsStore(cfg.ClientID)
	if err != nil || primary.path == s.path {
		t.Fatal("shared session")
	}
	if err = s.Save(&oauth2.Token{AccessToken: "synthetic-access", RefreshToken: "synthetic-refresh"}); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{config, session} {
		b, e := os.ReadFile(file)
		if e != nil || bytes.Contains(b, []byte("sample-fixture-only")) || bytes.Contains(b, []byte("synthetic-refresh")) {
			t.Fatal("unprotected data")
		}
	}
	_, again, e := ViewerConfig()
	if e != nil {
		t.Fatal(e)
	}
	if tok, e := again.Load(); e != nil || tok.RefreshToken != "synthetic-refresh" {
		t.Fatal("session lost")
	}
	if e = ForgetViewer(); e != nil {
		t.Fatal(e)
	}
	if _, e = again.Load(); !errors.Is(e, ErrNoSession) {
		t.Fatal("session retained")
	}
	if _, e = os.Stat(path); e != nil {
		t.Fatal("original configuration removed")
	}
}
func TestViewerOnlyRequestsAndAcceptsMetadata(t *testing.T) {
	for _, scope := range []string{MetadataScope, DriveScope, MetadataScope + " " + DriveScope, ""} {
		token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"access_token":"fixture","refresh_token":"fixture","token_type":"Bearer","expires_in":3600,"scope":%q}`, scope)
		}))
		cfg := oauth2.Config{ClientID: "fixture", Scopes: []string{MetadataScope}, Endpoint: oauth2.Endpoint{AuthURL: "https://example.invalid/oauth", TokenURL: token.URL, AuthStyle: oauth2.AuthStyleInParams}}
		accepted := false
		err := AuthorizeNextAccountToken(context.Background(), cfg, func(link string) error {
			u, e := url.Parse(link)
			if e != nil {
				return e
			}
			q := u.Query()
			if q.Get("scope") != MetadataScope || q.Get("code_challenge_method") != "S256" {
				return errors.New("invalid consent request")
			}
			res, e := http.Get(q.Get("redirect_uri") + "?code=fixture&state=" + url.QueryEscape(q.Get("state")))
			if e != nil {
				return e
			}
			res.Body.Close()
			return nil
		}, func(*oauth2.Token) error { accepted = true; return nil })
		token.Close()
		if scope == MetadataScope {
			if err != nil || !accepted {
				t.Fatal("metadata permission rejected", err)
			}
		} else if accepted || !errors.Is(err, ErrViewerScope) {
			t.Fatal("unexpected scope accepted", err)
		}
	}
}
