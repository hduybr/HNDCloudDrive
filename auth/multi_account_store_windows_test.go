//go:build windows

package auth

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func TestIndependentAccountDPAPITokensAndLegacyCompatibility(t *testing.T) {
	parent := t.TempDir()
	clientID := "test-google-client.apps.googleusercontent.com"
	a := &WindowsStore{path: filepath.Join(parent, "accounts", "A.dpapi"), clientID: clientID, accountID: "google-account-A"}
	b := &WindowsStore{path: filepath.Join(parent, "accounts", "B.dpapi"), clientID: clientID, accountID: "google-account-B"}
	legacy := &WindowsStore{path: filepath.Join(parent, "legacy.dpapi"), clientID: clientID}
	ta := &oauth2.Token{AccessToken: "a_access_secret", RefreshToken: "a_refresh_secret"}
	tb := &oauth2.Token{AccessToken: "b_access_secret", RefreshToken: "b_refresh_secret"}
	tl := &oauth2.Token{AccessToken: "legacy_access_secret", RefreshToken: "legacy_refresh_secret"}
	for _, entry := range []struct {
		store *WindowsStore
		token *oauth2.Token
	}{
		{a, ta}, {b, tb}, {legacy, tl},
	} {
		if e := entry.store.Save(entry.token); e != nil {
			t.Fatal(e)
		}
		encrypted, e := os.ReadFile(entry.store.path)
		if e != nil {
			t.Fatal(e)
		}
		for _, clear := range [][]byte{[]byte(entry.token.AccessToken), []byte(entry.token.RefreshToken), []byte(entry.store.accountID)} {
			if len(clear) > 0 && bytes.Contains(encrypted, clear) {
				t.Fatal("plaintext account identity or token was persisted")
			}
		}
	}
	for _, entry := range []struct {
		store *WindowsStore
		want  string
	}{
		{a, ta.RefreshToken}, {b, tb.RefreshToken}, {legacy, tl.RefreshToken},
	} {
		got, e := entry.store.Load()
		if e != nil || got.RefreshToken != entry.want {
			t.Fatalf("account DPAPI isolation broken: %v", e)
		}
	}
	if _, e := (&WindowsStore{path: a.path, clientID: clientID, accountID: "google-account-B"}).Load(); e == nil {
		t.Fatal("token from account A accepted by account B")
	}
	if _, e := (&WindowsStore{path: legacy.path, clientID: clientID, accountID: "google-account-A"}).Load(); e == nil {
		t.Fatal("unscoped legacy Google session adopted by newly enrolled account")
	}
	// Refreshing a scoped token must not alter another account or legacy credentials.
	beforeB, e := os.ReadFile(b.path)
	if e != nil {
		t.Fatal(e)
	}
	beforeLegacy, e := os.ReadFile(legacy.path)
	if e != nil {
		t.Fatal(e)
	}
	ta.RefreshToken = "a_refresh_secret_rotated"
	if e := a.Save(ta); e != nil {
		t.Fatal(e)
	}
	afterB, e := os.ReadFile(b.path)
	if e != nil {
		t.Fatal(e)
	}
	afterLegacy, e := os.ReadFile(legacy.path)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(beforeB, afterB) || !bytes.Equal(beforeLegacy, afterLegacy) {
		t.Fatal("account A refresh changed account B or legacy credentials")
	}
	got, e := a.Load()
	if e != nil || got.RefreshToken != "a_refresh_secret_rotated" {
		t.Fatalf("rotated account A credential was not saved: %v", e)
	}
	if bytes.Equal(afterB, beforeLegacy) {
		t.Fatal("separate OAuth sessions unexpectedly share identical ciphertext")
	}
}
func TestAccountIdentityValidationDoesNotAllowPathEscapes(t *testing.T) {
	for _, invalid := range []string{"", "../path", "a/b", "a\\b", "x.y", "with space", "ümlaut", strings.Repeat("A", 513)} {
		if validAccountID(invalid) {
			t.Fatalf("invalid account ID admitted: %q", invalid)
		}
	}
	for _, ok := range []string{"123456789", "abc_DEF-90"} {
		if !validAccountID(ok) {
			t.Fatalf("valid Google ID refused: %q", ok)
		}
	}
	if _, e := NewWindowsStoreForAccount("client", "../bad"); e == nil {
		t.Fatal("path escape allowed")
	}
	if _, e := NewWindowsStoreForAccount("", "valid-id"); e == nil {
		t.Fatal("missing client accepted")
	}
	store, e := NewWindowsStoreForAccount("client-1.apps.googleusercontent.com", "123456789")
	if e != nil {
		t.Fatal(e)
	}
	store2, e := NewWindowsStoreForAccount("client-1.apps.googleusercontent.com", "567890123")
	if e != nil {
		t.Fatal(e)
	}
	if store.path == store2.path || !strings.Contains(store.path, filepath.Join("HNDCloudDrive", "auth", "accounts")) {
		t.Fatalf("account namespace collision or untrusted path: %q %q", store.path, store2.path)
	}
	if _, e := store.Load(); !errors.Is(e, ErrNoSession) {
		t.Fatalf("unregistered account not empty: %v", e)
	}
}
