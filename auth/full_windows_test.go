//go:build windows && amd64

package auth

import (
	"bytes"
	"encoding/json"
	"golang.org/x/oauth2"
	"os"
	"path/filepath"
	"testing"
)

func TestFullAccountIsolation(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	for _, letter := range []string{"Z", "Y"} {
		a := FullAccount{ID: "sample" + letter, Letter: letter, Client: json.RawMessage(`{"installed":{"client_id":"fake.apps.googleusercontent.com","client_secret":"synthetic"}}`), Token: &oauth2.Token{RefreshToken: "generated-token-" + letter}}
		if err := a.persist(false); err != nil {
			t.Fatal(err)
		}
		if err := a.persist(false); err == nil {
			t.Fatal("overwrote account")
		}
	}
	accounts, e := FullAccounts()
	if e != nil || len(accounts) != 2 || accounts[0].Letter != "Z" || accounts[1].ID != "sampleY" {
		t.Fatal("identity")
	}
	d, _ := fullDir()
	raw, e := os.ReadFile(filepath.Join(d, "Z.dpapi"))
	if e != nil || bytes.Contains(raw, []byte("generated-token")) || bytes.Contains(raw, []byte("synthetic")) {
		t.Fatal("unsealed state")
	}
	if os.WriteFile(filepath.Join(d, "Y.dpapi"), raw, 0600) != nil {
		t.Fatal("fixture")
	}
	if _, err := FullAccounts(); err == nil {
		t.Fatal("swapped identity loaded")
	}
}

func TestFullNewLetterSkipsOccupiedZ(t *testing.T) {
	saved := map[string]bool{"Y": true}
	if freeFullLetter(saved, 0) != "Z" || freeFullLetter(saved, 1<<25) != "X" || freeFullLetter(saved, ^uint32(0)) != "" {
		t.Fatal("letter collision")
	}
}
