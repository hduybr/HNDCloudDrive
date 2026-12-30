//go:build windows && amd64

package main

import (
	"context"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
	"time"
)

func driveIdentity(a *auth.FullAccount) wincloud.FullDrive {
	d := wincloud.FullDrive{QuickKey: wincloud.ExplorerAccount(a.Key()), Letter: a.Letter, Email: a.Email, Status: "Đang kết nối…"}
	if a.IsOneDrive() {
		d.Microsoft = true
		d.Title = "OneDrive"
	}
	if a.IsDropbox() {
		d.Dropbox = true
		d.Title = "Dropbox"
	}
	return d
}

type startupUpdate func(wincloud.FullView)

func (c *controller) startAccounts(ctx context.Context, accounts []*auth.FullAccount, dial func(context.Context, *auth.FullAccount) (*mount, string, error), update startupUpdate) {
	c.startBatch(ctx, accounts, dial, update, func(l string, m *mount) bool {
		if !occupied(l) {
			return false
		}
		_, err := m.stats()
		return err == nil && m.alive()
	})
}

// Workers own their individual account until they send its result.
// The controller is the only writer of maps and published card snapshots.
func (c *controller) startBatch(ctx context.Context, accounts []*auth.FullAccount, dial func(context.Context, *auth.FullAccount) (*mount, string, error), update startupUpdate, probe func(string, *mount) bool) {
	type outcome struct {
		i    int
		m    *mount
		note string
		err  error
	}
	jobs := make(chan int, len(accounts))
	cards := make([]wincloud.FullDrive, len(accounts))
	for i, a := range accounts {
		cards[i] = driveIdentity(a)
		if c.mounts[a.Letter] == nil && !c.googlePaused(a) {
			jobs <- i
		}
	}
	close(jobs)
	n := len(jobs)
	results := make(chan outcome, n)
	ready := make(chan int, n)
	done := make(chan struct{})
	defer close(done)
	for range min(n, 4) {
		go func() {
			for i := range jobs {
				m, note, err := dial(ctx, accounts[i])
				results <- outcome{i, m, note, err}
			}
		}()
	}
	for remaining := n; remaining > 0; {
		select {
		case r := <-results:
			remaining--
			a := accounts[r.i]
			l := a.Letter
			c.notes[l] = r.note
			cards[r.i] = driveIdentity(a)
			if r.m == nil {
				if !c.noteGoogleFailure(a, r.err) {
					c.retry[l] = time.Now().Add(time.Minute)
				} else {
					c.decorateGoogle(a, &cards[r.i])
				}
				cards[r.i].Status = r.note
				continue
			}
			delete(c.retry, l)
			c.mounts[l] = r.m
			cards[r.i].Mounted = true
			cards[r.i].Local = r.m.local != nil
			cards[r.i].MountDone = r.m.done
			if update != nil && remaining > 0 {
				go func(i int, m *mount, letter string) {
					ticker := time.NewTicker(120 * time.Millisecond)
					defer ticker.Stop()
					for {
						select {
						case <-done:
							return
						case <-m.done:
							return
						case <-ctx.Done():
							return
						case <-ticker.C:
							if probe(letter, m) {
								ready <- i
								return
							}
						}
					}
				}(r.i, r.m, l)
			}
		case i := <-ready:
			if !c.mounts[cards[i].Letter].alive() {
				continue
			}
			cards[i].Ready = true
			if !cards[i].Local {
				cards[i].Status = "Đã gắn ổ"
			}
			update(wincloud.FullView{Partial: true, Drives: append([]wincloud.FullDrive(nil), cards...)})
		}
	}
}
