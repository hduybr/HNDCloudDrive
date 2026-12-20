//go:build windows && amd64 && !hnd_workspace_public_oauth

package main

import (
	"context"
	"errors"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/wincloud"
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopLocalClientExplicitOnly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	ctx := context.Background()
	_, _, e := resumeDesktop(ctx, ctx, nil)
	if !errors.Is(e, wincloud.ErrWorkspaceNotEnrolled) {
		t.Fatal(e)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatal("passive startup wrote state")
	}
	if !errors.Is(prepareClient(ctx, func() string { return "" }), context.Canceled) {
		t.Fatal("cancel")
	}
	path := filepath.Join(dir, "client.json")
	pick := func() string { return path }
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(prepareClient(ctx, pick), wincloud.ErrWorkspaceImport) {
		t.Fatal("invalid client accepted")
	}
	if err := os.WriteFile(path, []byte(`{"installed":{"client_id":"fixture.apps.googleusercontent.com","client_secret":"synthetic"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if e := prepareClient(ctx, pick); e != nil {
		t.Fatal(e)
	}
	if e := prepareClient(ctx, func() string { t.Fatal("re-prompted"); return "" }); e != nil {
		t.Fatal(e)
	}
	if _, e := auth.WorkspaceGooglePermissionID(); !errors.Is(e, auth.ErrNoSession) {
		t.Fatal("import granted access")
	}
}
