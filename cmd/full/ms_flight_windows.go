//go:build windows && amd64

package main

import (
	"context"
	"hnd/clouddrive/auth"
	"time"
)

// The worker owns the pending grant until it closes done. It never touches
// mounts, profiles or controller state. Only the controller may commit it.
type msFlight struct {
	done    chan struct{}
	cancel  context.CancelFunc
	browser bool
	pending *pendingMSLogin
	drive   oneDriveInfo
	err     error
}

func (c *controller) cancelMS() {
	c.pendingMS = nil
	if f := c.msFlight; f != nil {
		c.msFlight = nil
		f.cancel()
		// Give CommandContext time to reap the authorization process.
		select {
		case <-f.done:
		case <-time.After(2 * time.Second):
		}
	}
}

func (c *controller) stepMS(ctx context.Context) (*auth.FullAccount, error) {
	if f := c.msFlight; f != nil {
		select {
		case <-f.done:
			c.msFlight = nil
			f.cancel()
			return c.finishMS(f.pending, f.drive, f.err)
		default:
			return nil, errMSWaiting
		}
	}
	p := c.pendingMS
	if p.waiting(time.Now()) {
		return nil, errMSWaiting
	}
	c.pendingMS = nil
	ctx, cancel := context.WithCancel(ctx)
	f := &msFlight{done: make(chan struct{}), cancel: cancel, browser: p == nil, pending: p}
	c.msFlight = f
	go func() {
		defer close(f.done)
		defer cancel()
		if f.browser {
			f.pending, f.err = acquireMS(ctx)
			if f.err != nil {
				return
			}
		}
		f.drive, f.err = f.pending.query(ctx)
	}()
	return nil, errMSWaiting
}

func (c *controller) msStatus() string {
	if f := c.msFlight; f != nil {
		if f.browser {
			return "Hãy đăng nhập Microsoft và cấp quyền cho rclone."
		}
		return "Đang kiểm tra phiên đăng nhập…"
	}
	return c.pendingMS.waitStatus()
}

func (c *controller) finishMS(p *pendingMSLogin, d oneDriveInfo, e error) (*auth.FullAccount, error) {
	if e == errMSWaiting && p != nil {
		c.pendingMS = p
		return nil, e
	}
	if e != nil {
		return nil, e
	}
	if p == nil || !p.token.Valid() || !time.Now().Before(p.until) {
		return nil, auth.ErrReauthorize
	}
	if d.ID == "" || (d.DriveType != "personal" && d.DriveType != "business") {
		return nil, errMount
	}
	if old := c.activeOneDrive(d.ID); old != nil {
		return old, errOneMounted
	}
	return auth.SaveOneDrive(d.ID, d.DriveType, p.email, p.token, nil)
}
