//go:build windows && amd64

package auth

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/oauth2"
	"golang.org/x/sys/windows"
)

func (a *FullAccount) IsOneDrive() bool { return a != nil && a.MSDrive != "" && a.DropboxID == "" }
func oneID(drive string) string         { return fmt.Sprintf("onedrive_%x", sha256.Sum256([]byte(drive))) }
func validOne(a *FullAccount) bool {
	return a.IsOneDrive() && validWorkspaceBearer(a.MSDrive) && !strings.ContainsAny(a.MSDrive, "/\\?#") && (a.MSKind == "personal" || a.MSKind == "business") && a.ID == oneID(a.MSDrive) && len(a.Client) == 0 && a.Token != nil && validWorkspaceBearer(a.Token.RefreshToken) && validWorkspaceBearer(a.Token.AccessToken) && strings.EqualFold(a.Token.TokenType, "Bearer") && strings.Contains(a.Email, "@") && !strings.ContainsAny(a.Email, "\x00\r\n")
}
func loadOneAccounts(d string, accounts []*FullAccount) ([]*FullAccount, error) {
	used := map[string]bool{}
	seen := map[string]bool{}
	for _, a := range accounts {
		used[a.Letter] = true
		seen[a.ID] = true
	}
	for ch := 'Z'; ch >= 'E'; ch-- {
		l := string(ch)
		raw, e := readWorkspaceSecret(filepath.Join(d, "ms-"+l+".dpapi"))
		if e == ErrNoSession {
			continue
		}
		if e != nil {
			return accounts, ErrFullAccount
		}
		a := new(FullAccount)
		e = json.Unmarshal(raw, a)
		clear(raw)
		if e != nil || a.Letter != l || !validOne(a) || seen[a.ID] || used[l] {
			return accounts, ErrFullAccount
		}
		accounts = append(accounts, a)
		seen[a.ID] = true
	}
	return accounts, nil
}
func SaveOneDrive(drive, kind, email string, t *oauth2.Token, previous *FullAccount) (*FullAccount, error) {
	a := &FullAccount{MSDrive: drive, MSKind: kind, Email: email, Token: t, ID: oneID(drive)}
	if !validOne(a) {
		return nil, ErrFullAccount
	}
	all, e := FullAccounts()
	if e != nil {
		return nil, e
	}
	used := map[string]bool{}
	for _, old := range all {
		used[old.Letter] = true
		if old.ID == a.ID {
			if old.MSDrive != drive || old.MSKind != kind {
				return nil, ErrFullAccount
			}
			if previous != nil && (previous.Letter != old.Letter || previous.Token.RefreshToken != old.Token.RefreshToken) {
				return nil, ErrFullAccount
			}
			a.Letter = old.Letter
		}
	}
	replace := a.Letter != ""
	if !replace {
		if previous != nil {
			return nil, ErrFullAccount
		}
		mask, e := windows.GetLogicalDrives()
		if e != nil {
			return nil, e
		}
		a.Letter = freeFullLetter(used, mask)
		if a.Letter == "" {
			return nil, ErrFullAccount
		}
	}
	d, e := fullDir()
	if e != nil {
		return nil, e
	}
	raw, e := json.Marshal(a)
	if e != nil {
		return nil, ErrFullAccount
	}
	defer clear(raw)
	if e = writeWorkspaceSecret(filepath.Join(d, "ms-"+a.Letter+".dpapi"), raw, replace); e != nil {
		return nil, e
	}
	return a, nil
}
