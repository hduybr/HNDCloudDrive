// Package auth owns desktop OAuth; Drive data is never sent via our own server.
package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

const MetadataScope = "https://www.googleapis.com/auth/drive.metadata.readonly"
const DriveScope = "https://www.googleapis.com/auth/drive"
const DriveFileScope = "https://www.googleapis.com/auth/drive.file"

var ErrViewerScope = errors.New("only Drive read-only metadata access is allowed")
var ErrDriveFileScope = errors.New("only access to app-selected Drive files is allowed")
var ErrReauthorize = errors.New("Google authorization revoked or expired; reconnect account")
var ErrNoSession = errors.New("no saved Google session")

type Store interface {
	Load() (*oauth2.Token, error)
	Save(*oauth2.Token) error
}

// ReadDesktopConfig accepts only Google desktop client credentials, not web
// or service account keys. Endpoints are fixed to the official Google hosts.
func ReadDesktopConfig(path string) (oauth2.Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return oauth2.Config{}, errors.New("cannot read local OAuth desktop client configuration")
	}
	return parseDesktopConfig(b)
}

func parseDesktopConfig(b []byte) (oauth2.Config, error) {
	var cfg struct {
		Installed struct {
			ID     string `json:"client_id"`
			Secret string `json:"client_secret"`
		} `json:"installed"`
	}
	if json.Unmarshal(b, &cfg) != nil || !strings.HasSuffix(cfg.Installed.ID, ".apps.googleusercontent.com") || cfg.Installed.Secret == "" {
		return oauth2.Config{}, errors.New("Google Desktop app OAuth client JSON required")
	}
	return oauth2.Config{
		ClientID:     cfg.Installed.ID,
		ClientSecret: cfg.Installed.Secret,
		Scopes:       []string{DriveScope},
		Endpoint: oauth2.Endpoint{
			AuthURL:   "https://accounts.google.com/o/oauth2/v2/auth",
			TokenURL:  "https://oauth2.googleapis.com/token",
			AuthStyle: oauth2.AuthStyleInParams,
		},
	}, nil
}

type callback struct {
	code   string
	denied bool
}

// Authorize only on explicit first-time account setup. A localhost callback
// is reachable from the same desktop, never from another computer.
func Authorize(ctx context.Context, cfg oauth2.Config, store Store, openBrowser func(string) error) error {
	if _, err := store.Load(); err == nil {
		return errors.New("saved session already exists; routine login is unnecessary")
	} else if !errors.Is(err, ErrNoSession) {
		return err
	}
	return AuthorizeWithToken(ctx, cfg, openBrowser, store.Save)
}

// AuthorizeWithToken runs the same verified PKCE loopback OAuth handshake
// but delegates final persistence. For an additional Google account the
// caller MUST query Google's actual account identity using the newly issued
// token before binding any persistent DPAPI record to that identity.
// It does not write credentials on its own.
func AuthorizeWithToken(ctx context.Context, cfg oauth2.Config, openBrowser func(string) error, accept func(*oauth2.Token) error) error {
	return authorizeWithTokenOptions(ctx, cfg, openBrowser, accept, false)
}

