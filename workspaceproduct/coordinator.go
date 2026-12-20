package workspaceproduct

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"hnd/clouddrive/journal"
	"hnd/clouddrive/workspace"
)

const discoveryDwell = 750 * time.Millisecond

// FileStamp observes identity and change evidence from one pinned NTFS file
// handle. It is discovery evidence only; actual body SHA/size are read again.
type FileStamp struct {
	Volume, FileID, Size, LastWrite uint64
}

type Listing struct {
	Stamps   map[string]FileStamp // set by the production NTFS scanner; nil only for controlled inventories
	RootKey  string
	Names    []string
	Complete bool
	Skipped  int
}

type Scanner interface {
	Scan(context.Context) (Listing, error)
}

// Registry is dedicated to one authenticated workspace; it exposes only locally
// enrolled or remotely verified documents under that binding. List must be
// complete; Bind must durably and idempotently register an exact key/name, not
// rename or adopt untrusted cloud data.
type Registry interface {
	List(context.Context) ([]Document, error)
	Bind(context.Context, Document) error
}

type VersionStore interface {
	workspace.Store
	Catalog(context.Context) (workspace.Catalog, error)
}

type LocalDocument interface {
	Read(context.Context) (workspace.Local, []byte, error)
	Apply(context.Context, workspace.Decision, io.Reader) error
	Resume(context.Context) error
	CanPublish(journal.Job) error
	ConfirmUpload(context.Context, workspace.Revision) error
}

type Endpoint struct {
	RequireRemoteBootstrap bool // Never upload an unmanaged local file in place of a discovered remote seed.
	Binding                workspace.LedgerBinding
	Journal                *journal.Journal
	IntentDir              string
	Provider               VersionStore
	Local                  LocalDocument
}

type Config struct {
	// RequireExtensionForAutoEnrollment keeps unknown, extensionless Office
	// replacement files local in desktop indexed primary discovery. Already
	// bound names remain eligible, including prior extensionless documents.
	RequireExtensionForAutoEnrollment bool
	RemoteDiscoveryOnly               bool // Unknown local names are never registered by a following device.
	WorkspaceID, RootKey, AccountKey  string
	Scanner                           Scanner
	Registry                          Registry
	Open                              func(context.Context, Document) (*Endpoint, error)
	// Acquire provides a workspace-scoped OS single-owner lease. It is
	// required for both manual cycles and the polling worker. Open may only
	// return endpoints scoped to this lease's exact authorized account/root.
	Acquire    func(context.Context) (func(), error)
	MaxActions int // Maximum documents attempted per cycle; default 8.
}

type Report struct {
	Scanned, Registered, Published, Pulled                       int
	Conflicts, HeldMissing, Unchanged, Deferred, Failed, Skipped int
}

type Coordinator struct {
	cfg      Config
	mu       sync.Mutex
	running  atomic.Bool
	cursor   string
	observed map[string]discoveryObservation
}

type discoveryObservation struct {
	name  string
	stamp FileStamp
	since time.Time
}

func New(cfg Config) (*Coordinator, error) {
	if !workspaceID.MatchString(cfg.WorkspaceID) || !digest.MatchString(cfg.RootKey) || !digest.MatchString(cfg.AccountKey) ||
		cfg.Scanner == nil || cfg.Registry == nil || cfg.Open == nil || cfg.Acquire == nil || cfg.MaxActions < 0 || cfg.MaxActions > MaxDocuments {
		return nil, ErrScope
	}
	if cfg.MaxActions == 0 {
		cfg.MaxActions = 8
	}
	return &Coordinator{cfg: cfg}, nil
}

// Run executes bounded serialized cycles until cancellation. Untrusted error
// details are not forwarded to result listeners; construction/integration
// must not start this worker until explicit workspace opt-in.
func (c *Coordinator) Run(ctx context.Context, interval time.Duration, onResult func(Report, error)) error {
	if interval < time.Second {
		return ErrScope
	}
	if !c.running.CompareAndSwap(false, true) {
		return ErrBusy
	}
	defer c.running.Store(false)
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		r, e := c.Cycle(ctx)
		if onResult != nil {
			onResult(r, e)
		}
		wait := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			wait.Stop()
			return ctx.Err()
		case <-wait.C:
		}
	}
}

