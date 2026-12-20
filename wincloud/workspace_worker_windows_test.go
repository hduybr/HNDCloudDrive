//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/workspaceproduct"
)

type uxEmptyWorkspace string

func (s uxEmptyWorkspace) Scan(context.Context) (workspaceproduct.Listing, error) {
	return workspaceproduct.Listing{RootKey: string(s), Complete: true}, nil
}
func (s uxEmptyWorkspace) List(context.Context) ([]workspaceproduct.Document, error) { return nil, nil }
func (s uxEmptyWorkspace) Bind(context.Context, workspaceproduct.Document) error {
	return errors.New("empty workspace unexpectedly wrote a record")
}

func mockUXCoordinator(t *testing.T) *workspaceproduct.Coordinator {
	t.Helper()
	root := strings.Repeat("b", 64)
	mock := uxEmptyWorkspace(root)
	c, err := workspaceproduct.New(workspaceproduct.Config{
		WorkspaceID: "workspace-ux-qa", RootKey: root, AccountKey: strings.Repeat("a", 64),
		Scanner: mock, Registry: mock,
		Open: func(context.Context, workspaceproduct.Document) (*workspaceproduct.Endpoint, error) {
			return nil, errors.New("empty workspace unexpectedly opened a document")
		},
		Acquire: func(context.Context) (func(), error) { return func() {}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestWorkspaceWorkerBackgroundNeverEnrollsOrPrompts(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		initErr                 error
		authUnavailable, enable bool
	}{
		{"clean-off", ErrWorkspaceNotEnrolled, false, true},
		{"no-config", auth.ErrWorkspaceClientRequired, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var resumes, enrollment, probes atomic.Int32
			start := make(chan struct{}, 1)
			b := &WorkspaceWorkerBackend{
				Init: func(context.Context) (*workspaceproduct.Coordinator, func(context.Context) error, error) {
					resumes.Add(1)
					start <- struct{}{}
					return nil, nil, tc.initErr
				},
				Enroll:    func(context.Context) error { enrollment.Add(1); return nil },
				CheckAuth: func(context.Context) error { probes.Add(1); return nil },
			}
			s, _ := b.Status(ctx)
			if !s.Checking || haveWUI(s).view(previewEnglish).enable {
				t.Fatal("auth actions enabled before passive startup")
			}
			done := make(chan error, 1)
			go func() { done <- b.Run(ctx, time.Second) }()
			select {
			case <-start:
			case <-time.After(3 * time.Second):
				t.Fatal("Run did not make passive resume")
			}
			for until := time.Now().Add(time.Second); s.Checking && time.Now().Before(until); {
				s, _ = b.Status(ctx)
				time.Sleep(time.Millisecond)
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if resumes.Load() != 1 || enrollment.Load() != 0 || probes.Load() != 0 ||
				s.Checking || s.AuthUnavailable != tc.authUnavailable || haveWUI(s).view(previewEnglish).enable != tc.enable || s.Verified {
				t.Fatalf("wrong passive UX after probe: %+v, resumes=%d, enrollment=%d, probes=%d", s, resumes.Load(), enrollment.Load(), probes.Load())
			}
		})
	}
}

func TestWorkspaceWorkerReauthorizationAndOfflinePreserveLocalOpen(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		initErr                 error
		wantSignIn, wantOffline bool
	}{
		{"expired", auth.ErrReauthorize, true, false},
		{"offline", ErrWorkspaceOffline, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			opened, enrolled := 0, 0
			b := &WorkspaceWorkerBackend{
				Init: func(context.Context) (*workspaceproduct.Coordinator, func(context.Context) error, error) {
					return nil, func(context.Context) error { opened++; return nil }, tc.initErr
				},
				Enroll: func(context.Context) error { enrolled++; return nil },
			}
			if err := b.Resume(ctx); !errors.Is(err, tc.initErr) {
				t.Fatal(err)
			}
			s, _ := b.Status(ctx)
			p := haveWUI(s).view(previewEnglish)
			if !s.Configured || !s.FolderReady || s.Verified || !p.open || s.NeedsSignIn != tc.wantSignIn ||
				(s.Connectivity == WorkspaceUIOffline) != tc.wantOffline || p.enable != tc.wantSignIn {
				t.Fatalf("local access not preserved safely: %+v; %+v", s, p)
			}
			if err := b.OpenFolder(ctx); err != nil || opened != 1 || enrolled != 0 {
				t.Fatalf("local open was not independent: %v; opens=%d, enrolls=%d", err, opened, enrolled)
			}
		})
	}
}

func TestWorkspaceWorkerReauthAndLocalEditInvalidateStatus(t *testing.T) {
	ctx := context.Background()
	c := mockUXCoordinator(t)
	enrolled := false
	var b WorkspaceWorkerBackend
	invalidate, reauth := false, false
	b = WorkspaceWorkerBackend{
		Init: func(context.Context) (*workspaceproduct.Coordinator, func(context.Context) error, error) {
			if !enrolled {
				return nil, nil, ErrWorkspaceNotEnrolled
			}
			return c, func(context.Context) error { return nil }, nil
		},
		Enroll: func(context.Context) error { enrolled = true; reauth = false; return nil },
		CheckAuth: func(context.Context) error {
			if invalidate {
				b.InvalidateLocalChanges()
			}
			if reauth {
				return auth.ErrReauthorize
			}
			return nil
		},
	}
	if err := b.Resume(ctx); !errors.Is(err, ErrWorkspaceNotEnrolled) {
		t.Fatal(err)
	}
	if err := b.Enable(ctx); err != nil {
		t.Fatal(err)
	}
	if err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	s, _ := b.Status(ctx)
	if !s.LastCheck || s.Verified {
		t.Fatalf("checked snapshot was not conservative: %+v", s)
	}
	b.InvalidateLocalChanges()
	s, _ = b.Status(ctx)
	if s.LastCheck || s.Verified || s.Pending == 0 {
		t.Fatalf("idle edit did not invalidate evidence: %+v", s)
	}
	invalidate = true
	if err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	s, _ = b.Status(ctx)
	if s.LastCheck || s.Verified || s.Pending == 0 {
		t.Fatalf("edit during cycle was incorrectly acknowledged: %+v", s)
	}
	invalidate = false
	if err := b.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	reauth = true
	if err := b.Sync(ctx); !errors.Is(err, auth.ErrReauthorize) {
		t.Fatal(err)
	}
	s, _ = b.Status(ctx)
	if !s.NeedsSignIn || !s.FolderReady || s.LastCheck || s.Verified || !haveWUI(s).view(previewEnglish).open {
		t.Fatalf("reauth should clear online evidence but preserve local open: %+v", s)
	}
}
