//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

// Read-only viewing of a real Drive account is always separate from the
// generated writable test root. This adapter never has a mutation scope.
type personalHydration struct {
	client  *drive.Client
	account string
}

func (h personalHydration) Download(ctx context.Context, f drive.File) (io.ReadCloser, error) {
	if f.MimeType == drive.WorkspaceLinkMime {
		// A native Workspace document is a browser link, never a fabricated
		// editable/downloadable cloud blob. Generate it locally without HTTP.
		body, e := drive.WorkspaceLinkBytes(f.ID)
		if e != nil {
			return nil, e
		}
		sha := sha256.Sum256(body)
		md := md5.Sum(body)
		if f.Size == nil || *f.Size != int64(len(body)) ||
			f.SHA256 != hex.EncodeToString(sha[:]) || f.MD5 != hex.EncodeToString(md[:]) {
			return nil, drive.ErrRemoteChanged
		}
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	actual, e := h.client.AccountID(ctx)
	if e != nil {
		return nil, e
	}
	if actual != h.account {
		return nil, errors.New("My Drive account changed")
	}
	current, e := h.client.Metadata(ctx, f.ID)
	if e != nil {
		return nil, e
	}
	// A Google metadata-only update can advance Version without changing
	// the immutable content. Strong SHA-256, MD5, size, type and account
	// are the content fence; a version-only bump must not break Explorer.
	if current.Trashed || current.MimeType != f.MimeType || len(f.SHA256) != 64 ||
		current.SHA256 != f.SHA256 || current.MD5 != f.MD5 ||
		current.Size == nil || f.Size == nil || *current.Size != *f.Size || !current.Capabilities.CanDownload ||
		strings.HasPrefix(current.MimeType, "application/vnd.google-apps.") {
		return nil, drive.ErrRemoteChanged
	}
	return h.client.Download(ctx, current)
}

type MyDriveMountReport struct {
	Folders, Files, EmptyFiles, Unavailable, Projected, Moved, Deferred int
	RootReused, NoPrefetch, AccountBound, ReadOnly, LocalUnsynced       bool
	LocalRoot                                                           string
}

// Guarded My Drive metadata-only placement. Cloud writes do not exist in
// this code path. Never open the generated writable fixture's local state.
func CheckMyDriveMount(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (MyDriveMountReport, error) {
	appDir, e := AppStateDir()
	if e != nil {
		return MyDriveMountReport{}, e
	}
	return checkMyDriveMountAt(ctx, c, s, filepath.Join(filepath.Dir(appDir), "MyDriveReadOnly"))
}
func checkMyDriveMountAt(ctx context.Context, c *drive.Client, s *auth.WindowsStore, dir string) (out MyDriveMountReport, err error) {
	if err = workerAccount(ctx, c, s); err != nil {
		return
	}
	account, err := c.AccountID(ctx)
	if err != nil {
		return
	}
	id, err := c.MyDriveRoot(ctx)
	if err != nil {
		return
	}
	limits := drive.DefaultNamespaceLimits()
	desired, err := drive.BootstrapNamespace(ctx, c, id, limits)
	if err != nil {
		return
	}
	visible, _, e := visiblePersonalForAccount(dir, s, account, desired)
	if e != nil {
		return out, e
	}
	projected, e := drive.ProjectWorkspaceLinks(visible)
	if e != nil {
		return out, e
	}
	for _, n := range projected.Nodes {
		if n.File.MimeType == drive.FolderMime {
			out.Folders++
		} else if eligibleProjection(n) {
			out.Files++
			if n.File.Size != nil && *n.File.Size == 0 {
				out.EmptyFiles++
			}
		} else {
			out.Unavailable++
		}
	}
	// The caller selects only one of the validated HND-managed per-account
	// directories. Never infer scope from a user-supplied filesystem path.
	if e := os.MkdirAll(dir, 0700); e != nil {
		return out, e
	}
	if e := privateDir(dir); e != nil {
		return out, e
	}
	lease, e := acquirePreview(dir)
	if e != nil {
		return out, e
	}
	defer lease.Close()
	initial := false
	if _, e = os.Lstat(filepath.Join(dir, "applied.json")); errors.Is(e, os.ErrNotExist) {
		initial = true
		entries, re := os.ReadDir(dir)
		if re != nil {
			return out, re
		}
		for _, ent := range entries {
			if ent.Name() != "owner.lock" {
				return out, errors.New("incomplete My Drive mount retained for manual recovery")
			}
		}
	} else if e != nil {
		return out, e
	}
	// Save only under the current user's private local app directory.
	if e = drive.SaveNamespaceIndex(filepath.Join(dir, "desired.json"), account, desired, limits); e != nil {
		return out, e
	}
	p, e := openProjectionNamed(dir, account, projected, personalHydration{c, account}, initial, "My Drive (Read Only)")
	if e != nil {
		return out, e
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	out.LocalRoot = p.fs.path
	out.AccountBound = true
	out.RootReused = !initial
	// A viewing-only root may contain local edits made before this guard
	// existed. Keep that content accessible, but NEVER rewrite/reconcile
	// remote metadata on top of unuploaded local files.
	if warning := auditPersonalView(p); warning != nil {
		if !errors.Is(warning, ErrPersonalLocalUnsynced) {
			return out, warning
		}
		out.LocalUnsynced = true
		out.Deferred++
		out.NoPrefetch = true
		out.ReadOnly = true
		return out, nil
	}
	result, e := p.reconcile(projected, false)
	if e != nil {
		return out, e
	}
	out.Projected = result.Created
	out.Moved = result.Moved
	out.Deferred = result.Deferred + result.Retained + result.Unsupported
	// Never call capture, queue.drain or a mutation-scoped uploader for a
	// personal account in this mode. Native CFAPI callbacks are on-demand.
	out.NoPrefetch = p.fs.Fetches() == 0 && p.fs.provider.cache.Stats().Downloads == 0
	out.ReadOnly = true
	if !out.NoPrefetch {
		return out, errors.New("personal catalog was unexpectedly hydrated")
	}
	return
}
