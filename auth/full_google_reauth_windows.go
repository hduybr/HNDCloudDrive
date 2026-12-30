//go:build windows && amd64

package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/sys/windows"
)

// These classifications contain no request URLs, tokens, email or provider bodies.
var (
	ErrFullOAuthClient      = fmt.Errorf("Google OAuth client rejected; check project configuration: %w", ErrFullAccount)
	ErrFullGrantInvalid     = fmt.Errorf("saved Google grant is no longer valid: %w", ErrReauthorize)
	ErrFullScopeLost        = fmt.Errorf("required Google Drive permission missing: %w", ErrReauthorize)
	ErrFullTokenRejected    = fmt.Errorf("Google rejected the refreshed access token: %w", ErrReauthorize)
	ErrFullIdentityMismatch = errors.New("Google sign-in was for another account; existing drive unchanged")
	errFullStale            = errors.New("saved Google account changed; retry using the current profile")
)

// The disk lock protects different loaded snapshots (including in other
// processes). This additional gate protects simultaneous API calls on the
// exact same pointer. Do not put a mutex in FullAccount: callers copy the
// record by value. Waiting consumes the caller's existing deadline, and
// idle registry entries are removed. Ordinary fields still belong to the
// caller; do not mutate them concurrently with these API methods.
type fullPointerGate struct {
	hold chan struct{}
	refs int
}

var fullPointerRegistry struct {
	sync.Mutex
	gates map[*FullAccount]*fullPointerGate
}

func lockFullPointer(ctx context.Context, a *FullAccount) (func(), error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if a == nil {
		return nil, ErrFullAccount
	}
	fullPointerRegistry.Lock()
	if fullPointerRegistry.gates == nil {
		fullPointerRegistry.gates = make(map[*FullAccount]*fullPointerGate)
	}
	g := fullPointerRegistry.gates[a]
	if g == nil {
		g = &fullPointerGate{hold: make(chan struct{}, 1)}
		fullPointerRegistry.gates[a] = g
	}
	g.refs++
	fullPointerRegistry.Unlock()
	drop := func() {
		fullPointerRegistry.Lock()
		g.refs--
		if g.refs == 0 {
			delete(fullPointerRegistry.gates, a)
		}
		fullPointerRegistry.Unlock()
	}
	select {
	case g.hold <- struct{}{}:
		release := func() { <-g.hold; drop() }
		if e := ctx.Err(); e != nil {
			release()
			return nil, e
		}
		return release, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}
func fullGoogleSnapshot(a *FullAccount) FullAccount {
	s := *a
	s.Client = append(json.RawMessage(nil), a.Client...)
	t := *a.Token
	s.Token = &t
	return s
}

func fullGoogleTarget(a *FullAccount) bool {
	return a != nil && a.DropboxID == "" && a.MSDrive == "" && a.MSKind == "" &&
		validAccountID(a.ID) && len(a.Letter) == 1 && a.Letter[0] >= 'E' && a.Letter[0] <= 'Z' && a.Token != nil
}

// Every Google Full profile writer in this version participates in the same
// stable, exclusive Windows file handle (no FILE_SHARE_* flags). This covers
// different workers, processes and interactive logon sessions for this profile
// directory; a busy/unsafe lock fails closed. Never delete the guard file.
// Older binaries and external tools do not participate in this protocol.
func withFullWriteLock(ctx context.Context, work func(string) error) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	d, e := fullDir()
	if e != nil {
		return e
	}
	guard, e := openWorkspacePrivate(filepath.Join(d, "google-profile-write.lock"), windows.OPEN_ALWAYS, 0)
	if e != nil {
		return ErrFullAccount
	}
	defer guard.Close()
	if e = ctx.Err(); e != nil {
		return e
	}
	return work(d)
}

func replaceFullBound(ctx context.Context, previous, next *FullAccount) error {
	return withFullWriteLock(ctx, func(d string) error { return replaceFullBoundLocked(ctx, d, previous, next) })
}

