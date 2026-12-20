//go:build windows

package auth

import (
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"

	"golang.org/x/oauth2"
)

// Set only in an explicitly tagged, reviewed distribution build using -X.
// This is the base64 JSON for the public native application client, not a
// user credential or token. A normal/QA build ignores this linker setting.
var workspaceOAuthClientBase64 string

var (
	ErrWorkspaceOAuthBuildConfig    = errors.New("workspace release OAuth client configuration is invalid")
	ErrWorkspaceOAuthClientMismatch = errors.New("protected workspace uses a different Google Desktop client")
	ErrWorkspaceOAuthUnavailable    = errors.New("Google workspace sign-in is temporarily unavailable")
)

// WorkspaceOAuthReady checks locally whether workspace sign-in is configured.
// It never creates a credential directory, provisions a client, opens a
// browser, loads tokens or contacts Google. It is not provider verification.
func WorkspaceOAuthReady() (bool, error) {
	compiled, raw, err := compiledWorkspaceOAuth()
	defer clear(raw)
	if err != nil {
		return false, err
	}
	if workspacePublicOAuthBuild && compiled.ClientID == "" {
		return false, nil
	}
	dir, closeRoot, err := workspaceCredentialRoot(false)
	if errors.Is(err, ErrWorkspaceClientRequired) {
		return compiled.ClientID != "", nil
	}
	if err != nil {
		return false, err
	}
	defer closeRoot()
	saved, err := readSavedWorkspaceConfig(dir)
	if errors.Is(err, ErrWorkspaceClientRequired) {
		return compiled.ClientID != "", nil
	}
	if err != nil {
		return false, err
	}
	if compiled.ClientID != "" && !sameWorkspaceDesktopClient(compiled, saved) {
		return false, ErrWorkspaceOAuthClientMismatch
	}
	return !workspacePublicOAuthBuild || compiled.ClientID != "", nil
}

// WorkspaceOAuthNeedsReauth is true only for a missing or explicitly
// expired/revoked session. A UI still needs an explicit sign-in action and
// the existing workspace identity; this does not authorize a new account.
func WorkspaceOAuthNeedsReauth(err error) bool {
	return errors.Is(err, ErrNoSession) || errors.Is(err, ErrReauthorize)
}

func compiledWorkspaceOAuth() (oauth2.Config, []byte, error) {
	if !workspacePublicOAuthBuild || workspaceOAuthClientBase64 == "" {
		return oauth2.Config{}, nil, nil
	}
	if len(workspaceOAuthClientBase64) > base64.StdEncoding.EncodedLen(64<<10) {
		return oauth2.Config{}, nil, ErrWorkspaceOAuthBuildConfig
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(workspaceOAuthClientBase64)
	if err != nil || len(raw) > 64<<10 {
		clear(raw)
		return oauth2.Config{}, nil, ErrWorkspaceOAuthBuildConfig
	}
	// Google Desktop exports one installed-client object; web/service
	// credentials or a bundle of different clients do not qualify.
	var doc map[string]json.RawMessage
	cfg, parseErr := parseWorkspaceDesktop(raw)
	if err = json.Unmarshal(raw, &doc); err != nil || len(doc) != 1 || len(doc["installed"]) == 0 || parseErr != nil {
		clear(raw)
		return oauth2.Config{}, nil, ErrWorkspaceOAuthBuildConfig
	}
	return cfg, raw, nil
}

func sameWorkspaceDesktopClient(a, b oauth2.Config) bool {
	return a.ClientID == b.ClientID && subtle.ConstantTimeCompare([]byte(a.ClientSecret), []byte(b.ClientSecret)) == 1
}

func ensureWorkspaceClientBeforeSignIn() error {
	if !workspacePublicOAuthBuild {
		return nil // a QA client is explicitly provisioned out of band
	}
	compiled, raw, err := compiledWorkspaceOAuth()
	if err != nil {
		return err
	}
	defer clear(raw)
	if compiled.ClientID == "" {
		return ErrWorkspaceClientRequired
	}
	dir, hold, err := workspaceCredentialRoot(true)
	if err != nil {
		return err
	}
	defer hold()
	saved, err := readSavedWorkspaceConfig(dir)
	if err == nil {
		if !sameWorkspaceDesktopClient(saved, compiled) {
			return ErrWorkspaceOAuthClientMismatch
		}
		return nil
	}
	if !errors.Is(err, ErrWorkspaceClientRequired) {
		return err
	}
	if writeErr := writeWorkspaceSecret(workspaceConfigFile(dir), raw, false); writeErr != nil {
		// Another process may have provisioned the same immutable client.
		saved, err = readSavedWorkspaceConfig(dir)
		if err == nil && sameWorkspaceDesktopClient(saved, compiled) {
			return nil
		}
		if err == nil {
			return ErrWorkspaceOAuthClientMismatch
		}
		return writeErr
	}
	return nil
}

// WorkspaceAllowsLocalClient distinguishes user-supplied Desktop JSON from fixed-client distributions.
func WorkspaceAllowsLocalClient() bool { return !workspacePublicOAuthBuild }
