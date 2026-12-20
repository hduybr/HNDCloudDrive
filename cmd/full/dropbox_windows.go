//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"golang.org/x/oauth2"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var errDBDuplicate = errors.New("Dropbox already connected")

type dbIdentity struct {
	ID       string `json:"account_id"`
	Email    string
	Verified bool `json:"email_verified"`
	Disabled bool
}

func dbRPC(ctx context.Context, t *oauth2.Token, method string, arg, out any) error {
	if !t.Valid() {
		return auth.ErrReauthorize
	}
	data, e := json.Marshal(arg)
	if e != nil {
		return errMount
	}
	req, e := http.NewRequestWithContext(ctx, "POST", "https://api.dropboxapi.com/2/"+method, bytes.NewReader(data))
	if e != nil {
		return errMount
	}
	t.SetAuthHeader(req)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	if e != nil {
		return errMount
	}
	defer res.Body.Close()
	if res.StatusCode == 401 {
		return auth.ErrReauthorize
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return errMount
	}
	return nil
}
func dbWho(ctx context.Context, t *oauth2.Token) (dbIdentity, error) {
	var p dbIdentity
	e := dbRPC(ctx, t, "users/get_current_account", nil, &p)
	if e == nil && (!strings.HasPrefix(p.ID, "dbid:") || !p.Verified || p.Disabled || !strings.Contains(p.Email, "@")) {
		e = errMount
	}
	return p, e
}
func (c *controller) authorizeDropbox(ctx context.Context) (*auth.FullAccount, error) {
	engine, e := enginePath()
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	raw, e := runMS(ctx, engine, isolatedEnv(), "authorize", "dropbox", "--config", "NUL", "--dropbox-auth-url", "https://www.dropbox.com/oauth2/authorize?force_reapprove=true&force_reauthentication=true")
	if e != nil {
		return nil, e
	}
	defer clear(raw)
	t, e := msToken(raw)
	if e != nil {
		return nil, e
	}
	p, e := dbWho(ctx, t)
	if e != nil {
		return nil, e
	}
	for _, m := range c.mounts {
		if m != nil && m.account.IsDropbox() && m.account.DropboxID == p.ID && m.alive() {
			return m.account, errDBDuplicate
		}
	}
	return auth.SaveDropbox(p.ID, p.Email, t, nil)
}
func refreshDropbox(ctx context.Context, a *auth.FullAccount) error {
	if !a.IsDropbox() {
		return errMount
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	t := a.Token
	p, e := dbWho(ctx, t)
	if e == auth.ErrReauthorize {
		t, e = renewMS(ctx, a)
		if e != nil {
			return e
		}
		p, e = dbWho(ctx, t)
	}
	if e != nil {
		return e
	}
	if p.ID != a.DropboxID {
		return auth.ErrReauthorize
	}
	if t != a.Token || p.Email != a.Email {
		if _, e = auth.SaveDropbox(p.ID, p.Email, t, a); e != nil {
			return e
		}
		a.Token = t
		a.Email = p.Email
	}
	return nil
}
func dbQuota(ctx context.Context, a *auth.FullAccount) wincloud.FullQuota {
	var q struct {
		Used       int64
		Allocation struct {
			Allocated int64
			Tag       string `json:".tag"`
		}
	}
	if dbRPC(ctx, a.Token, "users/get_space_usage", nil, &q) != nil || q.Allocation.Tag != "individual" || q.Allocation.Allocated <= 0 || q.Used < 0 {
		return wincloud.FullQuota{}
	}
	return wincloud.FullQuota{Known: true, Used: q.Used, Limit: q.Allocation.Allocated}
}

// A copy operation must never create a shared link or widen access.
func dropboxLink(ctx context.Context, a *auth.FullAccount, path string, copyOnly bool) (string, error) {
	if !a.IsDropbox() || len(path) < 4 || path[:3] != a.Letter+":\\" {
		return "", errMount
	}
	remote := "/" + strings.ReplaceAll(path[3:], "\\", "/")
	for _, part := range strings.Split(remote[1:], "/") {
		if invalidComponent(part) {
			return "", errMount
		}
	}
	var item struct {
		ID      string
		Display string `json:"path_display"`
		Tag     string `json:".tag"`
	}
	if dbRPC(ctx, a.Token, "files/get_metadata", map[string]string{"path": remote}, &item) != nil || item.ID == "" || item.Display != remote || (item.Tag != "file" && item.Tag != "folder") {
		return "", errMount
	}
	if !copyOnly {
		prefix := "/home"
		if item.Tag == "file" {
			prefix = "/preview"
		}
		return (&url.URL{Scheme: "https", Host: "www.dropbox.com", Path: prefix + remote}).String(), nil
	}
	var list struct {
		Links []struct{ ID, URL string }
		More  bool `json:"has_more"`
	}
	if dbRPC(ctx, a.Token, "sharing/list_shared_links", map[string]any{"path": remote, "direct_only": true}, &list) != nil || list.More || len(list.Links) != 1 || list.Links[0].ID != item.ID {
		return "", errMount
	}
	link := list.Links[0].URL
	u, e := url.Parse(link)
	if e != nil || u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Host, "www.dropbox.com") || (!strings.HasPrefix(u.Path, "/s/") && !strings.HasPrefix(u.Path, "/scl/") && !strings.HasPrefix(u.Path, "/sh/")) || strings.ContainsAny(link, "\r\n\\") {
		return "", errMount
	}
	return link, nil
}
