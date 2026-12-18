//go:build windows && amd64

package wincloud

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/drive"
	"hnd/clouddrive/syncengine"
)

type projectionRefresh struct {
	Target drive.NamespaceNode
	Cached bool
}

func (p *dynamicProjection) refreshCandidate(n drive.NamespaceNode) (drive.NamespaceIndex, error) {
	next := copyProjection(p.state.Applied)
	old, ok := next.Nodes[n.File.ID]
	if !ok || old.File.MimeType == drive.FolderMime || old.File.MimeType != n.File.MimeType || old.Parent != n.Parent || old.LocalName != n.LocalName || !eligibleProjection(n) || old.File.SHA256 == n.File.SHA256 {
		return next, errProjectionDeferred
	}
	a, ae := strconv.ParseUint(old.File.Version, 10, 64)
	b, be := strconv.ParseUint(n.File.Version, 10, 64)
	if ae != nil || be != nil || b <= a {
		return next, errProjectionDeferred
	}
	next.Nodes[n.File.ID] = n
	return next, next.Validate(drive.DefaultNamespaceLimits())
}
func (p *dynamicProjection) startRefresh(n drive.NamespaceNode, cached bool) error {
	if p.state.Pending != nil || p.state.Incoming != nil {
		return errors.New("another projection transaction pending")
	}
	if _, e := p.refreshCandidate(n); e != nil {
		return e
	}
	st := p.state
	st.Incoming = &projectionRefresh{n, cached}
	return p.save(st)
}
func (p *dynamicProjection) commitRefresh(n drive.NamespaceNode) error {
	if p.state.Incoming == nil || p.state.Incoming.Target.File.ID != n.File.ID || p.state.Incoming.Target.File.SHA256 != n.File.SHA256 {
		return errors.New("unmatched refresh intent")
	}
	next, e := p.refreshCandidate(n)
	if e != nil {
		return e
	}
	state := p.state
	state.Applied = next
	state.Incoming = nil
	if e = p.save(state); e != nil {
		return e
	}
	provider := p.fs.provider
	provider.mu.Lock()
	provider.byID[n.File.ID] = n.File
	delete(provider.blocked, n.File.ID)
	provider.mu.Unlock()
	return nil
}
func (p *dynamicProjection) recoverRefresh(ctx context.Context) error {
	pending := p.state.Incoming
	if pending == nil {
		return nil
	}
	n := pending.Target
	next, e := p.refreshCandidate(n)
	if e != nil {
		return e
	}
	full, e := projectionPath(p.fs.path, next, n.File.ID)
	if e != nil {
		return e
	}
	if e = p.parents(next, n.Parent); e != nil {
		return e
	}
	if _, e = p.inspect(full, n, true); e == nil {
		if pending.Cached {
			cached, e := p.fs.provider.cache.Open(ctx, n.File, nil)
			if e != nil {
				return e
			}
			cached.Close()
		}
		return p.commitRefresh(n)
	}
	// Windows may not yet have executed the update. The exact prior
	// clean version remains valid; preserve backups and retry later.
	if _, e = p.inspect(full, p.state.Applied.Nodes[n.File.ID], true); e == nil {
		state := p.state
		state.Incoming = nil
		if e = p.save(state); e != nil {
			return e
		}
		provider := p.fs.provider
		provider.mu.Lock()
		provider.byID[n.File.ID] = state.Applied.Nodes[n.File.ID].File
		delete(provider.blocked, n.File.ID)
		provider.mu.Unlock()
		return nil
	}
	return errors.New("interrupted projection refresh ambiguous; all data retained")
}
func (p *dynamicProjection) refreshUnopened(full string, old, n drive.NamespaceNode) error {
	path, e := windows.UTF16PtrFromString(full)
	if e != nil {
		return e
	}
	h, e := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(e, windows.ERROR_SHARING_VIOLATION) {
		return errProjectionDeferred
	}
	if e != nil {
		return e
	}
	defer windows.CloseHandle(h)
	info, e := inspectNativeHandle(h, old.File.ID, p.state.LocalRoot)
	if e != nil || info.dirty || !info.partial || info.onDisk != 0 || info.stamp != old.File.SHA256 || old.File.Size == nil || info.size != *old.File.Size {
		return errProjectionDeferred
	}
	if e = p.startRefresh(n, false); e != nil {
		return e
	}
	provider := p.fs.provider
	provider.mu.Lock()
	provider.blocked[n.File.ID] = true
	provider.mu.Unlock()
	stamp := []byte(encodeNativeIdentity(n.File))
	meta := fsMetadata{Size: *n.File.Size}
	result, _, _ := updatePlaceholder.Call(uintptr(h), uintptr(unsafe.Pointer(&meta)), uintptr(unsafe.Pointer(&stamp[0])), uintptr(len(stamp)), 0, 0, 7, 0, 0)
	runtime.KeepAlive(meta)
	runtime.KeepAlive(stamp)
	if e = hresult("refresh unopened native placeholder", result); e != nil {
		provider.blockHydration.Store(true)
		return e
	}
	check, e := inspectNativeHandle(h, n.File.ID, p.state.LocalRoot)
	if e != nil || check.dirty || check.stamp != n.File.SHA256 || check.size != *n.File.Size {
		provider.blockHydration.Store(true)
		return errors.New("unopened refresh identity not confirmed")
	}
	if e = p.commitRefresh(n); e != nil {
		provider.blockHydration.Store(true)
		return e
	}
	return nil
}

