//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
)

const googleClientSetup = "Google từ chối cấu hình OAuth của ứng dụng. Chủ dự án cần kiểm tra mã ứng dụng."

const googleRebindPending = "Đã đăng nhập lại · Chờ phục hồi ổ cũ"

type googleClientBinding struct {
	key    string
	client [32]byte
}

func clientBinding(a *auth.FullAccount) googleClientBinding {
	return googleClientBinding{a.Key(), sha256.Sum256(a.Client)}
}
func (c *controller) needsOwner(a *auth.FullAccount) bool {
	return googleProfile(a) && c.googleOwner[a.Letter] == clientBinding(a)
}
func (c *controller) googlePaused(a *auth.FullAccount) bool {
	return c.needsGoogle(a) || c.needsOwner(a)
}
func (c *controller) awaitingRebind(a *auth.FullAccount) bool {
	return googleProfile(a) && c.googleRebind[a.Letter] == a.Key()
}
func sameRejectionGrant(a, b *auth.FullAccount) bool {
	if a == nil || b == nil || a.ID != b.ID || a.Letter != b.Letter || !bytes.Equal(a.Client, b.Client) {
		return false
	}
	if a.Token == nil || b.Token == nil {
		return a.Token == b.Token
	}
	return a.Token.AccessToken == b.Token.AccessToken && a.Token.RefreshToken == b.Token.RefreshToken && a.Token.Expiry.Equal(b.Token.Expiry)
}
func (c *controller) advanceGoogle(a *auth.FullAccount) {
	if !googleProfile(a) {
		return
	}
	if c.googleEpoch == nil {
		c.googleEpoch = map[string]uint64{}
	}
	c.googleEpoch[a.Letter]++
	if m := c.mounts[a.Letter]; m != nil {
		m.cancelProbe()
	}
}
func (c *controller) holdGoogleWork(a *auth.FullAccount, cmd int) bool {
	return (c.googlePaused(a) || c.awaitingRebind(a)) && (cmd == 609 || cmd == 610 || cmd == 614 || cmd >= 1000)
}
func (c *controller) markGoogleShares(a *auth.FullAccount) {
	if !googleProfile(a) {
		return
	}
	for letter, share := range c.shares {
		if share.owner == a.ID {
			if c.googleShareStale == nil {
				c.googleShareStale = map[string]string{}
			}
			c.googleShareStale[letter] = a.ID
		}
	}
}
func (c *controller) decorateGoogle(a *auth.FullAccount, d *wincloud.FullDrive) {
	if c.needsGoogle(a) {
		d.GoogleTarget = a.Key()
		d.Status = googleSignInNeeded
	} else if c.needsOwner(a) {
		d.GoogleConfigTarget = a.Key()
		d.Status = googleClientSetup
	} else if c.awaitingRebind(a) {
		d.RecoveryPending = true
		d.Status = googleRebindPending
	}
}

const googleSignInNeeded = "Cần đăng nhập lại đúng tài khoản."

func googleProfile(a *auth.FullAccount) bool {
	return a != nil && a.ID != "" && !a.IsOneDrive() && !a.IsDropbox()
}
func (c *controller) needsGoogle(a *auth.FullAccount) bool {
	return googleProfile(a) && c.googleBlocked[a.Letter] == a.Key()
}
func (c *controller) noteGoogleFailure(a *auth.FullAccount, err error) bool {
	if !googleProfile(a) {
		return false
	}
	if errors.Is(err, auth.ErrFullOAuthClient) {
		c.markGoogleShares(a)
		if c.googleOwner == nil {
			c.googleOwner = map[string]googleClientBinding{}
		}
		c.googleOwner[a.Letter] = clientBinding(a)
		delete(c.googleBlocked, a.Letter)
		delete(c.retry, a.Letter)
		if c.notes != nil {
			c.notes[a.Letter] = googleClientSetup
		}
		return true
	}
	if !errors.Is(err, auth.ErrReauthorize) {
		return false
	}
	delete(c.googleOwner, a.Letter)
	c.markGoogleShares(a)
	if c.googleBlocked == nil {
		c.googleBlocked = map[string]string{}
	}
	c.googleBlocked[a.Letter] = a.Key()
	delete(c.retry, a.Letter)
	if c.notes != nil {
		c.notes[a.Letter] = googleSignInNeeded
	}
	return true
}

type googleSignIn func(context.Context, *auth.FullAccount, func(string) error) (*auth.FullAccount, error)

func (c *controller) reauthorizeGoogle(ctx context.Context, a *auth.FullAccount, expected string, grant googleSignIn) (string, bool) {
	if !c.needsGoogle(a) || a.Key() != expected || len(c.jobs) != 0 {
		return "Không có yêu cầu đăng nhập lại cho ổ này.", false
	}
	next, err := grant(ctx, a, browser)
	if errors.Is(err, auth.ErrFullOAuthClient) {
		c.noteGoogleFailure(a, err)
		return googleClientSetup, false
	}
	if errors.Is(err, auth.ErrFullIdentityMismatch) {
		return "Sai tài khoản Google. Ổ và dữ liệu cũ được giữ nguyên.", false
	}
	if err != nil || !googleProfile(next) || next.ID != a.ID || next.Letter != a.Letter {
		return "Chưa đăng nhập lại. Ổ và dữ liệu cũ được giữ nguyên.", false
	}
	c.advanceGoogle(a)
	*a = *next
	delete(c.googleBlocked, a.Letter)
	delete(c.retry, a.Letter)
	return "Đã đăng nhập lại đúng tài khoản Google.", true
}
