//go:build windows && amd64

package main

import (
	"context"
	"hnd/clouddrive/auth"
	"time"
)

// FullAccounts has checked drive letters and IDs for uniqueness. Workers
// only touch their own accounts. The controller alone publishes mounts.
func (c *controller) startAccounts(ctx context.Context, accounts []*auth.FullAccount, dial func(context.Context, *auth.FullAccount) (*mount, string)) {
	type outcome struct {
		letter string
		m      *mount
		note   string
	}
	jobs := make(chan *auth.FullAccount, len(accounts))
	for _, a := range accounts {
		if c.mounts[a.Letter] == nil {
			jobs <- a
		}
	}
	close(jobs)
	n := len(jobs)
	results := make(chan outcome, n)
	for range min(n, 3) {
		go func() {
			for a := range jobs {
				m, note := dial(ctx, a)
				results <- outcome{a.Letter, m, note}
			}
		}()
	}
	for range n {
		r := <-results
		c.notes[r.letter] = r.note
		if r.m == nil {
			c.retry[r.letter] = time.Now().Add(time.Minute)
			continue
		}
		delete(c.retry, r.letter)
		c.mounts[r.letter] = r.m
	}
}
