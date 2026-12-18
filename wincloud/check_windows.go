//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/journal"
	"hnd/clouddrive/monitor"
)

type CheckResult struct {
	Platform                         Platform
	Fetches                          int64
	Hydration, LocalSave, StageDelay time.Duration
	StagedBytes, RestoredBytes       int64
	SampleDir                        string
}

// Check runs an isolated synthetic CFAPI -> local edit -> notification ->
// durable journal workflow. It never accesses a Google account.
func Check() (CheckResult, error) { return checkLocal(false) }

func checkLocal(keepSample bool) (result CheckResult, err error) {
	result.Platform, err = PlatformInfo()
	if err != nil {
		return
	}
	var base string
	if keepSample {
		local, e := os.UserCacheDir()
		if e != nil {
			return result, e
		}
		base = filepath.Join(local, "HNDCloudDrive-Samples")
		if e = os.MkdirAll(base, 0700); e != nil {
			return result, e
		}
		if e = privateDir(base); e != nil {
			return result, e
		}
	}
	dir, e := os.MkdirTemp(base, "hnd-cloud-check-")
	if e != nil {
		return result, e
	}
	root := filepath.Join(dir, "root")
	if e = os.Mkdir(root, 0700); e != nil {
		_ = os.RemoveAll(dir)
		return result, e
	}
	content := bytes.Repeat([]byte("HND CloudDrive test\r\n"), 4096)
	fixture, e := RegisterFixture(root, content)
	if e != nil {
		return result, fmt.Errorf("register fixture: %w", e)
	}
	defer func() {
		if closeErr := fixture.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
			return
		}
		if result.SampleDir == "" {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	start := time.Now()
	actual, e := os.ReadFile(fixture.File())
	result.Hydration = time.Since(start)
	if e != nil {
		return result, e
	}
	if !bytes.Equal(actual, content) {
		return result, errors.New("native hydration content mismatch")
	}
	result.Fetches = fixture.Fetches()
	if result.Fetches == 0 || fixture.FetchError() != nil {
		return result, errors.New("native hydration not verified")
	}
	if e = fixture.Disconnect(); e != nil {
		return result, e
	}
	q, e := journal.Open(filepath.Join(dir, "queue"))
	if e != nil {
		return result, e
	}
	digest := sha256.Sum256(content)
	watcher, e := monitor.New(root, q, []monitor.Track{{Name: "HND-test.txt", BaseVersion: "fixture-1", BaselineSHA256: hex.EncodeToString(digest[:])}})
	if e != nil {
		return result, e
	}
	ctx, cancel := context.WithCancel(context.Background())
	jobs := make(chan journal.Job, 8)
	watchErrors := make(chan error, 8)
	watcher.OnStage = func(j journal.Job) {
		select {
		case jobs <- j:
		default:
		}
	}
	watcher.OnError = func(e error) {
		select {
		case watchErrors <- e:
		default:
		}
	}
	done := make(chan error, 1)
	go func() { done <- watcher.Run(ctx) }()
	stopped := false
	stop := func() error {
		if stopped {
			return nil
		}
		stopped = true
		cancel()
		select {
		case e := <-done:
			return e
		case <-time.After(5 * time.Second):
			return errors.New("watcher shutdown timed out")
		}
	}
	defer func() { err = errors.Join(err, stop()) }()
	modified := []byte("Edited and saved offline.\r\n")
	start = time.Now()
	// The snapshot reader may briefly hold a read-only sharing handle during
	// startup reconciliation; wait only on sharing violations in the test.
	var out *os.File
	for i := 0; i < 20; i++ {
		out, e = os.OpenFile(fixture.File(), os.O_WRONLY|os.O_TRUNC, 0600)
		if e == nil {
			break
		}
		if i == 19 || !errors.Is(e, windows.ERROR_SHARING_VIOLATION) {
			return result, e
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, e = out.Write(modified)
	if e == nil {
		e = out.Sync()
	}
	if ce := out.Close(); e == nil {
		e = ce
	}
	result.LocalSave = time.Since(start)
	if e != nil {
		return result, e
	}
	saved := time.Now()
	actual, e = os.ReadFile(fixture.File())
	if e != nil || !bytes.Equal(actual, modified) {
		return result, errors.New("offline save mismatch")
	}
	var job journal.Job
	select {
	case job = <-jobs:
		result.StageDelay = time.Since(saved)
	case e := <-watchErrors:
		return result, fmt.Errorf("watcher: %w", e)
	case <-time.After(10 * time.Second):
		return result, errors.New("automatic journal stage timed out")
	}
	expected := sha256.Sum256(modified)
	if job.SHA256 != hex.EncodeToString(expected[:]) || job.Size != int64(len(modified)) {
		return result, errors.New("automatic snapshot mismatch")
	}
	if e = stop(); e != nil {
		return result, e
	}
	q, e = journal.Open(filepath.Join(dir, "queue"))
	if e != nil {
		return result, e
	}
	pending, e := q.Pending()
	if e != nil || len(pending) != 1 || pending[0] != job {
		return result, errors.New("automatic snapshot did not survive reopen")
	}
	result.StagedBytes = job.Size
	// Verify the content, not just the journal manifest. Restore only into
	// a new file outside the sync root and never acknowledge the pending job.
	target := filepath.Join(dir, "restored.txt")
	if e = q.RestoreCopy(job, target); e != nil {
		return result, e
	}
	restored, e := os.ReadFile(target)
	if e != nil || !bytes.Equal(restored, modified) {
		return result, errors.New("restored content mismatch")
	}
	pending, e = q.Pending()
	if e != nil || len(pending) != 1 || pending[0] != job {
		return result, errors.New("recovery changed pending job")
	}
	result.RestoredBytes = int64(len(restored))
	if keepSample {
		if e = q.RestoreCopy(job, filepath.Join(root, "HND-restored.txt")); e != nil {
			return result, e
		}
		result.SampleDir = root
	}
	return result, nil
}
