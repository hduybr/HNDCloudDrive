//go:build windows

// Package syncengine coordinates durable, explicitly enrolled file mappings.
// Production cloud writes remain disabled until the remote CAS contract is
// proven with an isolated account. The local adapter must preserve both
// versions when a compare-and-apply cannot be proven safe.
package syncengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
)

var ErrLocalChanged = errors.New("local file changed or unavailable")
var ErrBlocked = errors.New("file has unresolved conflict")

type Remote interface {
	drive.Source
	Metadata(context.Context, string) (drive.File, error)
	Changes(context.Context, string) (drive.ChangePage, error)
	Update(context.Context, string, string, string, int64, io.Reader) (drive.File, error)
}

// Apply must atomically compare the existing local content against expected,
// then install verified content, or return ErrLocalChanged without discarding
// either version. An already applied identical digest is successful.
type Local interface {
	Apply(ctx context.Context, name, expected, next string, src io.Reader) error
}
type Engine struct {
	mu      sync.Mutex // state publication only
	cycleMu sync.Mutex
	localMu sync.Mutex
	path    string
	state   State
	queue   *journal.Journal
	cache   *drive.Cache
	remote  Remote
	local   Local
}

func validName(n string) bool {
	return n != "" && n != "." && n != ".." && filepath.IsLocal(n) && filepath.Base(n) == n && !strings.ContainsAny(n, "/\\:\x00") && !strings.HasSuffix(n, ".") && !strings.HasSuffix(n, " ")
}

// Nested keys are canonical slash-separated relative paths. The concrete
// local adapter must independently validate parents before accessing files.
func validTrackedPath(n string) bool {
	if len(n) > 180 || strings.Contains(n, "\\") {
		return false
	}
	parts := strings.Split(n, "/")
	if len(parts) > 9 {
		return false
	}
	for _, part := range parts {
		if !validName(part) || strings.ContainsAny(part, `<>|"?*`) {
			return false
		}
	}
	return true
}
func validHash(h string) bool {
	b, e := hex.DecodeString(h)
	return e == nil && len(b) == sha256.Size
}
func validEntry(f Entry) bool { return f.ID != "" && f.Version != "" && validHash(f.SHA256) }
func copyState(s State) State {
	out := State{Cursor: s.Cursor, Files: make(map[string]Entry, len(s.Files))}
	for k, v := range s.Files {
		out.Files[k] = v
	}
	return out
}

// Open requires a dedicated state path and a baseline captured after obtaining
// the initial change token. Existing durable state always wins on restart.
func Open(path string, initial State, q *journal.Journal, c *drive.Cache, r Remote, l Local) (*Engine, error) {
	if q == nil || c == nil || r == nil || l == nil {
		return nil, errors.New("sync dependencies missing")
	}
	s, e := load(path)
	if errors.Is(e, os.ErrNotExist) {
		s = copyState(initial)
		if s.Cursor == "" || len(s.Files) == 0 {
			return nil, errors.New("initial tracked baseline required")
		}
		ids := map[string]bool{}
		names := map[string]bool{}
		for n, f := range s.Files {
			if !validTrackedPath(n) || !validEntry(f) || ids[f.ID] || names[strings.ToLower(n)] {
				return nil, errors.New("invalid or duplicate tracked baseline")
			}
			ids[f.ID] = true
			names[strings.ToLower(n)] = true
		}
		e = save(path, s)
	}
	if e != nil {
		return nil, e
	}
	return &Engine{path: path, state: s, queue: q, cache: c, remote: r, local: l}, nil
}
func (e *Engine) Snapshot() State { e.mu.Lock(); defer e.mu.Unlock(); return copyState(e.state) }
func (e *Engine) commit(s State) error {
	if err := save(e.path, s); err != nil {
		return err
	}
	e.mu.Lock()
	e.state = s
	e.mu.Unlock()
	return nil
}
func (e *Engine) entry(name string, f Entry) error {
	s := copyState(e.state)
	s.Files[name] = f
	return e.commit(s)
}

// Stage uses the current authoritative baseline, not a fixed startup version.
func (e *Engine) Stage(name string, src io.ReadSeeker) (journal.Job, bool, error) {
	e.localMu.Lock()
	defer e.localMu.Unlock()
	e.mu.Lock()
	f, ok := e.state.Files[name]
	e.mu.Unlock()
	if !ok {
		return journal.Job{}, false, errors.New("untracked file")
	}
	return e.queue.StageChanged(name, f.Version, f.SHA256, src)
}

type putFunc func(context.Context, journal.Job, io.Reader) error

func (f putFunc) Put(c context.Context, j journal.Job, r io.Reader) error { return f(c, j, r) }

