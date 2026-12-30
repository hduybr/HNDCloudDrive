//go:build windows

// The workspace is a separate Google Drive-file product mode. It never
// discovers, migrates or falls back to the Preview Viewer or pilot grants.
package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/sys/windows"
)

const (
	workspaceConfigName  = "desktop-client.dpapi"
	workspaceSessionName = "drive-file-session.dpapi"
	workspaceTokenURL    = "https://oauth2.googleapis.com/token"
	workspaceWhoURL      = "https://www.googleapis.com/drive/v3/about?fields=user%28permissionId%29"
)

var (
	ErrWorkspaceClientRequired = errors.New("workspace Google Desktop client is not configured")
	ErrWorkspaceAccount        = errors.New("workspace Google account does not match")
	ErrWorkspaceAuthChanged    = errors.New("workspace Google session changed; reconnect safely")
	errWorkspaceCredential     = errors.New("cannot access protected workspace credentials")
)

type workspaceAuthRecord struct {
	Version  int       "json:\"version\""
	ClientID string    "json:\"client_id\""
	Scope    string    "json:\"scope\""
	Account  string    "json:\"permission_id\""
	Access   string    "json:\"access_token\""
	Refresh  string    "json:\"refresh_token\""
	Expiry   time.Time "json:\"expiry\""
}

func (s workspaceAuthRecord) token() *oauth2.Token {
	return &oauth2.Token{AccessToken: s.Access, TokenType: "Bearer", Expiry: s.Expiry}
}

// ImportWorkspaceDesktopConfig provisions the explicit release-owned Google
// Desktop OAuth client. Nothing is automatically loaded from Viewer files, or
// the private pilot. Once provisioned, the workspace client is immutable.
func ImportWorkspaceDesktopConfig(path string) error {
	if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 {
		return ErrWorkspaceClientRequired
	}
	b, err := readWorkspaceRegular(path, 64<<10)
	if err != nil {
		return ErrWorkspaceClientRequired
	}
	defer clear(b)
	return ProvisionWorkspaceDesktopConfig(b)
}

// ProvisionWorkspaceDesktopConfig accepts the bundled, release-owned Desktop client.
// No product OAuth client is bundled unless distribution has explicitly set one.
func ProvisionWorkspaceDesktopConfig(data []byte) error {
	requested, err := parseWorkspaceDesktop(data)
	if err != nil {
		return err
	}
	if workspacePublicOAuthBuild {
		compiled, raw, e := compiledWorkspaceOAuth()
		defer clear(raw)
		if e != nil {
			return e
		}
		if compiled.ClientID == "" {
			return ErrWorkspaceClientRequired
		}
		if !sameWorkspaceDesktopClient(compiled, requested) {
			return ErrWorkspaceOAuthClientMismatch
		}
	}
	dir, hold, err := workspaceCredentialRoot(true)
	if err != nil {
		return err
	}
	defer hold()
	return writeWorkspaceSecret(filepath.Join(dir, workspaceConfigName), data, false)
}

func parseWorkspaceDesktop(data []byte) (oauth2.Config, error) {
	cfg, err := parseDesktopConfig(data)
	if err != nil || !validWorkspaceBearer(cfg.ClientID) || !validWorkspaceBearer(cfg.ClientSecret) {
		return oauth2.Config{}, ErrWorkspaceClientRequired
	}
	cfg.Scopes = []string{DriveFileScope}
	return cfg, nil
}

func workspaceConfigFile(dir string) string {
	return filepath.Join(dir, workspaceConfigName)
}

func readSavedWorkspaceConfig(dir string) (oauth2.Config, error) {
	raw, err := readWorkspaceSecret(workspaceConfigFile(dir))
	if errors.Is(err, ErrNoSession) {
		return oauth2.Config{}, ErrWorkspaceClientRequired
	}
	if err != nil {
		return oauth2.Config{}, err
	}
	defer clear(raw)
	cfg, err := parseWorkspaceDesktop(raw)
	if err != nil {
		return oauth2.Config{}, errWorkspaceCredential
	}
	return cfg, nil
}

