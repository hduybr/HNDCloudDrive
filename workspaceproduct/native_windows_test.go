//go:build windows

package workspaceproduct

import (
	"context"
	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeProductCoordinatorIdleNeverUsesGoogle(t *testing.T) {
	base := t.TempDir()
	local, err := workspace.CreateProductLocal(filepath.Join(base, "local"), "product")
	if err != nil {
		t.Fatal(err)
	}
	anchor, err := gdrive.CreateTrialState(filepath.Join(base, "anchor"), gdrive.Binding{
		Scope:        workspace.Scope{Workspace: "product", Document: gdrive.WorkspaceIndexDocument},
		PermissionID: "mock-user", FolderID: "mock-anchor",
	})
	if err != nil {
		t.Fatal(err)
	}
	n := NativeWorkspace{Local: local, Anchor: anchor, Source: useNoLiveToken(t)}
	dirs := []struct {
		dir, key *string
		name     string
	}{{&n.StateDir, &n.StateKey, "owner"}, {&n.RegistryDir, &n.RegistryKey, "manifest"}, {&n.RemoteDir, &n.RemoteKey, "provider"}}
	for _, d := range dirs {
		*d.dir = filepath.Join(base, d.name)
		if err = os.Mkdir(*d.dir, 0700); err != nil {
			t.Fatal(err)
		}
		if *d.key, err = workspace.GuardedLocalRootKey(*d.dir); err != nil {
			t.Fatal(err)
		}
	}
	c, err := BuildNativeCoordinator(n)
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Cycle(context.Background())
	if err != nil || r != (Report{}) {
		t.Fatal(r, err)
	}
	n.RegistryDir, n.RegistryKey = n.StateDir, n.StateKey
	if _, err = BuildNativeCoordinator(n); err == nil {
		t.Fatal("overlapping roots accepted")
	}
}

type forbiddenProductToken func() (*oauth2.Token, error)

func (f forbiddenProductToken) Token() (*oauth2.Token, error) { return f() }
func useNoLiveToken(t *testing.T) forbiddenProductToken {
	return func() (*oauth2.Token, error) { t.Fatal("idle product called Google"); return nil, nil }
}
