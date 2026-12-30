//go:build windows && amd64

package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
)

func TestGoogleDirtyChildWaitsForExplicitRecovery(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	quit := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/core/quit" {
			quit++
		}
		if r.URL.Path == "/vfs/stats" {
			io.WriteString(w, `{"inUse":2,"diskCache":{"uploadsQueued":2,"uploadsInProgress":0,"erroredFiles":1,"outOfSpace":false}}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	a, b := &auth.FullAccount{ID: "primary", Letter: "W"}, &auth.FullAccount{ID: "sibling", Letter: "V"}
	m := &mount{account: a, done: make(chan struct{}), addr: strings.TrimPrefix(srv.URL, "http://")}
	c := controller{mounts: map[string]*mount{"W": m}, retry: map[string]time.Time{}, notes: map[string]string{}}
	c.noteGoogleFailure(a, auth.ErrReauthorize)
	c.noteGoogleFailure(b, auth.ErrReauthorize)
	list := func() ([]*auth.FullAccount, error) { return []*auth.FullAccount{a, b}, nil }
	got := 0
	sign := func(_ context.Context, old *auth.FullAccount, _ func(string) error) (*auth.FullAccount, error) {
		got++
		next := *old
		return &next, nil
	}
	v := c.runAccounts(wincloud.FullAction{Command: wincloud.ReauthorizeGoogle, Letter: "W", AccountKey: a.Key()}, list, sign)
	if got != 1 || !v.Drives[0].RecoveryPending || v.Drives[0].GoogleTarget != "" || v.Drives[0].Status != googleRebindPending || v.Status != googleRebindPending || !v.Drives[0].Mounted || quit != 0 || c.mounts["W"] != m || v.Drives[1].GoogleTarget != b.Key() {
		t.Fatal("falsely reported recovered, lost data or switched sibling")
	}
	for _, cmd := range []int{609, 610, 614, 1000, 1001} {
		v = c.runAccounts(wincloud.FullAction{Command: cmd, Letter: "W"}, list, sign)
		if quit != 0 || c.mounts["W"] != m || !v.Drives[0].RecoveryPending || len(v.Choices) != 0 || len(c.jobs) != 0 || got != 1 {
			t.Fatal("queued offline/share action escaped recovery guard", cmd)
		}
	}
}

func TestGoogleOwnerConfigIsNotConsent(t *testing.T) {
	a := &auth.FullAccount{ID: "fixture-a", Letter: "W", Client: []byte("oldClient")}
	b := &auth.FullAccount{ID: "fixture-b", Letter: "V"}
	c := controller{retry: map[string]time.Time{"W": time.Now(), "V": time.Now()}, notes: map[string]string{}}
	if !c.noteGoogleFailure(a, auth.ErrFullOAuthClient) || c.needsGoogle(a) || !c.needsOwner(a) || c.needsOwner(b) || !c.retry["W"].IsZero() || c.retry["V"].IsZero() {
		t.Fatal("not separately blocked")
	}
	var card wincloud.FullDrive
	c.decorateGoogle(a, &card)
	if card.GoogleConfigTarget != a.Key() || card.GoogleTarget != "" || card.Status != googleClientSetup {
		t.Fatal("operator problem mislabelled as login")
	}
	for _, cmd := range []int{609, 610, 614, 1000} {
		if !c.holdGoogleWork(a, cmd) || c.holdGoogleWork(b, cmd) {
			t.Fatal("sibling/work not correctly scoped")
		}
	}
	if c.noteGoogleFailure(b, context.DeadlineExceeded) || c.googlePaused(b) {
		t.Fatal("temporary error prompted")
	}
	a.Client = []byte("changedClient")
	if c.needsOwner(a) {
		t.Fatal("changed client remained blocked")
	}
}
func TestGoogleStaleProbesAndSharedChildrenBoundToOwner(t *testing.T) {
	a := &auth.FullAccount{ID: "owner-A", Letter: "W", Token: &oauth2.Token{AccessToken: "new-only-test"}}
	b := &auth.FullAccount{ID: "owner-B", Letter: "V"}
	old := *a
	old.Token = &oauth2.Token{AccessToken: "old-only-test"}
	m := &mount{account: a, local: &localView{}, done: make(chan struct{})}
	c := controller{mounts: map[string]*mount{"W": m}, shares: map[string]shareView{"S": {owner: a.ID}, "T": {owner: b.ID}}, notes: map[string]string{}}
	c.advanceGoogle(a)
	for _, r := range []probeResult{{account: a, basis: a, revoked: true, epoch: 0}, {account: &old, basis: &old, revoked: true, epoch: 1}, {account: &old, basis: &old, clientRejected: true, epoch: 1}, {account: &old, basis: &old, verified: true, epoch: 1}} {
		if c.applyProbe(a, m, r, false, nil, nil) != m || c.googlePaused(a) || len(c.googleShareStale) != 0 {
			t.Fatal("stale probe changed state")
		}
	}
	other := &mount{account: a}
	if c.applyProbe(a, other, probeResult{account: a, basis: a, epoch: 1, revoked: true}, false, nil, nil) != other || c.googlePaused(a) {
		t.Fatal("retired mount result was accepted")
	}
	if c.applyProbe(a, m, probeResult{account: a, basis: a, epoch: 1, clientRejected: true}, false, nil, nil) != m || !c.needsOwner(a) || c.googleShareStale["S"] != a.ID || c.googleShareStale["T"] != "" {
		t.Fatal("current owner/sibling classification failed")
	}
}
