//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/journal"
)

const projectionQueueLimit = 256

var errQueueFull = errors.New("projection snapshot queue budget reached")

type projectionQueue struct {
	p   *dynamicProjection
	dir string
}
type queuedProjection struct {
	Path   string
	Intent localProjectionIntent
}
type QueueCycleReport struct{ Captured, Applied, Conflicts, Deferred, Pending int }

func (p *dynamicProjection) queue() (*projectionQueue, error) {
	dir := filepath.Join(filepath.Dir(p.file), "local-queue")
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	if e := privateDir(dir); e != nil {
		return nil, e
	}
	return &projectionQueue{p, dir}, nil
}
func (q *projectionQueue) withPath(path string, fn func() error) error {
	if q.p.intentPath != "" {
		return errors.New("projection queue already owns intent")
	}
	q.p.intentPath = path
	defer func() { q.p.intentPath = "" }()
	return fn()
}
func queueName(i localProjectionIntent) string {
	h := sha256.Sum256([]byte(i.Key))
	return hex.EncodeToString(h[:]) + ".json"
}
func (q *projectionQueue) pending() ([]queuedProjection, error) {
	entries, e := os.ReadDir(q.dir)
	if e != nil {
		return nil, e
	}
	var jobs []queuedProjection
	seen := map[string]bool{}
	var bytes int64
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(q.dir, entry.Name())
		var i localProjectionIntent
		e = q.withPath(path, func() error { var e error; i, e = q.p.loadLocal(); return e })
		if e != nil {
			return nil, e
		}
		if entry.Name() != queueName(i) || seen[i.Key] || seen["path:"+strings.ToLower(i.Relative)] {
			return nil, errors.New("ambiguous queued snapshot")
		}
		seen[i.Key] = true
		seen["path:"+strings.ToLower(i.Relative)] = true
		bytes += int64(len(i.Data))
		if bytes > 64<<20 {
			return nil, errors.New("queued snapshot memory budget exceeded; retained")
		}
		jobs = append(jobs, queuedProjection{path, i})
		if len(jobs) > projectionQueueLimit {
			return nil, errors.New("queue admission limit reached")
		}
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Intent.Relative < jobs[j].Intent.Relative })
	return jobs, nil
}
func (q *projectionQueue) capture() (int, error) {
	jobs, e := q.pending()
	if e != nil {
		return 0, e
	}
	skip := map[string]bool{}
	for _, j := range jobs {
		skip[j.Intent.Key] = true
		skip["path:"+strings.ToLower(j.Intent.Relative)] = true
	}
	var bytes int64
	for _, j := range jobs {
		bytes += int64(len(j.Intent.Data))
	}
	captured := 0
	for len(jobs)+captured < projectionQueueLimit {
		staged, e := q.p.captureLocalWith(skip, func(i localProjectionIntent) error {
			if bytes+int64(len(i.Data)) > 64<<20 {
				return errQueueFull
			}
			path := filepath.Join(q.dir, queueName(i))
			if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
				return errors.New("existing queue snapshot retained")
			}
			if e := q.withPath(path, func() error { return q.p.saveLocal(i) }); e != nil {
				return e
			}
			bytes += int64(len(i.Data))
			skip[i.Key] = true
			skip["path:"+strings.ToLower(i.Relative)] = true
			return nil
		})
		if errors.Is(e, errQueueFull) {
			return captured, nil
		}
		if e != nil {
			return captured, e
		}
		if !staged {
			return captured, nil
		}
		captured++
	}
	return captured, nil
}

// Single-owner scheduler. A stale baseline or locally changed file keeps
// its original immutable snapshot and does not block independent jobs.
// A network/unknown failure stops this cycle rather than blind retry.
func (q *projectionQueue) drain(ctx context.Context, s *drive.MutationScope) (out QueueCycleReport, err error) {
	jobs, err := q.pending()
	if err != nil {
		return
	}
	for _, j := range jobs {
		if err = ctx.Err(); err != nil {
			return
		}
		if j.Intent.HoldReason == "conflict" {
			out.Conflicts++
			continue
		}
		e := q.withPath(j.Path, func() error { _, e := q.p.applyLocal(ctx, s, false); return e })
		switch {
		case e == nil:
			out.Applied++
		case errors.Is(e, journal.ErrConflict) || errors.Is(e, drive.ErrRemoteChanged):
			// Reload the latest persisted record: it may contain a newly
			// reserved ID or acknowledgement. Never roll that state back.
			if e = q.withPath(j.Path, func() error {
				i, e := q.p.loadLocal()
				if e != nil {
					return e
				}
				i.HoldReason = "conflict"
				return q.p.saveLocal(i)
			}); e != nil {
				return out, e
			}
			out.Conflicts++
		case errors.Is(e, errProjectionDeferred) || errors.Is(e, os.ErrNotExist) || errors.Is(e, windows.ERROR_SHARING_VIOLATION):
			out.Deferred++
		default:
			return out, e
		}
	}
	left, e := q.pending()
	if e != nil {
		return out, e
	}
	out.Pending = len(left)
	return
}

