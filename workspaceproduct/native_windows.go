//go:build windows

package workspaceproduct

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/oauth2"
	"hnd/clouddrive/journal"
	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
)

type NativeWorkspace struct {
	RequireExtensionForAutoEnrollment bool                      // Desktop indexed owner mitigation for anonymous editor save files.
	RemoteIndex                       *gdrive.ProductIndexState // Explicit opt-in, never inferred by scanning Drive.
	AllowIndexedEnrollment            bool                      // Set only for the designated device for this anchor.
	// All directories are app-created private NTFS state, never the Files
	// directory or a folder supplied by the user.
	StateDir, StateKey, RegistryDir, RegistryKey, RemoteDir, RemoteKey string
	Local                                                              *workspace.ProductLocal
	Anchor                                                             *gdrive.TrialState
	Source                                                             oauth2.TokenSource
}

func BuildNativeCoordinator(n NativeWorkspace) (*Coordinator, error) {
	if n.Local == nil || n.Anchor == nil || n.Source == nil {
		return nil, ErrScope
	}
	anchor := n.Anchor.Binding()
	if anchor.Scope.Document != gdrive.WorkspaceIndexDocument || anchor.PermissionID == "" {
		return nil, ErrScope
	}
	dirs := []struct{ path, key string }{{n.StateDir, n.StateKey}, {n.RegistryDir, n.RegistryKey}, {n.RemoteDir, n.RemoteKey}}
	seen := map[string]bool{n.Local.LocalRootKey(): true}
	for _, d := range dirs {
		key, err := workspace.GuardedLocalRootKey(d.path)
		if err != nil || key != d.key || seen[key] {
			return nil, ErrScope
		}
		seen[key] = true
	}
	account := fmt.Sprintf("%x", sha256.Sum256([]byte(anchor.PermissionID)))
	lease := NTFSLease{Dir: n.StateDir, RootKey: n.StateKey}
	registry := NTFSRegistry{Dir: n.RegistryDir, Key: n.RegistryKey}
	if n.RemoteIndex != nil {
		if _, e := n.RemoteIndex.Load(); e != nil {
			return nil, e
		}
	}
	if e := checkNativeIndexMode(n, anchor, lease, registry); e != nil {
		return nil, e
	}
	var active Registry = registry
	var indexed *indexedNativeRegistry
	if n.RemoteIndex != nil {
		indexed = &indexedNativeRegistry{Native: n, Anchor: anchor, Local: registry}
		active = indexed
	}
	return New(Config{
		WorkspaceID: anchor.Scope.Workspace, RootKey: n.Local.LocalRootKey(), AccountKey: account,
		Scanner: NTFSScanner{Dir: n.Local.WorkDir(), RootKey: n.Local.LocalRootKey()}, Registry: active, Acquire: lease.Acquire,
		RemoteDiscoveryOnly:               indexed != nil && !n.AllowIndexedEnrollment,
		RequireExtensionForAutoEnrollment: indexed != nil && n.AllowIndexedEnrollment && n.RequireExtensionForAutoEnrollment,
		Open: func(ctx context.Context, d Document) (*Endpoint, error) {
			// Re-pin private state for each network/file opening, even after the
			// coordinator has passed its own inventory preflight.
			_, state, done, e := workspace.LockGuardedNTFSDirectory(n.RemoteDir)
			if e != nil {
				return nil, e
			}
			defer done()
			if state != n.RemoteKey {
				return nil, ErrScope
			}
			if _, e = n.Anchor.LoadCatalog(); e != nil {
				return nil, e
			}
			var p *gdrive.SealedDocument
			maySeed := true
			if indexed == nil {
				if _, e = os.Lstat(filepath.Join(n.RemoteDir, indexedFactoryMark)); !os.IsNotExist(e) {
					return nil, ErrScope
				}
				p, e = gdrive.OpenSealedDocument(ctx, n.Source, n.RemoteDir, anchor, d.Key, true)
			} else {
				p, maySeed, e = indexed.open(ctx, d)
			}
			if e != nil {
				return nil, e
			}
			b := workspace.LedgerBinding{Scope: p.Binding().Scope, AccountKey: account, FolderID: p.Binding().FolderID, LocalRootKey: n.Local.LocalRootKey()}
			loc, e := n.Local.OpenRegisteredDocument(d.Name, b)
			if e != nil {
				return nil, e
			}
			dir := filepath.Join(n.StateDir, "work-"+d.Key)
			e = os.Mkdir(dir, 0700)
			if e != nil && !os.IsExist(e) {
				return nil, e
			}
			_, _, release, e := workspace.LockGuardedNTFSDirectory(dir)
			if e != nil {
				return nil, e
			}
			defer release()
			journalDir, intentDir := filepath.Join(dir, "journal"), filepath.Join(dir, "intents")
			for _, child := range []string{journalDir, intentDir} {
				if e = os.Mkdir(child, 0700); e != nil && !os.IsExist(e) {
					return nil, e
				}
				_, _, closeChild, e := workspace.LockGuardedNTFSDirectory(child)
				if e != nil {
					return nil, e
				}
				defer closeChild()
			}
			j, e := journal.Open(journalDir)
			if e != nil {
				return nil, e
			}
			return &Endpoint{Binding: b, RequireRemoteBootstrap: !maySeed, Local: loc, Provider: p, Journal: j, IntentDir: intentDir}, nil
		},
	})
}
