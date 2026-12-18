//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"golang.org/x/oauth2"
	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
	"net/http"
	"os"
	"time"
)

type viewerTransport struct{ next http.RoundTripper }

// Restrict destinations before attaching a Google access token.
func (t viewerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	u := r.URL
	if r.Method != http.MethodGet || u.Scheme != "https" || u.Host != "www.googleapis.com" || r.Host != u.Host || u.User != nil || u.Opaque != "" || u.RawPath != "" || (u.Path != "/drive/v3/about" && u.Path != "/drive/v3/files") || u.Query().Has("alt") || r.Body != nil {
		return nil, errors.New("outside metadata viewer")
	}
	return t.next.RoundTrip(r)
}
func noViewerRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
func viewerClient(src oauth2.TokenSource) *drive.Client {
	return drive.New(&http.Client{Transport: viewerTransport{&oauth2.Transport{Source: src}}, Timeout: 25 * time.Second, CheckRedirect: noViewerRedirect})
}
func viewerBrowser(link string) error {
	return windows.ShellExecute(0, trayUTF("open"), trayUTF(link), nil, nil, 1)
}

type viewerPage struct {
	quota drive.AccountQuota
	files []drive.File
	next  string
}

var errViewerConfig = errors.New("viewer needs desktop OAuth configuration")
var errViewerLogin = errors.New("viewer login incomplete")

// viewerSession opens the UI for authentication only after an explicit
// sign-in action and a missing or revoked session. Do not delete the existing
// session or Desktop OAuth configuration before authentication succeeds.
func viewerSession(ctx context.Context, cfg oauth2.Config, store auth.Store, allowLogin bool, signIn func() error) (oauth2.TokenSource, error) {
	resume := func() (oauth2.TokenSource, error) {
		src, err := auth.Session(ctx, cfg, store)
		if err != nil {
			return nil, err
		}
		// A previously saved token can fail on its first refresh. Check before
		// deciding whether the user needs to authorize again.
		if _, err = src.Token(); err != nil {
			return nil, err
		}
		return src, nil
	}
	src, err := resume()
	if err == nil || !allowLogin || !(errors.Is(err, auth.ErrNoSession) || errors.Is(err, auth.ErrReauthorize)) {
		return src, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = signIn(); err != nil {
		return nil, errors.Join(errViewerLogin, err)
	}
	return resume()
}

func viewerAuthorize(ctx context.Context, cfg oauth2.Config, store auth.Store, browser func(string) error, probe func(context.Context, *oauth2.Token) (viewerPage, error)) (viewerPage, error) {
	var verified viewerPage
	err := auth.AuthorizeNextAccountToken(ctx, cfg, browser, func(tok *oauth2.Token) error {
		page, err := probe(ctx, tok)
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		// Keep the previous encrypted record until consent, account details,
		// and the first listing have succeeded. Save replaces it atomically.
		if err = store.Save(tok); err != nil {
			return err
		}
		verified = page
		return nil
	})
	return verified, err
}

func viewerReadPage(ctx context.Context, c *drive.Client, parent, page string) (viewerPage, error) {
	var p viewerPage
	var err error
	if p.quota, err = c.AboutAccount(ctx); err != nil {
		return viewerPage{}, err
	}
	if p.files, p.next, err = c.List(ctx, parent, page); err != nil {
		return viewerPage{}, err
	}
	return p, nil
}

func viewerLoad(ctx context.Context, parent, page string, allowLogin bool) (viewerPage, error) {
	var p viewerPage
	cfg, store, err := auth.ViewerConfig()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return p, errViewerConfig
		}
		return p, err
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Timeout: 25 * time.Second, CheckRedirect: noViewerRedirect})
	src, err := viewerSession(ctx, cfg, store, allowLogin, func() error {
		var e error
		p, e = viewerAuthorize(ctx, cfg, store, viewerBrowser, func(ctx context.Context, tok *oauth2.Token) (viewerPage, error) {
			return viewerReadPage(ctx, viewerClient(oauth2.StaticTokenSource(tok)), parent, page)
		})
		return e
	})
	if err != nil {
		return p, err
	}
	if p.quota.AccountID != "" {
		// Authorization already verified and fetched this page. Do not issue a
		// duplicate list after the new protected token is committed.
		return p, nil
	}
	return viewerReadPage(ctx, viewerClient(src), parent, page)
}