func (e *Engine) flush(ctx context.Context) error {
	rebased := make(map[string]bool)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var attempted journal.Job
		did, err := e.queue.FlushMatching(ctx, putFunc(func(ctx context.Context, j journal.Job, body io.Reader) error {
			attempted = j
			f := e.state.Files[j.Path]
			// A durable acknowledgment is committed before journal cleanup. Replays
			// after a crash cannot perform the same upload again.
			if f.LastJob == j.ID {
				return nil
			}
			if j.BaseVersion != f.Version && j.BaseVersion != f.Lineage {
				return journal.ErrConflict
			}
			after, err := e.remote.Update(ctx, f.ID, f.Version, j.SHA256, j.Size, body)
			if err != nil {
				return err
			}
			if after.ID != f.ID || after.Version == "" || after.Size == nil || *after.Size != j.Size || !strings.EqualFold(after.SHA256, j.SHA256) {
				return errors.New("unverified upload acknowledgement")
			}
			if f.Lineage == "" {
				f.Lineage = j.BaseVersion
			}
			f.Version = after.Version
			f.SHA256 = strings.ToLower(j.SHA256)
			f.LastJob = j.ID
			return e.entry(j.Path, f)
		}), func(j journal.Job) bool { f, ok := e.state.Files[j.Path]; return ok && f.Conflict == "" })
		if errors.Is(err, journal.ErrConflict) && attempted.ID != "" {
			f := e.state.Files[attempted.Path]
			// Rebase metadata-only changes once per job after confirming
			// the exact original content hash. The write still requires ETag.
			if !rebased[attempted.ID] && (attempted.BaseVersion == f.Version || attempted.BaseVersion == f.Lineage) {
				latest, readErr := e.remote.Metadata(ctx, f.ID)
				if readErr != nil {
					return readErr
				}
				if latest.ID == f.ID && !latest.Trashed && latest.Version != "" && latest.Version != f.Version && validHash(latest.SHA256) && strings.EqualFold(latest.SHA256, f.SHA256) {
					rebased[attempted.ID] = true
					if f.Lineage == "" || attempted.BaseVersion == f.Version {
						f.Lineage = attempted.BaseVersion
					}
					f.Version = latest.Version
					if err = e.entry(attempted.Path, f); err != nil {
						return err
					}
					continue
				}
			}
			f.Conflict = "remote version changed"
			if err = e.entry(attempted.Path, f); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !did {
			return nil
		}
	}
}

func (e *Engine) pull(ctx context.Context) error {
	// Bound pages per cycle to avoid starving local uploads.
	for i := 0; i < 32; i++ {
		page, err := e.remote.Changes(ctx, e.state.Cursor)
		if err != nil {
			return err
		}
		if (page.Next == "") == (page.Start == "") || page.Next == e.state.Cursor {
			return errors.New("invalid remote change continuation")
		}
		for _, ch := range page.Changes {
			name := ""
			var f Entry
			for n, v := range e.state.Files {
				if v.ID == ch.FileID {
					name = n
					f = v
					break
				}
			}
			if name == "" {
				continue
			} // enrollment/discovery is separate in this preview
			if ch.Removed {
				f.Conflict = "remote removed or access lost"
				if err = e.entry(name, f); err != nil {
					return err
				}
				continue
			}
			// Feed entries represent current state, but fetch authoritative metadata
			// again to avoid applying an obsolete entry after a successful upload.
			remote, err := e.remote.Metadata(ctx, f.ID)
			if err != nil {
				return err
			}
			if remote.ID != f.ID || remote.Version == "" {
				return errors.New("invalid changed metadata")
			}
			if remote.Trashed {
				f.Conflict = "remote removed"
				if err = e.entry(name, f); err != nil {
					return err
				}
				continue
			}
			if remote.Version == f.Version {
				continue
			}
			if !validHash(remote.SHA256) {
				return errors.New("remote SHA256 unavailable; preserve original")
			}
			if strings.EqualFold(remote.SHA256, f.SHA256) && f.Conflict == "" {
				f.Version = remote.Version
				f.Lineage = ""
				f.LastJob = ""
				if err = e.entry(name, f); err != nil {
					return err
				}
				continue
			}
			// If the first pending save already matches the remote, an upload
			// may have committed before its response was lost. Leave it eligible
			// for idempotent acknowledgment rather than blocking it as conflict.
			pending, err := e.queue.Pending()
			if err != nil {
				return err
			}
			matchesPending := false
			for _, j := range pending {
				if j.Path == name {
					matchesPending = strings.EqualFold(j.SHA256, remote.SHA256)
					break
				}
			}
			if matchesPending && f.Conflict == "" {
				continue
			}
			// Cache before marking conflict or advancing the cursor, including when
			// local edits are pending. Both versions survive restart.
			data, err := e.cache.Open(ctx, remote, e.remote)
			if err != nil {
				return err
			}
			if err = e.applyIncoming(ctx, name, f, remote, data); err != nil {
				return err
			}
		}
		s := copyState(e.state)
		s.Cursor = page.Next
		if s.Cursor == "" {
			s.Cursor = page.Start
		}
		if err = e.commit(s); err != nil {
			return err
		}
		if page.Next == "" {
			return nil
		}
	}
	return nil
}