// AuthorizeNextAccountToken always asks Google's browser account chooser
// to select a *different* account. No token is persisted before the caller
// verifies Google's stable account identity from the resulting token.
func AuthorizeNextAccountToken(ctx context.Context, cfg oauth2.Config, openBrowser func(string) error, accept func(*oauth2.Token) error) error {
	return authorizeWithTokenOptions(ctx, cfg, openBrowser, accept, true)
}
func authorizeWithTokenOptions(ctx context.Context, cfg oauth2.Config, openBrowser func(string) error, accept func(*oauth2.Token) error, selectAccount bool) error {
	if accept == nil {
		return errors.New("missing verified-token consumer")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("cannot open OAuth loopback listener: %w", err)
	}
	defer ln.Close()
	cfg.RedirectURL = "http://" + ln.Addr().String() + "/callback"
	state := oauth2.GenerateVerifier()
	verifier := oauth2.GenerateVerifier()
	result := make(chan callback, 1)
	var once sync.Once
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, MaxHeaderBytes: 16 << 10}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if r.Method != http.MethodGet || r.URL.Path != "/callback" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.Error(w, "Invalid authorization state.", http.StatusBadRequest)
			return
		}
		c := callback{code: q.Get("code"), denied: q.Get("error") != ""}
		if c.code == "" && !c.denied {
			http.Error(w, "Missing authorization response.", http.StatusBadRequest)
			return
		}
		accepted := false
		once.Do(func() { result <- c; accepted = true })
		if !accepted {
			http.Error(w, "Authorization response already received.", http.StatusConflict)
			return
		}
		fmt.Fprintln(w, "Authorization response received. Return to HND CloudDrive to see the result.")
	})
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(ln) }()
	defer func() {
		shutdown, c := context.WithTimeout(context.Background(), 2*time.Second)
		defer c()
		_ = server.Shutdown(shutdown)
	}()
	options := []oauth2.AuthCodeOption{oauth2.AccessTypeOffline, oauth2.ApprovalForce, oauth2.S256ChallengeOption(verifier)}
	if selectAccount {
		options = append(options, oauth2.SetAuthURLParam("prompt", "consent select_account"))
	}
	link := cfg.AuthCodeURL(state, options...)
	if err := openBrowser(link); err != nil {
		return errors.New("cannot open system browser for Google login")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-serveErr:
		return errors.New("OAuth callback listener stopped")
	case response := <-result:
		if response.denied {
			return errors.New("Google authorization was declined")
		}
		t, err := cfg.Exchange(ctx, response.code, oauth2.VerifierOption(verifier))
		if err != nil {
			return classify(err)
		}
		if t.RefreshToken == "" || t.AccessToken == "" {
			return errors.New("Google did not return a persistent offline session")
		}
		scopes, ok := t.Extra("scope").(string)
		if want := exactDriveScope(cfg.Scopes); want != "" {
			if !ok || strings.TrimSpace(scopes) != want {
				return scopeError(want)
			}
		} else if ok && !hasScope(scopes, DriveScope) {
			return errors.New("Google Drive access was not granted")
		}
		return accept(t)
	}
}

func exactDriveScope(scopes []string) string {
	if len(scopes) == 1 && (scopes[0] == MetadataScope || scopes[0] == DriveFileScope) {
		return scopes[0]
	}
	return ""
}

func scopeError(want string) error {
	if want == MetadataScope {
		return ErrViewerScope
	}
	return ErrDriveFileScope
}

func hasScope(scopes, want string) bool {
	for _, s := range strings.Fields(scopes) {
		if s == want {
			return true
		}
	}
	return false
}

func classify(err error) error {
	var e *oauth2.RetrieveError
	if errors.As(err, &e) && e.ErrorCode == "invalid_grant" {
		return ErrReauthorize
	}
	// Never surface provider response bodies, tokens, or request parameters.
	return errors.New("Google token request failed; check network or OAuth configuration")
}

// Session reuses cached tokens and persists refreshed tokens before use. No
// browser or interactive fallback is permitted here.
func Session(ctx context.Context, cfg oauth2.Config, store Store) (oauth2.TokenSource, error) {
	t, err := store.Load()
	if err != nil {
		return nil, err
	}
	if t.RefreshToken == "" {
		return nil, ErrReauthorize
	}
	return &persistentSource{source: cfg.TokenSource(ctx, t), store: store, saved: *t, exactScope: exactDriveScope(cfg.Scopes)}, nil
}

type persistentSource struct {
	exactScope string
	mu         sync.Mutex
	source     oauth2.TokenSource
	store      Store
	saved      oauth2.Token
}

func (s *persistentSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, err := s.source.Token()
	if err != nil {
		return nil, classify(err)
	}
	if t.RefreshToken == "" {
		return nil, ErrReauthorize
	}
	if scopes, ok := t.Extra("scope").(string); s.exactScope != "" && ok && strings.TrimSpace(scopes) != s.exactScope {
		return nil, scopeError(s.exactScope)
	}
	if t.AccessToken != s.saved.AccessToken || t.RefreshToken != s.saved.RefreshToken || !t.Expiry.Equal(s.saved.Expiry) || t.TokenType != s.saved.TokenType {
		if err := s.store.Save(t); err != nil {
			return nil, err
		}
		s.saved = *t
	}
	copy := *t
	return &copy, nil
}
