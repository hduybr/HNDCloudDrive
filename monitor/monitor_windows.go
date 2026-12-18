//go:build windows

// Package monitor watches explicitly tracked, hydrated files in a single
// isolated sync directory. It stages local changes but never writes remotely.
package monitor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/fsnotify/fsnotify"
	"hnd/clouddrive/journal"
)

const quiet = 180 * time.Millisecond
const recovery = 5 * time.Minute

var ErrNotLocal = errors.New("file is not fully available locally")
var ErrUnsafeFile = errors.New("unrecognized reparse point or nonregular file")

// Track must describe the authoritative baseline supplied by the catalog.
// The prototype accepts only explicitly tracked direct children.
type Track struct {
	Name           string
	BaseVersion    string
	BaselineSHA256 string
}
type Monitor struct {
	root   string
	q      *journal.Journal
	w      *fsnotify.Watcher
	tracks map[string]Track
	// StageFile optionally uses the engine's live baseline rather than the static fixture baseline.
	StageFile func(string, io.ReadSeeker) (journal.Job, bool, error)
	OnStage   func(journal.Job)
	OnError   func(error)
}

func New(root string, q *journal.Journal, tracks []Track) (*Monitor, error) {
	if q == nil || !filepath.IsAbs(root) || len(tracks) == 0 {
		return nil, errors.New("absolute root, journal and tracked files required")
	}
	root = filepath.Clean(root)
	st, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("invalid monitor root")
	}
	m := &Monitor{root: root, q: q, tracks: make(map[string]Track)}
	for _, tr := range tracks {
		n := tr.Name
		if n == "" || n == "." || n == ".." || filepath.Base(n) != n || strings.ContainsAny(n, "/\\:\x00") || strings.HasSuffix(n, ".") || strings.HasSuffix(n, " ") || !filepath.IsLocal(n) {
			return nil, errors.New("invalid tracked file name")
		}
		b, e := hex.DecodeString(tr.BaselineSHA256)
		if e != nil || len(b) != sha256.Size || tr.BaseVersion == "" {
			return nil, errors.New("invalid tracked baseline")
		}
		key := strings.ToLower(n)
		if _, ok := m.tracks[key]; ok {
			return nil, errors.New("duplicate tracked name")
		}
		m.tracks[key] = tr
	}
	m.w, err = fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if err = m.w.Add(root); err != nil {
		m.w.Close()
		return nil, err
	}
	return m, nil
}

func (m *Monitor) Close() error { return m.w.Close() }

// Checkpoint closes the gap between the last save and watcher shutdown.
// Call only after Run has returned. Use the enrolled name, never a caller path.
func (m *Monitor) Checkpoint(name string) error {
	tr, ok := m.tracks[strings.ToLower(name)]
	if !ok {
		return ErrUnsafeFile
	}
	return m.stage(tr)
}

func (m *Monitor) stage(tr Track) error {
	f, err := openStable(filepath.Join(m.root, tr.Name))
	if err != nil {
		// A missing or dehydrated file is never an implicit deletion/upload.
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrNotLocal) {
			return nil
		}
		return err
	}
	var j journal.Job
	var changed bool
	if m.StageFile != nil {
		j, changed, err = m.StageFile(tr.Name, f)
	} else {
		j, changed, err = m.q.StageChanged(tr.Name, tr.BaseVersion, tr.BaselineSHA256, f)
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if changed && m.OnStage != nil {
		m.OnStage(j)
	}
	return nil
}

type dueItem struct {
	when     time.Time
	attempts int
}

// Run is single-owner. It reconciles on startup, after notification errors,
// and on a low-frequency recovery timer; normally only changed names are read.
// Timers coalesce Office-style temp-file replacement bursts. No remote access.
func (m *Monitor) Run(ctx context.Context) error {
	defer m.Close()
	pending := make(map[string]dueItem, len(m.tracks))
	scheduleAll := func(when time.Time) {
		for k := range m.tracks {
			pending[k] = dueItem{when: when}
		}
	}
	scheduleAll(time.Now())
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	ticker := time.NewTicker(recovery)
	defer ticker.Stop()
	for {
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		var next time.Time
		for _, v := range pending {
			if next.IsZero() || v.when.Before(next) {
				next = v.when
			}
		}
		var timerC <-chan time.Time
		if !next.IsZero() {
			wait := time.Until(next)
			if wait < 0 {
				wait = 0
			}
			timer.Reset(wait)
			timerC = timer.C
		}
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-m.w.Events:
			if !ok {
				return errors.New("file notification stream closed")
			}
			if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) == 0 {
				continue
			}
			if !strings.EqualFold(filepath.Dir(filepath.Clean(ev.Name)), m.root) {
				continue
			}
			key := strings.ToLower(filepath.Base(ev.Name))
			if _, ok := m.tracks[key]; ok {
				pending[key] = dueItem{when: time.Now().Add(quiet)}
			}
		case e, ok := <-m.w.Errors:
			if !ok {
				return errors.New("file notification error stream closed")
			}
			if m.OnError != nil {
				m.OnError(e)
			}
			scheduleAll(time.Now().Add(quiet))
		case <-ticker.C:
			scheduleAll(time.Now())
		case <-timerC:
			now := time.Now()
			for key, due := range pending {
				if ctx.Err() != nil {
					return nil
				}
				if due.when.After(now) {
					continue
				}
				delete(pending, key)
				e := m.stage(m.tracks[key])
				if e == nil {
					continue
				}
				// Never spin on an editor's open write handle or disk failure.
				// Retry without opening a browser or contacting Drive.
				if due.attempts == 0 && m.OnError != nil && !errors.Is(e, syscall.Errno(32)) {
					m.OnError(fmt.Errorf("local snapshot deferred: %w", e))
				}
				if due.attempts < 6 {
					delay := 250 * time.Millisecond * time.Duration(1<<due.attempts)
					pending[key] = dueItem{when: time.Now().Add(delay), attempts: due.attempts + 1}
				}
			}
		}
	}
}

var getAttributesTag = syscall.NewLazyDLL("kernel32.dll").NewProc("GetFileInformationByHandleEx")

// Open with read sharing only, preventing writers and replacement during the
// two snapshot passes. An occupied file is retried, never force-closed.
func openStable(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	const openReparse = 0x00200000
	const sequential = 0x08000000
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, openReparse|sequential, 0)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			syscall.CloseHandle(h)
		}
	}()
	var meta syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &meta); err != nil {
		return nil, err
	}
	if meta.NumberOfLinks != 1 {
		return nil, ErrUnsafeFile
	}
	var info struct{ Attributes, Tag uint32 }
	r, _, e := getAttributesTag.Call(uintptr(h), 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if r == 0 {
		return nil, e
	}
	const recallMask = 0x00001000 | 0x00040000 | 0x00400000
	if info.Attributes&recallMask != 0 {
		return nil, ErrNotLocal
	}
	if info.Attributes&0x10 != 0 {
		return nil, ErrUnsafeFile
	}
	// Allow only Microsoft's cloud tags, never symlinks or junctions.
	if info.Attributes&0x400 != 0 && info.Tag&0xffff0fff != 0x9000001a {
		return nil, ErrUnsafeFile
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		return nil, errors.New("cannot adopt local file handle")
	}
	ok = true
	return f, nil
}