// Clean same-path payload refresh. Unopened placeholders receive only
// metadata; hydrated files retain their previous bytes in a recovery
// directory and the new verified cache before dehydration. Pinned files,
// partial dirty data, pending local edits and conflicts never enter it.
func (p *dynamicProjection) refreshIncoming(ctx context.Context, desired drive.NamespaceIndex) (updated, deferred int, err error) {
	ids := make([]string, 0, len(desired.Nodes))
	for id := range desired.Nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		n := desired.Nodes[id]
		old, ok := p.state.Applied.Nodes[id]
		if !ok || old.File.SHA256 == n.File.SHA256 || old.File.MimeType == drive.FolderMime {
			continue
		}
		if p.protected[id] {
			deferred++
			continue
		}
		if _, e := p.refreshCandidate(n); e != nil {
			deferred++
			continue
		}
		full, e := projectionPath(p.fs.path, p.state.Applied, id)
		if e != nil {
			deferred++
			continue
		}
		if e = p.parents(p.state.Applied, old.Parent); e != nil {
			deferred++
			continue
		}
		info, e := p.inspect(full, old, true)
		if e != nil {
			deferred++
			continue
		}
		path, e := windows.UTF16PtrFromString(full)
		if e != nil {
			return updated, deferred, e
		}
		attrs, e := windows.GetFileAttributes(path)
		if e != nil || attrs&0x80000 != 0 {
			deferred++
			continue
		}
		if info.partial {
			if info.onDisk != 0 {
				deferred++
				continue
			}
			e = p.refreshUnopened(full, old, n)
		} else {
			if old.File.Size == nil || *old.File.Size > drive.PreviewMaxBytes || *n.File.Size > drive.PreviewMaxBytes {
				deferred++
				continue
			}
			cached, ce := p.openManaged(ctx, n.File, p.source)
			if ce != nil {
				return updated, deferred, ce
			}
			recovery := filepath.Join(filepath.Dir(p.file), "incoming-recovery")
			if ce = os.MkdirAll(recovery, 0700); ce != nil {
				cached.Close()
				return updated, deferred, ce
			}
			if ce = privateDir(recovery); ce != nil {
				cached.Close()
				return updated, deferred, ce
			}
			adapter := &nativePull{root: &TreeRoot{path: filepath.Dir(full), provider: p.fs.provider}, name: filepath.Base(full), id: id, recovery: recovery, cache: p.fs.provider.cache, identityRoot: p.state.LocalRoot,
				beforeMeta: func(f drive.File) error {
					if f.ID != id || f.SHA256 != n.File.SHA256 {
						return errors.New("incoming cache identity mismatch")
					}
					return p.startRefresh(n, true)
				},
				afterMeta: func(f drive.File) error { return p.commitRefresh(n) },
			}
			e = adapter.Apply(ctx, filepath.Base(full), old.File.SHA256, n.File.SHA256, cached)
			cached.Close()
			if e == nil && !adapter.refreshed {
				e = errProjectionDeferred
			}
		}
		if errors.Is(e, errProjectionDeferred) || errors.Is(e, syncengine.ErrLocalChanged) {
			deferred++
			continue
		}
		if e != nil {
			return updated, deferred, e
		}
		updated++
	}
	return
}
