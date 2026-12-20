//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"sync"
	"time"

	"hnd/clouddrive/auth"
	"hnd/clouddrive/workspaceproduct"
)

var (
	// Init returns this only for a clean, not-yet-enrolled local workspace.
	ErrWorkspaceNotEnrolled = errors.New("scoped workspace has not been enabled")
	// Init or CheckAuth returns this only for a known reachability failure.
	ErrWorkspaceOffline = errors.New("workspace is offline")
)

// WorkspaceWorkerBackend wires the standalone panel to a scoped workspace.
// Init is passive: it may resume prior opt-in, but must not ask for browser
// consent or create a workspace. Even when offline or awaiting sign-in, Init
// may return a callback to open a locally verified app-owned folder. Enroll
// is the single explicit opt-in/reconnect path. CheckAuth, if supplied, is
// passive and returns typed auth/connectivity errors before the worker cycle.
type WorkspaceWorkerBackend struct {
	Init      func(context.Context) (*workspaceproduct.Coordinator, func(context.Context) error, error)
	Enroll    func(context.Context) error
	CheckAuth func(context.Context) error

	mu               sync.Mutex
	wake             chan struct{}
	open             func(context.Context) error
	worker           *workspaceproduct.Coordinator
	loop             bool
	busy             bool
	running          bool
	initialized      bool
	configured       bool
	notEnrolled      bool
	unavailable      bool
	needsSignIn      bool
	attention        bool
	checked          bool
	dirty            bool
	discoveryPending bool
	generation       uint64
	letter           bool
	skipped          uint32
	pending          uint32
	conflict         uint32
	connection       WorkspaceUIConnectivity
}

