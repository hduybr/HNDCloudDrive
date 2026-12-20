//go:build windows

package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type workspaceGoogleTestTransport func(*http.Request) (*http.Response, error)

func (f workspaceGoogleTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func testWorkspaceCredentialFiles(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", root)
	jsonPath := filepath.Join(root, "distribution-client.json")
	config := []byte("{\"installed\":{\"client_id\":\"synthetic.apps.googleusercontent.com\",\"client_secret\":\"synthetic-client-only\",\"token_uri\":\"https://example.invalid/ignored\"}}")
	if workspacePublicOAuthBuild {
		original := workspaceOAuthClientBase64
		workspaceOAuthClientBase64 = base64.StdEncoding.EncodeToString(config)
		t.Cleanup(func() { workspaceOAuthClientBase64 = original })
	}
	if err := os.WriteFile(jsonPath, config, 0600); err != nil {
		t.Fatal(err)
	}
	// Independent preexisting Viewer bytes: must never be loaded or mutated.
	viewerConfig, viewerSession, err := viewerFiles()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(filepath.Dir(viewerConfig), 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{viewerConfig, viewerSession} {
		if err = os.WriteFile(p, []byte("leave-viewer-bytes"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, p := range []string{viewerConfig, viewerSession} {
			b, e := os.ReadFile(p)
			if e != nil || string(b) != "leave-viewer-bytes" {
				t.Error("workspace mutated the Viewer")
			}
		}
	})
	if _, err := WorkspaceGooglePermissionID(); !errors.Is(err, ErrWorkspaceClientRequired) {
		t.Fatal("workspace accessed Viewer or invented unavailable client")
	}
	if err := ImportWorkspaceDesktopConfig(jsonPath); err != nil {
		t.Fatalf("explicit provisioning did not succeed: %v", err)
	}
	if err := ImportWorkspaceDesktopConfig(jsonPath); err == nil {
		t.Fatal("overwrote the independently configured workspace client")
	}
	return filepath.Join(root, "HNDCloudDrive-Workspace")
}

func workspaceJSON(t *testing.T, status int, values map[string]any) *http.Response {
	t.Helper()
	b, e := json.Marshal(values)
	if e != nil {
		t.Fatal(e)
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}, "Location": {"https://example.invalid/not-google"}}, Body: io.NopCloser(strings.NewReader(string(b)))}
}

func TestWorkspaceGoogleNativeSignInBindsAccountBeforeSaving(t *testing.T) {
	dir := testWorkspaceCredentialFiles(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cases := []struct {
		name, scope, uid, expected string
		wantErr                    error
		authorized                 bool
	}{
		{"mixed scope", DriveFileScope + " " + MetadataScope, "new-account", "", ErrDriveFileScope, false},
		{"wrong expected account", DriveFileScope, "wrong-account", "expected-first", ErrWorkspaceAccount, false},
		{"initial enrollment", DriveFileScope, "expected-first", "", nil, true},
		{"no automatic reenrollment", DriveFileScope, "expected-first", "", ErrWorkspaceAccount, false},
		{"wrong reauthorization", DriveFileScope, "wrong-account", "expected-first", ErrWorkspaceAccount, false},
		{"same account reauthorization", DriveFileScope, "expected-first", "expected-first", nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, workspaceSessionName)
			before, readErr := os.ReadFile(path)
			if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
				t.Fatal(readErr)
			}
			var tokenCalls, aboutCalls, browserCalls int
			rt := workspaceGoogleTestTransport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case workspaceTokenURL:
					tokenCalls++
					if r.Method != "POST" || r.ParseForm() != nil || r.Form.Get("code_verifier") == "" || r.Form.Get("grant_type") != "authorization_code" {
						t.Fatal("not native PKCE code exchange")
					}
					return workspaceJSON(t, 200, map[string]any{"access_token": "device-only-test", "refresh_token": "protected-test", "scope": tc.scope, "token_type": "Bearer", "expires_in": 3600}), nil
				case workspaceWhoURL:
					aboutCalls++
					if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer device-only-test" {
						t.Fatal("unexpected identity proof request")
					}
					return workspaceJSON(t, 200, map[string]any{"user": map[string]any{"permissionId": tc.uid}}), nil
				default:
					t.Fatal("unexpected auth origin")
					return nil, errors.New("blocked")
				}
			})
			open := func(link string) error {
				browserCalls++
				u, e := url.Parse(link)
				if e != nil {
					return e
				}
				vals := u.Query()
				if u.Host != "accounts.google.com" || u.Path != "/o/oauth2/v2/auth" || vals.Get("scope") != DriveFileScope ||
					vals.Get("access_type") != "offline" || vals.Get("code_challenge") == "" || vals.Get("code_challenge_method") != "S256" {
					t.Fatal("wrong native grant")
				}
				cb, e := url.Parse(vals.Get("redirect_uri"))
				if e != nil || cb.Scheme != "http" || cb.Hostname() != "127.0.0.1" {
					t.Fatal("not native loopback")
				}
				res, e := (&http.Client{Timeout: time.Second}).Get(cb.String() + "?code=synthetic&state=" + url.QueryEscape(vals.Get("state")))
				if e != nil {
					return e
				}
				res.Body.Close()
				if res.StatusCode != http.StatusOK {
					return errors.New("loopback failed")
				}
				return nil
			}
			id, err := authorizeWorkspaceGoogle(ctx, open, tc.expected, rt)
			if tc.authorized {
				if err != nil || id != tc.uid || browserCalls != 1 || tokenCalls != 1 || aboutCalls != 1 {
					t.Fatalf("native workspace sign-in failed: %v", err)
				}
				sid, e := WorkspaceGooglePermissionID()
				if e != nil || sid != tc.uid {
					t.Fatal("missing authenticated local account binding")
				}
				encrypted, e := os.ReadFile(path)
				if e != nil || strings.Contains(string(encrypted), "protected-test") || strings.Contains(string(encrypted), "device-only-test") {
					t.Fatal("session was not protected")
				}
				return
			}
			if id != "" || !errors.Is(err, tc.wantErr) {
				t.Fatalf("wrong rejected sign-in result: %v", err)
			}
			after, newErr := os.ReadFile(path)
			if string(before) != string(after) || errors.Is(readErr, os.ErrNotExist) != errors.Is(newErr, os.ErrNotExist) {
				t.Fatal("rejected sign-in wrote protected account")
			}
			if tc.name == "no automatic reenrollment" && (browserCalls != 0 || tokenCalls != 0 || aboutCalls != 0) {
				t.Fatal("existing workspace unexpectedly re-opened sign-in")
			}
			if tc.name == "mixed scope" && aboutCalls != 0 {
				t.Fatal("broadened OAuth grant reached account lookup")
			}
		})
	}
}