func readWorkspaceConfig(dir string) (oauth2.Config, error) {
	if !workspacePublicOAuthBuild {
		return readSavedWorkspaceConfig(dir)
	}
	compiled, raw, err := compiledWorkspaceOAuth()
	defer clear(raw)
	if err != nil {
		return oauth2.Config{}, err
	}
	if compiled.ClientID == "" {
		return oauth2.Config{}, ErrWorkspaceClientRequired
	}
	saved, err := readSavedWorkspaceConfig(dir)
	if err != nil {
		return oauth2.Config{}, err
	}
	if !sameWorkspaceDesktopClient(saved, compiled) {
		return oauth2.Config{}, ErrWorkspaceOAuthClientMismatch
	}
	return saved, nil
}

// WorkspaceGooglePermissionID returns only the locally recorded identity.
// It cannot authorize remote operations; the account must still be verified
// online, then matched to the exact authenticated workspace enrollment.
func WorkspaceGooglePermissionID() (string, error) {
	dir, done, err := workspaceCredentialRoot(false)
	if err != nil {
		return "", err
	}
	defer done()
	cfg, err := readWorkspaceConfig(dir)
	if err != nil {
		return "", err
	}
	s, err := readWorkspaceRecord(dir, cfg.ClientID)
	if err != nil {
		return "", err
	}
	return s.Account, nil
}

// AuthorizeWorkspaceGoogle opens browser consent only when explicitly
// invoked. After PKCE and exact DriveFileScope, it verifies provider identity
// before persisting. A subsequent sign-in needs the already-bound account.
func AuthorizeWorkspaceGoogle(ctx context.Context, openBrowser func(string) error, expectedPermissionID string) (string, error) {
	return authorizeWorkspaceGoogle(ctx, openBrowser, expectedPermissionID, nil)
}
func authorizeWorkspaceGoogle(ctx context.Context, openBrowser func(string) error, expected string, rt http.RoundTripper) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if openBrowser == nil {
		return "", errors.New("missing system browser callback")
	}
	if expected != "" && !validAccountID(expected) {
		return "", ErrWorkspaceAccount
	}
	if e := ensureWorkspaceClientBeforeSignIn(); e != nil {
		return "", e
	}
	dir, hold, err := workspaceCredentialRoot(false)
	if err != nil {
		return "", err
	}
	defer hold()
	cfg, err := readWorkspaceConfig(dir)
	if err != nil {
		return "", err
	}
	old, err := readWorkspaceRecord(dir, cfg.ClientID)
	absent := errors.Is(err, ErrNoSession)
	if !absent && err != nil {
		return "", err
	}
	if !absent && old.Account != expected {
		return "", ErrWorkspaceAccount
	}
	cl := workspaceAuthHTTP(rt)
	var who string
	err = AuthorizeNextAccountToken(context.WithValue(ctx, oauth2.HTTPClient, cl), cfg, openBrowser, func(t *oauth2.Token) error {
		if t == nil || !strings.EqualFold(t.TokenType, "Bearer") || !validWorkspaceBearer(t.AccessToken) ||
			!validWorkspaceBearer(t.RefreshToken) || t.Expiry.IsZero() || !t.Valid() {
			return ErrReauthorize
		}
		acct, e := verifyWorkspaceGoogleAccount(ctx, cl, t.AccessToken)
		if e != nil {
			return e
		}
		if expected != "" && expected != acct {
			return ErrWorkspaceAccount
		}
		next := workspaceAuthRecord{Version: 1, ClientID: cfg.ClientID, Scope: DriveFileScope, Account: acct, Access: t.AccessToken, Refresh: t.RefreshToken, Expiry: t.Expiry}
		if e = replaceWorkspaceRecord(dir, cfg.ClientID, old, absent, next); e != nil {
			return e
		}
		who = acct
		return nil
	})
	return who, err
}

