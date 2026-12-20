//go:build windows && amd64

package auth

import (
	"encoding/json"
	"golang.org/x/oauth2"
	"path/filepath"
	"testing"
)

func TestOneProfile(t *testing.T) {
	a := &FullAccount{ID: oneID("drive-id"), MSDrive: "drive-id", MSKind: "personal", Email: "qa@example.org", Letter: "X", Token: &oauth2.Token{TokenType: "Bearer", AccessToken: "test", RefreshToken: "refresh"}}
	dir := t.TempDir()
	raw, e := json.Marshal(a)
	if e != nil {
		t.Fatal("marshal")
	}
	if e = writeWorkspaceSecret(filepath.Join(dir, "ms-X.dpapi"), raw, false); e != nil {
		t.Fatal("protect")
	}
	g := &FullAccount{ID: "drive-id", Letter: "Z"}
	got, e := loadOneAccounts(dir, []*FullAccount{g})
	if e != nil || len(got) != 2 || got[1].MSDrive != a.MSDrive || g.Key() == a.Key() {
		t.Fatal("profile separation")
	}
	g.Letter = "X"
	if _, e = loadOneAccounts(dir, []*FullAccount{g}); e == nil {
		t.Fatal("letter collision")
	}
}
