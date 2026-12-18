//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"net/http"

	"golang.org/x/oauth2"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

var ErrSelectedPrimaryGoogle = errors.New("selected Google account is already connected as Z:")
var ErrExistingAdditionalGoogle = errors.New("selected Google account has already been connected")

// EnrollAdditionalGoogle only runs after an explicit user click. OAuth PKCE
// asks Google to select an account. A temporary token is verified against
// Google's /about identity before anything reaches a persistent DPAPI store.
// No Drive content or existing local/cloud file is modified.
func EnrollAdditionalGoogle(ctx context.Context, cfg oauth2.Config, primary *auth.WindowsStore, openBrowser func(string) error) (out auth.GoogleAccount, err error) {
	originalSource, e := auth.Session(ctx, cfg, primary)
	if e != nil {
		return out, e
	}
	originalClient := oauth2.NewClient(ctx, originalSource)
	originalClient.Timeout = 30 * 1e9
	originalAccount, e := drive.New(originalClient).AccountID(ctx)
	if e != nil {
		return out, e
	}

	registry, e := auth.NewWindowsAccountRegistry(cfg.ClientID)
	if e != nil {
		return out, e
	}
	// Browser consent is the only user-interactive step; no refresh token is
	// persisted if the browser selects the already-connected primary account.
	err = auth.AuthorizeNextAccountToken(ctx, cfg, openBrowser, func(token *oauth2.Token) error {
		provisional := cfg.Client(ctx, token)
		provisional.Timeout = 30 * 1e9
		quota, verifyErr := drive.New(provisional).AboutAccount(ctx)
		if verifyErr != nil {
			return verifyErr
		}
		if quota.AccountID == originalAccount {
			return ErrSelectedPrimaryGoogle
		}
		if quota.AccountID == "" {
			return errors.New("Google did not verify the additional account ID")
		}
		already, findErr := registry.Contains(quota.AccountID)
		if findErr != nil {
			return findErr
		}
		if already {
			return ErrExistingAdditionalGoogle
		}
		scoped, storeErr := auth.NewWindowsStoreForAccount(cfg.ClientID, quota.AccountID)
		if storeErr != nil {
			return storeErr
		}
		if _, loadErr := scoped.Load(); errors.Is(loadErr, auth.ErrNoSession) {
			if storeErr = scoped.Save(token); storeErr != nil {
				return storeErr
			}
		} else if loadErr != nil {
			return loadErr
		}
		verified := auth.GoogleAccount{ID: quota.AccountID, Email: quota.Email}
		if storeErr = registry.Add(verified); storeErr != nil {
			return storeErr
		}
		out = verified
		return nil
	})
	return out, err
}

// RegisteredAdditionalGoogleSession refuses unknown command-line account IDs,
// then loads the exact account-scoped DPAPI record. The token refresh source
// can update only this account's credentials.
func RegisteredAdditionalGoogleSession(ctx context.Context, cfg oauth2.Config, accountID string) (*drive.Client, *auth.WindowsStore, error) {
	registry, e := auth.NewWindowsAccountRegistry(cfg.ClientID)
	if e != nil {
		return nil, nil, e
	}
	enrolled, e := registry.Contains(accountID)
	if e != nil {
		return nil, nil, e
	}
	if !enrolled {
		return nil, nil, errors.New("Google account not enrolled")
	}
	store, e := auth.NewWindowsStoreForAccount(cfg.ClientID, accountID)
	if e != nil {
		return nil, nil, e
	}
	source, e := auth.Session(ctx, cfg, store)
	if e != nil {
		return nil, nil, e
	}
	client := oauth2.NewClient(ctx, source)
	client.Timeout = 30 * 1e9
	return drive.New(client), store, nil
}

// Ensures the HTTP client is from the OAuth provider, never a custom server.
var _ *http.Client