func (c *Coordinator) Cycle(ctx context.Context) (out Report, err error) {
	if !c.mu.TryLock() {
		return out, ErrBusy
	}
	defer c.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return out, e
	}
	release, e := c.cfg.Acquire(ctx)
	if e != nil || release == nil {
		return out, ErrBusy
	}
	defer release()

	prior := c.observed
	c.observed = nil // Incomplete cycle never carries forward stability evidence.
	in, e := c.cfg.Scanner.Scan(ctx)
	if errors.Is(e, ErrLimit) {
		return out, ErrLimit
	}
	if e != nil || !in.Complete || in.RootKey != c.cfg.RootKey {
		return out, ErrInventory
	}
	if len(in.Names) > MaxDocuments {
		return out, ErrLimit
	}
	out.Scanned, out.Skipped = len(in.Names), in.Skipped
	have, e := c.cfg.Registry.List(ctx)
	if e != nil {
		return out, ErrInventory
	}
	if len(have) > MaxDocuments {
		return out, ErrLimit
	}

	known := make(map[string]Document, len(have))
	for _, d := range have {
		canonical, e := DocumentForName(d.Name)
		if isTransientName(d.Name) {
			out.Skipped++
			continue
		}
		if e != nil || canonical != d || known[d.Key] != (Document{}) {
			return out, ErrInventory
		}
		known[d.Key] = d
	}
	seen := make(map[string]bool, len(in.Names))
	pool := make(map[string]Document, len(have)+len(in.Names))
	for _, d := range known {
		pool[d.Key] = d
	}
	for _, n := range in.Names {
		if isTransientName(n) {
			out.Skipped++
			continue
		}
		d, e := DocumentForName(n)
		if e != nil || seen[d.Key] {
			return out, ErrInventory
		}
		seen[d.Key] = true
		// Preserve the original spelling for the same Win32 file, not a
		// second key or an implicit remote rename.
		if _, ok := known[d.Key]; !ok {
			if c.cfg.RemoteDiscoveryOnly || c.cfg.RequireExtensionForAutoEnrollment && filepath.Ext(d.Name) == "" {
				out.Skipped++
				continue
			}
			pool[d.Key] = d
		}
	}
	if len(pool) > MaxDocuments {
		return out, ErrLimit
	}
	// Stability applies only to registering a new native entry, never
	// to observing user edits on previously registered files.
	fresh := make(map[string]discoveryObservation)
	now := time.Now()
	if in.Stamps != nil {
		for key, d := range pool {
			if _, ok := known[key]; ok {
				continue
			}
			stamp, ok := in.Stamps[d.Name]
			if !ok || stamp.FileID == 0 {
				return out, ErrInventory
			}
			seen := prior[key]
			if seen.name != d.Name || seen.stamp != stamp {
				seen = discoveryObservation{name: d.Name, stamp: stamp, since: now}
			}
			fresh[key] = seen
			if now.Sub(seen.since) < discoveryDwell {
				delete(pool, key)
				out.Deferred++
			}
		}
	}
	c.observed = fresh
	ds := make([]Document, 0, len(pool))
	for _, d := range pool {
		ds = append(ds, d)
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].Key < ds[j].Key })
	if len(ds) == 0 {
		return out, nil
	}
	i := sort.Search(len(ds), func(i int) bool { return ds[i].Key > c.cursor })
	if i == len(ds) {
		i = 0
	}
	budget := min(c.cfg.MaxActions, len(ds))
	out.Deferred += len(ds) - budget
	for n := 0; n < budget; n++ {
		if e := ctx.Err(); e != nil {
			out.Deferred += budget - n
			return out, e
		}
		d := ds[(i+n)%len(ds)]
		c.cursor = d.Key
		if _, ok := known[d.Key]; !ok {
			if e := c.cfg.Registry.Bind(ctx, d); e != nil {
				out.Failed++
				continue
			}
			out.Registered++
		}
		if e := c.runDocument(ctx, d, &out); e != nil {
			out.Failed++
		}
	}
	if e := ctx.Err(); e != nil {
		return out, e
	}
	if out.Failed > 0 {
		return out, ErrDocument
	}
	return out, nil
}

