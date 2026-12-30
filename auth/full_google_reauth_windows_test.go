//go:build windows && amd64

package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"golang.org/x/oauth2"
	"golang.org/x/sys/windows"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func google97Fixture(t *testing.T, id, letter string, expired bool) *FullAccount {
	t.Helper()
	exp := time.Now().UTC().Add(time.Hour)
	if expired {
		exp = exp.Add(-2 * time.Hour)
	}
	a := &FullAccount{ID: id, Email: "fixture@example.test", Letter: letter, Client: json.RawMessage(`{"installed":{"client_id":"bound-test.apps.googleusercontent.com","client_secret":"fixture-only"}}`), Token: &oauth2.Token{TokenType: "Bearer", AccessToken: "fixture-before", RefreshToken: "fixture-offline-" + id, Expiry: exp}}
	if e := a.persist(false); e != nil {
		t.Fatal(e)
	}
	return a
}
func google97Stored(t *testing.T, a *FullAccount) *FullAccount {
	t.Helper()
	all, e := FullAccounts()
	if e != nil {
		t.Fatal(e)
	}
	for _, item := range all {
		if item.Letter == a.Letter {
			return item
		}
	}
	t.Fatal("saved drive not found")
	return nil
}
func google97Sealed(t *testing.T, a *FullAccount) []byte {
	t.Helper()
	d, e := fullDir()
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(filepath.Join(d, a.Letter+".dpapi"))
	if e != nil {
		t.Fatal(e)
	}
	return b
}

type google97Transport func(*http.Request) (*http.Response, error)

