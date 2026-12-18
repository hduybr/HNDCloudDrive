//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
)

type StageOneReport struct {
	CloudFolder, Workspace                                                                                                                                  string
	Bytes, ReclaimedBytes, RejectedRequests                                                                                                                 int64
	OfflineCaptured, Recovered, Applied, ConflictCopies                                                                                                     int
	StreamedSnapshot, SameRoot, NetworkRecovered, LargeCreate, LargeEditPreserved, OriginalRetained, StreamHydration, TrashRestored, QuotaProtected, NoEcho bool
	ElapsedMillis                                                                                                                                           int64
}

func writeAcceptanceLarge(path string, size int64, existing bool) (string, error) {
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if existing {
		flags = os.O_WRONLY | os.O_TRUNC
	}
	f, e := os.OpenFile(path, flags, 0600)
	if e != nil {
		return "", e
	}
	h := sha256.New()
	n, e := io.CopyN(io.MultiWriter(f, h), rand.Reader, size)
	if e == nil && n != size {
		e = io.ErrUnexpectedEOF
	}
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	return hex.EncodeToString(h.Sum(nil)), e
}
func verifyAcceptanceFile(path string, size int64, want string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	if e != nil || n != size || hex.EncodeToString(h.Sum(nil)) != want {
		return errors.Join(e, errors.New("acceptance file digest mismatch"))
	}
	return nil
}
func CheckStageOne(ctx context.Context, original *drive.Client, s *auth.WindowsStore) (out StageOneReport, err error) {
	start := time.Now()
	defer func() { out.ElapsedMillis = time.Since(start).Milliseconds() }()
	c, gate := original.WithFixtureNetworkGate()
	if err = workerAccount(ctx, c, s); err != nil {
		return
	}
	account, err := c.AccountID(ctx)
	if err != nil {
		return
	}
	scope, err := drive.NewMutationScope(ctx, c)
	if err != nil {
		return
	}
	out.CloudFolder = scope.Root.Name
	dir, err := os.MkdirTemp("", "hnd-stage-one-")
	if err != nil {
		return
	}
	lease, err := acquirePreview(dir)
	if err != nil {
		return
	}
	defer lease.Close()
	desired, err := drive.BootstrapNamespace(ctx, c, scope.Root.ID, drive.DefaultNamespaceLimits())
	if err != nil {
		return
	}
	if err = saveQueueEnrollment(dir, s, account, scope); err != nil {
		return
	}
	if err = drive.SaveNamespaceIndex(filepath.Join(dir, "desired.json"), account, desired, drive.DefaultNamespaceLimits()); err != nil {
		return
	}
	p, err := openProjection(dir, account, desired, unifiedHydration{c, scope, account}, true)
	if err != nil {
		return
	}
	rootID := p.state.LocalRoot
	if err = p.fs.Disconnect(); err != nil {
		return
	}
	w, err := openUnified(dir, c, s)
	if err != nil {
		return
	}
	defer func() {
		if w != nil {
			err = errors.Join(err, w.p.fs.Disconnect())
		}
	}()
	out.Workspace = w.p.fs.path
	const size int64 = 20*1024*1024 + 123
	out.Bytes = size
	const name = "streamed.bin"
	const smallName = "recoverable.txt"
	const smallBody = "reversible trash snapshot"
	full := filepath.Join(w.p.fs.path, name)
	gate.Offline.Store(true)
	digest, err := writeAcceptanceLarge(full, size, false)
	if err != nil {
		return
	}
	if err = createUnifiedFile(filepath.Join(w.p.fs.path, smallName), smallBody); err != nil {
		return
	}
	fatal, transient := w.cycle(ctx, true, true, false)
	if fatal != nil || transient == nil || gate.Rejected.Load() == 0 {
		return out, errors.Join(fatal, errors.New("network gate did not interrupt worker"))
	}
	jobs, err := w.q.pending()
	if err != nil || len(jobs) != 2 {
		return out, errors.Join(err, errors.New("offline multi-file queue incomplete"))
	}
	for _, job := range jobs {
		if job.Intent.Mutation.Name == name {
			i := job.Intent
			if i.Payload == "" || len(i.Data) != 0 || i.Mutation.Size != size || i.Mutation.SHA256 != digest {
				return out, errors.New("large capture was not disk backed")
			}
			snap, e := w.p.openPayload(i)
			if e != nil {
				return out, e
			}
			got, e := hashStableProjection(snap, size)
			snap.Close()
			if e != nil || got != digest {
				return out, errors.New("immutable disk snapshot mismatch")
			}
			out.StreamedSnapshot = true
		}
	}
	if !out.StreamedSnapshot {
		return out, errors.New("large snapshot missing")
	}
	out.OfflineCaptured = len(jobs)
	out.RejectedRequests = gate.Rejected.Load()
	if err = w.p.fs.Disconnect(); err != nil {
		return
	}
	w = nil
	next, e := openUnified(dir, c, s)
	if e != nil {
		return out, e
	}
	w = next
	out.SameRoot = w.p.state.LocalRoot == rootID
	jobs, err = w.q.pending()
	if err != nil || len(jobs) != 2 || !out.SameRoot {
		return out, errors.New("queue not recovered offline")
	}
	out.Recovered = len(jobs)
	gate.Offline.Store(false)
	fatal, transient = w.cycle(ctx, true, true, false)
	if fatal != nil || transient != nil {
		return out, errors.Join(fatal, transient)
	}
	big, ok := w.nodeByName(name)
	if !ok || big.File.SHA256 != digest {
		return out, errors.New("streamed creation not acknowledged")
	}
	small, ok := w.nodeByName(smallName)
	if !ok || small.File.SHA256 != namespaceHash(smallBody) {
		return out, errors.New("independent file not acknowledged")
	}
	if w.report.Pending != 0 || w.report.Applied != 2 {
		return out, errors.New("recovered uploads not drained")
	}
	out.Applied = w.report.Applied
	out.LargeCreate = true
	out.NetworkRecovered = true
	if err = verifyAcceptanceFile(full, size, digest); err != nil {
		return
	}
	newDigest, err := writeAcceptanceLarge(full, size, true)
	if err != nil {
		return
	}
	if newDigest == digest {
		return out, errors.New("edited fixture digest unchanged")
	}
	const cloudBody = "independent remote version of large file"
	remoteBytes := []byte(cloudBody)
	// Only the newly generated test file may be written here. Google v2
	// conditional ETags can advance after initial upload even when content
	// has not changed. Re-read the *actual remote version* and retry only
	// while the immutable original bytes/ID still match exactly; never
	// retry a true content conflict or weaken the server If-Match guard.
	var competing drive.NamespaceNode
	for attempt := 0; attempt < 4; attempt++ {
		fresh, refreshErr := c.Metadata(ctx, big.File.ID)
		if refreshErr != nil {
			return out, refreshErr
		}
		if fresh.Trashed || fresh.SHA256 != digest || fresh.Size == nil || *fresh.Size != size || fresh.MimeType != big.File.MimeType || fresh.Name != big.File.Name {
			return out, errors.New("generated test baseline content changed; refusing remote overwrite")
		}
		before := big
		before.File = fresh
		competing, err = w.scope.Apply(ctx, drive.NamespaceMutation{Kind: "update", ID: big.File.ID, Parent: big.Parent, Name: big.File.Name, Before: before, Size: int64(len(remoteBytes)), SHA256: namespaceHash(cloudBody)}, remoteBytes)
		if err == nil {
			break
		}
		if !errors.Is(err, journal.ErrConflict) || attempt == 3 {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(180 * time.Millisecond):
		}
	}
	fatal, transient = w.cycle(ctx, true, true, false)
	if fatal != nil || transient != nil {
		return out, errors.Join(fatal, transient)
	}
	jobs, err = w.q.pending()
	if err != nil || len(jobs) != 1 {
		return out, errors.Join(err, errors.New("large conflict record missing"))
	}
	i := jobs[0].Intent
	if i.HoldReason != "conflict" || i.ConflictAck == nil || i.ConflictCopy == nil || i.Payload == "" || i.Mutation.ID != big.File.ID || i.Mutation.SHA256 != newDigest || i.ConflictAck.File.SHA256 != newDigest {
		return out, errors.New("large edit conflict copy not acknowledged")
	}
	copyNode := *i.ConflictAck
	if copyNode.File.ID == big.File.ID {
		return out, errors.New("unsafe overwrite")
	}
	current, err := c.Metadata(ctx, big.File.ID)
	if err != nil || current.SHA256 != competing.File.SHA256 {
		return out, errors.New("remote version overwritten")
	}
	out.OriginalRetained = true
	if err = verifyAcceptanceFile(full, size, newDigest); err != nil {
		return
	}
	snap, err := w.p.openPayload(i)
	if err != nil {
		return
	}
	got, err := hashStableProjection(snap, size)
	snap.Close()
	if err != nil || got != newDigest {
		return out, errors.New("large conflict payload missing")
	}
	out.LargeEditPreserved = true
	out.ConflictCopies = 1
	deadline := time.Now().Add(25 * time.Second)
	for {
		if _, ok = w.p.state.Applied.Nodes[copyNode.File.ID]; ok {
			break
		}
		if time.Now().After(deadline) {
			return out, errors.New("conflict copy projection missing")
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
		fatal, transient = w.cycle(ctx, false, true, false)
		if fatal != nil || transient != nil {
			return out, errors.Join(fatal, transient)
		}
	}
	projected := w.p.state.Applied.Nodes[copyNode.File.ID]
	projectedPath, err := projectionPath(w.p.fs.path, w.p.state.Applied, copyNode.File.ID)
	if err != nil {
		return
	}
	info, err := w.p.inspect(projectedPath, projected, true)
	if err != nil || !info.partial || info.onDisk != 0 {
		return out, errors.New("large conflict copy prefetched")
	}
	fetches := w.p.fs.Fetches()
	if err = verifyAcceptanceFile(projectedPath, size, newDigest); err != nil {
		return out, errors.Join(err, w.p.fs.FetchError())
	}
	if w.p.fs.Fetches() <= fetches {
		return out, errors.New("large CFAPI transfer not observed")
	}
	out.StreamHydration = true
	w.p.fs.SetOffline(true)
	if err = verifyAcceptanceFile(projectedPath, size, newDigest); err != nil {
		return
	}
	w.p.fs.SetOffline(false)
	if _, err = w.scope.Trash(ctx, small, []byte(smallBody)); err != nil {
		return
	}
	restored, err := w.scope.RestoreTrash(ctx, small, []byte(smallBody))
	if err != nil || restored.Trashed || restored.ID != small.File.ID || restored.SHA256 != small.File.SHA256 {
		return out, errors.Join(err, errors.New("trash restoration not verified"))
	}
	if err = verifyAcceptanceFile(filepath.Join(w.p.fs.path, smallName), int64(len(smallBody)), small.File.SHA256); err != nil {
		return
	}
	out.TrashRestored = true
	quota, err := drive.OpenManagedCache(filepath.Join(dir, "quota-pressure"), size+int64(len(cloudBody)), 2)
	if err != nil {
		return
	}
	for _, m := range []drive.File{restored, current} {
		f, e := quota.Open(ctx, m, c)
		if e != nil {
			return out, e
		}
		f.Close()
	}
	f, reclaim, e := quota.OpenReclaiming(ctx, copyNode.File, c, drive.ReclaimPolicy{Clean: []drive.File{restored, current}, KeepIDs: map[string]bool{current.ID: true}}, c)
	if e != nil {
		return out, e
	}
	f.Close()
	out.ReclaimedBytes = reclaim.Bytes
	if reclaim.Files != 1 || reclaim.Bytes != int64(len(smallBody)) || reclaim.Protected != 1 {
		return out, errors.New("unsafe or incomplete cache pressure reclaim")
	}
	f, e = quota.Open(ctx, current, nil)
	if e != nil {
		return out, e
	}
	f.Close()
	if f, e = quota.Open(ctx, restored, nil); e == nil {
		f.Close()
		return out, errors.New("eligible cache blob not reclaimed")
	}
	out.QuotaProtected = true
	fatal, transient = w.cycle(ctx, true, true, false)
	if fatal != nil || transient != nil {
		return out, errors.Join(fatal, transient)
	}
	jobs, err = w.q.pending()
	if err != nil || len(jobs) != 1 || jobs[0].Intent.ConflictAck == nil {
		return out, errors.New("unexpected echo after acceptance")
	}
	out.NoEcho = w.report.Applied == 2
	if !out.NoEcho {
		return out, errors.New("repeated upload detected")
	}
	return
}
