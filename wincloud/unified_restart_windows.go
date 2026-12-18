//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

type UnifiedRestartReport struct {
	RootID                                                                               uint64
	FilesVerified, Cycles, Pending, Conflicts, Downloads, NewJobs                        int
	SameRoot, OfflineOnly, ConflictRetained, NoEcho, ProtectedConflict, UnopenedRetained bool
	ConflictListed                                                                       bool
	ReopenMillis, ElapsedMillis                                                          int64
}

func CheckUnifiedRestart(ctx context.Context, c *drive.Client, s *auth.WindowsStore, dir string) (out UnifiedRestartReport, err error) {
	started := time.Now()
	lease, err := acquirePreview(dir)
	if err != nil {
		return
	}
	defer lease.Close()
	w, err := openUnified(dir, c, s)
	if err != nil {
		return
	}
	defer func() {
		err = errors.Join(err, w.p.fs.Disconnect())
		out.ElapsedMillis = time.Since(started).Milliseconds()
	}()
	out.ReopenMillis = time.Since(started).Milliseconds()
	out.RootID = w.report.RootID
	if w.report.Conflicts != 1 || !strings.Contains(w.report.ConflictDetails, "a.txt") {
		return out, errors.New("recovered conflict file missing from native tray details")
	}
	out.ConflictListed = true
	w.p.fs.SetOffline(true)
	before := w.p.fs.provider.cache.Stats().Downloads
	expected := map[string]string{"a.txt": "conflicting local snapshot", "b.txt": "unified independent incoming content", "auto-small.txt": "unified watcher offline save"}
	for name, body := range expected {
		f, e := os.ReadFile(filepath.Join(w.p.fs.path, name))
		if e != nil || string(f) != body {
			return out, errors.Join(e, errors.New("reopened offline content mismatch"))
		}
		out.FilesVerified++
	}
	big, ok := w.nodeByName("auto-large.bin")
	if !ok {
		return out, errors.New("large acknowledged object missing")
	}
	f, err := os.Open(filepath.Join(w.p.fs.path, big.LocalName))
	if err != nil {
		return
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	f.Close()
	if err != nil || n != 6291579 || big.File.SHA256 != hex.EncodeToString(h.Sum(nil)) {
		return out, errors.New("reopened large file mismatch")
	}
	out.FilesVerified++
	a, ok := w.nodeByName("a.txt")
	if !ok {
		return out, errors.New("conflict identity missing")
	}
	f, meta, err := w.p.fs.provider.cache.OpenCached(ctx, a.File.ID)
	if err != nil {
		return
	}
	data, err := io.ReadAll(f)
	f.Close()
	if err != nil || string(data) != "different remote snapshot" || meta.SHA256 != namespaceHash("different remote snapshot") {
		return out, errors.New("remote conflict snapshot missing after restart")
	}
	out.ConflictRetained = true
	policy, err := w.cachePolicy()
	if err != nil {
		return
	}
	if !policy.KeepIDs[a.File.ID] {
		return out, errors.New("conflict not protected")
	}
	out.ProtectedConflict = true
	untouched, ok := w.nodeByName("resumable-fixture.bin")
	if !ok {
		return out, errors.New("unopened fixture missing")
	}
	full, err := projectionPath(w.p.fs.path, w.p.state.Applied, untouched.File.ID)
	if err != nil {
		return
	}
	info, err := w.p.inspect(full, untouched, true)
	if err != nil || !info.partial || info.onDisk != 0 {
		return out, errors.New("unopened placeholder changed after restart")
	}
	out.UnopenedRetained = true
	// Run exactly two genuine offline worker cycles, including watcher
	// setup and queue discovery; no cloud writes or feed requests.
	err = w.run(ctx, 250*time.Millisecond, func() bool { return true }, func() (bool, error) {
		if w.report.Pending != 1 || w.report.Conflicts != 1 || w.report.Captured != 0 || w.report.Polls != 0 || w.report.Applied != 0 {
			return false, errors.New("restarted worker generated unexpected intent")
		}
		return w.report.Cycles >= 2, nil
	})
	if err != nil {
		return
	}
	out.Cycles = w.report.Cycles
	out.Pending = w.report.Pending
	out.Conflicts = w.report.Conflicts
	out.NewJobs = w.report.Captured
	out.Downloads = w.p.fs.provider.cache.Stats().Downloads - before
	id, err := rootIdentity(w.p.fs.path)
	if err != nil || id != out.RootID {
		return out, errors.New("restart root identity changed")
	}
	out.SameRoot = true
	out.NoEcho = true
	out.OfflineOnly = out.Downloads == 0 && w.report.Polls == 0 && w.report.Applied == 0
	if !out.OfflineOnly {
		return out, errors.New("unexpected remote activity during offline restart")
	}
	return
}
