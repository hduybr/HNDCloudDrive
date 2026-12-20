//go:build windows && amd64

package main

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"

	"golang.org/x/oauth2"
	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
	"hnd/clouddrive/workspaceproduct"
)

var errDesktopState = errors.New("workspace setup could not be verified")

func desktopBackend(lifetime context.Context, letter *wincloud.WorkspaceLetter) *wincloud.WorkspaceWorkerBackend {
	var watcher desktopWatcher
	var b *wincloud.WorkspaceWorkerBackend
	b = &wincloud.WorkspaceWorkerBackend{
		Enroll: func(ctx context.Context) error { return enrollDesktop(ctx, lifetime) },
		Init: func(ctx context.Context) (*workspaceproduct.Coordinator, func(context.Context) error, error) {
			return resumeDesktop(ctx, lifetime, func(path, key string) {
				b.SetWorkspaceLetter(letter.Attach(ctx, path, key))
				if err := watcher.attach(lifetime, path, key, b.InvalidateLocalChanges); err != nil {
					b.InvalidateLocalChanges()
				}
			})
		},
	}
	return b
}

func desktopStatePath() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil || !filepath.IsAbs(base) {
		return "", errDesktopState
	}
	return filepath.Join(base, "HNDCloudDrive-WorkspaceData"), nil
}

func enrollDesktop(ctx, lifetime context.Context) error {
	if err := prepareClient(ctx, wincloud.PickWorkspaceClient); err != nil {
		return err
	}
	path, err := desktopStatePath()
	if err != nil {
		return err
	}
	expected := ""
	_, pathErr := os.Lstat(path)
	if pathErr != nil && !errors.Is(pathErr, os.ErrNotExist) {
		return errDesktopState
	}
	existing, err := workspaceproduct.OpenDesktopState(path)
	if err == nil {
		expected = existing.PermissionID()
	} else if _, e := os.Lstat(path); e != nil && !errors.Is(e, os.ErrNotExist) {
		return errDesktopState
	}
	// Never replace a stored Google principal. Existing sessions are reused
	// without opening a browser; only the explicit Enable action can authorize.
	saved, authErr := auth.WorkspaceGooglePermissionID()
	if authErr == nil {
		if expected != "" && expected != saved {
			return errDesktopState
		}
		expected = saved
	} else if !auth.WorkspaceOAuthNeedsReauth(authErr) {
		return authErr
	}
	// A pre-existing but unreadable setup without its already authorized
	// session cannot be replaced with a newly selected Google account.
	if pathErr == nil && existing == nil && saved == "" {
		return errDesktopState
	}
	var src oauth2.TokenSource
	if saved != "" {
		src, err = auth.OpenWorkspaceGoogleSession(lifetime, saved)
		if err != nil && !auth.WorkspaceOAuthNeedsReauth(err) {
			return err
		}
	}
	if src == nil {
		who, e := auth.AuthorizeWorkspaceGoogle(ctx, openWorkspaceBrowser, expected)
		if e != nil {
			return e
		}
		if who == "" || expected != "" && who != expected {
			return errDesktopState
		}
		expected = who
		src, err = auth.OpenWorkspaceGoogleSession(lifetime, expected)
		if err != nil {
			return err
		}
	}
	if existing == nil {
		existing, err = workspaceproduct.ProvisionDesktopState(path, expected)
		if err != nil {
			return err
		}
	}
	if err = existing.VerifyAccount(expected); err != nil {
		return err
	}
	_, err = desktopAnchor(ctx, existing, src, true)
	return err
}

type desktopEnrollmentOps struct {
	open     func(context.Context, oauth2.TokenSource, gdrive.Binding) (*gdrive.Adapter, error)
	prepare  func(context.Context, oauth2.TokenSource, string, workspace.Scope) (gdrive.Binding, error)
	activate func(context.Context, oauth2.TokenSource, gdrive.Binding, func() error) (*gdrive.Adapter, error)
}

func desktopAnchor(ctx context.Context, d *workspaceproduct.DesktopState, src oauth2.TokenSource, allowCreate bool) (*gdrive.TrialState, error) {
	return desktopAnchorWithOps(ctx, d, src, allowCreate, desktopEnrollmentOps{
		open: gdrive.Open, prepare: gdrive.PrepareEnrollment, activate: gdrive.ActivateDesktopEnrollment,
	})
}

