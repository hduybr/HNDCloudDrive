package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

type memoryStore struct {
	mu    sync.Mutex
	t     *oauth2.Token
	saves int
	fail  bool
}

func (s *memoryStore) Load() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.t == nil {
		return nil, ErrNoSession
	}
	t := *s.t
	return &t, nil
}
func (s *memoryStore) Save(t *oauth2.Token) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail {
		return errors.New("store unavailable")
	}
	copy := *t
	s.t = &copy
	s.saves++
	return nil
}

func TestAuthorizeStatePKCEAndNoSecondLogin(t *testing.T) {
	var challenge string
	var exchanges atomic.Int32
	token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exchanges.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Error(err)
			http.Error(w, "bad", 400)
			return
		}
		h := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if r.Form.Get("code") != "fake-code" || base64.RawURLEncoding.EncodeToString(h[:]) != challenge {
			t.Error("authorization code or PKCE mismatch")
			http.Error(w, "bad", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":"synthetic-access","refresh_token":"synthetic-refresh","token_type":"Bearer","expires_in":3600,"scope":%q}`, DriveScope)
	}))
	defer token.Close()
	cfg := oauth2.Config{ClientID: "fixture", ClientSecret: "fixture", Scopes: []string{DriveScope}, Endpoint: oauth2.Endpoint{AuthURL: "https://example.invalid/authorize", TokenURL: token.URL, AuthStyle: oauth2.AuthStyleInParams}}
	s := &memoryStore{}
	browserCalls := 0
	browser := func(link string) error {
		browserCalls++
		u, e := url.Parse(link)
		if e != nil {
			return e
		}
		q := u.Query()
		challenge = q.Get("code_challenge")
		if q.Get("code_challenge_method") != "S256" || q.Get("access_type") != "offline" || challenge == "" {
			return errors.New("missing required OAuth options")
		}
		base := q.Get("redirect_uri")
		resp, e := http.Get(base + "?code=fake-code&state=wrong")
		if e != nil {
			return e
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			return errors.New("incorrect state accepted")
		}
		resp, e = http.Get(base + "?code=fake-code&state=" + url.QueryEscape(q.Get("state")))
		if e != nil {
			return e
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return errors.New("valid state rejected")
		}
		return nil
	}
	if e := Authorize(context.Background(), cfg, s, browser); e != nil {
		t.Fatal(e)
	}
	if e := Authorize(context.Background(), cfg, s, browser); e == nil {
		t.Fatal("unexpected second login")
	}
	if browserCalls != 1 || exchanges.Load() != 1 || s.saves != 1 {
		t.Fatal("unexpected login/exchange count")
	}
}

func TestSessionRefreshConcurrentAndRestart(t *testing.T) {
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if e := r.ParseForm(); e != nil || r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "fake-refresh" {
			http.Error(w, "bad", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"fresh","token_type":"Bearer","expires_in":3600}`)
	}))
	defer ts.Close()
	s := &memoryStore{t: &oauth2.Token{AccessToken: "old", RefreshToken: "fake-refresh", Expiry: time.Now().Add(-time.Hour)}}
	cfg := oauth2.Config{ClientID: "fixture", Endpoint: oauth2.Endpoint{TokenURL: ts.URL, AuthStyle: oauth2.AuthStyleInParams}}
	src, e := Session(context.Background(), cfg, s)
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tok, e := src.Token()
			if e != nil || tok.AccessToken != "fresh" || tok.RefreshToken != "fake-refresh" {
				t.Error("refresh failed")
			}
		}()
	}
	wg.Wait()
	src, e = Session(context.Background(), cfg, s)
	if e != nil {
		t.Fatal(e)
	}
	if tok, e := src.Token(); e != nil || tok.AccessToken != "fresh" {
		t.Fatal("cached session not reused")
	}
	if requests.Load() != 1 || s.saves != 1 {
		t.Fatalf("refreshes=%d saves=%d", requests.Load(), s.saves)
	}
}
func TestRefreshFailureDoesNotDiscardSession(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":"invalid_grant","error_description":"private fixture text"}`)
	}))
	defer ts.Close()
	s := &memoryStore{t: &oauth2.Token{AccessToken: "old", RefreshToken: "fake", Expiry: time.Now().Add(-time.Hour)}}
	cfg := oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: ts.URL, AuthStyle: oauth2.AuthStyleInParams}}
	src, e := Session(context.Background(), cfg, s)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := src.Token(); !errors.Is(e, ErrReauthorize) {
		t.Fatalf("unexpected error: %v", e)
	}
	if s.saves != 0 || s.t.RefreshToken != "fake" {
		t.Fatal("session lost")
	}
}
func TestPersistBeforeReturningRefreshedToken(t *testing.T) {
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"access_token":"new","refresh_token":"rotated","token_type":"Bearer","expires_in":3600}`)
	}))
	defer ts.Close()
	s := &memoryStore{fail: true, t: &oauth2.Token{AccessToken: "old", RefreshToken: "old-refresh", Expiry: time.Now().Add(-time.Hour)}}
	cfg := oauth2.Config{Endpoint: oauth2.Endpoint{TokenURL: ts.URL, AuthStyle: oauth2.AuthStyleInParams}}
	src, e := Session(context.Background(), cfg, s)
	if e != nil {
		t.Fatal(e)
	}
	if _, e := src.Token(); e == nil {
		t.Fatal("returned unpersisted refreshed token")
	}
	s.fail = false
	if tok, e := src.Token(); e != nil || tok.RefreshToken != "rotated" {
		t.Fatal("failed to persist rotated token")
	}
	if requests.Load() != 1 || s.saves != 1 {
		t.Fatal("unexpected redundant refresh")
	}
}