func TestWorkspaceGoogleRefreshPersistsOnlyExactAccountAndScope(t *testing.T) {
	for _, tc := range []struct {
		name, scope, account string
		status               int
		wantErr              error
	}{
		{"verified", DriveFileScope, "bound-1", 200, nil},
		{"mismatched account", DriveFileScope, "other-2", 200, ErrWorkspaceAccount},
		{"mixed scope", MetadataScope + " " + DriveFileScope, "bound-1", 200, ErrDriveFileScope},
		{"missing scope", "", "bound-1", 200, ErrDriveFileScope},
		{"redirect", DriveFileScope, "bound-1", 307, ErrWorkspaceOAuthUnavailable},
		{"revoked", DriveFileScope, "bound-1", 400, ErrReauthorize},
		{"invalid client", DriveFileScope, "bound-1", 401, ErrWorkspaceOAuthBuildConfig},
		{"rate limited", DriveFileScope, "bound-1", 429, ErrWorkspaceOAuthUnavailable},
		{"server unavailable", DriveFileScope, "bound-1", 503, ErrWorkspaceOAuthUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := testWorkspaceCredentialFiles(t)
			cfg, e := readWorkspaceConfig(dir)
			if e != nil {
				t.Fatal(e)
			}
			old := workspaceAuthRecord{Version: 1, ClientID: cfg.ClientID, Scope: DriveFileScope, Account: "bound-1", Access: "expired", Refresh: "old-refresh-test", Expiry: time.Now().Add(-time.Hour)}
			if e = replaceWorkspaceRecord(dir, cfg.ClientID, workspaceAuthRecord{}, true, old); e != nil {
				t.Fatal(e)
			}
			var refreshCalls, identityCalls int
			rt := workspaceGoogleTestTransport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case workspaceTokenURL:
					refreshCalls++
					if r.Method != "POST" || r.ParseForm() != nil || r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "old-refresh-test" {
						t.Fatal("unexpected refresh")
					}
					if tc.name == "revoked" {
						return workspaceJSON(t, tc.status, map[string]any{"error": "invalid_grant", "error_description": "private-marker"}), nil
					}
					if tc.name == "invalid client" {
						return workspaceJSON(t, tc.status, map[string]any{"error": "invalid_client", "error_description": "private-marker"}), nil
					}
					return workspaceJSON(t, tc.status, map[string]any{"access_token": "new-access-test", "refresh_token": "new-refresh-test", "expires_in": 3600, "token_type": "Bearer", "scope": tc.scope}), nil
				case workspaceWhoURL:
					identityCalls++
					if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer new-access-test" {
						t.Fatal("identity did not use isolated fresh token")
					}
					return workspaceJSON(t, 200, map[string]any{"user": map[string]any{"permissionId": tc.account}}), nil
				default:
					t.Fatal("accepted token redirect or wrong outbound origin")
					return nil, errors.New("blocked")
				}
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			src, err := openWorkspaceGoogleSession(ctx, "bound-1", rt)
			if refreshCalls != 1 {
				t.Fatal("unexpected refresh count")
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("unexpected refresh outcome: %v", err)
			}
			now, e := readWorkspaceRecord(dir, cfg.ClientID)
			if e != nil {
				t.Fatal(e)
			}
			if tc.wantErr != nil {
				if src != nil || !sameWorkspaceRecord(now, old) {
					t.Fatal("rejected token mutated the saved workspace")
				}
				return
			}
			tok, e := src.Token()
			if e != nil || tok.AccessToken != "new-access-test" || tok.RefreshToken != "" || tok.Extra("refresh_token") != nil || identityCalls != 1 || refreshCalls != 1 ||
				now.Access != "new-access-test" || now.Refresh != "new-refresh-test" || now.Account != old.Account {
				t.Fatal("not a clean durable access-only workspace lease")
			}
			if _, e = openWorkspaceGoogleSession(ctx, "different", rt); !errors.Is(e, ErrWorkspaceAccount) || identityCalls != 1 {
				t.Fatal("foreign expected account reached Google or leased a token")
			}
			cancel()
			if _, e = src.Token(); !errors.Is(e, context.Canceled) {
				t.Fatal("lease survived lifetime context")
			}
		})
	}
}
