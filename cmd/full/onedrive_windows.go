//go:build windows && amd64

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/nacl/secretbox"
	"golang.org/x/oauth2"
	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
)

const msScopes = "Files.ReadWrite User.Read offline_access"

func isolatedEnv() []string {
	env := []string{"PATH=" + filepath.Join(os.Getenv("SystemRoot"), "System32")}
	for _, k := range []string{"SYSTEMROOT", "WINDIR", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "SystemDrive", "USERNAME", "USERDOMAIN"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func runMS(ctx context.Context, engine string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, engine, args...)
	cmd.Dir = filepath.Dir(engine)
	cmd.Env = env
	cmd.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	if cmd.Run() != nil {
		clear(out.Bytes())
		return nil, errMount
	}
	return out.Bytes(), nil
}
func msToken(raw []byte) (*oauth2.Token, error) {
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if bytes.HasPrefix(line, []byte("token = ")) {
			line = bytes.TrimSpace(line[8:])
		}
		var t oauth2.Token
		if json.Unmarshal(line, &t) == nil && t.RefreshToken != "" && t.Valid() && strings.EqualFold(t.TokenType, "Bearer") {
			return &t, nil
		}
	}
	return nil, errMount
}

type oneDriveInfo struct {
	ID, DriveType string
	Quota         struct{ Used, Total int64 }
}

var errMSLimited = errors.New("Microsoft Graph throttled")

