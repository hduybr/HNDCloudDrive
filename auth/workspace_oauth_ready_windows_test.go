//go:build windows

package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func workspaceFixtureDesktopJSON(client string) []byte {
	return []byte(fmt.Sprintf("{\"installed\":{\"client_id\":\"%s.apps.googleusercontent.com\",\"client_secret\":\"synthetic-public-only\"}}", client))
}

func useWorkspaceFixtureBuildValue(t *testing.T, s string) {
	t.Helper()
	old := workspaceOAuthClientBase64
	workspaceOAuthClientBase64 = s
	t.Cleanup(func() { workspaceOAuthClientBase64 = old })
}

func TestWorkspaceOAuthReadinessRespectsBuildModeAndIsReadOnly(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", root)
	approved := workspaceFixtureDesktopJSON("synthetic-approved")
	useWorkspaceFixtureBuildValue(t, base64.StdEncoding.EncodeToString(approved))
	emptyRoot := filepath.Join(root, "HNDCloudDrive-Workspace")
	if ready, err := WorkspaceOAuthReady(); err != nil || ready != workspacePublicOAuthBuild {
		t.Fatalf("wrong readiness for build mode: %t %v", ready, err)
	}
	if _, err := os.Lstat(emptyRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("readiness wrote on disk")
	}
	if !workspacePublicOAuthBuild {
		if _, err := AuthorizeWorkspaceGoogle(context.Background(), func(string) error { t.Fatal("no default build client provisioned"); return nil }, ""); !errors.Is(err, ErrWorkspaceClientRequired) {
			t.Fatal("default build accepted linker material")
		}
		if err := ProvisionWorkspaceDesktopConfig(approved); err != nil {
			t.Fatal("explicit QA provisioning failed")
		}
		if ready, err := WorkspaceOAuthReady(); !ready || err != nil {
			t.Fatal("isolated, explicitly provisioned QA config should be ready")
		}
		return
	}
	// No client is materialized unless explicit sign-in requests it.
	if err := ensureWorkspaceClientBeforeSignIn(); err != nil {
		t.Fatal(err)
	}
	cfg, e := readWorkspaceConfig(emptyRoot)
	if e != nil || len(cfg.Scopes) != 1 || cfg.Scopes[0] != DriveFileScope || cfg.ClientID != "synthetic-approved.apps.googleusercontent.com" {
		t.Fatal("wrong provisioned release client")
	}
	if _, e = WorkspaceGooglePermissionID(); !errors.Is(e, ErrNoSession) {
		t.Fatal("client provisioning did not leave sign-in to the user")
	}
	if err := ProvisionWorkspaceDesktopConfig(workspaceFixtureDesktopJSON("synthetic-foreign")); !errors.Is(err, ErrWorkspaceOAuthClientMismatch) {
		t.Fatal("local import may not replace release client")
	}
	// Synthetic an older independently provisioned client, then ensure no
	// product path silently overwrites it (including explicit sign-in).
	if err := writeWorkspaceSecret(workspaceConfigFile(emptyRoot), workspaceFixtureDesktopJSON("synthetic-foreign"), true); err != nil {
		t.Fatal(err)
	}
	before, e := os.ReadFile(workspaceConfigFile(emptyRoot))
	if e != nil {
		t.Fatal(e)
	}
	if ready, err := WorkspaceOAuthReady(); ready || !errors.Is(err, ErrWorkspaceOAuthClientMismatch) {
		t.Fatal("mismatched local authorized client must stay blocked")
	}
	if _, err := AuthorizeWorkspaceGoogle(context.Background(), func(string) error { t.Fatal("mismatched OAuth launched browser"); return nil }, ""); !errors.Is(err, ErrWorkspaceOAuthClientMismatch) {
		t.Fatal("sign-in should report separate mismatched client rather than silently replacing or using")
	}
	after, e := os.ReadFile(workspaceConfigFile(emptyRoot))
	if e != nil || string(before) != string(after) {
		t.Fatal("sign-in mutated mismatched client")
	}
}

func TestWorkspaceOAuthReadinessRejectsUnapprovedOrMalformedBuild(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		malformed   bool
	}{
		{"absent", "", false},
		{"not base64", "INVALID!", true},
		{"web grant", base64.StdEncoding.EncodeToString([]byte("{\"web\":{\"client_id\":\"synthetic.apps.googleusercontent.com\",\"client_secret\":\"fake\"}}")), true},
		{"combined credentials", base64.StdEncoding.EncodeToString([]byte("{\"installed\":{\"client_id\":\"synthetic.apps.googleusercontent.com\",\"client_secret\":\"fake\"},\"web\":{}}")), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("LOCALAPPDATA", root)
			useWorkspaceFixtureBuildValue(t, tc.value)
			wantErr := workspacePublicOAuthBuild && tc.malformed
			if ok, err := WorkspaceOAuthReady(); ok || (wantErr != errors.Is(err, ErrWorkspaceOAuthBuildConfig)) {
				t.Fatal("unprovisioned release should not offer login")
			}
			if _, err := os.Lstat(filepath.Join(root, "HNDCloudDrive-Workspace")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("probing invalid setup wrote files")
			}
		})
	}
}

func TestWorkspaceOAuthReauthClassification(t *testing.T) {
	for _, tc := range []struct {
		err      error
		expected bool
	}{
		{nil, false},
		{ErrNoSession, true},
		{fmt.Errorf("operation: %w", ErrReauthorize), true},
		{ErrWorkspaceOAuthUnavailable, false},
		{ErrWorkspaceAccount, false},
		{ErrWorkspaceAuthChanged, false},
		{ErrWorkspaceClientRequired, false},
		{ErrWorkspaceOAuthBuildConfig, false},
		{ErrWorkspaceOAuthClientMismatch, false},
		{ErrDriveFileScope, false},
		{context.Canceled, false},
	} {
		if WorkspaceOAuthNeedsReauth(tc.err) != tc.expected {
			t.Fatalf("wrong sign-in action for %v", tc.err)
		}
	}
}