// OpenWorkspaceGoogleSession binds the token source to one workspace account.
// ctx owns the source lifetime. Refresh is noninteractive and account- and
// scope-checked before any new access is persisted/returned. Returned values
// carry access only, never the refresh token or raw provider fields.
func OpenWorkspaceGoogleSession(ctx context.Context, expectedPermissionID string) (oauth2.TokenSource, error) {
	return openWorkspaceGoogleSession(ctx, expectedPermissionID, nil)
}
func openWorkspaceGoogleSession(ctx context.Context, expected string, rt http.RoundTripper) (oauth2.TokenSource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !validAccountID(expected) {
		return nil, ErrWorkspaceAccount
	}
	s := &workspaceGoogleSource{ctx: ctx, expected: expected, client: workspaceAuthHTTP(rt)}
	if _, err := s.lease(true); err != nil {
		return nil, err
	}
	return s, nil
}

type workspaceGoogleSource struct {
	ctx      context.Context
	mu       sync.Mutex
	expected string
	client   *http.Client
}

func (s *workspaceGoogleSource) Token() (*oauth2.Token, error) { return s.lease(false) }
func (s *workspaceGoogleSource) lease(checkIdentity bool) (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	dir, hold, err := workspaceCredentialRoot(false)
	if err != nil {
		return nil, err
	}
	defer hold()
	cfg, err := readWorkspaceConfig(dir)
	if err != nil {
		return nil, err
	}
	old, err := readWorkspaceRecord(dir, cfg.ClientID)
	if err != nil {
		return nil, err
	}
	if old.Account != s.expected {
		return nil, ErrWorkspaceAccount
	}
	next := old
	refresh := !old.token().Valid()
	if refresh {
		next, err = refreshWorkspaceGoogle(s.ctx, s.client, cfg, old)
		if err != nil {
			return nil, err
		}
	}
	if checkIdentity || refresh {
		who, e := verifyWorkspaceGoogleAccount(s.ctx, s.client, next.Access)
		if e != nil {
			return nil, e
		}
		if who != s.expected {
			return nil, ErrWorkspaceAccount
		}
	}
	if refresh {
		if err := replaceWorkspaceRecord(dir, cfg.ClientID, old, false, next); err != nil {
			return nil, err
		}
	}
	return next.token(), nil
}

