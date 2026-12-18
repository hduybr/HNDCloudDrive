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
	"hnd/clouddrive/journal"
)

type ProjectionWriterReport struct {
	CloudFolder, LocalFixture                                                                         string
	Folders, Files, Updates, Moves, Retained, Replay                                                  int
	OfflineIntent, SnapshotReopened, SameID, RemoteReflected, ConflictRetained, TrashVerified, NoEcho bool
	ElapsedMillis                                                                                     int64
}

func CheckProjectionWriter(ctx context.Context, c *drive.Client, store *auth.WindowsStore) (out ProjectionWriterReport, err error) {
	if err = workerAccount(ctx, c, store); err != nil {
		return
	}
	start := time.Now()
	defer func() { out.ElapsedMillis = time.Since(start).Milliseconds() }()
	account, err := c.AccountID(ctx)
	if err != nil {
		return
	}
	scope, err := drive.NewMutationScope(ctx, c)
	if err != nil {
		return
	}
	out.CloudFolder = scope.Root.Name
	desired, err := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return
	}
	dir, err := os.MkdirTemp("", "hnd-projection-writer-")
	if err != nil {
		return
	}
	out.LocalFixture = dir
	p, err := openProjection(dir, account, desired, c, true)
	if err != nil {
		return
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	syncOne := func(kind string, replay bool) (drive.NamespaceNode, error) {
		staged, e := p.captureLocal()
		if e != nil || !staged {
			return drive.NamespaceNode{}, errors.Join(e, fmt.Errorf("expected local %s intent", kind))
		}
		i, e := p.loadLocal()
		if e != nil || i.Mutation.Kind != kind {
			return drive.NamespaceNode{}, errors.Join(e, fmt.Errorf("expected %s, got %s", kind, i.Mutation.Kind))
		}
		n, e := p.applyLocal(ctx, scope, replay)
		if e != nil {
			return n, fmt.Errorf("apply %s: %w", kind, e)
		}
		if replay {
			out.Replay++
		}
		return n, nil
	}
	refresh := func() error {
		next, _, e := drive.PollNamespace(ctx, c, desired, drive.DefaultNamespaceLimits())
		if e != nil {
			return e
		}
		if e = drive.SaveNamespaceIndex(filepath.Join(dir, "desired.json"), account, next, drive.DefaultNamespaceLimits()); e != nil {
			return e
		}
		desired = next
		p.source.allow(next)
		return nil
	}
	root := p.fs.path
	a := filepath.Join(root, "A")
	b := filepath.Join(root, "B")
	if err = os.Mkdir(a, 0700); err != nil {
		return
	}
	if err = os.Mkdir(b, 0700); err != nil {
		return
	}
	folderA, err := syncOne("create", true)
	if err != nil {
		return
	}
	out.Folders++
	folderB, err := syncOne("create", true)
	if err != nil {
		return
	}
	out.Folders++
	if folderA.File.Name != "A" || folderB.File.Name != "B" {
		return out, errors.New("directory identity mismatch")
	}
	file := filepath.Join(a, "first.txt")
	original := "offline creation snapshot"
	if err = os.WriteFile(file, []byte(original), 0600); err != nil {
		return
	}
	// Stage with no cloud calls, then reload the durable intent.
	if staged, e := p.captureLocal(); e != nil || !staged {
		return out, errors.Join(e, errors.New("offline create not captured"))
	}
	out.OfflineIntent = true
	i, err := p.loadLocal()
	if err != nil {
		return
	}
	if i.Mutation.ID != "" || string(i.Data) != original || i.Mutation.Kind != "create" {
		return out, errors.New("offline snapshot mismatch")
	}
	out.SnapshotReopened = true
	first, err := p.applyLocal(ctx, scope, true)
	if err != nil {
		return
	}
	out.Files++
	out.Replay++
	edited := "edited native payload"
	if err = workerWrite(file, edited); err != nil {
		return
	}
	updated, err := syncOne("update", true)
	if err != nil {
		return
	}
	out.Updates++
	if updated.File.ID != first.File.ID || updated.File.SHA256 != namespaceHash(edited) {
		return out, errors.New("update identity or checksum mismatch")
	}
	renamed := filepath.Join(a, "renamed.txt")
	if err = os.Rename(file, renamed); err != nil {
		return
	}
	renamedNode, err := syncOne("move", true)
	if err != nil {
		return
	}
	out.Moves++
	moved := filepath.Join(b, "renamed.txt")
	if err = os.Rename(renamed, moved); err != nil {
		return
	}
	movedNode, err := syncOne("move", true)
	if err != nil {
		return
	}
	out.Moves++
	out.SameID = renamedNode.File.ID == first.File.ID && movedNode.File.ID == first.File.ID && movedNode.Parent == folderB.File.ID
	if !out.SameID {
		return out, errors.New("local rename/move identity changed")
	}
	// Create another binary remotely within the same generated scope; the
	// existing dynamic projection must apply it without local echo.
	remoteBody := []byte("remote new payload")
	id, err := scope.Reserve(ctx)
	if err != nil {
		return
	}
	remote, err := scope.Apply(ctx, drive.NamespaceMutation{Kind: "create", ID: id, Parent: folderA.File.ID, Name: "remote.txt", Size: int64(len(remoteBody)), SHA256: namespaceHash(string(remoteBody))}, remoteBody)
	if err != nil {
		return
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err = refresh(); err != nil {
			return
		}
		if _, ok := desired.Nodes[id]; ok && len(desired.Nodes) >= 4 {
			break
		}
		if time.Now().After(deadline) {
			return out, errors.New("dynamic feed visibility timeout")
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	if _, err = p.reconcile(desired, false); err != nil {
		return
	}
	bytes, err := os.ReadFile(filepath.Join(a, "remote.txt"))
	if err != nil {
		return
	}
	if string(bytes) != string(remoteBody) || remote.File.ID != id {
		return out, errors.New("remote projection not verified")
	}
	out.RemoteReflected = true
	if staged, e := p.captureLocal(); e != nil || staged {
		return out, errors.Join(e, errors.New("unexpected local echo"))
	}
	out.NoEcho = true
	// Explicit conditional trash of the remotely created test file. Local
	// acknowledged bytes remain at their existing path and in cache.
	if _, err = scope.Trash(ctx, remote, remoteBody); err != nil {
		return
	}
	out.TrashVerified = true
	if data, e := os.ReadFile(filepath.Join(a, "remote.txt")); e != nil || string(data) != string(remoteBody) {
		return out, errors.New("trash lost local snapshot")
	}
	// Stage a conflicting local edit, then independently modify the remote
	// file. A stale baseline must not overwrite the competing cloud bytes.
	localConflict := "local unsynchronized content"
	remoteConflict := []byte("independent cloud content")
	if err = workerWrite(moved, localConflict); err != nil {
		return
	}
	if staged, e := p.captureLocal(); e != nil || !staged {
		return out, errors.Join(e, errors.New("local conflict intent missing"))
	}
	competing, err := scope.Apply(ctx, drive.NamespaceMutation{Kind: "update", ID: first.File.ID, Parent: folderB.File.ID, Name: "renamed.txt", Before: movedNode, Size: int64(len(remoteConflict)), SHA256: namespaceHash(string(remoteConflict))}, remoteConflict)
	if err != nil {
		return
	}
	if _, e := p.applyLocal(ctx, scope, false); !errors.Is(e, journal.ErrConflict) {
		return out, errors.Join(e, errors.New("stale write was not rejected"))
	}
	pending, err := p.loadLocal()
	if err != nil {
		return
	}
	if string(pending.Data) != localConflict || pending.Mutation.Before.File.ID != first.File.ID {
		return out, errors.New("conflict intent not retained")
	}
	actual, err := c.Metadata(ctx, first.File.ID)
	if err != nil {
		return
	}
	if actual.SHA256 != competing.File.SHA256 {
		return out, errors.New("competing remote payload overwritten")
	}
	local, err := os.ReadFile(moved)
	if err != nil {
		return
	}
	if string(local) != localConflict {
		return out, errors.New("local conflict lost")
	}
	out.ConflictRetained = true
	out.Retained = 2
	return
}
