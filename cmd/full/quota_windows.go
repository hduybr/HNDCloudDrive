//go:build windows && amd64

package main

import (
	"context"
	"net/http"
	"time"

	"golang.org/x/oauth2"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/wincloud"
)

// Only the serialized controller consumes results. A slow Drive request
// must not stall the panel, stats checks or scheduled reconciliation.
type quotaPoll struct {
	due     time.Time
	pending chan wincloud.FullQuota
	value   wincloud.FullQuota
}

func (c *controller) accountQuota(a *auth.FullAccount) wincloud.FullQuota {
	if c.quotas == nil {
		c.quotas = make(map[string]*quotaPoll)
	}
	key := a.Key()
	p := c.quotas[key]
	if p == nil {
		p = new(quotaPoll)
		c.quotas[key] = p
	}
	if p.pending != nil {
		select {
		case value := <-p.pending:
			p.pending = nil
			p.value = value
			interval := 5 * time.Minute
			if !value.Known {
				interval = time.Minute
			}
			p.due = time.Now().Add(interval)
		default:
		}
	}
	if p.pending == nil && !time.Now().Before(p.due) {
		p.pending = make(chan wincloud.FullQuota, 1)
		go func(a auth.FullAccount, ch chan<- wincloud.FullQuota) { ch <- readQuota(&a) }(*a, p.pending)
	}
	return p.value
}

func readQuota(a *auth.FullAccount) wincloud.FullQuota {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if a.IsDropbox() {
		return dbQuota(ctx, a)
	}
	if a.IsOneDrive() {
		return oneQuota(ctx, a)
	}
	cfg, e := a.Config()
	if e != nil {
		return wincloud.FullQuota{}
	}
	base := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, base)
	client := oauth2.NewClient(ctx, cfg.TokenSource(ctx, a.Token))
	client.CheckRedirect = base.CheckRedirect
	q, e := drive.New(client).AboutAccount(ctx)
	if e != nil || q.AccountID != a.ID {
		return wincloud.FullQuota{}
	}
	out := wincloud.FullQuota{Known: true, Used: q.Usage}
	if q.Limit != nil {
		out.Limit = *q.Limit
	}
	return out
}

// Reuse the authenticated drive response exactly once per mount.
func (c *controller) mountedQuota(a *auth.FullAccount, m *mount) wincloud.FullQuota {
	if m.initialQuota.Known && a.IsOneDrive() && m.account.MSDrive == a.MSDrive {
		if c.quotas == nil {
			c.quotas = make(map[string]*quotaPoll)
		}
		c.quotas[a.Key()] = &quotaPoll{value: m.initialQuota, due: time.Now().Add(5 * time.Minute)}
		m.initialQuota = wincloud.FullQuota{}
	}
	return c.accountQuota(a)
}