func workspaceAuthHTTP(rt http.RoundTripper) *http.Client {
	return &http.Client{Timeout: 20 * time.Second, Transport: rt,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func verifyWorkspaceGoogleAccount(ctx context.Context, cl *http.Client, access string) (string, error) {
	if !validWorkspaceBearer(access) {
		return "", ErrReauthorize
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, workspaceWhoURL, nil)
	if err != nil {
		return "", ErrWorkspaceAccount
	}
	req.Header.Set("Authorization", "Bearer "+access)
	res, err := performWorkspaceAuth(ctx, cl, req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		return "", ErrReauthorize
	}
	if res.StatusCode != http.StatusOK {
		return "", ErrWorkspaceOAuthUnavailable
	}
	var account struct {
		User struct {
			PermissionID string "json:\"permissionId\""
		} "json:\"user\""
	}
	if readWorkspaceAuthReply(res.Body, &account) != nil || !validAccountID(account.User.PermissionID) {
		return "", ErrWorkspaceAccount
	}
	return account.User.PermissionID, nil
}

func refreshWorkspaceGoogle(ctx context.Context, cl *http.Client, cfg oauth2.Config, old workspaceAuthRecord) (workspaceAuthRecord, error) {
	if exactDriveScope(cfg.Scopes) != DriveFileScope || old.Scope != DriveFileScope {
		return workspaceAuthRecord{}, ErrDriveFileScope
	}
	// Google derives the granted scope from the saved refresh token. Require
	// the response to attest the exact scope before even reading account info.
	form := url.Values{"grant_type": {"refresh_token"}, "client_id": {cfg.ClientID}, "client_secret": {cfg.ClientSecret}, "refresh_token": {old.Refresh}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, workspaceTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return workspaceAuthRecord{}, ErrReauthorize
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := performWorkspaceAuth(ctx, cl, req)
	if err != nil {
		return workspaceAuthRecord{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var failure struct{ Error string }
		if (res.StatusCode == http.StatusBadRequest || res.StatusCode == http.StatusUnauthorized) &&
			readWorkspaceAuthReply(res.Body, &failure) == nil {
			switch failure.Error {
			case "invalid_grant", "invalid_token":
				return workspaceAuthRecord{}, ErrReauthorize
			case "invalid_client", "unauthorized_client":
				return workspaceAuthRecord{}, ErrWorkspaceOAuthBuildConfig
			}
		}
		return workspaceAuthRecord{}, ErrWorkspaceOAuthUnavailable
	}
	var reply struct {
		Scope   string "json:\"scope\""
		Access  string "json:\"access_token\""
		Refresh string "json:\"refresh_token\""
		Type    string "json:\"token_type\""
		Expires int    "json:\"expires_in\""
		Error   string "json:\"error\""
	}
	if readWorkspaceAuthReply(res.Body, &reply) != nil || reply.Error != "" || !strings.EqualFold(reply.Type, "Bearer") ||
		!validWorkspaceBearer(reply.Access) || reply.Expires < 30 || reply.Expires > 24*3600 {
		return workspaceAuthRecord{}, ErrWorkspaceOAuthUnavailable
	}
	if reply.Scope != DriveFileScope {
		return workspaceAuthRecord{}, ErrDriveFileScope
	}
	if reply.Refresh != "" {
		if !validWorkspaceBearer(reply.Refresh) {
			return workspaceAuthRecord{}, ErrReauthorize
		}
		old.Refresh = reply.Refresh
	}
	old.Access = reply.Access
	old.Expiry = time.Now().UTC().Add(time.Duration(reply.Expires) * time.Second)
	return old, nil
}

func performWorkspaceAuth(ctx context.Context, cl *http.Client, req *http.Request) (*http.Response, error) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-store")
	res, err := cl.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrWorkspaceOAuthUnavailable
	}
	return res, nil
}

func readWorkspaceAuthReply(r io.Reader, result any) error {
	const limit = 32 << 10
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	defer clear(b)
	if err != nil || len(b) > limit {
		return ErrReauthorize
	}
	if err = json.Unmarshal(b, result); err != nil {
		return ErrReauthorize
	}
	return nil
}

func validateWorkspaceRecord(s workspaceAuthRecord, clientID string) bool {
	return s.Version == 1 && s.ClientID == clientID && s.Scope == DriveFileScope && validAccountID(s.Account) &&
		validWorkspaceBearer(s.Access) && validWorkspaceBearer(s.Refresh) && !s.Expiry.IsZero()
}
func readWorkspaceRecord(dir, clientID string) (workspaceAuthRecord, error) {
	b, err := readWorkspaceSecret(filepath.Join(dir, workspaceSessionName))
	if err != nil {
		return workspaceAuthRecord{}, err
	}
	defer clear(b)
	var state workspaceAuthRecord
	if json.Unmarshal(b, &state) != nil || !validateWorkspaceRecord(state, clientID) {
		return workspaceAuthRecord{}, errWorkspaceCredential
	}
	return state, nil
}

func replaceWorkspaceRecord(dir, clientID string, old workspaceAuthRecord, absent bool, next workspaceAuthRecord) error {
	if !validateWorkspaceRecord(next, clientID) || (!absent && old.Account != next.Account) {
		return ErrWorkspaceAccount
	}
	lock, err := openWorkspacePrivate(filepath.Join(dir, "session.lock"), windows.OPEN_ALWAYS, 0)
	if err != nil {
		return ErrWorkspaceAuthChanged
	}
	defer lock.Close()
	cur, err := readWorkspaceRecord(dir, clientID)
	if absent {
		if !errors.Is(err, ErrNoSession) {
			return ErrWorkspaceAuthChanged
		}
	} else if err != nil || !sameWorkspaceRecord(cur, old) {
		return ErrWorkspaceAuthChanged
	}
	data, encodeErr := json.Marshal(next)
	if encodeErr != nil {
		return errWorkspaceCredential
	}
	defer clear(data)
	return writeWorkspaceSecret(filepath.Join(dir, workspaceSessionName), data, !absent)
}
func sameWorkspaceRecord(a, b workspaceAuthRecord) bool {
	return a.Version == b.Version && a.Scope == b.Scope && a.ClientID == b.ClientID && a.Account == b.Account &&
		a.Access == b.Access && a.Refresh == b.Refresh && a.Expiry.Equal(b.Expiry)
}

// Pin the fixed, current-user directory while it is used and deny reparse
// points. The project never writes into the independently installed Viewer.
func workspaceCredentialRoot(create bool) (string, func(), error) {
	base, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(base) || len(filepath.VolumeName(base)) != 2 {
		return "", nil, errWorkspaceCredential
	}
	dir := filepath.Join(base, "HNDCloudDrive-Workspace")
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", nil, errWorkspaceCredential
		}
	}
	ptr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", nil, errWorkspaceCredential
	}
	h, err := windows.CreateFile(ptr, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
		return "", nil, ErrWorkspaceClientRequired
	}
	if err != nil {
		return "", nil, errWorkspaceCredential
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		windows.CloseHandle(h)
		return "", nil, errWorkspaceCredential
	}
	return dir, func() { windows.CloseHandle(h) }, nil
}

