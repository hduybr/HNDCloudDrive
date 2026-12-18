//go:build windows && amd64

package wincloud

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/auth"
	"hnd/clouddrive/drive"
)

// The desired Drive catalog and the applied NTFS catalog are independent.
// A pending operation is flushed before the corresponding filesystem call.
// Recovery may confirm only the exact enrolled identity at its expected
// destination; it cannot adopt an arbitrary regular file or overwrite it.
type projectionOp struct {
	Target drive.NamespaceNode
	Move   bool
}
type projectionLedger struct {
	Schema    int
	Account   string
	LocalRoot uint64
	Applied   drive.NamespaceIndex
	Pending   *projectionOp
	Incoming  *projectionRefresh
}
type projectionSource struct {
	mu      sync.RWMutex
	source  drive.Source
	allowed map[string]string
}

func (s *projectionSource) allow(index drive.NamespaceIndex) {
	next := map[string]string{}
	for id, n := range index.Nodes {
		if n.File.MimeType != drive.FolderMime {
			next[id] = n.File.SHA256
		}
	}
	s.mu.Lock()
	s.allowed = next
	s.mu.Unlock()
}
func (s *projectionSource) Download(ctx context.Context, f drive.File) (io.ReadCloser, error) {
	s.mu.RLock()
	digest, ok := s.allowed[f.ID]
	src := s.source
	s.mu.RUnlock()
	if !ok || digest == "" || digest != f.SHA256 {
		return nil, errors.New("remote version outside current projected namespace")
	}
	if src == nil {
		return nil, errors.New("hydration source unavailable; local placeholder preserved")
	}
	return src.Download(ctx, f)
}

type dynamicProjection struct {
	fs                *TreeRoot
	source            *projectionSource
	file              string
	state             projectionLedger
	intentPath        string
	reserveCheckpoint func(*drive.MutationScope) error
	largeStore        *auth.WindowsStore
	protected         map[string]bool
	cachePolicy       func() (drive.ReclaimPolicy, error)
	cacheRemote       drive.ReclaimVerifier
	cacheReclaimed    int64
}
type ProjectionReport struct {
	Created, Moved, Deferred, Unsupported, Retained, Recovered int
	ApplyMillis                                                int64
}

const projectionLimit = 128 << 20
const projectionMaxBytes int64 = 1 << 30
const projectionCacheBytes int64 = 2 << 30

var errProjectionDeferred = errors.New("local namespace occupied or modified; retained")
var errProjectionCheckpoint = errors.New("injected projection commit interruption")

