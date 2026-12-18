package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestDriveFileGrantIsExactAndRejectedTokenNeverSaved(t *testing.T) {
	for _, tc := range []struct {
		name, scope string
		ok          bool
	}{
		{"exact", DriveFileScope, true},
		{"full", DriveScope, false},
		{"mixed", DriveFileScope + " " + DriveScope, false},
		{"metadata", MetadataScope, false},
		{"missing", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				scope := ""
				if tc.scope != "" {
					scope = fmt.Sprintf(",%q:%q", "scope", tc.scope)
				}
				fmt.Fprintf(w, "{\"access_token\":\"fixture\",\"refresh_token\":\"fixture-refresh\",\"expires_in\":3600%s}", scope)
			}))
			defer token.Close()
			cfg := oauth2.Config{ClientID: "fixture", Scopes: []string{DriveFileScope}, Endpoint: oauth2.Endpoint{AuthURL: "https://example.invalid/auth", TokenURL: token.URL, AuthStyle: oauth2.AuthStyleInParams}}
			store := &memoryStore{}
			browser := func(link string) error {
				u, err := url.Parse(link)
				if err != nil {
					return err
				}
				q := u.Query()
				if q.Get("scope") != DriveFileScope || q.Get("code_challenge_method") != "S256" {
					return errors.New("wrong authorization request")
				}
				resp, err := http.Get(q.Get("redirect_uri") + "?code=fixture&state=" + url.QueryEscape(q.Get("state")))
				if err != nil {
					return err
				}
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					return errors.New("callback failed")
				}
				return nil
			}
			err := Authorize(context.Background(), cfg, store, browser)
			if tc.ok && (err != nil || store.saves != 1) {
				t.Fatalf("exact scope rejected: %v, saves=%d", err, store.saves)
			}
			if !tc.ok && (!errors.Is(err, ErrDriveFileScope) || store.saves != 0) {
				t.Fatalf("unexpected scope accepted: %v, saves=%d", err, store.saves)
			}
		})
	}
}

func TestDriveFileRefreshDoesNotPersistScopeEscalation(t *testing.T) {
	for _, tc := range []struct {
		name, scope string
		ok          bool
	}{
		{"exact", DriveFileScope, true},
		{"omitted", "", true},
		{"full", DriveScope, false},
		{"mixed", DriveFileScope + " " + DriveScope, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				scope := ""
				if tc.scope != "" {
					scope = fmt.Sprintf(",%q:%q", "scope", tc.scope)
				}
				fmt.Fprintf(w, "{\"access_token\":\"fixture-new\",\"expires_in\":3600%s}", scope)
			}))
			defer token.Close()
			cfg := oauth2.Config{ClientID: "fixture", Scopes: []string{DriveFileScope}, Endpoint: oauth2.Endpoint{TokenURL: token.URL, AuthStyle: oauth2.AuthStyleInParams}}
			store := &memoryStore{t: &oauth2.Token{AccessToken: "fixture-old", RefreshToken: "fixture-refresh", Expiry: time.Now().Add(-time.Hour)}}
			src, err := Session(context.Background(), cfg, store)
			if err != nil {
				t.Fatal(err)
			}
			result, err := src.Token()
			if tc.ok && (err != nil || result == nil || store.saves != 1) {
				t.Fatalf("valid refresh rejected: %v, saves=%d", err, store.saves)
			}
			if !tc.ok && (!errors.Is(err, ErrDriveFileScope) || result != nil || store.saves != 0 || store.t.AccessToken != "fixture-old") {
				t.Fatalf("scope escalation persisted: %v, saves=%d", err, store.saves)
			}
		})
	}
}
