//go:build windows

package gdrive

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"golang.org/x/oauth2"
	"hnd/clouddrive/workspace"
)

// SealedDocument couples a verified provider to its durable, exact catalog.
type SealedDocument struct {
	adapter *Adapter
	state   *TrialState
}

func (d *SealedDocument) Catalog(ctx context.Context) (workspace.Catalog, error) {
	return d.adapter.CatalogWithCheckpoint(ctx, d.state.SaveCatalog)
}

// OpenSealedDocument is for an app-owned NTFS registry under an exclusive
// workspace owner. A document directory is named by the validated stable key.
// Create is caller intent to enroll one specific new app-owned document.
// Absence and invalid existing state are deliberately separate.
func OpenSealedDocument(ctx context.Context, src oauth2.TokenSource, registry string, anchor Binding, key string, create bool) (*SealedDocument, error) {
	return openSealedDocument(ctx, src, registry, anchor, key, create, http.DefaultTransport)
}

func openSealedDocument(ctx context.Context, src oauth2.TokenSource, registry string, anchor Binding, key string, create bool, rt http.RoundTripper) (*SealedDocument, error) {
	if src == nil || !validBinding(anchor) || anchor.Scope.Document != WorkspaceIndexDocument || !sha.MatchString(key) {
		return nil, ErrEnrollment
	}
	_, _, release, err := workspace.LockGuardedNTFSDirectory(registry)
	if err != nil {
		return nil, ErrEnrollment
	}
	defer release()
	dir := filepath.Join(registry, key)
	expected := workspace.Scope{Workspace: anchor.Scope.Workspace, Document: key}
	var state *TrialState
	var b DocumentFolder
	created := false
	_, err = os.Lstat(dir)
	switch {
	case err == nil:
		state, err = OpenTrialState(dir, expected, anchor.PermissionID)
		if err != nil {
			return nil, err
		}
		b = DocumentFolder{Anchor: anchor, Document: state.Binding()}
	case errors.Is(err, os.ErrNotExist) && create:
		b, err = prepareDocumentFolder(ctx, src, anchor, key, rt)
		if err != nil {
			return nil, err
		}
		state, err = CreateTrialState(dir, b.Document)
		created = err == nil
		if err != nil {
			return nil, err
		}
	default:
		return nil, ErrEnrollment
	}
	// Restore first. A missing/tampered checkpoint must never be interpreted as
	// authorization to re-create a lost remote folder.
	observed, err := state.LoadCatalog()
	if err != nil {
		return nil, err
	}
	a, err := openDocumentFolder(ctx, src, b, rt, created)
	if err != nil {
		return nil, err
	}
	if err = a.RestoreCatalog(observed); err != nil {
		return nil, err
	}
	return &SealedDocument{adapter: a, state: state}, nil
}

func (d *SealedDocument) Reserve(ctx context.Context, s workspace.Scope) (string, error) {
	return d.adapter.Reserve(ctx, s)
}
func (d *SealedDocument) Create(ctx context.Context, r workspace.Revision, p io.Reader) error {
	return d.adapter.Create(ctx, r, p)
}
func (d *SealedDocument) Read(ctx context.Context, s workspace.Scope, id string) (workspace.Revision, io.ReadCloser, error) {
	return d.adapter.Read(ctx, s, id)
}
func (d *SealedDocument) BindPendingRevision(r workspace.Revision) error {
	return d.adapter.BindPendingRevision(r)
}
func (d *SealedDocument) Binding() Binding { return d.state.Binding() }