func replaceFullBoundLocked(ctx context.Context, d string, previous, next *FullAccount) error {
	if !fullGoogleTarget(previous) || !fullGoogleTarget(next) || previous.ID != next.ID || previous.Letter != next.Letter {
		return ErrFullAccount
	}
	raw, e := readWorkspaceSecret(filepath.Join(d, previous.Letter+".dpapi"))
	if e != nil {
		return e
	}
	defer clear(raw)
	var saved FullAccount
	if json.Unmarshal(raw, &saved) != nil || !fullGoogleTarget(&saved) || saved.ID != previous.ID || saved.Letter != previous.Letter {
		return errFullStale
	}
	oldCfg, e := previous.Config()
	if e != nil {
		return ErrFullAccount
	}
	savedCfg, e := saved.Config()
	if e != nil || savedCfg.ClientID != oldCfg.ClientID || savedCfg.ClientSecret != oldCfg.ClientSecret ||
		saved.Token.AccessToken != previous.Token.AccessToken || saved.Token.RefreshToken != previous.Token.RefreshToken || !saved.Token.Expiry.Equal(previous.Token.Expiry) || saved.Token.TokenType != previous.Token.TokenType || saved.Email != previous.Email {
		return errFullStale
	}
	return next.persistContext(ctx, true)
}

// New enrollment chooses an unused letter under the same lock. If another
// participating writer enrolled the identity after sign-in began, retry rather
// than overwriting the newly saved session.
func saveFullEnrollment(ctx context.Context, initial []*FullAccount, a *FullAccount) error {
	return withFullWriteLock(ctx, func(d string) error {
		for _, old := range initial {
			if old.ID == a.ID {
				a.Letter = old.Letter
				return replaceFullBoundLocked(ctx, d, old, a)
			}
		}
		current, e := FullAccounts()
		if e != nil {
			return e
		}
		used := map[string]bool{}
		for _, old := range current {
			if old.ID == a.ID {
				return errFullStale
			}
			used[old.Letter] = true
		}
		mask, e := windows.GetLogicalDrives()
		if e != nil {
			return e
		}
		a.Letter = freeFullLetter(used, mask)
		if a.Letter == "" {
			return ErrFullAccount
		}
		return a.persistContext(ctx, false)
	})
}

// Google's omitted token_type follows oauth2.Token.Type's Bearer default;
// explicit unsupported types and invalid/unusable access tokens are rejected
// without a Drive identity request or credential write.
func validFullGoogleAccess(t *oauth2.Token) bool {
	return t != nil && t.Valid() && validWorkspaceBearer(t.AccessToken) && strings.EqualFold(t.Type(), "Bearer")
}

type fullAuthorize func(context.Context, oauth2.Config, func(string) error, func(*oauth2.Token) error) error
type fullWho func(context.Context, *oauth2.Token) (string, string, error)

// ReauthorizeFull is an explicit user action for an existing Google drive.
// The browser handshake uses the stored OAuth client and verified PKCE/state;
// a different Google identity never updates or enrolls any drive.
func ReauthorizeFull(ctx context.Context, existing *FullAccount, open func(string) error) (*FullAccount, error) {
	return reauthorizeFull(ctx, existing, open, AuthorizeNextAccountToken, fullIdentity)
}

func reauthorizeFull(ctx context.Context, existing *FullAccount, open func(string) error, authorize fullAuthorize, who fullWho) (*FullAccount, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if open == nil {
		return nil, ErrFullAccount
	}
	release, e := lockFullPointer(ctx, existing)
	if e != nil {
		return nil, e
	}
	if !fullGoogleTarget(existing) {
		release()
		return nil, ErrFullAccount
	}
	target := fullGoogleSnapshot(existing)
	release()
	cfg, e := target.Config()
	if e != nil {
		return nil, ErrFullAccount
	}
	var updated *FullAccount
	e = authorize(context.WithValue(ctx, oauth2.HTTPClient, workspaceAuthHTTP(nil)), cfg, open, func(t *oauth2.Token) error {
		if !validFullGoogleAccess(t) || !validWorkspaceBearer(t.RefreshToken) {
			return ErrFullAccount
		}
		scope, _ := t.Extra("scope").(string)
		if !hasScope(scope, DriveScope) {
			return ErrFullScopeLost
		}
		id, email, e := who(ctx, t)
		if e != nil {
			return e
		}
		if id != target.ID {
			return ErrFullIdentityMismatch
		}
		next := target
		next.Token = t
		next.Email = email
		if e = replaceFullBound(ctx, &target, &next); e != nil {
			return e
		}
		updated = &next
		return nil
	})
	if e != nil {
		return nil, e
	}
	if updated == nil {
		return nil, ErrFullAccount
	}
	return updated, nil
}

