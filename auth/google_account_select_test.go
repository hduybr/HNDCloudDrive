package auth

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func TestAdditionalAccountOAuthAlwaysRequestsAccountChooserAndPKCE(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := oauth2.Config{
		ClientID: "fake-test.apps.googleusercontent.com",
		Scopes:   []string{DriveScope},
		Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token"},
	}
	called := false
	err := AuthorizeNextAccountToken(ctx, cfg, func(link string) error {
		called = true
		parsed, e := url.Parse(link)
		if e != nil {
			t.Fatal(e)
		}
		q := parsed.Query()
		if !strings.Contains(q.Get("prompt"), "select_account") || q.Get("access_type") != "offline" ||
			q.Get("code_challenge_method") != "S256" || q.Get("state") == "" ||
			!strings.Contains(q.Get("redirect_uri"), "127.0.0.1") {
			t.Fatalf("unsafe OAuth account selection parameters: %v", q)
		}
		cancel()
		return nil
	}, func(_ *oauth2.Token) error {
		t.Fatal("unexpected token before Google OAuth consent")
		return nil
	})
	if !called || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled OAuth was not clean: visited=%t error=%v", called, err)
	}
}
