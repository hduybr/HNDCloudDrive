//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

// Real My Drive integration is strictly read-only. Choose a small eligible
// binary by stable identity; neither filename, ID nor file content is logged.
type PersonalReadReport struct {
	ContentVerified, OfflineRead, OfflineReopened, SameRoot, NoUploadScope bool
	BytesVerified                                                          int64
	Downloads                                                              int
}

func CheckPersonalRead(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out PersonalReadReport, err error) {
	if _, err = CheckMyDriveMount(ctx, c, s); err != nil {
		return
	}
	account, err := c.AccountID(ctx)
	if err != nil {
		return
	}
	root, err := c.MyDriveRoot(ctx)
	if err != nil {
		return
	}
	appDir, err := AppStateDir()
	if err != nil {
		return
	}
	dir := filepath.Join(filepath.Dir(appDir), "MyDriveReadOnly")
	lease, err := acquirePreview(dir)
	if err != nil {
		return
	}
	defer lease.Close()
	desired, err := drive.LoadNamespaceIndex(filepath.Join(dir, "desired.json"), account, root, drive.DefaultNamespaceLimits())
	if err != nil {
		return
	}
	ids := make([]string, 0, len(desired.Nodes))
	for id, n := range desired.Nodes {
		if n.File.MimeType != drive.FolderMime && eligibleProjection(n) && n.File.Size != nil && *n.File.Size > 0 && *n.File.Size <= 2<<20 {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		return out, errors.New("no small eligible personal binary file; no personal content inspected")
	}
	id := ids[0]
	n := desired.Nodes[id]
	projected, e := drive.ProjectWorkspaceLinks(desired)
	if e != nil {
		return out, e
	}
	p, err := openProjectionNamed(dir, account, projected, personalHydration{c, account}, false, "My Drive (Read Only)")
	if err != nil {
		return
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	rootID := p.state.LocalRoot
	full, err := projectionPath(p.fs.path, p.state.Applied, id)
	if err != nil {
		return
	}
	before := p.fs.provider.cache.Stats().Downloads
	b, e := os.ReadFile(full)
	if e != nil {
		return out, e
	}
	hash := sha256.Sum256(b)
	if n.File.Size == nil || int64(len(b)) != *n.File.Size || hex.EncodeToString(hash[:]) != n.File.SHA256 {
		return out, errors.New("personal read-only hydration checksum mismatch")
	}
	out.BytesVerified = int64(len(b))
	out.ContentVerified = true
	out.Downloads = p.fs.provider.cache.Stats().Downloads - before
	p.fs.SetOffline(true)
	again, e := os.ReadFile(full)
	if e != nil || !sameBytesHash(again, n.File.SHA256) {
		return out, errors.Join(e, errors.New("personal cached content not readable offline"))
	}
	out.OfflineRead = true
	if e = p.fs.Disconnect(); e != nil {
		return out, e
	}
	next, e := openProjectionNamed(dir, account, projected, personalHydration{c, account}, false, "My Drive (Read Only)")
	if e != nil {
		return out, e
	}
	p = next
	p.fs.SetOffline(true)
	beforeOffline := p.fs.provider.cache.Stats().Downloads
	reopened, e := os.ReadFile(full)
	if e != nil || !sameBytesHash(reopened, n.File.SHA256) {
		return out, errors.Join(e, errors.New("offline reopened personal content mismatch"))
	}
	out.OfflineReopened = p.fs.provider.cache.Stats().Downloads == beforeOffline
	currentRoot, e := rootIdentity(p.fs.path)
	out.SameRoot = e == nil && currentRoot == rootID
	_, e = os.Lstat(filepath.Join(dir, "local-queue"))
	out.NoUploadScope = errors.Is(e, os.ErrNotExist)
	if !out.OfflineReopened || !out.SameRoot || !out.NoUploadScope {
		return out, errors.New("personal read-only recovery checks failed")
	}
	return
}
func sameBytesHash(b []byte, want string) bool {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]) == want
}