func fullRefreshError(e error) error {
	var re *oauth2.RetrieveError
	if errors.As(e, &re) && re.Response != nil {
		switch re.Response.StatusCode {
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden:
			if re.ErrorCode == "invalid_client" || re.ErrorCode == "unauthorized_client" || re.ErrorCode == "deleted_client" {
				return ErrFullOAuthClient
			}
			if re.ErrorCode == "invalid_grant" && re.Response.StatusCode != http.StatusForbidden {
				return ErrFullGrantInvalid
			}
		}
	}
	return ErrFullAccount // Includes quota, network, server outage and client configuration.
}

func (a *FullAccount) refreshGoogle(ctx context.Context, cl *http.Client, who fullWho) error {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	release, e := lockFullPointer(ctx, a)
	if e != nil {
		return e
	}
	defer release()
	if !fullGoogleTarget(a) {
		return ErrFullAccount
	}
	expected := fullGoogleSnapshot(a)
	if !validWorkspaceBearer(expected.Token.RefreshToken) {
		return ErrFullGrantInvalid
	}
	cfg, e := expected.Config()
	if e != nil {
		return ErrFullAccount
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, cl)
	from := *expected.Token
	for attempt := 0; attempt < 2; attempt++ {
		t, e := cfg.TokenSource(ctx, &from).Token()
		if e != nil {
			return fullRefreshError(e)
		}
		if t == nil {
			return ErrFullAccount
		}
		// An ordinary refresh response need not repeat the refresh token. Never
		// apply this fallback to a new interactive authorization response.
		candidate := *t
		if candidate.RefreshToken == "" {
			candidate.RefreshToken = from.RefreshToken
		}
		if !validFullGoogleAccess(&candidate) || !validWorkspaceBearer(candidate.RefreshToken) {
			return ErrFullAccount
		}
		if s, ok := candidate.Extra("scope").(string); ok && !hasScope(s, DriveScope) {
			return ErrFullScopeLost
		}
		id, email, e := who(ctx, &candidate)
		if errors.Is(e, ErrFullScopeLost) {
			return ErrFullScopeLost
		}
		if errors.Is(e, ErrReauthorize) {
			if attempt == 0 {
				from = candidate
				from.AccessToken = ""
				continue
			}
			return ErrFullTokenRejected
		}
		if e != nil || id != expected.ID {
			return ErrFullAccount
		}
		if expected.Token.Expiry.Equal(candidate.Expiry) && expected.Token.AccessToken == candidate.AccessToken && expected.Token.RefreshToken == candidate.RefreshToken && expected.Token.TokenType == candidate.TokenType && expected.Email == email {
			return nil
		}
		next := expected
		next.Token = &candidate
		next.Email = email
		if e = replaceFullBound(ctx, &expected, &next); e != nil {
			return e
		}
		*a = next
		return nil
	}
	return ErrFullAccount
}

func fullScopeDenied(res *http.Response) bool {
	// Only explicit insufficient OAuth scope, not quota, organization policy,
	// ordinary file permissions, rate limits or disabled Drive API.
	var reply struct {
		Error struct {
			Errors  []struct{ Reason string }
			Details []struct{ Reason string }
		}
	}
	if readWorkspaceAuthReply(res.Body, &reply) != nil {
		return false
	}
	for _, r := range reply.Error.Errors {
		if r.Reason == "insufficientPermissions" {
			return true
		}
	}
	for _, r := range reply.Error.Details {
		if r.Reason == "ACCESS_TOKEN_SCOPE_INSUFFICIENT" {
			return true
		}
	}
	return false
}
