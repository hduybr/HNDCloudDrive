//go:build windows

package auth

import (
	"golang.org/x/oauth2"
	"path/filepath"
	"testing"
	"time"
)

func TestCacheBindingSurvivesRestartAndRejectsAnotherAccount(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth", "test.dpapi")
	s := &WindowsStore{path: path, clientID: "fixture"}
	if _, e := s.BindCache("accountA"); e == nil {
		t.Fatal("binding without session")
	}
	if e := s.Save(&oauth2.Token{AccessToken: "fake", RefreshToken: "fake-refresh", Expiry: time.Now().Add(-time.Hour)}); e != nil {
		t.Fatal(e)
	}
	first, e := s.BindCache("accountA")
	if e != nil {
		t.Fatal(e)
	}
	reopened := &WindowsStore{path: path, clientID: "fixture"}
	got, e := reopened.OfflineCache()
	if e != nil || got != first {
		t.Fatal("offline binding lost")
	}
	if e := reopened.VerifyBoundAccount("accountA"); e != nil {
		t.Fatalf("valid offline account binding rejected: %v", e)
	}
	if e := reopened.VerifyBoundAccount("accountB"); e == nil {
		t.Fatal("wrong account accepted by offline root")
	}
	if e := reopened.VerifyBoundAccount("../bad"); e == nil {
		t.Fatal("malformed account accepted")
	}

	if _, e := reopened.BindCache("accountB"); e == nil {
		t.Fatal("different account inherited cache")
	}
	got, e = reopened.OfflineCache()
	if e != nil || got != first {
		t.Fatal("account binding changed")
	}
	unbound := &WindowsStore{path: filepath.Join(t.TempDir(), "unbound.dpapi"), clientID: "fixture"}
	if e := unbound.Save(&oauth2.Token{AccessToken: "fake", RefreshToken: "refresh"}); e != nil {
		t.Fatal(e)
	}
	if e := unbound.VerifyBoundAccount("accountA"); e == nil {
		t.Fatal("offline root should not invent missing binding")
	}

}