func openWorkspacePrivate(path string, how, share uint32) (*os.File, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, errWorkspaceCredential
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ, share, nil, how, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil, ErrNoSession
	}
	if err != nil {
		return nil, errWorkspaceCredential
	}
	var info windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &info); err != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		windows.CloseHandle(h)
		return nil, errWorkspaceCredential
	}
	return os.NewFile(uintptr(h), path), nil
}

func readWorkspaceRegular(path string, limit int64) ([]byte, error) {
	f, err := openWorkspacePrivate(path, windows.OPEN_EXISTING, windows.FILE_SHARE_READ)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) == 0 || int64(len(b)) > limit {
		clear(b)
		return nil, errWorkspaceCredential
	}
	return b, nil
}
func readWorkspaceSecret(path string) ([]byte, error) {
	b, err := readWorkspaceRegular(path, 1<<20)
	if err != nil {
		return nil, err
	}
	raw, err := protect(b, false)
	if err != nil {
		return nil, errWorkspaceCredential
	}
	return raw, nil
}

func writeWorkspaceSecret(path string, raw []byte, replace bool) error {
	return writeWorkspaceSecretContext(context.Background(), path, raw, replace)
}
func writeWorkspaceSecretContext(ctx context.Context, path string, raw []byte, replace bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b, err := protect(raw, true)
	if err != nil {
		return errWorkspaceCredential
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".workspace-auth-")
	if err != nil {
		return errWorkspaceCredential
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, bytes.NewReader(b))
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return errWorkspaceCredential
	}
	from, e1 := windows.UTF16PtrFromString(f.Name())
	dest, e2 := windows.UTF16PtrFromString(path)
	if e1 != nil || e2 != nil {
		return errWorkspaceCredential
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if replace {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	// The rename is the commit point. Do not commit an already canceled operation.
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = windows.MoveFileEx(from, dest, flags); err != nil {
		return errWorkspaceCredential
	}
	return nil
}

func validWorkspaceBearer(v string) bool {
	if len(v) == 0 || len(v) > 8192 {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return false
		}
	}
	return true
}
