//go:build windows && amd64

package auth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/oauth2"
	"golang.org/x/sys/windows"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

var ErrFullAccount = errors.New("Drive account or permission could not be verified")

// Keep whole-Drive consent separate from the Workspace and Viewer grants.
type FullAccount struct {
	DropboxID         string          `json:",omitempty"`
	MSDrive, MSKind   string          `json:",omitempty"`
	Client            json.RawMessage `json:",omitempty"`
	Token             *oauth2.Token
	ID, Email, Letter string
}

func (a *FullAccount) Key() string                    { return fmt.Sprintf("%x", sha256.Sum256([]byte(a.ID))) }
func (a *FullAccount) Config() (oauth2.Config, error) { return parseDesktopConfig(a.Client) }
func fullDir() (string, error) {
	base, e := os.UserCacheDir()
	if e != nil || !filepath.IsAbs(base) {
		return "", ErrFullAccount
	}
	dir := filepath.Join(base, "HNDCloudDrive-Full", "accounts")
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", e
	}
	for _, p := range []string{filepath.Dir(dir), dir} {
		ptr, e := windows.UTF16PtrFromString(p)
		if e != nil {
			return "", e
		}
		attr, e := windows.GetFileAttributes(ptr)
		if e != nil || attr&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attr&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			return "", ErrFullAccount
		}
	}
	return dir, nil
}
func (a *FullAccount) persist(replace bool) error {
	return a.persistContext(context.Background(), replace)
}
func (a *FullAccount) persistContext(ctx context.Context, replace bool) error {
	if !validAccountID(a.ID) || len(a.Letter) != 1 || a.Letter[0] < 'E' || a.Letter[0] > 'Z' || a.Token == nil || !validWorkspaceBearer(a.Token.RefreshToken) {
		return ErrFullAccount
	}
	d, e := fullDir()
	if e != nil {
		return e
	}
	raw, e := json.Marshal(a)
	if e != nil {
		return ErrFullAccount
	}
	defer clear(raw)
	return writeWorkspaceSecretContext(ctx, filepath.Join(d, a.Letter+".dpapi"), raw, replace)
}
func FullAccounts() ([]*FullAccount, error) {
	d, e := fullDir()
	if e != nil {
		return nil, e
	}
	var out []*FullAccount
	seen := map[string]bool{}
	for ch := 'Z'; ch >= 'E'; ch-- {
		p := filepath.Join(d, string(ch)+".dpapi")
		raw, e := readWorkspaceSecret(p)
		if errors.Is(e, ErrNoSession) {
			continue
		}
		if e != nil {
			return nil, e
		}
		a := new(FullAccount)
		e = json.Unmarshal(raw, a)
		clear(raw)
		if e != nil || a.MSDrive != "" || a.MSKind != "" || a.DropboxID != "" || a.Letter != string(ch) || !validAccountID(a.ID) || seen[a.ID] || a.Token == nil || a.Token.RefreshToken == "" {
			return nil, ErrFullAccount
		}
		if _, e = a.Config(); e != nil {
			return nil, ErrFullAccount
		}
		seen[a.ID] = true
		out = append(out, a)
	}
	all, e := loadOneAccounts(d, out)
	if e != nil {
		return nil, e
	}
	return loadDropboxAccounts(d, all)
}
func fullIdentity(ctx context.Context, t *oauth2.Token) (string, string, error) {
	return fullIdentityHTTP(ctx, t, workspaceAuthHTTP(nil))
}
func fullIdentityHTTP(ctx context.Context, t *oauth2.Token, cl *http.Client) (string, string, error) {
	if !validFullGoogleAccess(t) {
		return "", "", ErrFullAccount
	}
	req, e := http.NewRequestWithContext(ctx, "GET", "https://www.googleapis.com/drive/v3/about?fields=user%28permissionId%2CemailAddress%29", nil)
	if e != nil {
		return "", "", ErrFullAccount
	}
	t.SetAuthHeader(req)
	res, e := cl.Do(req)
	if e != nil {
		return "", "", ErrFullAccount
	}
	defer res.Body.Close()
	var x struct {
		User struct{ PermissionID, EmailAddress string }
	}
	if res.StatusCode == http.StatusUnauthorized {
		return "", "", ErrReauthorize
	}
	if res.StatusCode == http.StatusForbidden && fullScopeDenied(res) {
		return "", "", ErrFullScopeLost
	}
	if res.StatusCode != 200 || readWorkspaceAuthReply(res.Body, &x) != nil || !validAccountID(x.User.PermissionID) {
		return "", "", ErrFullAccount
	}
	return x.User.PermissionID, x.User.EmailAddress, nil
}
func (a *FullAccount) Refresh(ctx context.Context) error {
	return a.refreshGoogle(ctx, workspaceAuthHTTP(nil), fullIdentity)
}

// AuthorizeFull runs only after an explicit sign-in or add-account command.
// A new account cannot take the letter or dirty cache of another identity.
func AuthorizeFull(ctx context.Context, path string, open func(string) error) (*FullAccount, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	accounts, e := FullAccounts()
	if e != nil {
		return nil, e
	}
	var client []byte
	if path == "" && HasDesktopClient() {
		client = []byte(releaseDesktop)
	} else if path == "" && len(accounts) > 0 && !accounts[0].IsOneDrive() && !accounts[0].IsDropbox() {
		client = accounts[0].Client
	} else {
		if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 {
			return nil, ErrFullAccount
		}
		client, e = readWorkspaceRegular(path, 65536)
		if e != nil {
			return nil, ErrFullAccount
		}
	}
	cfg, e := parseDesktopConfig(client)
	if e != nil || !validWorkspaceBearer(cfg.ClientID) || !validWorkspaceBearer(cfg.ClientSecret) {
		return nil, ErrFullAccount
	}
	var added *FullAccount
	e = AuthorizeNextAccountToken(context.WithValue(ctx, oauth2.HTTPClient, workspaceAuthHTTP(nil)), cfg, open, func(t *oauth2.Token) error {
		scope, _ := t.Extra("scope").(string)
		if !hasScope(scope, DriveScope) || !validFullGoogleAccess(t) || !validWorkspaceBearer(t.RefreshToken) {
			return ErrFullAccount
		}
		who, email, e := fullIdentity(ctx, t)
		if e != nil {
			return e
		}
		a := &FullAccount{Client: client, Token: t, ID: who, Email: email}
		if e = saveFullEnrollment(ctx, accounts, a); e != nil {
			return e
		}
		added = a
		return nil
	})
	if e != nil {
		return nil, e
	}
	return added, nil
}

func freeFullLetter(used map[string]bool, mask uint32) string {
	for _, ch := range "ZYXWVUTSRQPONMLKJIHGFE" {
		if !used[string(ch)] && mask&(1<<uint(ch-'A')) == 0 {
			return string(ch)
		}
	}
	return ""
}