// Serialize only local application and staging, not network transfer. A
// short local critical section prevents re-staging our own downloaded edit.
func (e *Engine) applyIncoming(ctx context.Context, name string, f Entry, remote drive.File, data *os.File) (err error) {
	defer func() { err = errors.Join(err, data.Close()) }()
	e.localMu.Lock()
	defer e.localMu.Unlock()
	jobs, err := e.queue.Pending()
	if err != nil {
		return err
	}
	dirty := f.Conflict != ""
	for _, j := range jobs {
		if j.Path == name {
			dirty = true
			break
		}
	}
	if !dirty {
		err = e.local.Apply(ctx, name, f.SHA256, strings.ToLower(remote.SHA256), data)
		if errors.Is(err, ErrLocalChanged) {
			dirty = true
			err = nil
		}
		if err != nil {
			return err
		}
	}
	if dirty {
		f.Conflict = "both versions preserved"
		f.IncomingVersion = remote.Version
	} else {
		f.Version = remote.Version
		f.SHA256 = strings.ToLower(remote.SHA256)
		f.LastJob = ""
		f.Lineage = ""
		f.IncomingVersion = ""
	}
	return e.entry(name, f)
}

// Cycle attempts upload and pull independently. A transient failed upload
// must not suppress remote changes; a blocked path never stops other paths.
func (e *Engine) Cycle(ctx context.Context) error {
	e.cycleMu.Lock()
	defer e.cycleMu.Unlock()
	upload := e.flush(ctx)
	if ctx.Err() != nil {
		return errors.Join(upload, ctx.Err())
	}
	download := e.pull(ctx)
	return errors.Join(upload, download)
}

// Run wakes immediately on local change/reconnect signals, otherwise polls
// the incremental feed. On failure use bounded exponential backoff; a signal
// can bypass that backoff. No repeated full directory scans.
func (e *Engine) Run(ctx context.Context, wake <-chan struct{}, interval time.Duration, report func(error)) error {
	if interval < time.Second {
		interval = time.Second
	}
	delay := time.Duration(0)
	backoff := time.Second
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-wake:
			if !ok {
				wake = nil
				continue
			}
		case <-timer.C:
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		cycleCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := e.Cycle(cycleCtx)
		cancel()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			if report != nil {
				report(fmt.Errorf("sync deferred: %w", err))
			}
			delay = backoff
			backoff *= 2
			if backoff > time.Minute {
				backoff = time.Minute
			}
		} else {
			delay = interval
			backoff = time.Second
		}
		timer.Reset(delay)
	}
}

// RecoverInstalledBaseline is for a trusted local adapter that has verified
// a clean native placeholder's durable content identity. The exact cached
// bytes must exist, no outstanding local job or conflict may be present,
// and versions cannot regress. Never move the remote change cursor here.
func (e *Engine) RecoverInstalledBaseline(ctx context.Context, name string, meta drive.File) error {
	e.cycleMu.Lock()
	defer e.cycleMu.Unlock()
	e.localMu.Lock()
	defer e.localMu.Unlock()
	f, ok := e.state.Files[name]
	if !ok || f.ID != meta.ID || meta.Trashed || !validHash(meta.SHA256) || f.Conflict != "" || f.IncomingVersion != "" {
		return ErrLocalChanged
	}
	jobs, err := e.queue.Pending()
	if err != nil {
		return err
	}
	for _, job := range jobs {
		if job.Path == name {
			return ErrLocalChanged
		}
	}
	old, oe := strconv.ParseUint(f.Version, 10, 64)
	next, ne := strconv.ParseUint(meta.Version, 10, 64)
	if oe != nil || ne != nil || next < old || (next == old && f.SHA256 != meta.SHA256) {
		return errors.New("installed version would regress")
	}
	h, err := e.cache.Open(ctx, meta, nil)
	if err != nil {
		return err
	}
	if err = h.Close(); err != nil {
		return err
	}
	if f.SHA256 == meta.SHA256 {
		return nil
	}
	f.Version = meta.Version
	f.SHA256 = meta.SHA256
	f.LastJob = ""
	f.Lineage = ""
	f.IncomingVersion = ""
	return e.entry(name, f)
}
