//go:build windows

package workspaceproduct

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
)

const desktopTestAccount = "drive_permission_for_isolated_native_test"

func desktopTestDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "HNDCloudDrive-WorkspaceData")
}

func TestDesktopStateSealsExactAccountWorkspaceAndNativeRoots(t *testing.T) {
	dir := desktopTestDir(t)
	s, e := ProvisionDesktopState(dir, desktopTestAccount)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(filepath.Join(dir, desktopSeedName))
	if e != nil || bytes.Contains(raw, []byte(desktopTestAccount)) || bytes.Contains(raw, []byte(s.WorkspaceID())) {
		t.Fatal("unsealed account or workspace", e)
	}
	reopened, e := OpenDesktopState(dir)
	if e != nil || reopened.WorkspaceID() != s.WorkspaceID() || s.WorkDir() != reopened.WorkDir() || reopened.PermissionID() != desktopTestAccount {
		t.Fatal("wrong reopened state", e)
	}
	if _, e := ProvisionDesktopState(dir, "other"); !errors.Is(e, ErrScope) {
		t.Fatalf("wrong account accepted: %v", e)
	}
	again, e := ProvisionDesktopState(dir, desktopTestAccount)
	if e != nil || again.WorkspaceID() != s.WorkspaceID() {
		t.Fatal("provisioning did not reuse exact identity", e)
	}
	if _, e := s.OpenWorkspaceAnchor(); !errors.Is(e, ErrDesktopNotEnrolled) {
		t.Fatalf("not-yet-enrolled state not recognized: %v", e)
	}
	scope := workspace.Scope{Workspace: s.WorkspaceID(), Document: gdrive.WorkspaceIndexDocument}
	b := gdrive.Binding{Scope: scope, PermissionID: desktopTestAccount, FolderID: "fixture_reserved_1"}
	anchor, e := s.SealWorkspaceAnchor(b)
	if e != nil || anchor.Binding() != b {
		t.Fatal(e)
	}
	saved, e := reopened.OpenWorkspaceAnchor()
	if e != nil || saved.Binding() != b {
		t.Fatal(e)
	}
	native, e := s.NativeWorkspace(anchor, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "synthetic_token_not_used"}))
	if e != nil || native.Local.WorkDir() != s.WorkDir() {
		t.Fatal(e)
	}
	if _, e = BuildNativeCoordinator(native); e != nil {
		t.Fatal(e)
	}
	b.FolderID = "fixture_retired_other_id"
	if _, e = s.SealWorkspaceAnchor(b); !errors.Is(e, ErrScope) {
		t.Fatalf("folder identity replaced: %v", e)
	}
	if e = os.Rename(s.AnchorDir(), filepath.Join(dir, "HiddenPastAnchor")); e != nil {
		t.Fatal(e)
	}
	if _, e = s.OpenWorkspaceAnchor(); !errors.Is(e, ErrDesktopState) {
		t.Fatalf("lost established anchor misreported as new: %v", e)
	}
	if _, e = s.SealWorkspaceAnchor(b); !errors.Is(e, ErrDesktopState) {
		t.Fatalf("lost anchor allowed reallocation: %v", e)
	}
}

func TestDesktopStateResumesExactLocalEnrollmentAfterProcessExit(t *testing.T) {
	const childPath = "HND_DESKTOP_TEST_CRASH_PATH"
	const childPhase = "HND_DESKTOP_TEST_CRASH_PHASE"
	if dir := os.Getenv(childPath); dir != "" {
		_, e := desktopProvision(dir, desktopTestAccount, func(point string) error {
			if point == os.Getenv(childPhase) {
				os.Exit(87)
			}
			return nil
		})
		t.Fatalf("unexpected completion: %v", e)
	}
	for _, point := range []string{"enrollment", "Workspace:created", "Inventory:sealed", "Remote:created"} {
		t.Run(point, func(t *testing.T) {
			dir := desktopTestDir(t)
			cmd := exec.Command(os.Args[0], "-test.run=^TestDesktopStateResumesExactLocalEnrollmentAfterProcessExit$")
			cmd.Env = append(os.Environ(), childPath+"="+dir, childPhase+"="+point)
			out, e := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(e, &exit) || exit.ExitCode() != 87 {
				t.Fatalf("unexpected abrupt-exit result %v: %s", e, out)
			}
			if _, e = OpenDesktopState(dir); !errors.Is(e, ErrDesktopState) {
				t.Fatalf("opened partial state for background use: %v", e)
			}
			canonical, key, release, e := workspace.LockGuardedNTFSDirectory(dir)
			if e != nil {
				t.Fatal(e)
			}
			var started desktopSeed
			e = readDesktopSeal(filepath.Join(canonical, desktopSeedName), key, &started)
			release()
			if e != nil || !desktopWorkspaceID.MatchString(started.Workspace) {
				t.Fatal(e)
			}
			if _, e = ProvisionDesktopState(dir, "wrong_account"); !errors.Is(e, ErrScope) {
				t.Fatalf("partial state accepted second account: %v", e)
			}
			s, e := ProvisionDesktopState(dir, desktopTestAccount)
			if point == "Remote:created" {
				if !errors.Is(e, ErrDesktopState) {
					t.Fatalf("unsealed child was adopted: %v", e)
				}
				return
			}
			if e != nil || s.WorkspaceID() != started.Workspace {
				t.Fatalf("did not recover exact sealed ID: %v", e)
			}
		})
	}
}

func TestDesktopStateRefusesUnknownRootOrSubstitutedNativeState(t *testing.T) {
	dir := desktopTestDir(t)
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := ProvisionDesktopState(dir, desktopTestAccount); !errors.Is(e, ErrDesktopState) {
		t.Fatalf("adopted unverified existing root: %v", e)
	}
	all, e := os.ReadDir(dir)
	if e != nil || len(all) != 0 {
		t.Fatal("existing folder was modified", e)
	}
	dir = desktopTestDir(t)
	s, e := ProvisionDesktopState(dir, desktopTestAccount)
	if e != nil {
		t.Fatal(e)
	}
	inv := filepath.Join(dir, desktopInventoryName)
	if e = os.Rename(inv, inv+"-prior"); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(inv, 0700); e != nil {
		t.Fatal(e)
	}
	if _, e = OpenDesktopState(dir); !errors.Is(e, ErrDesktopState) {
		t.Fatalf("swapped local registry accepted: %v", e)
	}
	if _, e = ProvisionDesktopState(dir, s.PermissionID()); !errors.Is(e, ErrDesktopState) {
		t.Fatalf("substituted directory adopted by explicit resume: %v", e)
	}
}

func TestDesktopStateRefusesCopiedOrCorruptSeal(t *testing.T) {
	otherDir := desktopTestDir(t)
	dir := desktopTestDir(t)
	if _, e := ProvisionDesktopState(otherDir, desktopTestAccount); e != nil {
		t.Fatal(e)
	}
	if _, e := ProvisionDesktopState(dir, desktopTestAccount); e != nil {
		t.Fatal(e)
	}
	raw, e := os.ReadFile(filepath.Join(otherDir, desktopSeedName))
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, desktopSeedName), raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = OpenDesktopState(dir); !errors.Is(e, ErrDesktopState) {
		t.Fatalf("copied DPAPI enrollment accepted: %v", e)
	}
}
