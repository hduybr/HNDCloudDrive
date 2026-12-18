//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type PersonalFeedReport struct {
	NewFolderFound, NewFileFound, ProjectionUpdated, NoPrefetch, OnDemandRead, OfflineRead, SameRoot, NoUpload bool
	Polls                                                                                                      int
}

// Live change feed exercised only by creating a fresh uniquely generated
// HND test folder/file. Existing user My Drive files are neither read nor
// modified. The real CFAPI projection receives remote adds after mount.
func CheckPersonalFeed(ctx context.Context, c *drive.Client, s *auth.WindowsStore) (out PersonalFeedReport, err error) {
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
	stateDir, err := AppStateDir()
	if err != nil {
		return
	}
	dir := filepath.Join(filepath.Dir(stateDir), "MyDriveReadOnly")
	lease, err := acquirePreview(dir)
	if err != nil {
		return
	}
	defer lease.Close()
	limits := drive.DefaultNamespaceLimits()
	desired, err := drive.LoadNamespaceIndex(filepath.Join(dir, "desired.json"), account, root, limits)
	if err != nil {
		return
	}
	projectedCatalog, e := drive.ProjectWorkspaceLinks(desired)
	if e != nil {
		return out, e
	}
	p, err := openProjectionNamed(dir, account, projectedCatalog, personalHydration{c, account}, false, "My Drive (Read Only)")
	if err != nil {
		return
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	rootIdentityBefore := p.state.LocalRoot
	scope, err := drive.NewMutationScope(ctx, c)
	if err != nil {
		return
	}
	id, err := scope.Reserve(ctx)
	if err != nil {
		return
	}
	const body = "This generated folder verifies live read-only Google Drive changes."
	created, err := scope.Apply(ctx, drive.NamespaceMutation{
		Kind: "create", ID: id, Parent: scope.Root.ID, Name: "Live-feed-fixture.txt",
		Size: int64(len(body)), SHA256: namespaceHash(body),
	}, []byte(body))
	if err != nil {
		return
	}
	deadline := time.Now().Add(65 * time.Second)
	for {
		next, _, e := drive.PollNamespace(ctx, c, desired, limits)
		if e != nil {
			return out, e
		}
		desired = next
		out.Polls++
		_, out.NewFolderFound = next.Nodes[scope.Root.ID]
		_, out.NewFileFound = next.Nodes[id]
		if out.NewFolderFound && out.NewFileFound {
			break
		}
		if time.Now().After(deadline) {
			return out, errors.New("real My Drive change feed did not reach isolated fixture")
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(600 * time.Millisecond):
		}
	}
	if e := drive.SaveNamespaceIndex(filepath.Join(dir, "desired.json"), account, desired, limits); e != nil {
		return out, e
	}
	projectedNext, e := drive.ProjectWorkspaceLinks(desired)
	if e != nil {
		return out, e
	}
	report, e := p.reconcile(projectedNext, false)
	if e != nil {
		return out, e
	}
	out.ProjectionUpdated = report.Created >= 2
	if !out.ProjectionUpdated {
		return out, errors.New("live personal CFAPI additions not projected")
	}
	out.NoPrefetch = p.fs.Fetches() == 0 && p.fs.provider.cache.Stats().Downloads == 0
	if !out.NoPrefetch {
		return out, errors.New("live feed unexpectedly hydrated personal data")
	}
	full, e := projectionPath(p.fs.path, p.state.Applied, id)
	if e != nil {
		return out, e
	}
	b, e := os.ReadFile(full)
	if e != nil || string(b) != body || created.File.ID != id {
		p.fs.provider.mu.Lock()
		cause := p.fs.provider.firstErr
		p.fs.provider.mu.Unlock()
		meta, metaErr := c.Metadata(ctx, id)
		origin := desired.Nodes[id].File
		versionMatch := metaErr == nil && meta.Version == origin.Version
		shaMatch := metaErr == nil && meta.SHA256 == origin.SHA256
		md5Match := metaErr == nil && meta.MD5 == origin.MD5
		sizeMatch := metaErr == nil && meta.Size != nil && origin.Size != nil && *meta.Size == *origin.Size
		return out, errors.Join(e, fmt.Errorf("live on-demand read deferred: provider=%v version=%t sha=%t md5=%t size=%t metadataFetchErr=%v", cause, versionMatch, shaMatch, md5Match, sizeMatch, metaErr))
	}
	out.OnDemandRead = true
	p.fs.SetOffline(true)
	b, e = os.ReadFile(full)
	if e != nil || string(b) != body {
		return out, errors.Join(e, errors.New("live feed offline file lost"))
	}
	out.OfflineRead = true
	actual, e := rootIdentity(p.fs.path)
	if e != nil {
		return out, e
	}
	out.SameRoot = actual == rootIdentityBefore
	_, e = os.Lstat(filepath.Join(dir, "local-queue"))
	out.NoUpload = errors.Is(e, os.ErrNotExist)
	if !out.SameRoot || !out.NoUpload {
		return out, errors.New("live personal read-only scope changed")
	}
	return
}
