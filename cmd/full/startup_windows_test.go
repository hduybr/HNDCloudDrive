//go:build windows && amd64

package main

import (
	"context"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
	"sync/atomic"
	"testing"
	"time"
)

func TestParallelStartup(t *testing.T) {
	c := controller{notes: map[string]string{}, retry: map[string]time.Time{}, mounts: map[string]*mount{"W": {}}}
	var active, peak, calls atomic.Int32
	accounts := []*auth.FullAccount{{Letter: "X"}, {Letter: "Y"}, {Letter: "Z"}, {Letter: "W"}, {Letter: "V"}}
	release := make(chan struct{})
	timer := time.AfterFunc(2*time.Second, func() { close(release) })
	c.startAccounts(context.Background(), accounts, func(_ context.Context, a *auth.FullAccount) (*mount, string, error) {
		calls.Add(1)
		n := active.Add(1)
		defer active.Add(-1)
		if n == 4 && timer.Stop() {
			peak.Store(n)
			close(release)
		}
		if n > 4 {
			t.Error("unbounded")
		}
		<-release
		if a.Letter == "Y" {
			return nil, "failed", nil
		}
		return &mount{account: a}, a.Letter, nil
	}, nil)
	if peak.Load() != 4 || calls.Load() != 4 || c.mounts["Y"] != nil || len(c.retry) != 1 || c.retry["Y"].IsZero() {
		t.Fatal("bad isolation")
	}
	for _, l := range []string{"X", "Z", "V"} {
		if c.mounts[l].account.Letter != l || c.notes[l] != l {
			t.Fatal("wrong drive")
		}
	}
}
func BenchmarkStartThree(b *testing.B) {
	accounts := []*auth.FullAccount{{Letter: "X"}, {Letter: "Y"}, {Letter: "Z"}}
	dial := func(_ context.Context, a *auth.FullAccount) (*mount, string, error) {
		time.Sleep(120 * time.Millisecond)
		return &mount{account: a}, "ok", nil
	}
	for _, mode := range []string{"serial", "parallel"} {
		b.Run(mode, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				c := controller{notes: map[string]string{}, retry: map[string]time.Time{}, mounts: map[string]*mount{}}
				if mode == "parallel" {
					c.startAccounts(context.Background(), accounts, dial, nil)
				} else {
					for _, a := range accounts {
						c.mounts[a.Letter], c.notes[a.Letter], _ = dial(context.Background(), a)
					}
				}
			}
		})
	}
}

func TestReuseVerifiedQuota(t *testing.T) {
	a := testMS()
	c := controller{}
	m := &mount{account: a, initialQuota: wincloud.FullQuota{Known: true, Used: 20, Limit: 100}}
	for range 2 {
		q := c.mountedQuota(a, m)
		if !q.Known || q.Used != 20 || q.Limit != 100 || m.initialQuota.Known || c.quotas[a.Key()].pending != nil {
			t.Fatal("unexpected quota request")
		}
	}
}

func TestBrowseCachePolicy(t *testing.T) {
	if browseCacheTime(nil) != "5m" || browseCacheTime(&sharedRoot{}) != "2m" || browseCacheTime(&sharedRoot{ID: "test"}) != "2m" {
		t.Fatal("unexpected metadata lifetime")
	}
}
