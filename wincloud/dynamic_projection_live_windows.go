//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type DynamicProjectionReport struct {
	Cloud                                                                                  drive.NamespaceIndexLiveReport
	Created, Moved, Retained, Recovered                                                    int
	RootID                                                                                 uint64
	RootReused, NoPrefetch, ReadVerified, OfflineVerified, DirtyRetained, OccupiedRetained bool
}

func CheckDynamicProjection(ctx context.Context, c *drive.Client, store *auth.WindowsStore) (out DynamicProjectionReport, err error) {
	if err = workerAccount(ctx, c, store); err != nil {
		return
	}
	var p *dynamicProjection
	var childID, oldPath, body string
	defer func() {
		if p != nil {
			err = errors.Join(err, p.fs.Disconnect())
		}
	}()
	observe := func(stage, dir, account string, index drive.NamespaceIndex) error {
		switch stage {
		case "init":
			var e error
			p, e = openProjection(dir, account, index, c, true)
			if e != nil {
				return e
			}
			out.RootID = p.state.LocalRoot
		case "entered":
			// Simulate a durable intent left after CfCreatePlaceholders succeeded
			// but before the applied ledger commit. Reopen the same registered root.
			if _, e := p.reconcile(index, true); !errors.Is(e, errProjectionCheckpoint) {
				return errors.Join(e, errors.New("missing create checkpoint"))
			}
			if e := p.fs.Disconnect(); e != nil {
				return e
			}
			p = nil
			next, e := openProjection(dir, account, index, c, false)
			if e != nil {
				return e
			}
			p = next
			if p.state.Pending != nil || len(p.state.Applied.Nodes) != 1 {
				return errors.New("interrupted create not recovered")
			}
			out.Recovered = 1
			result, e := p.reconcile(index, false)
			if e != nil {
				return e
			}
			out.Created = result.Created + 1
			if out.Created != 3 || p.fs.Fetches() != 0 || p.fs.provider.cache.Stats().Downloads != 0 {
				return errors.New("dynamic additions or deferred hydration not verified")
			}
			out.NoPrefetch = true
			for id, n := range index.Nodes {
				if n.File.MimeType != drive.FolderMime {
					childID = id
				}
			}
			if childID == "" {
				return errors.New("dynamic child missing")
			}
			oldPath, e = projectionPath(p.fs.path, index, childID)
			if e != nil {
				return e
			}
			b, e := os.ReadFile(oldPath)
			if e != nil || namespaceHash(string(b)) != index.Nodes[childID].File.SHA256 {
				return errors.Join(e, p.fs.FetchError(), errors.New("dynamic hydration failed"))
			}
			body = string(b)
			out.ReadVerified = true
		case "renamed":
			// A local regular-file/directory collision must never be replaced.
			var folder drive.NamespaceNode
			for _, n := range index.Nodes {
				if n.Parent == index.RootID {
					folder = n
				}
			}
			occupied := filepath.Join(p.fs.path, folder.LocalName)
			if e := os.Mkdir(occupied, 0700); e != nil {
				return e
			}
			marker := filepath.Join(occupied, "keep.txt")
			if e := os.WriteFile(marker, []byte("local only"), 0600); e != nil {
				return e
			}
			result, e := p.reconcile(index, false)
			if e != nil {
				return e
			}
			b, e := os.ReadFile(marker)
			if e != nil || string(b) != "local only" || result.Moved != 0 || result.Deferred == 0 {
				return errors.New("occupied path was not retained")
			}
			out.OccupiedRetained = true
			// Move the test-owned collision outside the workspace; keep its bytes.
			if e = os.Rename(occupied, filepath.Join(dir, "retained-collision")); e != nil {
				return e
			}
			if _, e = p.reconcile(index, true); !errors.Is(e, errProjectionCheckpoint) {
				return errors.Join(e, errors.New("missing rename checkpoint"))
			}
			if e = p.fs.Disconnect(); e != nil {
				return e
			}
			p = nil
			next, e := openProjection(dir, account, index, c, false)
			if e != nil {
				return e
			}
			p = next
			out.Recovered++
			if p.state.Pending != nil {
				return errors.New("interrupted rename not recovered")
			}
			out.Moved = 1
			current, e := projectionPath(p.fs.path, p.state.Applied, childID)
			if e != nil {
				return e
			}
			if oldPath == current {
				return errors.New("descendant path did not change")
			}
			if present, e := pathExists(oldPath); e != nil || present {
				return errors.New("old child path remained")
			}
			p.fs.SetOffline(true)
			b, e = os.ReadFile(current)
			if e != nil || string(b) != body {
				return errors.New("renamed offline file not retained")
			}
			out.OfflineVerified = true
			// A local edit is deliberately left in the workspace while its
			// cloud subtree departs. Departure does not authorize deletion.
			if e = workerWrite(current, "local unacknowledged edit"); e != nil {
				return e
			}
			oldPath = current
		case "departed":
			result, e := p.reconcile(index, false)
			if e != nil {
				return e
			}
			out.Retained = result.Retained
			b, e := os.ReadFile(oldPath)
			if e != nil || string(b) != "local unacknowledged edit" || out.Retained != 3 {
				return errors.New("departed local edit lost")
			}
			out.DirtyRetained = true
			out.RootReused = p.state.LocalRoot == out.RootID
			if !out.RootReused {
				return errors.New("sync root replaced")
			}
		}
		return nil
	}
	out.Cloud, err = c.CheckNamespaceIndexObserved(ctx, observe)
	return
}
