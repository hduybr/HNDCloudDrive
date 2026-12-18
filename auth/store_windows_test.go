//go:build windows

package auth

import (
	"bytes"
	"errors"
	"golang.org/x/oauth2"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDPAPISessionReplaceAndRestart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "auth", "fixture.dpapi")
	s := &WindowsStore{path: p, clientID: "test"}
	if _, e := s.Load(); !errors.Is(e, ErrNoSession) {
		t.Fatal(e)
	}
	tok := &oauth2.Token{AccessToken: "fake-access-A", RefreshToken: "fake-refresh-A", Expiry: time.Now().Add(time.Hour)}
	if e := s.Save(tok); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	if bytes.Contains(raw, []byte(tok.RefreshToken)) || bytes.Contains(raw, []byte(tok.AccessToken)) {
		t.Fatal("plaintext persisted")
	}
	tok.AccessToken = "fake-access-B"
	tok.RefreshToken = "fake-refresh-B"
	if e := s.Save(tok); e != nil {
		t.Fatal(e)
	}
	restart := &WindowsStore{path: p, clientID: "test"}
	got, e := restart.Load()
	if e != nil || got.RefreshToken != tok.RefreshToken || got.AccessToken != tok.AccessToken {
		t.Fatal("failed to restore changed session")
	}
	other := &WindowsStore{path: p, clientID: "other"}
	if _, e := other.Load(); e == nil {
		t.Fatal("wrong client accepted")
	}
	raw, e = os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	raw[len(raw)/2] ^= 1
	if e = os.WriteFile(p, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := restart.Load(); e == nil {
		t.Fatal("corrupt session accepted")
	}
}