func (f google97Transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func google97Response(n int, body string) *http.Response {
	return &http.Response{StatusCode: n, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestFullGoogleReconnectBoundAccount(t *testing.T) {
	for _, tc := range []string{"same", "wrong", "cancel", "no_refresh", "insufficient_scope", "stale", "provider_mismatch"} {
		t.Run(tc, func(t *testing.T) {
			t.Setenv("LOCALAPPDATA", t.TempDir())
			old := google97Fixture(t, "stable-owner", "Z", true)
			other := google97Fixture(t, "other-owner", "Y", false)
			oldSealed, otherSealed := google97Sealed(t, old), google97Sealed(t, other)
			whoCalls := 0
			token := &oauth2.Token{AccessToken: "fresh", TokenType: "Bearer", RefreshToken: "new-fixture-offline", Expiry: time.Now().Add(time.Hour)}
			token = token.WithExtra(map[string]any{"scope": DriveScope})
			if tc == "no_refresh" {
				token.RefreshToken = ""
			}
			if tc == "insufficient_scope" {
				token = token.WithExtra(map[string]any{"scope": DriveFileScope})
			}
			cancel := errors.New("fixture cancelled")
			flow := func(ctx context.Context, cfg oauth2.Config, open func(string) error, accept func(*oauth2.Token) error) error {
				if cfg.ClientID != "bound-test.apps.googleusercontent.com" || len(cfg.Scopes) != 1 || cfg.Scopes[0] != DriveScope {
					t.Fatal("did not reuse bound client/scope")
				}
				if tc == "cancel" {
					return cancel
				}
				if tc == "stale" {
					v := *old
					tok := *old.Token
					tok.RefreshToken = "intervening-fixture"
					v.Token = &tok
					if e := replaceFullBound(context.Background(), old, &v); e != nil {
						t.Fatal(e)
					}
				}
				return accept(token)
			}
			if tc == "provider_mismatch" {
				copy := *old
				copy.MSDrive = "synthetic"
				old = &copy
			}
			got, e := reauthorizeFull(context.Background(), old, func(string) error { return nil }, flow, func(context.Context, *oauth2.Token) (string, string, error) {
				whoCalls++
				if tc == "wrong" {
					return other.ID, other.Email, nil
				}
				return old.ID, "updated-identity@example.test", nil
			})
			a := google97Stored(t, old)
			if tc == "same" {
				if e != nil || got == nil || got.ID != old.ID || got.Key() != old.Key() || got.Letter != old.Letter || a.Token.RefreshToken != token.RefreshToken || whoCalls != 1 {
					t.Fatalf("same-owner reconnect failed: %v", e)
				}
				if bytes.Contains(google97Sealed(t, old), []byte(token.RefreshToken)) {
					t.Fatal("unsealed token")
				}
			} else {
				if got != nil || e == nil {
					t.Fatal("unexpected successful replacement")
				}
				if tc == "wrong" && !errors.Is(e, ErrFullIdentityMismatch) {
					t.Fatal("wrong identity classification")
				}
				if tc == "cancel" && !errors.Is(e, cancel) {
					t.Fatal("lost cancellation")
				}
				if tc == "stale" {
					if !errors.Is(e, errFullStale) || a.Token.RefreshToken != "intervening-fixture" {
						t.Fatal("overwrote intervening consent")
					}
				} else if !bytes.Equal(oldSealed, google97Sealed(t, old)) {
					t.Fatal("changed failed target")
				}
				if (tc == "cancel" || tc == "no_refresh" || tc == "insufficient_scope" || tc == "provider_mismatch") && whoCalls != 0 {
					t.Fatal("bad interactive token used")
				}
			}
			all, e := FullAccounts()
			if e != nil || len(all) != 2 {
				t.Fatal("wrong account enrolled/deleted")
			}
			if !bytes.Equal(otherSealed, google97Sealed(t, other)) {
				t.Fatal("modified unrelated Google drive")
			}
		})
	}
}

func TestFullGoogleSilentRefreshPolicy(t *testing.T) {
	for _, tc := range []struct {
		name        string
		expired     bool
		tokenStatus int
		tokenBody   string
		about       []int
		aboutError  string
		want        error
		calls       int
		wantRefresh string
	}{
		{"cached", false, 200, "", []int{200}, "", nil, 0, "fixture-offline-stable-owner"},
		{"expired_omitted_refresh", true, 200, `{"access_token":"fixture-new","token_type":"Bearer","expires_in":3600}`, []int{200}, "", nil, 1, "fixture-offline-stable-owner"},
		{"malformed_access", true, 200, `{"access_token":"malformed\nfixture","token_type":"Bearer","expires_in":3600}`, nil, "", ErrFullAccount, 1, ""},
		{"non_bearer", true, 200, `{"access_token":"fixture-new","token_type":"MAC","expires_in":3600}`, nil, "", ErrFullAccount, 1, ""},
		{"expired_candidate", true, 200, `{"access_token":"fixture-new","token_type":"Bearer","expires_in":-3600}`, nil, "", ErrFullAccount, 1, ""},
		{"omitted_type_default", true, 200, `{"access_token":"fixture-new","expires_in":3600}`, []int{200}, "", nil, 1, "fixture-offline-stable-owner"},
		{"rotated_refresh", true, 200, `{"access_token":"fixture-new","refresh_token":"fixture-new-offline","token_type":"Bearer","expires_in":3600}`, []int{200}, "", nil, 1, "fixture-new-offline"},
		{"early_401_recovers", false, 200, `{"access_token":"fixture-new","token_type":"Bearer","expires_in":3600}`, []int{401, 200}, "", nil, 1, "fixture-offline-stable-owner"},
		{"persistent_401", false, 200, `{"access_token":"fixture-new","token_type":"Bearer","expires_in":3600}`, []int{401, 401}, "", ErrFullTokenRejected, 1, ""},
		{"invalid_grant", true, 400, `{"error":"invalid_grant","error_description":"fixture must not appear"}`, nil, "", ErrFullGrantInvalid, 1, ""},
		{"invalid_client", true, 401, `{"error":"invalid_client"}`, nil, "", ErrFullOAuthClient, 1, ""},
		{"rate_limited", true, 429, `{"error":"invalid_grant"}`, nil, "", ErrFullAccount, 1, ""},
		{"provider_unavailable", true, 503, `{"error":"invalid_grant"}`, nil, "", ErrFullAccount, 1, ""},
		{"offline", true, 0, "", nil, "", ErrFullAccount, 1, ""},
		{"scope_response", true, 200, `{"access_token":"fixture-new","token_type":"Bearer","expires_in":3600,"scope":"https://www.googleapis.com/auth/drive.file"}`, nil, "", ErrFullScopeLost, 1, ""},
		{"about_scope_denied", false, 200, "", []int{403}, `{"error":{"details":[{"reason":"ACCESS_TOKEN_SCOPE_INSUFFICIENT"}]}}`, ErrFullScopeLost, 0, ""},
		{"about_quota", false, 200, "", []int{403}, `{"error":{"errors":[{"reason":"dailyLimitExceeded"}]}}`, ErrFullAccount, 0, ""},
		{"about_outage", false, 200, "", []int{503}, "", ErrFullAccount, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LOCALAPPDATA", t.TempDir())
			a := google97Fixture(t, "stable-owner", "Z", tc.expired)
			sealed := google97Sealed(t, a)
			nt, na := 0, 0

			cl := workspaceAuthHTTP(google97Transport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Host {
				case "oauth2.googleapis.com":
					nt++
					if r.Method != "POST" || r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "fixture-offline-stable-owner" {
						t.Fatal("bad refresh request")
					}
					if tc.tokenStatus == 0 {
						return nil, errors.New("network unavailable")
					}
					return google97Response(tc.tokenStatus, tc.tokenBody), nil
				case "www.googleapis.com":
					if r.URL.Path != "/drive/v3/about" || na >= len(tc.about) {
						t.Fatalf("unexpected identity request on %s", tc.name)
					}
					n := tc.about[na]
					na++
					body := tc.aboutError
					if n == 200 {
						body = `{"user":{"permissionId":"stable-owner","emailAddress":"fixture@example.test"}}`
					}
					return google97Response(n, body), nil
				default:
					t.Fatal("unexpected connection")
					return nil, errors.New("unexpected")
				}
			}))
			e := a.refreshGoogle(context.Background(), cl, func(ctx context.Context, tok *oauth2.Token) (string, string, error) {
				return fullIdentityHTTP(ctx, tok, cl)
			})
			if !errors.Is(e, tc.want) || nt != tc.calls || na != len(tc.about) {
				t.Fatalf("got err=%v, token calls=%d, identity calls=%d", e, nt, na)
			}
			if tc.want == ErrFullAccount && errors.Is(e, ErrReauthorize) {
				t.Fatal("transient/config failure marked revoked")
			}
			if tc.want == ErrFullGrantInvalid || tc.want == ErrFullScopeLost || tc.want == ErrFullTokenRejected {
				if !errors.Is(e, ErrReauthorize) {
					t.Fatal("missing reauth classification")
				}
			}
			if e != nil {
				if !bytes.Equal(sealed, google97Sealed(t, a)) || strings.Contains(e.Error(), "fixture must not appear") {
					t.Fatal("diagnostic leak or changed failing grant")
				}
			} else if google97Stored(t, a).Token.RefreshToken != tc.wantRefresh {
				t.Fatal("lost or failed to persist refresh token")
			}
		})
	}
}

