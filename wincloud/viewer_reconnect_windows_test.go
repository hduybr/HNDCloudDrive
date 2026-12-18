//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

func TestViewerReconnectWithLocalAuthorizationFixture(t *testing.T) {
	for _, tc := range []struct {
		name, previous, scope, failProbe               string
		allow, decline, noRefresh, outage, cancelProbe bool
		expected                                       error
		wantBrowser, wantSave, wantProbe               bool
	}{
		{name: "passive revoked", previous: "expired", scope: auth.MetadataScope, expected: auth.ErrReauthorize},
		{name: "passive missing", expected: auth.ErrNoSession},
		{name: "reuse valid", previous: "valid", allow: true},
		{name: "transient failure never signs in", previous: "expired", allow: true, outage: true, expected: errors.New("Google token request failed; check network or OAuth configuration")},
		{name: "declined retains old token", previous: "expired", allow: true, decline: true, expected: errViewerLogin, wantBrowser: true},
		{name: "broader scope rejected", previous: "expired", allow: true, scope: auth.DriveScope, expected: auth.ErrViewerScope, wantBrowser: true},
		{name: "missing refresh token rejected", previous: "expired", allow: true, scope: auth.MetadataScope, noRefresh: true, expected: errViewerLogin, wantBrowser: true},
		{name: "quota failure retains token", previous: "expired", allow: true, scope: auth.MetadataScope, failProbe: "/drive/v3/about", expected: errViewerLogin, wantBrowser: true, wantProbe: true},
		{name: "first list failure retains token", previous: "expired", allow: true, scope: auth.MetadataScope, failProbe: "/drive/v3/files", expected: errViewerLogin, wantBrowser: true, wantProbe: true},
		{name: "cancel before save retains token", previous: "expired", allow: true, scope: auth.MetadataScope, cancelProbe: true, expected: context.Canceled, wantBrowser: true, wantProbe: true},
		{name: "explicit reconnect", previous: "expired", allow: true, scope: auth.MetadataScope, wantBrowser: true, wantSave: true, wantProbe: true},
		{name: "explicit first login", allow: true, scope: auth.MetadataScope, wantBrowser: true, wantSave: true, wantProbe: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			t.Setenv("LOCALAPPDATA", base)
			t.Setenv("APPDATA", base)
			desktop := filepath.Join(base, "generated-desktop.json")
			if err := os.WriteFile(desktop, []byte(`{"installed":{"client_id":"fixture.apps.googleusercontent.com","client_secret":"generated-test-value"}}`), 0600); err != nil {
				t.Fatal(err)
			}
			if err := auth.ImportViewerConfig(desktop); err != nil {
				t.Fatal(err)
			}
			cfg, store, err := auth.ViewerConfig()
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(base, "HNDCloudDrive-Preview")
			configPath, sessionPath := filepath.Join(dir, "desktop.dpapi"), filepath.Join(dir, "metadata.dpapi")
			configBefore, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			var sessionBefore []byte
			if tc.previous != "" {
				expiry := time.Now().Add(-time.Hour)
				if tc.previous == "valid" {
					expiry = time.Now().Add(time.Hour)
				}
				if err = store.Save(&oauth2.Token{AccessToken: "old-access", RefreshToken: "old-refresh", Expiry: expiry}); err != nil {
					t.Fatal(err)
				}
				sessionBefore, err = os.ReadFile(sessionPath)
				if err != nil {
					t.Fatal(err)
				}
			}

			var refreshes, exchanges atomic.Int32
			tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = r.ParseForm()
				switch r.Form.Get("grant_type") {
				case "refresh_token":
					refreshes.Add(1)
					if r.Form.Get("refresh_token") != "old-refresh" {
						t.Error("unexpected fixture refresh")
					}
					code, status := "invalid_grant", http.StatusBadRequest
					if tc.outage {
						code, status = "temporarily_unavailable", http.StatusServiceUnavailable
					}
					w.WriteHeader(status)
					_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
				case "authorization_code":
					exchanges.Add(1)
					if r.Form.Get("code") != "fixture-code" || r.Form.Get("code_verifier") == "" {
						t.Error("missing fixture code or PKCE verifier")
					}
					refresh := "new-refresh"
					if tc.noRefresh {
						refresh = ""
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "new-access", "refresh_token": refresh, "token_type": "Bearer", "expires_in": 3600, "scope": tc.scope})
				default:
					t.Error("unexpected fixture OAuth grant")
					http.Error(w, "invalid grant", http.StatusBadRequest)
				}
			}))
			defer tokenServer.Close()
			cfg.Endpoint = oauth2.Endpoint{AuthURL: "https://fixture.invalid/oauth", TokenURL: tokenServer.URL, AuthStyle: oauth2.AuthStyleInParams}
			client := &http.Client{Timeout: 3 * time.Second}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			ctx = context.WithValue(ctx, oauth2.HTTPClient, client)
			browser, probes, requests := 0, 0, 0
			source, err := viewerSession(ctx, cfg, store, tc.allow, func() error {
				_, e := viewerAuthorize(ctx, cfg, store, func(link string) error {
					browser++
					u, err := url.Parse(link)
					if err != nil {
						return err
					}
					q := u.Query()
					callback, err := url.Parse(q.Get("redirect_uri"))
					if err != nil || callback.Scheme != "http" || callback.Hostname() != "127.0.0.1" ||
						callback.Path != "/callback" || q.Get("scope") != auth.MetadataScope || q.Get("code_challenge_method") != "S256" || q.Get("state") == "" {
						return errors.New("incorrect fixture authorization request")
					}
					// Exercise only the app's real loopback handler, never Google.
					reply := url.Values{"state": {q.Get("state")}}
					if tc.decline {
						reply.Set("error", "access_denied")
					} else {
						reply.Set("code", "fixture-code")
					}
					callback.RawQuery = reply.Encode()
					resp, err := client.Get(callback.String())
					if err != nil {
						return err
					}
					resp.Body.Close()
					if resp.StatusCode != http.StatusOK {
						return fmt.Errorf("unexpected fixture callback: %d", resp.StatusCode)
					}
					return nil
				}, func(ctx context.Context, tok *oauth2.Token) (viewerPage, error) {
					probes++
					if tok.AccessToken != "new-access" {
						t.Error("incorrect token supplied to account verification")
					}
					old, err := os.ReadFile(sessionPath)
					if tc.previous == "" && !errors.Is(err, os.ErrNotExist) || tc.previous != "" && (err != nil || !bytes.Equal(old, sessionBefore)) {
						t.Error("protected token changed before account verification")
					}
					// This transport handles both metadata endpoints in-process.
					// It cannot send fixture credentials to the public Google API.
					transport := viewerTransport{fixtureViewerHTTP(func(r *http.Request) (*http.Response, error) {
						requests++
						status, body := http.StatusOK, ""
						switch r.URL.Path {
						case "/drive/v3/about":
							body = `{"user":{"permissionId":"generated-identity"},"storageQuota":{"usage":"100"}}`
						case "/drive/v3/files":
							body = `{"files":[{"id":"generated-file","name":"example","version":"1"}]}`
						default:
							return nil, errors.New("unexpected fixture endpoint")
						}
						if tc.failProbe == r.URL.Path {
							status = http.StatusServiceUnavailable
						}
						return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
					})}
					page, err := viewerReadPage(ctx, drive.New(&http.Client{Transport: transport}), "root", "")
					if err == nil && (len(page.files) != 1 || page.quota.AccountID != "generated-identity") {
						t.Error("read-only metadata fixture did not return account and folder results")
					}
					if tc.cancelProbe {
						cancel()
					}
					return page, err
				})
				return e
			})
			if tc.outage {
				if err == nil || err.Error() != tc.expected.Error() {
					t.Fatalf("wrong typed transient failure: %v", err)
				}
			} else if !errors.Is(err, tc.expected) {
				t.Fatalf("got %v, want %v", err, tc.expected)
			}
			if browser > 1 || probes > 1 || (browser == 1) != tc.wantBrowser || (probes == 1) != tc.wantProbe {
				t.Fatalf("browser opens: %d, quota checks: %d", browser, probes)
			}
			wantRequests := 0
			if tc.wantProbe {
				wantRequests = 2
				if tc.failProbe == "/drive/v3/about" {
					wantRequests = 1
				}
			}
			if requests != wantRequests {
				t.Fatalf("metadata requests: %d, want %d", requests, wantRequests)
			}
			if refreshes.Load() > 1 || exchanges.Load() > 1 || (refreshes.Load() == 1) != (tc.previous == "expired") || (exchanges.Load() == 1) != (tc.wantBrowser && !tc.decline) {
				t.Fatalf("refreshes: %d, exchanges: %d", refreshes.Load(), exchanges.Load())
			}
			configAfter, readErr := os.ReadFile(configPath)
			if readErr != nil || !bytes.Equal(configBefore, configAfter) {
				t.Fatal("stored Desktop config changed")
			}
			if tc.wantSave {
				tok, err := source.Token()
				if err != nil || tok.RefreshToken != "new-refresh" {
					t.Fatal("reopened session is not the fresh token")
				}
				_, reloaded, err := auth.ViewerConfig()
				if err != nil {
					t.Fatal(err)
				}
				saved, err := reloaded.Load()
				if err != nil || saved.RefreshToken != "new-refresh" {
					t.Fatal("new token not atomically retained")
				}
			} else {
				after, err := os.ReadFile(sessionPath)
				if tc.previous == "" && !errors.Is(err, os.ErrNotExist) || tc.previous != "" && (err != nil || !bytes.Equal(sessionBefore, after)) {
					t.Fatal("previous protected user session changed")
				}
			}
		})
	}
}
