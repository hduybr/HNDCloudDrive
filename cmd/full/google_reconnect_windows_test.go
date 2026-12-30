//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
	"net/http"
	"net/http/httptest"
	"strings"
)

func TestGoogleReconnectBindingAndFailure(t *testing.T) {
	a := &auth.FullAccount{ID: "permission-A", Letter: "Z", Email: "a@example.invalid"}
	b := &auth.FullAccount{ID: "permission-B", Letter: "Y", Email: "b@example.invalid"}
	c := controller{notes: map[string]string{}, retry: map[string]time.Time{"Z": time.Now(), "Y": time.Now()}}
	if c.noteGoogleFailure(a, context.DeadlineExceeded) || c.needsGoogle(a) || c.retry["Z"].IsZero() {
		t.Fatal("transient network failure became a login request")
	}
	if !c.noteGoogleFailure(a, auth.ErrReauthorize) || c.needsGoogle(b) || !c.retry["Z"].IsZero() || c.retry["Y"].IsZero() {
		t.Fatal("unrelated drive or retry changed")
	}
	if !c.noteGoogleFailure(b, auth.ErrReauthorize) {
		t.Fatal("second account state not recorded")
	}
	never := func(context.Context, *auth.FullAccount, func(string) error) (*auth.FullAccount, error) {
		t.Fatal("wrong action opened a browser")
		return nil, nil
	}
	c.reauthorizeGoogle(context.Background(), a, b.Key(), never)
	c.jobs = map[string]chan error{"Y": make(chan error)}
	c.reauthorizeGoogle(context.Background(), a, a.Key(), never)
	delete(c.jobs, "Y")
	for _, row := range []struct {
		next *auth.FullAccount
		err  error
	}{{nil, context.Canceled}, {nil, auth.ErrFullIdentityMismatch}, {nil, errors.New("temporary network error")}, {b, nil}} {
		before := *a
		_, ok := c.reauthorizeGoogle(context.Background(), a, a.Key(), func(context.Context, *auth.FullAccount, func(string) error) (*auth.FullAccount, error) {
			return row.next, row.err
		})
		if ok || a.ID != before.ID || a.Letter != before.Letter || a.Token != before.Token || a.Email != before.Email || !c.needsGoogle(a) || !c.needsGoogle(b) {
			t.Fatal("failed or wrong sign-in changed an enrollment")
		}
	}
	oldKey := a.Key()
	_, ok := c.reauthorizeGoogle(context.Background(), a, a.Key(), func(_ context.Context, target *auth.FullAccount, _ func(string) error) (*auth.FullAccount, error) {
		if target != a {
			t.Fatal("wrong target")
		}
		copy := *a
		copy.Email = "renamed@example.invalid"
		return &copy, nil
	})
	if !ok || a.Key() != oldKey || a.Letter != "Z" || a.Email != "renamed@example.invalid" || c.needsGoogle(a) || !c.needsGoogle(b) {
		t.Fatal("restored different profile or removed both blockers")
	}
	for _, p := range []*auth.FullAccount{{ID: "m", MSDrive: "m", Letter: "W"}, {ID: "d", DropboxID: "d", Letter: "V"}} {
		if c.noteGoogleFailure(p, auth.ErrReauthorize) {
			t.Fatal("non-Google provider now prompts for Google")
		}
	}
}
func TestGoogleRevokedProbePreservesMountAndEdits(t *testing.T) {
	a := &auth.FullAccount{ID: "permission-A", Letter: "Z"}
	for _, v := range []*localView{nil, {}} {
		m := &mount{account: a, local: v, done: make(chan struct{})}
		c := controller{mounts: map[string]*mount{"Z": m}, retry: map[string]time.Time{"Z": time.Now()}}
		got := c.applyProbe(a, m, probeResult{revoked: true, account: a}, false, nil, nil)
		if got != m || c.mounts["Z"] != m || !m.alive() || !c.needsGoogle(a) || !c.retry["Z"].IsZero() {
			t.Fatal("revocation stopped a live/dirty mount")
		}
		if c.networkTick(a, m) != m || m.probing != nil {
			t.Fatal("continued automatic retries after revocation")
		}
	}
}

// Run the same controller entry used by the Windows panel; the selected account
// and visible pending mount are synthetic. No browser, real account or disk mount.
func TestGooglePanelCommandRestoresOnlySelectedProfile(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a, b := &auth.FullAccount{ID: "fixture-A", Letter: "W"}, &auth.FullAccount{ID: "fixture-B", Letter: "V"}
	seen := 0
	grant := func(_ context.Context, p *auth.FullAccount, _ func(string) error) (*auth.FullAccount, error) {
		seen++
		if p.ID != a.ID || p.Letter != "W" {
			t.Fatal("login for wrong card")
		}
		v := *p
		return &v, nil
	}
	// An unreachable stats call is allowed. Never mark this fake drive ready.
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	m := &mount{account: a, local: &localView{}, done: make(chan struct{}), addr: strings.TrimPrefix(srv.URL, "http://")}
	c := controller{mounts: map[string]*mount{"W": m}, notes: map[string]string{}, retry: map[string]time.Time{}}
	c.noteGoogleFailure(a, auth.ErrReauthorize)
	c.noteGoogleFailure(b, auth.ErrReauthorize)
	list := func() ([]*auth.FullAccount, error) { return []*auth.FullAccount{a, b}, nil }
	for _, act := range []wincloud.FullAction{{Command: 605, Letter: "V"}, {Command: wincloud.ReauthorizeGoogle, Letter: "W", AccountKey: b.Key()}} {
		v := c.runAccounts(act, list, grant)
		if seen != 0 || len(v.Drives) != 2 || v.Drives[0].GoogleTarget != a.Key() || v.Drives[1].GoogleTarget != b.Key() {
			t.Fatal("stale or silent command prompted")
		}
	}
	v := c.runAccounts(wincloud.FullAction{Command: wincloud.ReauthorizeGoogle, Letter: "W", AccountKey: a.Key()}, list, grant)
	if seen != 1 || len(v.Drives) != 2 || v.Drives[0].GoogleTarget != "" || !v.Drives[0].Mounted || !v.Drives[0].Local || v.Drives[1].GoogleTarget != b.Key() || c.mounts["W"] != m || !m.alive() {
		t.Fatal("wrong mount or sibling touched")
	}
}

func TestGoogleStartupOnlyPermanentFailureWaitsForUser(t *testing.T) {
	a := &auth.FullAccount{ID: "p1", Letter: "Z"}
	b := &auth.FullAccount{ID: "p2", Letter: "Y"}
	c := controller{notes: map[string]string{}, retry: map[string]time.Time{}, mounts: map[string]*mount{}}
	c.startAccounts(context.Background(), []*auth.FullAccount{a, b}, func(_ context.Context, x *auth.FullAccount) (*mount, string, error) {
		if x.ID == a.ID {
			return nil, googleSignInNeeded, auth.ErrReauthorize
		}
		return nil, "offline", context.DeadlineExceeded
	}, nil)
	if !c.needsGoogle(a) || c.needsGoogle(b) || !c.retry["Z"].IsZero() || c.retry["Y"].IsZero() {
		t.Fatal("startup classified a transient failure as permanent")
	}
}