func (c *Coordinator) runDocument(ctx context.Context, d Document, out *Report) error {
	f, e := c.cfg.Open(ctx, d)
	if e != nil {
		return e
	}
	scope := workspace.Scope{Workspace: c.cfg.WorkspaceID, Document: d.Key}
	if f == nil || f.Local == nil || f.Provider == nil || f.Journal == nil || !filepath.IsAbs(f.IntentDir) ||
		f.Binding.Scope != scope || f.Binding.AccountKey != c.cfg.AccountKey || f.Binding.FolderID == "" || f.Binding.LocalRootKey != c.cfg.RootKey {
		return ErrScope
	}
	if e = f.Local.Resume(ctx); e != nil {
		return e
	}
	local, b, e := f.Local.Read(ctx)
	if e != nil {
		return e
	}
	if local.Pending {
		return ErrInventory
	}
	if !snapshotMatches(local, b) {
		return ErrInventory
	}
	pending, e := f.Journal.Pending()
	if e != nil {
		return e
	}
	if len(pending) > 1 {
		return ErrInventory
	}
	if !local.Present && (local.Applied != "" || len(pending) > 0) {
		out.HeldMissing++
		return nil
	}
	catalog, e := f.Provider.Catalog(ctx)
	if e != nil {
		return e
	}
	// A live fork freezes this one document, even if local edits or a queued
	// retry would otherwise be publishable. Other documents remain independent.
	tip, e := catalog.Plan(workspace.Local{})
	if e != nil {
		return e
	}
	if tip.Action == workspace.Conflict {
		out.Conflicts++
		return nil
	}
	if f.RequireRemoteBootstrap && local.Applied == "" && (local.Present || len(pending) > 0) {
		out.Conflicts++
		return nil
	}
	if len(pending) == 1 {
		if pending[0].Path != d.Name {
			return ErrScope
		}
		if e = flush(ctx, d, f, pending[0]); e != nil {
			return e
		}
		out.Published++
		return nil
	}
	decision, e := catalog.Plan(local)
	if e != nil {
		return e
	}
	switch decision.Action {
	case workspace.NoChange:
		out.Unchanged++
	case workspace.Conflict:
		out.Conflicts++
	case workspace.HoldMissing:
		out.HeldMissing++
	case workspace.Publish:
		if !local.Present || local.Content != decision.Expected {
			return ErrInventory
		}
		job, e := f.Journal.Stage(d.Name, decision.Parent, bytes.NewReader(b))
		if e != nil {
			return e
		}
		if e = flush(ctx, d, f, job); e != nil {
			return e
		}
		out.Published++
	case workspace.Pull:
		if e = pull(ctx, scope, decision, f); e != nil {
			return e
		}
		out.Pulled++
	default:
		return ErrInventory
	}
	return nil
}

func snapshotMatches(v workspace.Local, b []byte) bool {
	if !v.Present {
		return len(b) == 0 && v.Content == (workspace.Content{})
	}
	h, n := content(b)
	return n <= MaxDataSize && v.Content == (workspace.Content{SHA256: h, Size: n})
}

func flush(ctx context.Context, d Document, f *Endpoint, job journal.Job) error {
	p := workspace.Publisher{Scope: f.Binding.Scope, DocumentName: d.Name, IntentDir: f.IntentDir, Provider: f.Provider,
		BeforePublish: f.Local.CanPublish, BeforeAck: f.Local.ConfirmUpload,
	}
	ok, e := f.Journal.FlushOne(ctx, p)
	if e != nil {
		return e
	}
	if !ok {
		return ErrInventory
	}
	got, _, e := f.Local.Read(ctx)
	if e != nil {
		return e
	}
	if got.Pending || got.Applied != job.ID {
		return ErrInventory
	}
	return nil
}

func pull(ctx context.Context, s workspace.Scope, d workspace.Decision, f *Endpoint) error {
	if d.Head.Scope != s || d.Head.ObjectID == "" || d.Head.Content.Size < 0 || d.Head.Content.Size > MaxDataSize {
		return ErrScope
	}
	head, r, e := f.Provider.Read(ctx, s, d.Head.ObjectID)
	if e != nil {
		if r != nil {
			_ = r.Close()
		}
		return e
	}
	if r == nil {
		return ErrInventory
	}
	b, e := io.ReadAll(io.LimitReader(r, d.Head.Content.Size+1))
	e = errors.Join(e, r.Close())
	hash, n := content(b)
	if e != nil || head != d.Head || head.Content != (workspace.Content{SHA256: hash, Size: n}) {
		return ErrInventory
	}
	if e = f.Local.Apply(ctx, d, bytes.NewReader(b)); e != nil {
		return e
	}
	got, working, e := f.Local.Read(ctx)
	if e != nil {
		return e
	}
	if !got.Present || got.Pending || got.Applied != head.ID || got.Content != head.Content || !snapshotMatches(got, working) {
		return ErrInventory
	}
	return nil
}
