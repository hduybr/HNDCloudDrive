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
	src, err := auth.Session(ctx, cfg, store)
	if errors.Is(err, auth.ErrNoSession) && allowLogin {
		err = auth.AuthorizeNextAccountToken(ctx, cfg, viewerBrowser, func(tok *oauth2.Token) error {
			q, e := viewerClient(oauth2.StaticTokenSource(tok)).AboutAccount(ctx)
			if e != nil {
				return e
			}
			p.quota = q
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return store.Save(tok)
		})
		if err != nil {
			return p, errors.Join(errViewerLogin, err)
		}
		src, err = auth.Session(ctx, cfg, store)
	}
	if err != nil {
		return p, err
	}
	if _, err = src.Token(); err != nil {
		return p, err
	}
	c := viewerClient(src)
	if p.quota.AccountID == "" {
		p.quota, err = c.AboutAccount(ctx)
	}
	if err != nil {
		return p, err
	}
	p.files, p.next, err = c.List(ctx, parent, page)
	return p, err
}
