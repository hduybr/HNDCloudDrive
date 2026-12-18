//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"
	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
)

type autoObservation struct {
	Key, Name, SHA256 string
	Nested            bool
	Data              []byte
}
type autoState struct {
	Observed  autoObservation
	Reserved  drive.NamespaceCreation
	Confirmed autoObservation
	RemoteID  string
}
type AutoNamespaceReport struct {
	CloudFolder, LocalFixture                                                                             string
	OfflineCaptured, IntentRecovered, Created, Renamed, Moved, SameIdentity, MissingRetained, NoDuplicate bool
	LocalCaptureMillis                                                                                    int64
}

func readAutoFile(path string, nested bool) (v autoObservation, err error) {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return v, e
	}
	h, e := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_SEQUENTIAL_SCAN, 0)
	if e != nil {
		return v, e
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		windows.CloseHandle(h)
		return v, errors.New("invalid snapshot handle")
	}
	defer f.Close()
	var meta windows.ByHandleFileInformation
	if e = windows.GetFileInformationByHandle(h, &meta); e != nil {
		return v, e
	}
	if meta.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 || meta.NumberOfLinks != 1 {
		return v, errors.New("unsafe regular file fixture")
	}
	v.Data, e = io.ReadAll(io.LimitReader(f, 5_000_001))
	if e != nil {
		return v, e
	}
	if len(v.Data) > 5_000_000 {
		return v, errors.New("fixture size limit")
	}
	v.Key = fmt.Sprintf("%08x:%08x%08x:%08x%08x", meta.VolumeSerialNumber, meta.FileIndexHigh, meta.FileIndexLow, meta.CreationTime.HighDateTime, meta.CreationTime.LowDateTime)
	v.Name = filepath.Base(path)
	v.Nested = nested
	sum := sha256.Sum256(v.Data)
	v.SHA256 = hex.EncodeToString(sum[:])
	return v, nil
}
func scanAuto(root string) (v autoObservation, err error) {
	for _, nested := range []bool{false, true} {
		dir := root
		if nested {
			dir = filepath.Join(root, "Nested")
		}
		p, e := windows.UTF16PtrFromString(dir)
		if e != nil {
			return v, e
		}
		attrs, e := windows.GetFileAttributes(p)
		if e != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return v, errors.New("unsafe fixture directory")
		}
		entries, e := os.ReadDir(dir)
		if e != nil {
			return v, e
		}
		for _, item := range entries {
			if !nested && item.Name() == "Nested" && item.IsDir() {
				continue
			}
			if item.IsDir() || v.Key != "" {
				return v, errors.New("ambiguous fixture namespace")
			}
			v, e = readAutoFile(filepath.Join(dir, item.Name()), nested)
			if e != nil {
				return v, e
			}
		}
	}
	return v, nil
}
func storeAuto(path string, s autoState) error {
	tmp, e := os.CreateTemp(filepath.Dir(path), ".namespace-")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	e = json.NewEncoder(tmp).Encode(s)
	if e == nil {
		e = tmp.Sync()
	}
	e = errors.Join(e, tmp.Close())
	if e != nil {
		return e
	}
	from, e := windows.UTF16PtrFromString(tmp.Name())
	if e != nil {
		return e
	}
	to, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return e
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
func loadAuto(path string) (s autoState, err error) {
	f, e := os.Open(path)
	if e != nil {
		return s, e
	}
	defer f.Close()
	err = json.NewDecoder(io.LimitReader(f, 24<<20)).Decode(&s)
	return
}
func sameAuto(a, b autoObservation) bool {
	return a.Key == b.Key && a.Name == b.Name && a.Nested == b.Nested && a.SHA256 == b.SHA256
}

type autoResult struct {
	state   autoState
	err     error
	missing bool
}
type autoWorker struct {
	root, path string
	scope      *drive.AutoNamespace
	state      autoState
	offline    atomic.Bool
	wake       chan struct{}
	results    chan autoResult
}

func (w *autoWorker) step(ctx context.Context) (missing bool, err error) {
	observed, err := scanAuto(w.root)
	if err != nil {
		return false, err
	}
	if observed.Key == "" {
		return w.state.Observed.Key != "", nil
	}
	if w.state.Observed.Key != "" && (w.state.Observed.Key != observed.Key || w.state.Observed.SHA256 != observed.SHA256) {
		return false, journal.ErrConflict
	}
	if !sameAuto(w.state.Observed, observed) {
		w.state.Observed = observed
		if err = storeAuto(w.path, w.state); err != nil {
			return false, err
		}
	}
	if w.offline.Load() {
		return false, nil
	}
	// Recover the durable snapshot even for the first online request.
	if w.state.RemoteID == "" {
		if w.state.Reserved.ID == "" {
			w.state.Reserved, err = w.scope.Reserve(ctx, observed.Name, observed.Nested, observed.Data)
			if err != nil {
				return false, err
			}
			if err = storeAuto(w.path, w.state); err != nil {
				return false, err
			}
		}
		recovered, e := loadAuto(w.path)
		if e != nil {
			return false, e
		}
		if recovered.Reserved != w.state.Reserved || !sameAuto(recovered.Observed, w.state.Observed) {
			return false, errors.New("durable intent changed")
		}
		f, e := w.scope.Commit(ctx, recovered.Reserved, recovered.Observed.Data)
		if e != nil {
			return false, e
		}
		w.state.RemoteID = f.ID
		// A move while offline may precede creation. Reconcile the reserved
		// destination first and then the latest stable observed location.
		confirmed := observed
		confirmed.Name = recovered.Reserved.Name
		confirmed.Nested = recovered.Reserved.Nested
		w.state.Confirmed = confirmed
		if err = storeAuto(w.path, w.state); err != nil {
			return false, err
		}
	}
	if !sameAuto(w.state.Confirmed, observed) {
		f, e := w.scope.Relocate(ctx, observed.Name, observed.Nested, observed.SHA256)
		if e != nil {
			return false, e
		}
		if f.ID != w.state.RemoteID {
			return false, errors.New("namespace remote identity changed")
		}
		w.state.Confirmed = observed
		if err = storeAuto(w.path, w.state); err != nil {
			return false, err
		}
	}
	return false, nil
}
func (w *autoWorker) run(ctx context.Context, watch *fsnotify.Watcher) error {
	defer watch.Close()
	timer := time.NewTimer(0)
	defer timer.Stop()
	recovery := time.NewTicker(5 * time.Minute)
	defer recovery.Stop()
	reset := func(d time.Duration) {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(d)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-w.wake:
			reset(0)
		case <-recovery.C:
			reset(0)
		case ev, ok := <-watch.Events:
			if !ok {
				return errors.New("namespace watcher closed")
			}
			if ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Rename|fsnotify.Remove) != 0 {
				reset(180 * time.Millisecond)
			}
		case e, ok := <-watch.Errors:
			if !ok {
				return errors.New("namespace error stream closed")
			}
			if e != nil {
				reset(180 * time.Millisecond)
			}
		case <-timer.C:
			missing, e := w.step(ctx)
			// Keep durable state on every failure. Sharing violations are transient.
			if errors.Is(e, windows.ERROR_SHARING_VIOLATION) || errors.Is(e, os.ErrNotExist) {
				reset(250 * time.Millisecond)
				continue
			}
			// Publish an independent result; worker state remains single-owner.
			select {
			case w.results <- autoResult{state: w.state, err: e, missing: missing}:
			case <-ctx.Done():
				return nil
			}
		}
	}
}
func CheckAutoNamespace(ctx context.Context, c *drive.Client) (out AutoNamespaceReport, err error) {
	scope, err := drive.NewAutoNamespace(ctx, c)
	if err != nil {
		return out, err
	}
	out.CloudFolder = scope.Root.Name
	dir, err := os.MkdirTemp("", "hnd-auto-namespace-")
	if err != nil {
		return out, err
	}
	out.LocalFixture = dir
	root := filepath.Join(dir, "workspace")
	if err = os.MkdirAll(filepath.Join(root, "Nested"), 0700); err != nil {
		return out, err
	}
	w := &autoWorker{root: root, path: filepath.Join(dir, "namespace.json"), scope: scope, wake: make(chan struct{}, 1), results: make(chan autoResult, 16)}
	w.offline.Store(true)
	watch, err := fsnotify.NewWatcher()
	if err != nil {
		return out, err
	}
	if err = watch.Add(root); err != nil {
		watch.Close()
		return out, err
	}
	if err = watch.Add(filepath.Join(root, "Nested")); err != nil {
		watch.Close()
		return out, err
	}
	workerCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- w.run(workerCtx, watch) }()
	defer func() {
		cancel()
		select {
		case e := <-done:
			err = errors.Join(err, e)
		case <-time.After(5 * time.Second):
			err = errors.Join(err, errors.New("namespace worker shutdown timeout"))
		}
	}()
	wait := func(predicate func(autoResult) bool) (autoResult, error) {
		timeout := time.NewTimer(25 * time.Second)
		defer timeout.Stop()
		for {
			select {
			case <-ctx.Done():
				return autoResult{}, ctx.Err()
			case <-timeout.C:
				return autoResult{}, errors.New("namespace event timed out")
			case result := <-w.results:
				if result.err != nil {
					return result, result.err
				}
				if predicate(result) {
					return result, nil
				}
			}
		}
	}
	start := time.Now()
	path := filepath.Join(root, "New.txt")
	if err = os.WriteFile(path, []byte("HND locally created offline\n"), 0600); err != nil {
		return out, err
	}
	observed, err := wait(func(v autoResult) bool { return v.state.Observed.Name == "New.txt" && v.state.RemoteID == "" })
	if err != nil {
		return out, err
	}
	out.LocalCaptureMillis = time.Since(start).Milliseconds()
	out.OfflineCaptured = true
	recovered, err := loadAuto(w.path)
	if err != nil || !sameAuto(recovered.Observed, observed.state.Observed) || string(recovered.Observed.Data) != "HND locally created offline\n" {
		return out, errors.New("offline creation snapshot not recovered")
	}
	out.IntentRecovered = true
	w.offline.Store(false)
	w.wake <- struct{}{}
	created, err := wait(func(v autoResult) bool { return v.state.Confirmed.Name == "New.txt" && v.state.RemoteID != "" })
	if err != nil {
		return out, err
	}
	if created.state.Reserved.ID != created.state.RemoteID {
		return out, errors.New("generated ID not preserved")
	}
	out.Created = true
	renamed := filepath.Join(root, "Đã đổi tên.txt")
	if err = os.Rename(path, renamed); err != nil {
		return out, err
	}
	after, err := wait(func(v autoResult) bool {
		return v.state.Confirmed.Name == "Đã đổi tên.txt" && !v.state.Confirmed.Nested
	})
	if err != nil {
		return out, err
	}
	out.Renamed = true
	moved := filepath.Join(root, "Nested", filepath.Base(renamed))
	if err = os.Rename(renamed, moved); err != nil {
		return out, err
	}
	final, err := wait(func(v autoResult) bool {
		return v.state.Confirmed.Name == "Đã đổi tên.txt" && v.state.Confirmed.Nested
	})
	if err != nil {
		return out, err
	}
	out.Moved = true
	out.SameIdentity = created.state.RemoteID == after.state.RemoteID && after.state.RemoteID == final.state.RemoteID && created.state.Observed.Key == final.state.Observed.Key
	if !out.SameIdentity {
		return out, errors.New("file identity changed")
	}
	// Move outside the test workspace: this is not authorization to delete
	// the cloud object. Keep the file and all durable records.
	if err = os.Rename(moved, filepath.Join(dir, "preserved-local.txt")); err != nil {
		return out, err
	}
	_, err = wait(func(v autoResult) bool { return v.missing })
	if err != nil {
		return out, err
	}
	f, err := scope.Confirm(ctx, final.state.Confirmed.Name, true, final.state.Confirmed.SHA256)
	if err != nil || f.ID != final.state.RemoteID {
		return out, errors.New("missing local file propagated deletion")
	}
	out.MissingRetained = true
	children, token, err := c.List(ctx, scope.Sub.ID, "")
	if err != nil || token != "" || len(children) != 1 || children[0].ID != f.ID {
		return out, errors.New("duplicate or missing cloud file")
	}
	out.NoDuplicate = true
	return out, nil
}