func (b *WorkspaceWorkerBackend) Status(ctx context.Context) (WorkspaceUIStatus, error) {
	if err := ctx.Err(); err != nil {
		return WorkspaceUIStatus{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	pending := b.pending
	if b.dirty && pending == 0 {
		pending = 1 // uninspected local change, not a count of known queued files
	}
	return WorkspaceUIStatus{Configured: b.configured, FolderReady: b.open != nil,
		Checking: !b.initialized, AuthUnavailable: b.unavailable, NeedsSignIn: b.needsSignIn,
		Attention: b.attention, LastCheck: b.checked, InProgress: b.running,
		Letter: b.letter, Skipped: b.skipped, Pending: pending, Conflicts: b.conflict, Connectivity: b.connection}, nil
}

func needsWorkspaceSignIn(err error) bool {
	return errors.Is(err, auth.ErrNoSession) || errors.Is(err, auth.ErrReauthorize) ||
		errors.Is(err, auth.ErrWorkspaceAuthChanged) || errors.Is(err, auth.ErrWorkspaceAccount)
}

func (b *WorkspaceWorkerBackend) initResult(c *workspaceproduct.Coordinator, open func(context.Context) error, err error) error {
	if err == nil && (c == nil || open == nil) {
		err = workspaceproduct.ErrScope
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.initialized, b.busy, b.checked = true, false, false
	b.connection = WorkspaceUIUnknown
	if open != nil {
		b.open = open
	}
	switch {
	case err == nil:
		b.worker, b.configured = c, true
		b.notEnrolled, b.unavailable, b.needsSignIn, b.attention = false, false, false, false
	case errors.Is(err, ErrWorkspaceNotEnrolled):
		b.worker, b.open = nil, nil
		b.configured, b.notEnrolled, b.unavailable, b.needsSignIn, b.attention = false, true, false, false, false
	default:
		b.worker = nil
		b.notEnrolled = false
		b.unavailable = errors.Is(err, auth.ErrWorkspaceClientRequired)
		b.needsSignIn = needsWorkspaceSignIn(err)
		if b.open != nil || b.needsSignIn {
			// A typed no-session/reconnect error from Init is reserved for a
			// previously enabled workspace, not an empty installation.
			b.configured = true
		}
		if errors.Is(err, ErrWorkspaceOffline) {
			b.connection = WorkspaceUIOffline
		}
		b.attention = !b.unavailable && !b.needsSignIn && b.connection != WorkspaceUIOffline
	}
	return err
}

// Resume is a bounded passive probe. ErrWorkspaceNotEnrolled is a successful
// determination that the user must opt in. It is never a request to Enroll.
func (b *WorkspaceWorkerBackend) Resume(ctx context.Context) error {
	if b.Init == nil {
		return b.initResult(nil, nil, auth.ErrWorkspaceClientRequired)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	if b.busy {
		b.mu.Unlock()
		return workspaceproduct.ErrBusy
	}
	b.busy = true
	b.mu.Unlock()
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, open, err := b.Init(bounded)
	if err == nil {
		err = bounded.Err()
	}
	return b.initResult(c, open, err)
}

func (b *WorkspaceWorkerBackend) Enable(ctx context.Context) error {
	if b.Enroll == nil || b.Init == nil {
		return auth.ErrWorkspaceClientRequired
	}
	b.mu.Lock()
	if b.unavailable {
		b.mu.Unlock()
		return auth.ErrWorkspaceClientRequired
	}
	if b.busy || !b.initialized || (!b.notEnrolled && !b.needsSignIn) {
		b.mu.Unlock()
		return workspaceproduct.ErrBusy
	}
	b.busy, b.checked = true, false
	b.mu.Unlock()
	if err := ctx.Err(); err != nil {
		b.mu.Lock()
		b.busy = false
		b.mu.Unlock()
		return err
	}
	if err := b.Enroll(ctx); err != nil {
		b.mu.Lock()
		b.busy = false
		if errors.Is(err, auth.ErrWorkspaceClientRequired) {
			b.unavailable = true
		}
		b.mu.Unlock()
		return err
	}
	bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, open, err := b.Init(bounded)
	if err == nil {
		err = bounded.Err()
	}
	return b.initResult(c, open, err)
}

func (b *WorkspaceWorkerBackend) OpenFolder(ctx context.Context) error {
	b.mu.Lock()
	open := b.open
	b.mu.Unlock()
	if open == nil {
		return workspaceproduct.ErrScope
	}
	return open(ctx)
}

// InvalidateLocalChanges can be called by a trusted local watcher. An edit
// during a cycle invalidates that cycle's display evidence as well.
func (b *WorkspaceWorkerBackend) InvalidateLocalChanges() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.generation++
	b.checked = false
	b.dirty = b.configured
	if b.dirty && b.wake != nil {
		select {
		case b.wake <- struct{}{}:
		default:
		}
	}
}

func (b *WorkspaceWorkerBackend) Sync(ctx context.Context) error {
	b.mu.Lock()
	recoverLocal := b.worker == nil && b.configured && !b.busy && !b.needsSignIn && !b.unavailable
	b.mu.Unlock()
	if recoverLocal {
		if err := b.Resume(ctx); err != nil {
			return err
		}
	}
	b.mu.Lock()
	c, generation := b.worker, b.generation
	if c == nil || b.busy || b.needsSignIn || b.unavailable {
		b.mu.Unlock()
		return workspaceproduct.ErrBusy
	}
	b.busy, b.running, b.checked = true, true, false
	b.mu.Unlock()

	var r workspaceproduct.Report
	var err error
	if b.CheckAuth != nil {
		err = b.CheckAuth(ctx)
	}
	if err == nil {
		r, err = c.Cycle(ctx)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.busy, b.running = false, false
	b.attention = false
	b.discoveryPending = err == nil && r.Deferred > 0 && r.Scanned > 0 && r.HeldMissing == 0
	switch {
	case errors.Is(err, auth.ErrWorkspaceClientRequired):
		b.unavailable, b.connection = true, WorkspaceUIUnknown
	case needsWorkspaceSignIn(err):
		b.needsSignIn, b.connection = true, WorkspaceUIUnknown
	case errors.Is(err, ErrWorkspaceOffline):
		b.connection = WorkspaceUIOffline
	case err != nil:
		b.connection, b.attention = WorkspaceUIUnknown, true
	default:
		b.connection = WorkspaceUIUnknown
		if b.CheckAuth != nil || r.Published+r.Pulled+r.Unchanged+r.Conflicts > 0 {
			b.connection = WorkspaceUIOnline
		}
	}
	// Before Cycle, a failed auth probe carries no new queue evidence.
	if err == nil || r != (workspaceproduct.Report{}) {
		b.pending = uint32(r.Deferred + r.Failed + r.HeldMissing)
		b.skipped = uint32(r.Skipped)
		b.conflict = uint32(r.Conflicts)
	}
	if err == nil && generation == b.generation {
		b.checked = b.pending == 0 && b.conflict == 0 && r.Skipped == 0 && b.connection == WorkspaceUIOnline
		if b.pending == 0 && b.conflict == 0 && r.Skipped == 0 {
			b.dirty = false
		}
	}
	// The worker does not own a native watcher; no sticky Verified assertion.
	return err
}

// Run resumes passive state and polls only an enabled workspace. It never
// invokes Enable, Enroll, a consent browser or a browse action.
func (b *WorkspaceWorkerBackend) Run(ctx context.Context, interval time.Duration) error {
	if interval < time.Second {
		return workspaceproduct.ErrScope
	}
	b.mu.Lock()
	if b.loop {
		b.mu.Unlock()
		return workspaceproduct.ErrBusy
	}
	b.loop = true
	b.wake = make(chan struct{}, 1)
	wake := b.wake
	b.mu.Unlock()
	defer func() { b.mu.Lock(); b.loop = false; b.mu.Unlock() }()

	for ctx.Err() == nil {
		b.mu.Lock()
		resume := !b.busy && b.worker == nil && !b.notEnrolled && !b.unavailable && !b.needsSignIn
		b.mu.Unlock()
		if resume {
			_ = b.Resume(ctx)
		}
		b.mu.Lock()
		poll := !b.busy && b.worker != nil && !b.unavailable && !b.needsSignIn
		b.mu.Unlock()
		if poll {
			bounded, cancel := context.WithTimeout(ctx, 90*time.Second)
			_ = b.Sync(bounded)
			cancel()
		}
		next := interval
		b.mu.Lock()
		if b.dirty && b.discoveryPending && !b.attention && !b.needsSignIn && b.connection != WorkspaceUIOffline {
			next = 3 * time.Second
		}
		b.mu.Unlock()
		wait := time.NewTimer(next)
		select {
		case <-ctx.Done():
			wait.Stop()
		case <-wake:
			wait.Stop()
			// Wait for normal save/rename bursts and the scanner stability window.
			delay := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				delay.Stop()
				return ctx.Err()
			case <-delay.C:
			}
		case <-wait.C:
		}
	}
	return ctx.Err()
}

func (b *WorkspaceWorkerBackend) SetWorkspaceLetter(mapped bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.letter = mapped
}