type queueEnrollment struct {
	Schema        int
	Account, Root string
	Scope         drive.MutationEnrollment
}

func saveQueueEnrollment(dir string, s *auth.WindowsStore, account string, scope *drive.MutationScope) error {
	raw, e := json.Marshal(queueEnrollment{Schema: 22, Account: account, Root: scope.Root.ID, Scope: scope.Enrollment()})
	if e != nil {
		return e
	}
	sealed, e := s.SealFixtureScope(raw)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".scope-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(sealed)
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	a, e := windows.UTF16PtrFromString(f.Name())
	if e != nil {
		return e
	}
	b, e := windows.UTF16PtrFromString(filepath.Join(dir, "queue-scope.dpapi"))
	if e != nil {
		return e
	}
	return windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
func loadQueueEnrollment(dir string, s *auth.WindowsStore, c *drive.Client, account string) (*drive.MutationScope, error) {
	scope, bound, e := loadBoundQueueEnrollment(dir, s, c)
	if e != nil {
		return nil, e
	}
	if account != bound {
		return nil, errors.New("queue account mismatch")
	}
	return scope, nil
}

// DPAPI already authenticates the saved OAuth client and account binding;
// no network call is needed to recover the offline workspace.
func loadBoundQueueEnrollment(dir string, s *auth.WindowsStore, c *drive.Client) (*drive.MutationScope, string, error) {
	path := filepath.Join(dir, "queue-scope.dpapi")
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
		return nil, "", errors.New("queue enrollment unavailable")
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return nil, "", e
	}
	raw, e = s.UnsealFixtureScope(raw)
	if e != nil {
		return nil, "", e
	}
	var m queueEnrollment
	if json.Unmarshal(raw, &m) != nil || m.Schema != 22 || m.Account == "" || m.Root != m.Scope.Root.ID {
		return nil, "", errors.New("queue account/root mismatch")
	}
	scope, e := drive.RestoreMutationScope(c, m.Scope)
	return scope, m.Account, e
}

type PersistentQueueReport struct {
	RootID                                                                        uint64
	Workspace, CloudFolder                                                        string
	Captured, Recovered, Applied, Conflicts, Pending                              int
	Offline, SameRoot, ReservedIDRecovered, IndependentProgress, Retained, NoEcho bool
	CaptureMillis, ResumeMillis                                                   int64
}

const queueCrashExit = 75