// Simulate only the provider/browser while exercising the actual loopback,
// state validation, PKCE exchange, Drive about identity, and Windows DPAPI.
func TestFullGoogleReauthorizeLoopbackEndToEnd(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	existing := google97Fixture(t, "bound-owner", "Z", true)
	var challenge string
	tokenCalls, aboutCalls := 0, 0
	cl := workspaceAuthHTTP(google97Transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "oauth2.googleapis.com":
			tokenCalls++
			sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
			if r.FormValue("grant_type") != "authorization_code" || r.FormValue("code") != "simulated-code" || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
				t.Fatal("PKCE exchange not bound")
			}
			payload, _ := json.Marshal(map[string]any{"scope": DriveScope, "access_token": "loopback-access", "refresh_token": "loopback-refresh", "token_type": "Bearer", "expires_in": 3600})
			return google97Response(200, string(payload)), nil
		case "www.googleapis.com":
			aboutCalls++
			if r.URL.Path != "/drive/v3/about" || r.Header.Get("Authorization") != "Bearer loopback-access" {
				t.Fatal("wrong identity probe")
			}
			return google97Response(200, `{"user":{"permissionId":"bound-owner","emailAddress":"changed@example.test"}}`), nil
		default:
			t.Fatal("unexpected external destination")
			return nil, errors.New("unexpected")
		}
	}))
	flow := func(ctx context.Context, cfg oauth2.Config, open func(string) error, accept func(*oauth2.Token) error) error {
		return AuthorizeNextAccountToken(context.WithValue(ctx, oauth2.HTTPClient, cl), cfg, open, accept)
	}
	open := func(link string) error {
		login, e := url.Parse(link)
		if e != nil {
			return e
		}
		p := login.Query()
		if login.Host != "accounts.google.com" || p.Get("code_challenge_method") != "S256" || p.Get("access_type") != "offline" || !strings.Contains(p.Get("prompt"), "select_account") || p.Get("state") == "" {
			t.Fatal("unexpected sign-in URL")
		}
		challenge = p.Get("code_challenge")
		callback, e := url.Parse(p.Get("redirect_uri"))
		if e != nil {
			return e
		}
		if callback.Scheme != "http" || callback.Hostname() != "127.0.0.1" || callback.Path != "/callback" {
			t.Fatal("callback not loopback")
		}
		loop := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
		defer loop.CloseIdleConnections()
		for i, state := range []string{"wrong-synthetic-state", p.Get("state")} {
			q := url.Values{"state": {state}, "code": {"simulated-code"}}
			callback.RawQuery = q.Encode()
			res, e := loop.Get(callback.String())
			if e != nil {
				return e
			}
			res.Body.Close()
			if (i == 0 && res.StatusCode != 400) || (i == 1 && res.StatusCode != 200) {
				t.Fatal("state validation did not match")
			}
		}
		return nil
	}
	updated, e := reauthorizeFull(context.Background(), existing, open, flow, func(ctx context.Context, tok *oauth2.Token) (string, string, error) {
		return fullIdentityHTTP(ctx, tok, cl)
	})
	if e != nil || updated == nil || updated.Key() != existing.Key() || updated.Letter != existing.Letter || tokenCalls != 1 || aboutCalls != 1 || google97Stored(t, existing).Token.RefreshToken != "loopback-refresh" {
		t.Fatalf("full interactive flow failed: %v", e)
	}
}