func eligibleProjection(n drive.NamespaceNode) bool {
	if n.File.MimeType == drive.FolderMime {
		return len(n.File.ID) <= 512
	}
	h, e := hex.DecodeString(n.File.SHA256)
	return e == nil && len(h) == 32 && strings.ToLower(n.File.SHA256) == n.File.SHA256 && len(n.File.ID) <= 440 && n.File.Size != nil && *n.File.Size >= 0 && *n.File.Size <= projectionMaxBytes && n.File.Capabilities.CanDownload && !strings.HasPrefix(n.File.MimeType, "application/vnd.google-apps.")
}
func copyProjection(i drive.NamespaceIndex) drive.NamespaceIndex {
	n := i
	n.Nodes = make(map[string]drive.NamespaceNode, len(i.Nodes))
	for k, v := range i.Nodes {
		n.Nodes[k] = v
	}
	return n
}
func (p *dynamicProjection) save(state projectionLedger) error {
	if e := state.Applied.Validate(drive.DefaultNamespaceLimits()); e != nil {
		return e
	}
	raw, e := json.Marshal(state)
	if e != nil {
		return e
	}
	if len(raw) > projectionLimit {
		return errors.New("projection ledger storage budget")
	}
	f, e := os.CreateTemp(filepath.Dir(p.file), ".projection-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(raw)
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
	b, e := windows.UTF16PtrFromString(p.file)
	if e != nil {
		return e
	}
	if e = windows.MoveFileEx(a, b, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); e != nil {
		return e
	}
	p.state = state
	return nil
}
func (p *dynamicProjection) candidate(op projectionOp) (drive.NamespaceIndex, error) {
	next := copyProjection(p.state.Applied)
	_, exists := next.Nodes[op.Target.File.ID]
	if exists != op.Move || !eligibleProjection(op.Target) {
		return next, errors.New("invalid projection operation")
	}
	next.Nodes[op.Target.File.ID] = op.Target
	if e := next.Validate(drive.DefaultNamespaceLimits()); e != nil {
		return next, e
	}
	return next, nil
}
func projectionPath(root string, index drive.NamespaceIndex, id string) (string, error) {
	if id == index.RootID {
		return root, nil
	}
	parts, e := index.RelativePath(id)
	if e != nil {
		return "", e
	}
	for _, s := range parts {
		if !filepath.IsLocal(s) || filepath.Base(s) != s || s == "." || strings.ContainsAny(s, "/\\:\x00<>|\"?*") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") {
			return "", errors.New("unsafe projected path")
		}
	}
	out := filepath.Join(append([]string{root}, parts...)...)
	// Longer paths are retained in the desired catalog until extended-path
	// support is validated for every CFAPI and Win32 call.
	if len([]rune(out)) > 240 {
		return "", errProjectionDeferred
	}
	return out, nil
}
func (p *dynamicProjection) inspect(full string, n drive.NamespaceNode, clean bool) (nativeInfo, error) {
	s, e := windows.UTF16PtrFromString(full)
	if e != nil {
		return nativeInfo{}, e
	}
	h, e := windows.CreateFile(s, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if e != nil {
		return nativeInfo{}, e
	}
	defer windows.CloseHandle(h)
	info, e := inspectNativeHandle(h, n.File.ID, p.state.LocalRoot)
	if e != nil {
		return info, e
	}
	dir := n.File.MimeType == drive.FolderMime
	if info.directory != dir || (!dir && (n.File.Size == nil || info.stamp != n.File.SHA256 || (clean && info.dirty) || (info.size != *n.File.Size && (!info.dirty || info.partial)))) {
		return info, errProjectionDeferred
	}
	return info, nil
}
func (p *dynamicProjection) parents(index drive.NamespaceIndex, id string) error {
	root, e := rootIdentity(p.fs.path)
	if e != nil || root != p.state.LocalRoot {
		return errors.New("projection sync root changed")
	}
	var chain []drive.NamespaceNode
	for id != index.RootID {
		n, ok := index.Nodes[id]
		if !ok || n.File.MimeType != drive.FolderMime {
			return errProjectionDeferred
		}
		chain = append(chain, n)
		id = n.Parent
	}
	for i := len(chain) - 1; i >= 0; i-- {
		n := chain[i]
		full, e := projectionPath(p.fs.path, index, n.File.ID)
		if e != nil {
			return e
		}
		if _, e = p.inspect(full, n, false); e != nil {
			return errors.Join(errProjectionDeferred, e)
		}
	}
	return nil
}
func pathExists(full string) (bool, error) {
	_, e := os.Lstat(full)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	return e == nil, e
}
func (p *dynamicProjection) create(n drive.NamespaceNode, full string) error {
	parent, e := windows.UTF16PtrFromString(filepath.Dir(full))
	if e != nil {
		return e
	}
	name, e := windows.UTF16PtrFromString(filepath.Base(full))
	if e != nil {
		return e
	}
	attr, flags, size := uint32(0x80), uint32(2), int64(0)
	id := []byte(n.File.ID)
	if n.File.MimeType == drive.FolderMime {
		attr = 0x10
		flags = 3
	} else {
		size = *n.File.Size
		id = []byte(encodeNativeIdentity(n.File))
		p.fs.provider.mu.Lock()
		p.fs.provider.byID[n.File.ID] = n.File
		p.fs.provider.mu.Unlock()
	}
	now := time.Now().UnixNano()/100 + 116444736000000000
	info := placeholderCreateInfo{Name: name, Metadata: fsMetadata{Basic: fileBasicInfo{Creation: now, Access: now, Write: now, Change: now, Attributes: attr}, Size: size}, Identity: unsafe.Pointer(&id[0]), IdentityLength: uint32(len(id)), Flags: flags}
	var done uint32
	result, _, _ := create.Call(uintptr(unsafe.Pointer(parent)), uintptr(unsafe.Pointer(&info)), 1, 1, uintptr(unsafe.Pointer(&done)))
	runtime.KeepAlive(parent)
	runtime.KeepAlive(name)
	runtime.KeepAlive(id)
	if e = hresult("dynamic create placeholder", result); e != nil {
		return e
	}
	if e = hresult("dynamic placeholder result", uintptr(uint32(info.Result))); e != nil {
		return e
	}
	if done != 1 {
		return errors.New("dynamic placeholder not created")
	}
	return nil
}

// A directory relocation carries its existing descendants without fetching
// their bytes. Check every member and refuse unknown or dirty children;
// no automatic local removal or replacement is performed.
func (p *dynamicProjection) checkSubtree(index drive.NamespaceIndex, id, full string) error {
	root := index.Nodes[id]
	if _, e := p.inspect(full, root, true); e != nil {
		return errors.Join(errProjectionDeferred, e)
	}
	if root.File.MimeType != drive.FolderMime {
		return nil
	}
	known := map[string]drive.NamespaceNode{}
	for k, n := range index.Nodes {
		if k == id {
			continue
		}
		path, e := projectionPath(p.fs.path, index, k)
		if e != nil {
			return e
		}
		rel, e := filepath.Rel(full, path)
		if e != nil {
			return e
		}
		if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		known[strings.ToLower(rel)] = n
	}
	seen := 0
	e := filepath.WalkDir(full, func(path string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if path == full {
			return nil
		}
		rel, e := filepath.Rel(full, path)
		if e != nil {
			return e
		}
		n, ok := known[strings.ToLower(rel)]
		if !ok {
			return errProjectionDeferred
		}
		if _, e = p.inspect(path, n, true); e != nil {
			return e
		}
		seen++
		return nil
	})
	if e != nil || seen != len(known) {
		return errors.Join(errProjectionDeferred, e)
	}
	return nil
}
func (p *dynamicProjection) finish(inject bool) error {
	if p.state.Pending == nil {
		return nil
	}
	op := *p.state.Pending
	next, e := p.candidate(op)
	if e != nil {
		return e
	}
	id := op.Target.File.ID
	target, e := projectionPath(p.fs.path, next, id)
	if e != nil {
		return e
	}
	if e = p.parents(next, op.Target.Parent); e != nil {
		return e
	}
	exists, e := pathExists(target)
	if e != nil {
		return e
	}
	if op.Move {
		old := p.state.Applied.Nodes[id]
		source, e := projectionPath(p.fs.path, p.state.Applied, id)
		if e != nil {
			return e
		}
		if strings.EqualFold(source, target) {
			return errProjectionDeferred
		} // case-only rename requires separate transaction
		if e = p.parents(p.state.Applied, old.Parent); e != nil {
			return e
		}
		present, e := pathExists(source)
		if e != nil {
			return e
		}
		switch {
		case present && !exists:
			if e = p.checkSubtree(p.state.Applied, id, source); e != nil {
				return e
			}
			a, e := windows.UTF16PtrFromString(source)
			if e != nil {
				return e
			}
			b, e := windows.UTF16PtrFromString(target)
			if e != nil {
				return e
			}
			// No REPLACE_EXISTING, COPY_ALLOWED, or delayed operation.
			guarded := p.fs.provider.denyChanges.Load()
			if guarded {
				p.fs.provider.allowVerifiedRename.Store(true)
			}
			e = windows.MoveFileEx(a, b, windows.MOVEFILE_WRITE_THROUGH)
			if guarded {
				p.fs.provider.allowVerifiedRename.Store(false)
			}
			if e != nil {
				return e
			}
		case !present && exists:
			// Interrupted after the rename. Verify exact identity at destination.
		default:
			return errProjectionDeferred
		}
		// Windows marks an internally moved placeholder out-of-sync.
		// Verify the retained ID/checksum under the durable remote journal
		// before acknowledging this specific rename as cloud-controlled.
		if e = p.confirmOwnReadOnlyRename(target, op.Target); e != nil {
			return e
		}
		if e = p.checkSubtree(next, id, target); e != nil {
			return e
		}
	} else {
		if !exists {
			if e = p.create(op.Target, target); e != nil {
				return e
			}
		}
		if _, e = p.inspect(target, op.Target, true); e != nil {
			return errors.Join(errProjectionDeferred, e)
		}
	}
	if inject {
		return errProjectionCheckpoint
	}
	state := p.state
	state.Applied = next
	state.Pending = nil
	if e = p.save(state); e != nil {
		return e
	}
	if op.Target.File.MimeType != drive.FolderMime {
		p.fs.provider.mu.Lock()
		p.fs.provider.byID[id] = op.Target.File
		p.fs.provider.mu.Unlock()
	}
	return nil
}
func (p *dynamicProjection) reconcile(desired drive.NamespaceIndex, inject bool) (out ProjectionReport, err error) {
	start := time.Now()
	defer func() { out.ApplyMillis = time.Since(start).Milliseconds() }()
	if e := desired.Validate(drive.DefaultNamespaceLimits()); e != nil {
		return out, e
	}
	if desired.RootID != p.state.Applied.RootID {
		return out, errors.New("projection root mismatch")
	}
	p.source.allow(desired)
	if p.state.Pending != nil {
		if e := p.finish(false); e != nil {
			return out, e
		}
		out.Recovered++
	}
	// Parents before children. Existing directories can relocate once; their
	// children's path resolves through the updated parent in the ledger.
	type item struct {
		id    string
		depth int
	}
	ordered := make([]item, 0, len(desired.Nodes))
	for id := range desired.Nodes {
		parts, e := desired.RelativePath(id)
		if e != nil {
			return out, e
		}
		ordered = append(ordered, item{id, len(parts)})
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].depth != ordered[j].depth {
			return ordered[i].depth < ordered[j].depth
		}
		return ordered[i].id < ordered[j].id
	})
	for _, v := range ordered {
		n := desired.Nodes[v.id]
		old, exists := p.state.Applied.Nodes[v.id]
		if p.protected[v.id] {
			out.Deferred++
			continue
		}
		if exists {
			a, ae := strconv.ParseUint(old.File.Version, 10, 64)
			b, be := strconv.ParseUint(n.File.Version, 10, 64)
			if ae != nil || be != nil || b < a {
				out.Deferred++
				continue
			}
		}
		if !eligibleProjection(n) {
			out.Unsupported++
			continue
		}
		if exists {
			// Content changes are handled by the separate Build18 refresh engine.
			// Do not misrepresent a new version as installed here.
			if old.File.MimeType != n.File.MimeType || old.File.SHA256 != n.File.SHA256 ||
				(old.File.Size == nil) != (n.File.Size == nil) || (old.File.Size != nil && *old.File.Size != *n.File.Size) {
				out.Deferred++
				continue
			}
			if old.Parent == n.Parent && old.LocalName == n.LocalName {
				continue
			}
		}
		if n.Parent != desired.RootID {
			actual, ok := p.state.Applied.Nodes[n.Parent]
			want := desired.Nodes[n.Parent]
			if !ok || actual.Parent != want.Parent || actual.LocalName != want.LocalName {
				out.Deferred++
				continue
			}
		}
		op := projectionOp{Target: n, Move: exists}
		next, e := p.candidate(op)
		if e != nil {
			out.Deferred++
			continue
		}
		target, e := projectionPath(p.fs.path, next, n.File.ID)
		if e != nil {
			out.Deferred++
			continue
		}
		occupied, e := pathExists(target)
		if e != nil {
			return out, e
		}
		if occupied {
			out.Deferred++
			continue
		}
		if e = p.parents(next, n.Parent); e != nil {
			out.Deferred++
			continue
		}
		if exists {
			source, e := projectionPath(p.fs.path, p.state.Applied, n.File.ID)
			if e != nil || p.checkSubtree(p.state.Applied, n.File.ID, source) != nil {
				out.Deferred++
				continue
			}
		}
		state := p.state
		state.Pending = &op
		if e = p.save(state); e != nil {
			return out, e
		}
		if e = p.finish(inject); e != nil {
			return out, e
		}
		if exists {
			out.Moved++
		} else {
			out.Created++
		}
	}
	for id := range p.state.Applied.Nodes {
		if _, ok := desired.Nodes[id]; !ok {
			out.Retained++
		}
	}
	return out, nil
}
func openProjection(dir, account string, desired drive.NamespaceIndex, source drive.Source, init bool) (p *dynamicProjection, err error) {
	return openProjectionNamed(dir, account, desired, source, init, "Dynamic Preview")
}
func openProjectionNamed(dir, account string, desired drive.NamespaceIndex, source drive.Source, init bool, rootName string) (p *dynamicProjection, err error) {
	if rootName != "Dynamic Preview" && rootName != "My Drive (Read Only)" {
		return nil, errors.New("unknown guarded projection root")
	}
	root := filepath.Join(dir, rootName)
	cache, err := drive.OpenManagedCache(filepath.Join(dir, "projection-cache"), projectionCacheBytes, 2)
	if err != nil {
		return nil, err
	}
	s := &projectionSource{source: source}
	s.allow(desired)
	p = &dynamicProjection{file: filepath.Join(dir, "applied.json"), source: s}
	if init {
		if err = os.Mkdir(root, 0700); err != nil {
			return nil, err
		}
		fs, e := registerPreviewTree(root, drive.TreePlan{}, cache, s, true)
		if e != nil {
			return nil, e
		}
		p.fs = fs
		// This root is new and has not published any user files. If setup
		// fails, release its registration as well as its connection.
		defer func() {
			if err != nil {
				err = errors.Join(err, fs.Close())
			}
		}()
		fs.provider.streaming.Store(true)
		// No placeholders exist during first registration. Reconnect with
		// strict viewing-only notifications before publishing real items.
		if rootName == "My Drive (Read Only)" {
			if e = fs.Disconnect(); e != nil {
				return nil, e
			}
			fs.provider.denyChanges.Store(true)
			if e = reconnectPersistentNative(&persistentNative{n: &nativeWorkspace{fs: fs}, root: root}); e != nil {
				return nil, e
			}
		}

		id, e := rootIdentity(root)
		if e != nil {
			return nil, e
		}
		state := projectionLedger{Schema: 1, Account: account, LocalRoot: id, Applied: drive.NamespaceIndex{RootID: desired.RootID, Cursor: "applied", Nodes: map[string]drive.NamespaceNode{}, Departed: map[string]drive.NamespaceNode{}}}
		if e = p.save(state); e != nil {
			return nil, e
		}
		return p, nil
	}
	st, e := os.Lstat(p.file)
	if e != nil || !st.Mode().IsRegular() || st.Size() > projectionLimit {
		return nil, errors.New("projection ledger unavailable")
	}
	raw, e := os.ReadFile(p.file)
	if e != nil {
		return nil, e
	}
	if json.Unmarshal(raw, &p.state) != nil || p.state.Schema != 1 || p.state.Account != account || p.state.LocalRoot == 0 || p.state.Applied.RootID != desired.RootID {
		return nil, errors.New("projection ledger binding mismatch")
	}
	if e = p.state.Applied.Validate(drive.DefaultNamespaceLimits()); e != nil {
		return nil, e
	}
	if p.state.Pending != nil {
		if _, e = p.candidate(*p.state.Pending); e != nil {
			return nil, e
		}
	}
	provider := &treeProvider{byID: map[string]drive.File{}, blocked: map[string]bool{}, cache: cache, source: s}
	for id, n := range p.state.Applied.Nodes {
		if n.File.MimeType != drive.FolderMime {
			provider.byID[id] = n.File
		}
	}
	if op := p.state.Pending; op != nil && op.Target.File.MimeType != drive.FolderMime {
		provider.byID[op.Target.File.ID] = op.Target.File
	}
	provider.streaming.Store(true)
	provider.blockHydration.Store(true)
	provider.denyChanges.Store(rootName == "My Drive (Read Only)")

	fs := &TreeRoot{path: root, provider: provider, registered: true}
	p.fs = fs
	temp := &persistentNative{n: &nativeWorkspace{fs: fs}, root: root}
	if e = reconnectPersistentNative(temp); e != nil {
		return nil, e
	}
	defer func() {
		if err != nil {
			fs.Disconnect()
		}
	}()
	id, e := rootIdentity(root)
	if e != nil || id != p.state.LocalRoot {
		return nil, errors.New("projection root identity mismatch")
	}
	// Pending reconciliation occurs while hydration is fenced. The desired
	// index is not authority to mutate cloud or adopt unknown local content.
	if p.state.Pending != nil {
		if e = p.finish(false); e != nil {
			return nil, e
		}
	}
	if e = p.recoverRefresh(context.Background()); e != nil {
		return nil, e
	}
	var recoveryJobs []queuedProjection
	recoveryRead := false
	for id, n := range p.state.Applied.Nodes {
		full, e := projectionPath(root, p.state.Applied, id)
		if e != nil {
			return nil, e
		}
		info, inspectErr := p.inspect(full, n, false)
		if inspectErr != nil && rootName == "My Drive (Read Only)" {
			// Windows may have completed an explicitly journalled Delete
			// before the cloud worker restarted. Only a truly missing
			// exact enrolled object with a matching account/root C: receipt
			// is allowed to reconnect. Nonempty registered directories
			// remain protected even if a forged/stale receipt exists.
			if n.File.MimeType != drive.FolderMime || emptyEnrolledFolder(p.state.Applied, n.File.ID) {
				present, pathErr := pathExists(full)
				if pathErr != nil {
					return nil, pathErr
				}
				if !present {
					approved, receiptErr := missingPersonalFileHasRecoveryReceipt(dir, account, p.state.Applied.RootID, n)
					if receiptErr != nil {
						return nil, receiptErr
					}
					if approved {
						continue
					}
				}
			}
			return nil, fmt.Errorf("personal projection changed without a verified C: recovery journal: %w", inspectErr)
		}
		if inspectErr != nil && rootName == "Dynamic Preview" && n.File.MimeType != drive.FolderMime {
			// Explorer can remove a known local file while offline. Merely
			// reopening the provider never means a cloud delete. Retain the
			// enrolled identity; a later explicit, snapshot-fenced command is
			// required before Google Trash may be touched.
			present, checkErr := pathExists(full)
			if checkErr == nil && !present {
				if parentErr := p.parents(p.state.Applied, n.Parent); parentErr == nil {
					continue
				}
			}
		}
		if inspectErr != nil {
			if !recoveryRead {
				// A replaced ordinary file is not a Cloud Files placeholder.
				// Read a durable local snapshot before allowing reconnect.
				recoveryJobs, e = p.pendingAtomicRecovery()
				if e != nil {
					return nil, errors.Join(inspectErr, e)
				}
				recoveryRead = true
			}
			trusted, e := p.recoverAtomicAt(full, n, recoveryJobs)
			if e != nil {
				return nil, errors.Join(inspectErr, e)
			}
			if !trusted {
				return nil, fmt.Errorf("validate applied projection: %w", inspectErr)
			}
			provider.mu.Lock()
			provider.blocked[id] = true
			provider.mu.Unlock()
			continue
		}
		if info.dirty && !info.directory {
			provider.mu.Lock()
			provider.blocked[id] = true
			provider.mu.Unlock()
		}
	}
	provider.blockHydration.Store(false)
	return p, nil
}
