//go:build windows && amd64

package auth

import (
	"encoding/json"
	"golang.org/x/oauth2"
	"path/filepath"
	"testing"
)

func TestDropboxProfile(t *testing.T) {
	a := &FullAccount{ID: dropboxKey("dbid:id"), DropboxID: "dbid:id", Email: "qa@example.org", Letter: "X", Token: &oauth2.Token{TokenType: "Bearer", AccessToken: "test", RefreshToken: "refresh"}}
	dir := t.TempDir()
	raw, e := json.Marshal(a)
	if e != nil {
		t.Fatal("marshal")
	}
	if e = writeWorkspaceSecret(filepath.Join(dir, "dbx-X.dpapi"), raw, false); e != nil {
		t.Fatal("protect")
	}
	g := &FullAccount{ID: "dbid:id", Letter: "Z"}
	got, e := loadDropboxAccounts(dir, []*FullAccount{g})
	if e != nil || len(got) != 2 || got[1].DropboxID != a.DropboxID || g.Key() == a.Key() {
		t.Fatal("profile separation")
	}
	g.Letter = "X"
	if _, e = loadDropboxAccounts(dir, []*FullAccount{g}); e == nil {
		t.Fatal("letter collision")
	}
}

func TestDropboxSecondAccount(t *testing.T) {
	dir := t.TempDir()
	google := []*FullAccount{{Letter: "Z", ID: "googleZ"}, {Letter: "Y", ID: "googleY"}}
	for _, l := range []string{"X", "W"} {
		id := "dbid:" + l
		a := FullAccount{ID: dropboxKey(id), DropboxID: id, Email: l + "@example.org", Letter: l, Token: &oauth2.Token{TokenType: "Bearer", AccessToken: "test", RefreshToken: "test"}}
		raw, _ := json.Marshal(a)
		if writeWorkspaceSecret(filepath.Join(dir, "dbx-"+l+".dpapi"), raw, false) != nil {
			t.Fatal("write")
		}
	}
	all, e := loadDropboxAccounts(dir, google)
	if e != nil || len(all) != 4 || all[2].Letter != "X" || all[3].Letter != "W" || all[2].Key() == all[3].Key() {
		t.Fatal("account isolation")
	}
	if freeFullLetter(map[string]bool{"Z": true, "Y": true, "X": true}, 0) != "W" {
		t.Fatal("next letter")
	}
}
