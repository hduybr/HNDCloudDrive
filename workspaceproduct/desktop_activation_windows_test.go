//go:build windows

package workspaceproduct

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
)

func TestDesktopLegacyActivationNeverGrantsCreate(t *testing.T) {
	dir := desktopTestDir(t)
	s, e := ProvisionDesktopState(dir, desktopTestAccount)
	if e != nil {
		t.Fatal(e)
	}
	b := gdrive.Binding{Scope: workspace.Scope{Workspace: s.WorkspaceID(), Document: gdrive.WorkspaceIndexDocument}, PermissionID: desktopTestAccount, FolderID: "legacy_root"}
	// Fresh fixture writes the exact prior on-disk format (no activation).
	if e = writeDesktopSeal(filepath.Join(dir, desktopAnchorSeal), s.seed.RootKey, b); e != nil {
		t.Fatal(e)
	}
	if _, e = gdrive.CreateTrialState(s.AnchorDir(), b); e != nil {
		t.Fatal(e)
	}
	if a, e := s.OpenWorkspaceAnchor(); e != nil || a.Binding() != b {
		t.Fatal("legacy established identity no longer readable", e)
	}
	if allowed, e := s.WorkspaceActivationPending(b); e != nil || allowed {
		t.Fatal("legacy seal gained create rights", e)
	}
	if e := s.ConsumeWorkspaceActivation(b); !errors.Is(e, ErrDesktopState) {
		t.Fatal("legacy seal was reusable", e)
	}
}

func TestDesktopActivationRequiresExactIndexedAnchorAndSpendsOnce(t *testing.T) {
	dir := desktopTestDir(t)
	s, e := ProvisionDesktopState(dir, desktopTestAccount)
	if e != nil {
		t.Fatal(e)
	}
	b := gdrive.Binding{Scope: workspace.Scope{Workspace: s.WorkspaceID(), Document: gdrive.WorkspaceIndexDocument}, PermissionID: desktopTestAccount, FolderID: "generated_root"}
	if _, e = s.SealWorkspaceAnchor(b); e != nil {
		t.Fatal(e)
	}
	if e = s.ConsumeWorkspaceActivation(b); !errors.Is(e, ErrDesktopState) {
		t.Fatal("spent an unindexed permit", e)
	}
	if _, e = s.SealDocumentIndex(); e != nil {
		t.Fatal(e)
	}
	same := b
	same.FolderID = "different_root"
	if e = s.ConsumeWorkspaceActivation(same); !errors.Is(e, ErrDesktopState) {
		t.Fatal("accepted a different root", e)
	}
	if e = s.ConsumeWorkspaceActivation(b); e != nil {
		t.Fatal(e)
	}
	if e = s.ConsumeWorkspaceActivation(b); !errors.Is(e, ErrDesktopState) {
		t.Fatal("double-spent an exact permit", e)
	}
	if _, e = s.SealWorkspaceAnchor(b); e != nil {
		t.Fatal(e)
	}
	if pending, e := s.WorkspaceActivationPending(b); e != nil || pending {
		t.Fatal("resealing re-armed a spent permit", e)
	}
	if e := os.Remove(filepath.Join(dir, desktopAnchorSeal)); e != nil {
		t.Fatal(e)
	}
	if _, e := s.SealWorkspaceAnchor(b); !errors.Is(e, ErrDesktopState) {
		t.Fatal("missing seal should not re-arm previously used anchor", e)
	}
}
