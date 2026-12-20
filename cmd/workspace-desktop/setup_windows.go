//go:build windows && amd64

package main

import (
	"context"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
)

// Client selection is an explicit user action. Passive startup never reads
// Downloads, discovers other profiles or launches a browser.
func prepareClient(ctx context.Context, pick func() string) error {
	ready, err := auth.WorkspaceOAuthReady()
	if err != nil || ready {
		return err
	}
	if !auth.WorkspaceAllowsLocalClient() {
		return auth.ErrWorkspaceClientRequired
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	path := pick()
	if path == "" {
		return context.Canceled
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = auth.ImportWorkspaceDesktopConfig(path); err != nil {
		return wincloud.ErrWorkspaceImport
	}
	return nil
}

func initialClientState() error {
	if auth.WorkspaceAllowsLocalClient() {
		return wincloud.ErrWorkspaceNotEnrolled
	}
	return auth.ErrWorkspaceClientRequired
}