func CheckPersistentQueue(ctx context.Context, c *drive.Client, s *auth.WindowsStore, dir, mode string) (out PersistentQueueReport, err error) {
	lease, err := acquirePreview(dir)
	if err != nil {
		return
	}
	defer lease.Close()
	if err = workerAccount(ctx, c, s); err != nil {
		return
	}
	account, err := c.AccountID(ctx)
	if err != nil {
		return
	}
	var scope *drive.MutationScope
	var desired drive.NamespaceIndex
	limits := drive.DefaultNamespaceLimits()
	indexPath := filepath.Join(dir, "desired.json")
	init := mode == "capture"
	if init {
		for _, v := range []string{"queue-scope.dpapi", "Dynamic Preview", "applied.json", "desired.json"} {
			if _, e := os.Lstat(filepath.Join(dir, v)); !errors.Is(e, os.ErrNotExist) {
				return out, errors.New("existing queue fixture retained")
			}
		}
		scope, err = drive.NewMutationScope(ctx, c)
		if err != nil {
			return
		}
		if err = saveQueueEnrollment(dir, s, account, scope); err != nil {
			return
		}
		desired, err = drive.BootstrapNamespace(ctx, c, scope.Root.ID, limits)
		if err != nil {
			return
		}
		if err = drive.SaveNamespaceIndex(indexPath, account, desired, limits); err != nil {
			return
		}
	} else if mode == "resume" {
		scope, err = loadQueueEnrollment(dir, s, c, account)
		if err != nil {
			return
		}
		if err = scope.Verify(ctx); err != nil {
			return
		}
		desired, err = drive.LoadNamespaceIndex(indexPath, account, scope.Root.ID, limits)
		if err != nil {
			return
		}
	} else {
		return out, errors.New("unknown queue mode")
	}
	p, err := openProjection(dir, account, desired, c, init)
	if err != nil {
		return
	}
	defer func() { err = errors.Join(err, p.fs.Disconnect()) }()
	p.reserveCheckpoint = func(scp *drive.MutationScope) error { return saveQueueEnrollment(dir, s, account, scp) }
	q, err := p.queue()
	if err != nil {
		return
	}
	out.Workspace = p.fs.path
	out.CloudFolder = scope.Root.Name
	out.RootID = p.state.LocalRoot
	if init {
		start := time.Now()
		p.fs.SetOffline(true)
		for name, body := range map[string]string{"a.txt": "first offline snapshot", "b.txt": "second offline snapshot", "c.txt": "third offline snapshot"} {
			f, e := os.OpenFile(filepath.Join(p.fs.path, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				return out, e
			}
			_, e = f.WriteString(body)
			if e == nil {
				e = f.Sync()
			}
			if e = errors.Join(e, f.Close()); e != nil {
				return out, e
			}
		}
		out.Captured, err = q.capture()
		if err != nil {
			return
		}
		out.CaptureMillis = time.Since(start).Milliseconds()
		jobs, e := q.pending()
		if e != nil || len(jobs) != 3 || out.Captured != 3 {
			return out, errors.Join(e, errors.New("offline queue incomplete"))
		}
		out.Offline = true
		out.Pending = 3
		// Reserve one identity after offline capture, persist scope BEFORE job.
		// Do not POST any file before process interruption.
		i := jobs[0].Intent
		i.Mutation.ID, err = scope.Reserve(ctx)
		if err != nil {
			return
		}
		if err = p.reserveCheckpoint(scope); err != nil {
			return
		}
		if err = q.withPath(jobs[0].Path, func() error { return p.saveLocal(i) }); err != nil {
			return
		}
		fmt.Printf("Persistent queue checkpoint: %+v\n", out)
		os.Exit(queueCrashExit)
	}
	start := time.Now()
	jobs, err := q.pending()
	if err != nil {
		return
	}
	if len(jobs) != 3 || jobs[0].Intent.Mutation.ID == "" {
		return out, errors.New("queue or reserved identity did not survive exit")
	}
	firstID := jobs[0].Intent.Mutation.ID
	out.Recovered = len(jobs)
	out.SameRoot = true
	report, err := q.drain(ctx, scope)
	if err != nil {
		return
	}
	if report.Applied != 3 || report.Pending != 0 {
		return out, errors.New("queue replay incomplete")
	}
	out.Applied = report.Applied
	if p.state.Applied.Nodes[firstID].File.Name != "a.txt" {
		return out, errors.New("reserved ID not reused")
	}
	out.ReservedIDRecovered = true
	// Deliberately produce one stale update and an independent new file.
	a := p.state.Applied.Nodes[firstID]
	if err = workerWrite(filepath.Join(p.fs.path, "a.txt"), "conflicting local snapshot"); err != nil {
		return
	}
	if err = os.WriteFile(filepath.Join(p.fs.path, "d.txt"), []byte("independent queued file"), 0600); err != nil {
		return
	}
	n, err := q.capture()
	if err != nil {
		return
	}
	if n != 2 {
		return out, errors.New("multi-intent capture incomplete")
	}
	cloud := []byte("different remote snapshot")
	after, err := scope.Apply(ctx, drive.NamespaceMutation{Kind: "update", ID: firstID, Parent: a.Parent, Name: a.File.Name, Before: a, Size: int64(len(cloud)), SHA256: namespaceHash(string(cloud))}, cloud)
	if err != nil {
		return
	}
	report, err = q.drain(ctx, scope)
	if err != nil {
		return
	}
	if report.Applied != 1 || report.Conflicts != 1 || report.Pending != 1 {
		return out, errors.New("conflict blocked independent job")
	}
	out.Applied += report.Applied
	out.Conflicts = report.Conflicts
	out.Pending = report.Pending
	out.IndependentProgress = true
	left, err := q.pending()
	if err != nil || len(left) != 1 || string(left[0].Intent.Data) != "conflicting local snapshot" {
		return out, errors.New("conflict snapshot lost")
	}
	f, err := c.Metadata(ctx, firstID)
	if err != nil || f.SHA256 != after.File.SHA256 {
		return out, errors.New("remote conflict overwritten")
	}
	data, err := os.ReadFile(filepath.Join(p.fs.path, "a.txt"))
	if err != nil || string(data) != "conflicting local snapshot" {
		return out, errors.New("local conflict overwritten")
	}
	out.Retained = true
	if n, e := q.capture(); e != nil || n != 0 {
		return out, errors.Join(e, errors.New("duplicate local queue intent"))
	}
	out.NoEcho = true
	out.ResumeMillis = time.Since(start).Milliseconds()
	return
}
