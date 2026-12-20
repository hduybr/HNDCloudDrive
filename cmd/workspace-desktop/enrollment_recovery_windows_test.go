//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
	"hnd/clouddrive/workspaceproduct"
)

func TestDesktopEnrollmentRetryUsesExactPendingAnchor(t *testing.T) {
	ctx := context.Background()
	for _, scenario := range []string{"before-dispatch", "after-commit", "ambiguous-before-commit"} {
		t.Run(scenario, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "desktop")
			d, err := workspaceproduct.ProvisionDesktopState(dir, "isolated_permission")
			if err != nil {
				t.Fatal(err)
			}
			want := gdrive.Binding{
				Scope:        workspace.Scope{Workspace: d.WorkspaceID(), Document: gdrive.WorkspaceIndexDocument},
				PermissionID: d.PermissionID(), FolderID: "generated_fixture",
			}
			reopen := func() *workspaceproduct.DesktopState {
				t.Helper()
				current, e := workspaceproduct.OpenDesktopState(dir)
				if e != nil {
					t.Fatal(e)
				}
				return current
			}
			failed := errors.New("simulated unavailable")
			missing := errors.New("fixture root missing")
			allocated, opens, tries, creates := 0, 0, 0, 0
			remote := false
			ops := desktopEnrollmentOps{
				prepare: func(_ context.Context, _ oauth2.TokenSource, a string, s workspace.Scope) (gdrive.Binding, error) {
					allocated++
					if a != want.PermissionID || s != want.Scope {
						t.Fatal("wrong prepare account/scope")
					}
					return want, nil
				},
				open: func(_ context.Context, _ oauth2.TokenSource, b gdrive.Binding) (*gdrive.Adapter, error) {
					opens++
					if b != want {
						t.Fatal("opened substituted root")
					}
					if !remote {
						return nil, missing
					}
					return nil, nil
				},
				activate: func(_ context.Context, _ oauth2.TokenSource, b gdrive.Binding, fence func() error) (*gdrive.Adapter, error) {
					tries++
					if b != want {
						t.Fatal("activated substituted root")
					}
					if tries == 1 && scenario == "before-dispatch" {
						return nil, failed
					}
					index, e := reopen().OpenDocumentIndex()
					if e != nil || index == nil {
						t.Fatal("index must be durably sealed before the fence", e)
					}
					if e = fence(); e != nil {
						return nil, e
					}
					if pending, e := reopen().WorkspaceActivationPending(want); e != nil || pending {
						t.Fatal("dispatch occurred before spending the durable permit", e)
					}
					creates++
					remote = scenario != "ambiguous-before-commit"
					if tries == 1 {
						return nil, failed
					}
					return nil, nil
				},
			}
			if _, e := desktopAnchorWithOps(ctx, d, nil, true, ops); !errors.Is(e, failed) {
				t.Fatal("fault was not reached", e)
			}
			// Background resume may verify a spent anchor, but may never create.
			_, e := desktopAnchorWithOps(ctx, reopen(), nil, false, ops)
			switch scenario {
			case "before-dispatch":
				if !errors.Is(e, workspaceproduct.ErrDesktopNotEnrolled) || opens != 0 || creates != 0 {
					t.Fatal("pending background operation escaped", e, opens, creates)
				}
			case "after-commit":
				if e != nil || opens != 1 || creates != 1 {
					t.Fatal("committed root did not reconcile via reads", e, opens, creates)
				}
			case "ambiguous-before-commit":
				if !errors.Is(e, missing) || opens != 1 || creates != 1 {
					t.Fatal("ambiguous create did not hold", e, opens, creates)
				}
			}
			_, e = desktopAnchorWithOps(ctx, reopen(), nil, true, ops)
			if scenario == "ambiguous-before-commit" {
				if !errors.Is(e, missing) {
					t.Fatal("explicit retry of ambiguous create did not hold", e)
				}
			} else if e != nil {
				t.Fatal("explicit retry should open/complete original enrollment", e)
			}
			if allocated != 1 || creates != 1 {
				t.Fatalf("allocated=%d dispatched=%d", allocated, creates)
			}
			// Loss of a previously verified root must never re-arm dispatch.
			remote = false
			if _, e = desktopAnchorWithOps(ctx, reopen(), nil, true, ops); !errors.Is(e, missing) || allocated != 1 || creates != 1 {
				t.Fatal("missing spent/established root triggered creation", e, allocated, creates)
			}
		})
	}
}