func desktopAnchorWithOps(ctx context.Context, d *workspaceproduct.DesktopState, src oauth2.TokenSource, allowCreate bool, ops desktopEnrollmentOps) (*gdrive.TrialState, error) {
	saved, err := d.OpenWorkspaceAnchor()
	if err == nil {
		pending, e := d.WorkspaceActivationPending(saved.Binding())
		if e != nil {
			return nil, e
		}
		if !pending {
			if _, e = ops.open(ctx, src, saved.Binding()); e != nil {
				return nil, e
			}
			return saved, nil
		}
		if !allowCreate {
			return nil, workspaceproduct.ErrDesktopNotEnrolled
		}
	} else {
		if !errors.Is(err, workspaceproduct.ErrDesktopNotEnrolled) || !allowCreate {
			return nil, err
		}
		scope := workspace.Scope{Workspace: d.WorkspaceID(), Document: gdrive.WorkspaceIndexDocument}
		binding, e := ops.prepare(ctx, src, d.PermissionID(), scope)
		if e != nil {
			return nil, e
		}
		saved, err = d.SealWorkspaceAnchor(binding)
		if err != nil {
			return nil, err
		}
	}
	if index, e := d.SealDocumentIndex(); e != nil || index == nil {
		if e != nil {
			return nil, e
		}
		return nil, workspaceproduct.ErrDesktopState
	}
	binding := saved.Binding()
	if _, err = ops.activate(ctx, src, binding, func() error { return d.ConsumeWorkspaceActivation(binding) }); err != nil {
		return nil, err
	}
	return saved, nil
}

func resumeDesktop(ctx, lifetime context.Context, observe func(string, string)) (*workspaceproduct.Coordinator, func(context.Context) error, error) {
	ready, err := auth.WorkspaceOAuthReady()
	if err != nil {
		return nil, nil, err
	}
	if !ready {
		return nil, nil, initialClientState()
	}
	path, err := desktopStatePath()
	if err != nil {
		return nil, nil, err
	}
	if _, err = os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil, wincloud.ErrWorkspaceNotEnrolled
	} else if err != nil {
		return nil, nil, errDesktopState
	}
	d, err := workspaceproduct.OpenDesktopState(path)
	if err != nil {
		return nil, nil, err
	}
	open := func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		again, e := workspaceproduct.OpenDesktopState(path)
		if e != nil || again.VerifyAccount(d.PermissionID()) != nil || again.WorkDir() != d.WorkDir() {
			return errDesktopState
		}
		return openDesktopTarget("explore", again.WorkDir())
	}
	current, err := auth.WorkspaceGooglePermissionID()
	if err != nil {
		return nil, open, err
	}
	if err = d.VerifyAccount(current); err != nil {
		return nil, nil, err
	}
	// Reopen only an already activated, sealed directory before contacting
	// Google. Offline access must never enroll a folder or switch principals.
	if observe != nil {
		localAnchor, e := d.OpenWorkspaceAnchor()
		if e == nil {
			pending, check := d.WorkspaceActivationPending(localAnchor.Binding())
			if check == nil && !pending {
				observe(d.WorkDir(), d.LocalRootKey())
			}
		}
	}
	src, err := auth.OpenWorkspaceGoogleSession(lifetime, current)
	if err != nil {
		return nil, open, typedDesktopError(err)
	}
	anchor, err := desktopAnchor(ctx, d, src, false)
	if err != nil {
		return nil, open, typedDesktopError(err)
	}
	n, err := d.NativeWorkspace(anchor, src)
	if err != nil {
		return nil, open, err
	}
	index, err := d.OpenDocumentIndex()
	if err != nil {
		return nil, open, err
	}
	n.RemoteIndex = index
	// Only the desktop that explicitly created this new workspace owns
	// name enrollment. No implicit join or copying another PC's private state.
	n.AllowIndexedEnrollment = index != nil
	n.RequireExtensionForAutoEnrollment = n.AllowIndexedEnrollment
	c, err := workspaceproduct.BuildNativeCoordinator(n)
	if err != nil {
		return nil, open, err
	}

	return c, open, nil
}

func typedDesktopError(err error) error {
	var netErr net.Error
	if errors.As(err, &netErr) || errors.Is(err, auth.ErrWorkspaceOAuthUnavailable) {
		return errors.Join(wincloud.ErrWorkspaceOffline, err)
	}
	return err
}

func openWorkspaceBrowser(link string) error {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Host != "accounts.google.com" || u.User != nil {
		return errDesktopState
	}
	return openDesktopTarget("open", link)
}
func openDesktopTarget(verb, value string) error {
	lpVerb, e := windows.UTF16PtrFromString(verb)
	if e != nil {
		return errDesktopState
	}
	lpFile, e := windows.UTF16PtrFromString(value)
	if e != nil {
		return errDesktopState
	}
	return windows.ShellExecute(0, lpVerb, lpFile, nil, nil, 1)
}