func msDelay(header string, attempt int) time.Duration {
	if n, e := strconv.ParseUint(strings.TrimSpace(header), 10, 32); e == nil {
		if n == 0 {
			return time.Second
		}
		return time.Duration(n) * time.Second
	}
	if at, e := http.ParseTime(header); e == nil && time.Until(at) > time.Second {
		return time.Until(at)
	}
	return (5 * time.Second) << min(attempt, 5)
}
func graphRead(ctx context.Context, t *oauth2.Token, path string, out any) error {
	for attempt := 0; ; attempt++ {
		var delay time.Duration
		e := graphOnce(ctx, t, path, out, attempt, &delay)
		if e != errMSLimited || attempt >= 6 {
			return e
		}
		if end, ok := ctx.Deadline(); !ok || time.Until(end) <= delay {
			return e
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
func graphOnce(ctx context.Context, t *oauth2.Token, path string, out any, attempt int, delay *time.Duration) error {
	key, _ := ctx.Value(msDriveContext{}).(string)
	if left := msRemaining(key); left > 0 {
		*delay = left
		return errMSLimited
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, "https://graph.microsoft.com/v1.0/me"+path, nil)
	if e != nil {
		return errMount
	}
	t.SetAuthHeader(req)
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return errMount }}
	res, e := client.Do(req)
	if e != nil {
		return errMount
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable {
		*delay = msDelay(res.Header.Get("Retry-After"), attempt)
		pauseMS(key, *delay)
		return errMSLimited
	}
	if res.StatusCode == 401 {
		return auth.ErrReauthorize
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return errMount
	}
	return nil
}
func msInfo(ctx context.Context, t *oauth2.Token) (oneDriveInfo, error) {
	var d oneDriveInfo
	e := graphRead(ctx, t, "/drive?$select=id,driveType,quota", &d)
	if e == nil && (d.ID == "" || (d.DriveType != "personal" && d.DriveType != "business")) {
		e = errMount
	}
	return d, e
}

var errOneMounted = errors.New("OneDrive is already mounted")

const msChooser = "https://login.microsoftonline.com/common/oauth2/v2.0/authorize?prompt=select_account"

func (c *controller) activeOneDrive(id string) *auth.FullAccount {
	if id == "" {
		return nil
	}
	for _, m := range c.mounts {
		if m != nil && m.account.IsOneDrive() && m.account.MSDrive == id && m.alive() {
			return m.account
		}
	}
	return nil
}
func (c *controller) authorizeOneDrive(ctx context.Context) (*auth.FullAccount, error) {
	engine, e := enginePath()
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	raw, e := runMS(ctx, engine, isolatedEnv(), "authorize", "onedrive", "--config", "NUL", "--onedrive-access-scopes", msScopes, "--onedrive-auth-url", msChooser)
	if e != nil {
		return nil, e
	}
	defer clear(raw)
	t, e := msToken(raw)
	if e != nil {
		return nil, e
	}
	c.pendingMS = &pendingMSLogin{token: t, until: time.Now().Add(time.Hour)}
	return c.resumeMS(ctx)
}

var errMSWaiting = errors.New("waiting for OneDrive")

type pendingMSLogin struct {
	token      *oauth2.Token
	email      string
	due, until time.Time
	attempts   int
}

// The controller serializes login, retries and account storage. No token is
// persisted before Graph verifies the drive. Never sleep on the UI worker.
func (c *controller) resumeMS(ctx context.Context) (*auth.FullAccount, error) {
	p := c.pendingMS
	if p == nil {
		return nil, errMount
	}
	if !p.token.Valid() || !time.Now().Before(p.until) {
		c.pendingMS = nil
		return nil, auth.ErrReauthorize
	}
	if time.Now().Before(p.due) {
		return nil, errMSWaiting
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var delay time.Duration
	var e error
	if p.email == "" {
		var profile struct{ Mail, UserPrincipalName string }
		e = graphOnce(ctx, p.token, "?$select=mail,userPrincipalName", &profile, p.attempts, &delay)
		if e == nil {
			p.email = profile.Mail
			if p.email == "" {
				p.email = profile.UserPrincipalName
			}
			if !strings.Contains(p.email, "@") {
				c.pendingMS = nil
				return nil, errMount
			}
			p.attempts = 0
		}
	}
	var d oneDriveInfo
	if e == nil {
		e = graphOnce(ctx, p.token, "/drive?$select=id,driveType", &d, p.attempts, &delay)
	}
	if e == errMSLimited {
		p.due = time.Now().Add(max(delay, 5*time.Second))
		p.attempts++
		if p.due.Before(p.until) && (p.token.Expiry.IsZero() || p.due.Before(p.token.Expiry)) {
			return nil, errMSWaiting
		}
	}
	c.pendingMS = nil
	if e != nil {
		return nil, e
	}
	if d.ID == "" || (d.DriveType != "personal" && d.DriveType != "business") {
		return nil, errMount
	}
	if old := c.activeOneDrive(d.ID); old != nil {
		return old, errOneMounted
	}
	return auth.SaveOneDrive(d.ID, d.DriveType, p.email, p.token, nil)
}

// Give rclone an encrypted, short-lived configuration to persist its own
// rotated token. Only the pinned engine handles its OAuth client credentials.
func msSealed(a *auth.FullAccount, password string) ([]byte, error) {
	token, e := json.Marshal(a.Token)
	if e != nil {
		return nil, e
	}
	defer clear(token)
	if strings.ContainsAny(a.MSDrive+a.MSKind, "\r\n\x00") {
		return nil, errMount
	}
	content := []byte("[hnd]\ntype = onedrive\ndrive_id = " + a.MSDrive + "\ndrive_type = " + a.MSKind + "\naccess_scopes = " + msScopes + "\ntoken = ")
	if a.IsDropbox() {
		content = []byte("[hnd]\ntype = dropbox\ntoken = ")
	}
	content = append(content, token...)
	content = append(content, '\n')
	defer clear(content)
	var nonce [24]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return nil, e
	}
	key := sha256.Sum256([]byte("[" + password + "][rclone-config]"))
	sealed := secretbox.Seal(nonce[:], content, &nonce, &key)
	clear(key[:])
	return []byte("RCLONE_ENCRYPT_V0:\n" + base64.StdEncoding.EncodeToString(sealed) + "\n"), nil
}
func renewMS(ctx context.Context, a *auth.FullAccount) (*oauth2.Token, error) {
	engine, e := enginePath()
	if e != nil {
		return nil, e
	}
	dir, e := os.MkdirTemp("", "hnd-ms-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(dir)
	password := rand.Text() + rand.Text()
	expired := *a.Token
	expired.Expiry = time.Now().Add(-time.Hour)
	snapshot := *a
	snapshot.Token = &expired
	data, e := msSealed(&snapshot, password)
	if e != nil {
		return nil, e
	}
	file := filepath.Join(dir, "session.conf")
	if os.WriteFile(file, data, 0600) != nil {
		return nil, errMount
	}
	env := append(isolatedEnv(), "RCLONE_CONFIG_PASS="+password)
	if _, e = runMS(ctx, engine, env, "about", "hnd:", "--json", "--config", file, "--ask-password=false", "--retries", "1"); e != nil {
		return nil, errMount
	}
	raw, e := runMS(ctx, engine, env, "config", "show", "hnd", "--config", file, "--ask-password=false")
	if e != nil {
		return nil, e
	}
	defer clear(raw)
	return msToken(raw)
}
func checkOne(ctx context.Context, a *auth.FullAccount) (oneDriveInfo, error) {
	if msRemaining(a.Key()) > 0 {
		return oneDriveInfo{}, errMSLimited
	}
	ctx, cancel := context.WithTimeout(driveContext(ctx, a.Key()), 35*time.Second)
	defer cancel()
	var d oneDriveInfo
	e := auth.ErrReauthorize
	if a.Token.Valid() {
		d, e = msInfo(ctx, a.Token)
	}
	if e == auth.ErrReauthorize {
		t, err := renewMS(ctx, a)
		if err != nil {
			return d, err
		}
		d, e = msInfo(ctx, t)
		if e == nil && d.ID == a.MSDrive && d.DriveType == a.MSKind {
			if _, e = auth.SaveOneDrive(d.ID, d.DriveType, a.Email, t, a); e == nil {
				a.Token = t
			}
		}
	}
	if e != nil {
		return d, e
	}
	if d.ID != a.MSDrive || d.DriveType != a.MSKind {
		return d, auth.ErrReauthorize
	}
	return d, nil
}
func refreshAccount(ctx context.Context, a *auth.FullAccount) error {
	if a.IsDropbox() {
		return refreshDropbox(ctx, a)
	}
	if !a.IsOneDrive() {
		return a.Refresh(ctx)
	}
	_, e := checkOne(ctx, a)
	return e
}
func oneQuota(ctx context.Context, a *auth.FullAccount) wincloud.FullQuota {
	d, e := checkOne(ctx, a)
	if e != nil || d.Quota.Total <= 0 {
		return wincloud.FullQuota{}
	}
	return wincloud.FullQuota{Known: true, Used: d.Quota.Used, Limit: d.Quota.Total}
}
func oneLink(ctx context.Context, a *auth.FullAccount, path string) (string, error) {
	if len(path) < 4 || path[:1] != a.Letter {
		return "", errMount
	}
	parts := strings.Split(path[3:], "\\")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	var item struct {
		WebURL              string
		ParentReference     struct{ DriveID string }
		Deleted, RemoteItem any
	}
	if graphRead(driveContext(ctx, a.Key()), a.Token, "/drive/root:/"+strings.Join(parts, "/")+"?$select=webUrl,parentReference,deleted,remoteItem", &item) != nil || item.Deleted != nil || item.RemoteItem != nil || item.ParentReference.DriveID != a.MSDrive || !validOneLink(item.WebURL) {
		return "", errMount
	}
	return item.WebURL, nil
}
func validOneLink(link string) bool {
	u, e := url.Parse(link)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || strings.ContainsAny(link, "\r\n\x00") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "onedrive.live.com" || strings.HasSuffix(host, ".sharepoint.com") || host == "1drv.ms"
}

// Only the fresh grant from this action can avoid a second GET /me/drive.
// Never reuse it for reconnects, a different letter or a changed credential.
func sameEnrollment(a, b *auth.FullAccount) bool {
	return a.IsOneDrive() && b.IsOneDrive() && a.MSDrive == b.MSDrive && a.MSKind == b.MSKind && a.Letter == b.Letter && a.ID == b.ID && a.Email == b.Email && a.Token.Valid() && b.Token.Valid() && a.Token.AccessToken == b.Token.AccessToken && a.Token.RefreshToken == b.Token.RefreshToken
}

func (c *controller) deferFirstQuota(a *auth.FullAccount) {
	if c.quotas == nil {
		c.quotas = make(map[string]*quotaPoll)
	}
	c.quotas[a.Key()] = &quotaPoll{due: time.Now().Add(time.Minute)}
}

func (p *pendingMSLogin) waiting(now time.Time) bool {
	return p != nil && now.Before(p.due) && now.Before(p.until) && p.token.Valid()
}
func (p *pendingMSLogin) waitStatus() string {
	if p == nil {
		return "OneDrive đang chờ Microsoft. Ứng dụng sẽ tự thử lại."
	}
	return fmt.Sprintf("OneDrive sẽ tự thử lại lúc %s.", p.due.Format("15:04:05"))
}