func TestFullGoogleCanceledAfterIdentityDoesNotCommit(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	existing := google97Fixture(t, "bound-owner", "Z", true)
	sealed := google97Sealed(t, existing)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	flow := func(ctx context.Context, cfg oauth2.Config, open func(string) error, accept func(*oauth2.Token) error) error {
		token := (&oauth2.Token{AccessToken: "new-fixture-access", RefreshToken: "new-fixture-refresh", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)}).WithExtra(map[string]any{"scope": DriveScope})
		return accept(token)
	}
	got, e := reauthorizeFull(ctx, existing, func(string) error { return nil }, flow, func(context.Context, *oauth2.Token) (string, string, error) {
		cancel()
		return existing.ID, existing.Email, nil
	})
	if got != nil || !errors.Is(e, context.Canceled) || !bytes.Equal(sealed, google97Sealed(t, existing)) {
		t.Fatal("canceled sign-in wrote record")
	}
}

func TestFullGoogleWriteGuardAcrossProcesses(t *testing.T) {
	// Exercise the actual exclusive Windows guard in a fresh child process.
	// No real profile, account, network or credential is used.
	if os.Getenv("HND_TEST_GOOGLE_GUARD_CHILD") == "1" {
		existing := google97Stored(t, &FullAccount{Letter: "Z"})
		next := *existing
		token := *existing.Token
		token.RefreshToken = "child-replacement-fixture"
		next.Token = &token
		if e := replaceFullBound(context.Background(), existing, &next); !errors.Is(e, ErrFullAccount) {
			t.Fatalf("busy guard not enforced: %v", e)
		}
		return
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	existing := google97Fixture(t, "bound-owner", "Z", true)
	sealed := google97Sealed(t, existing)
	d, e := fullDir()
	if e != nil {
		t.Fatal(e)
	}
	guard, e := openWorkspacePrivate(filepath.Join(d, "google-profile-write.lock"), windows.OPEN_ALWAYS, 0)
	if e != nil {
		t.Fatal(e)
	}
	path, e := os.Executable()
	if e != nil {
		guard.Close()
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-test.run=^TestFullGoogleWriteGuardAcrossProcesses$")
	cmd.Env = append(os.Environ(), "HND_TEST_GOOGLE_GUARD_CHILD=1")
	// Child output is synthetic; only status is needed in the parent report.
	e = cmd.Run()
	guard.Close()
	if e != nil || !bytes.Equal(sealed, google97Sealed(t, existing)) {
		t.Fatalf("cross-process guard failed: %v", e)
	}
	next := *existing
	tok := *existing.Token
	tok.RefreshToken = "post-lock-replacement-fixture"
	next.Token = &tok
	if e = replaceFullBound(context.Background(), existing, &next); e != nil {
		t.Fatal(e)
	}
	if e = replaceFullBound(context.Background(), existing, &next); !errors.Is(e, errFullStale) {
		t.Fatal("stale write did not fail")
	}
}

func TestFullGoogleEnrollmentRejectsConcurrentDuplicate(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	existing := google97Fixture(t, "bound-owner", "Z", true)
	sealed := google97Sealed(t, existing)
	next := *existing
	tok := *existing.Token
	tok.RefreshToken = "new-fixture"
	next.Token = &tok
	next.Letter = ""
	if e := saveFullEnrollment(context.Background(), nil, &next); !errors.Is(e, errFullStale) {
		t.Fatal("same identity enrolled while login pending")
	}
	if !bytes.Equal(sealed, google97Sealed(t, existing)) {
		t.Fatal("concurrent enrollment replaced record")
	}
	all, e := FullAccounts()
	if e != nil || len(all) != 1 {
		t.Fatal("duplicate persisted")
	}
}

func TestFullGoogleSimultaneousRefreshSamePointer(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := google97Fixture(t, "bound-owner", "Z", true)
	firstReached := make(chan struct{})
	unblock := make(chan struct{})
	defer func() {
		select {
		case <-unblock:
		default:
			close(unblock)
		}
	}()
	firstDone := make(chan error, 1)
	secondDone := make(chan error, 1)
	secondStarted := make(chan struct{})
	cancelDone := make(chan error, 1)
	firstClient := workspaceAuthHTTP(google97Transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "oauth2.googleapis.com" {
			return nil, errors.New("unexpected synthetic request")
		}
		return google97Response(200, `{"access_token":"first-replacement","refresh_token":"rotated-fixture","token_type":"Bearer","expires_in":3600}`), nil
	}))
	secondClient := workspaceAuthHTTP(google97Transport(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("a second refresh must reuse first successful token")
	}))
	go func() {
		firstDone <- a.refreshGoogle(context.Background(), firstClient, func(ctx context.Context, tok *oauth2.Token) (string, string, error) {
			close(firstReached)
			select {
			case <-unblock:
			case <-ctx.Done():
				return "", "", ctx.Err()
			}
			return "bound-owner", "fixture@example.test", nil
		})
	}()
	select {
	case <-firstReached:
	case e := <-firstDone:
		t.Fatalf("first failed before verification: %v", e)
	case <-time.After(5 * time.Second):
		t.Fatal("first never reached identity")
	}
	go func() {
		close(secondStarted)
		secondDone <- a.refreshGoogle(context.Background(), secondClient, func(ctx context.Context, tok *oauth2.Token) (string, string, error) {
			if tok.AccessToken != "first-replacement" || tok.RefreshToken != "rotated-fixture" {
				return "", "", errors.New("second observed stale token")
			}
			return "bound-owner", "fixture@example.test", nil
		})
	}()
	<-secondStarted
	// Observe actual registry state so this is not a sleep-timing test.
	waitForRefs := func(want int) {
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			fullPointerRegistry.Lock()
			g := fullPointerRegistry.gates[a]
			refs := 0
			if g != nil {
				refs = g.refs
			}
			fullPointerRegistry.Unlock()
			if refs == want {
				return
			}
			select {
			case e := <-secondDone:
				t.Fatalf("second escaped guard: %v", e)
			case <-deadline.C:
				t.Fatal("concurrent caller never waited")
			case <-ticker.C:
			}
		}
	}
	waitForRefs(2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		cancelDone <- a.refreshGoogle(ctx, secondClient, func(context.Context, *oauth2.Token) (string, string, error) {
			return "", "", errors.New("canceled waiter reached Google")
		})
	}()
	waitForRefs(3)
	cancel()
	select {
	case e := <-cancelDone:
		if !errors.Is(e, context.Canceled) {
			t.Fatalf("canceled waiter failed: %v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled waiter did not release")
	}
	close(unblock)
	for _, ch := range []chan error{firstDone, secondDone} {
		select {
		case e := <-ch:
			if e != nil {
				t.Fatalf("serialized refresh failed: %v", e)
			}
		case <-time.After(8 * time.Second):
			t.Fatal("refresh guard hung")
		}
	}
	saved := google97Stored(t, a)
	if saved.Token.RefreshToken != "rotated-fixture" || a.Token.RefreshToken != "rotated-fixture" {
		t.Fatal("lost newer refresh")
	}
	fullPointerRegistry.Lock()
	_, leaked := fullPointerRegistry.gates[a]
	fullPointerRegistry.Unlock()
	if leaked {
		t.Fatal("idle pointer guard leaked")
	}
}
