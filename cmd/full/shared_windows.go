//go:build windows && amd64

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
)

type sharedRoot struct{ ID, Name string }
type shareView struct {
	owner, letter string
	root          sharedRoot
}

func sharedDrives(ctx context.Context, a *auth.FullAccount) ([]sharedRoot, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cl := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return errMount }}
	return drivePages(func(token string) ([]sharedRoot, string, error) {
		q := url.Values{"fields": {"nextPageToken,drives(id,name)"}, "pageSize": {"100"}}
		if token != "" {
			q.Set("pageToken", token)
		}
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.googleapis.com/drive/v3/drives?"+q.Encode(), nil)
		if e != nil {
			return nil, "", errMount
		}
		a.Token.SetAuthHeader(req)
		res, e := cl.Do(req)
		if e != nil {
			return nil, "", errMount
		}
		defer res.Body.Close()
		var page struct {
			NextPageToken string
			Drives        []sharedRoot
		}
		if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&page) != nil {
			return nil, "", errMount
		}
		return page.Drives, page.NextPageToken, nil
	})
}
func drivePages(fetch func(string) ([]sharedRoot, string, error)) ([]sharedRoot, error) {
	var out []sharedRoot
	seen := map[string]bool{}
	for token := ""; !seen[token]; {
		seen[token] = true
		page, next, e := fetch(token)
		if e != nil {
			return nil, e
		}
		for _, v := range page {
			if v.ID == "" || strings.ContainsAny(v.ID, "\x00\r\n") {
				return nil, errMount
			}
			v.Name = strings.Map(func(r rune) rune {
				if r < 32 {
					return ' '
				}
				return r
			}, v.Name)
			out = append(out, v)
		}
		if next == "" {
			return out, nil
		}
		token = next
	}
	return nil, errMount
}

func (c *controller) chooseShare(ctx context.Context, a *auth.FullAccount, cmd int, v *wincloud.FullView, accounts []*auth.FullAccount) {
	if cmd == 609 {
		if a.Refresh(ctx) != nil {
			v.Status = "Không kiểm tra được phiên. Thử kết nối lại."
			return
		}
		list, e := sharedDrives(ctx, a)
		c.choices = []sharedRoot{{Name: "Được chia sẻ với tôi"}}
		if e == nil {
			c.choices = append(c.choices, list...)
		} else {
			v.Status = "Không tải được danh sách bộ nhớ dùng chung."
		}
		c.choiceOwner = a.ID
		v.Owner = a.Letter
		for _, r := range c.choices {
			v.Choices = append(v.Choices, strings.ReplaceAll(r.Name, "&", "&&"))
		}
		return
	}
	i := cmd - 1000
	if i < 0 || i >= len(c.choices) || a.ID != c.choiceOwner {
		return
	}
	root := c.choices[i]
	c.choices = nil
	used := map[string]bool{}
	for _, p := range accounts {
		used[p.Letter] = true
	}
	for l, s := range c.shares {
		if s.owner == a.ID && s.root.ID == root.ID {
			v.Status = "Đã có ổ " + l + ": cho mục này."
			return
		}
		used[l] = true
	}
	for _, ch := range "ZYXWVUTSRQPONMLKJIHGFE" {
		l := string(ch)
		if used[l] || occupied(l) {
			continue
		}
		if a.Refresh(ctx) != nil {
			v.Status = "Không xác minh được tài khoản."
			return
		}
		b := *a
		b.Letter = l
		m, e := startMount(&b, &root)
		if e != nil {
			v.Status = "Không khởi động được ổ dùng chung."
			return
		}
		c.attachShared(shareView{a.ID, l, root}, m)
		v.Status = fmt.Sprintf("Đang gắn %s: chỉ đọc cho tài khoản %s:", l, a.Letter)
		return
	}
	v.Status = "Không còn ký tự ổ trống."
}

// A share is registered only after successful auth and mount launch.
func (c *controller) attachShared(s shareView, m *mount) {
	delete(c.googleShareStale, s.letter)
	c.shares[s.letter] = s
	c.mounts[s.letter] = m
}

// Both a dead child and an intentional safe disconnect release its identity.
func (c *controller) forgetShared(letter string) {
	if m := c.mounts[letter]; m != nil {
		m.cancelProbe()
	}
	delete(c.mounts, letter)
	delete(c.shares, letter)
	delete(c.googleShareStale, letter)
}
func (c *controller) showShares(action wincloud.FullAction, v *wincloud.FullView) {
	for _, ch := range "ZYXWVUTSRQPONMLKJIHGFE" {
		l := string(ch)
		s, ok := c.shares[l]
		if !ok {
			continue
		}
		m := c.mounts[l]
		if m == nil || !m.alive() {
			c.forgetShared(l)
			v.Status = "Ổ dùng chung đã dừng."
			continue
		}
		label := "Đang kết nối…"
		if _, e := m.stats(); e == nil && occupied(l) {
			m.decorate()
			label = "Chỉ đọc"
		}
		stale := c.googleShareStale[l] == s.owner && s.owner != ""
		if stale {
			label = "Đóng tệp, ngắt ổ dùng chung rồi mở lại từ ổ Google chính sau khi kết nối lại."
		}
		if action.Letter == l {
			switch action.Command {
			case 604:
				if label != "Chỉ đọc" || launch(l+":\\") != nil {
					v.Status = "Chưa mở được ổ dùng chung."
				}
			case 606:
				if m.stop() == nil {
					c.forgetShared(l)
					continue
				}
				v.Status = "Ổ đang bận."
			case 605, 609, 610, 611, 614, 615:
				v.Status = "Hãy chọn ổ My Drive của tài khoản."
			}
		}
		v.Drives = append(v.Drives, wincloud.FullDrive{MountDone: m.done, Letter: l, Title: s.root.Name, Email: m.account.Email, Status: label, SharedNeedsReopen: stale, Ready: label == "Chỉ đọc", Mounted: true, Shared: true})
	}
}
