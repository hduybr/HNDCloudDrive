//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"hnd/clouddrive/drive"
)

type treeProvider struct {
	legacyFence         legacyDeleteFence
	legacyDelete        bool
	byID                map[string]drive.File
	blocked             map[string]bool // edited placeholder: never serve its obsolete baseline
	cache               *drive.Cache
	source              drive.Source
	offline             atomic.Bool
	blockHydration      atomic.Bool
	streaming           atomic.Bool
	denyChanges         atomic.Bool // registered viewing-only Cloud Files root
	deniedChanges       atomic.Int64
	allowVerifiedRename atomic.Bool // only during an identity-checked remote move
	// An optional local-only synchronous delete stage hook is installed
	// exclusively by a verified generated mutation-scope test. Personal
	// Z: remains read-only until a separately audited enrollment exists.
	stageScopedDelete func(*callbackInfo) error
	onFileClose       func(*callbackInfo)
	fileCloses        atomic.Int64
	allowUserRename   func(*callbackInfo, *fetchParams) error // local move journaled after NTFS commit

	fetches  atomic.Int64
	mu       sync.Mutex
	firstErr error
}

func (p *treeProvider) fail(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.firstErr == nil {
		p.firstErr = err
	}
}

var treeSequence atomic.Uint64
var treeProviders sync.Map
var treeCallback = syscall.NewCallback(dispatchTree)

func dispatchTree(info *callbackInfo, params *fetchParams) uintptr {
	if info == nil || info.Size < uint32(unsafe.Sizeof(callbackInfo{})) {
		return 0
	}
	v, ok := treeProviders.Load(info.Context)
	if !ok {
		return 0
	}
	return v.(*treeProvider).fetch(info, params)
}
func (p *treeProvider) fetch(info *callbackInfo, params *fetchParams) uintptr {
	if params == nil || params.Size < 32 {
		return 0
	}
	p.fetches.Add(1)
	op := operationInfo{Size: uint32(unsafe.Sizeof(operationInfo{})), Connection: info.Connection, Transfer: info.Transfer, Correlation: info.Correlation, Request: info.Request}
	tr := transferParams{Size: uint32(unsafe.Sizeof(transferParams{})), Status: -1073741823, Offset: params.RequiredOffset, Length: params.RequiredLength}
	var data []byte
	streamed := false
	func() {
		if info.Identity == nil || info.IdentityLength == 0 || info.IdentityLength > 512 {
			p.fail(errors.New("unknown placeholder identity"))
			return
		}
		if p.blockHydration.Load() {
			p.fail(errors.New("fixture hydration fenced after editing"))
			return
		}
		id, stamp, valid := decodeNativeIdentity(string(unsafe.Slice((*byte)(info.Identity), int(info.IdentityLength))))
		if !valid {
			p.fail(errors.New("invalid placeholder identity"))
			return
		}
		p.mu.Lock()
		f, ok := p.byID[id]
		blocked := p.blocked[id]
		p.mu.Unlock()
		if blocked || (stamp != "" && stamp != f.SHA256) {
			p.fail(errors.New("edited or stale placeholder hydration deferred"))
			return
		}
		if !ok || f.Size == nil || *f.Size != info.FileSize || *f.Size <= 0 || (*f.Size > drive.PreviewMaxBytes && (!p.streaming.Load() || *f.Size > projectionMaxBytes)) {
			p.fail(errors.New("placeholder identity or size mismatch"))
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		src := p.source
		if p.offline.Load() {
			src = nil
		}
		file, e := p.cache.Open(ctx, f, src)
		if e != nil {
			p.fail(e)
			return
		}
		defer file.Close()
		if *f.Size > drive.PreviewMaxBytes {
			streamed = p.streamHydration(ctx, file, f, id, op, params)
			return
		}
		data, e = io.ReadAll(io.LimitReader(file, *f.Size+1))
		if e != nil || int64(len(data)) != *f.Size {
			p.fail(errors.New("incomplete hydration"))
			return
		}
		sha := sha256.Sum256(data)
		md := md5.Sum(data)
		if (f.SHA256 != "" && !strings.EqualFold(f.SHA256, hex.EncodeToString(sha[:]))) || (f.MD5 != "" && !strings.EqualFold(f.MD5, hex.EncodeToString(md[:]))) {
			p.fail(errors.New("cached hydration checksum mismatch"))
			return
		}
		p.mu.Lock()
		current := p.byID[id]
		obsolete := p.blockHydration.Load() || p.blocked[id] || current.SHA256 != f.SHA256
		p.mu.Unlock()
		if obsolete {
			p.fail(errors.New("placeholder version changed during hydration"))
			return
		}
		tr.Status = 0
		tr.Offset = 0
		tr.Length = int64(len(data))
		tr.Buffer = unsafe.Pointer(&data[0])
	}()
	if streamed {
		return 0
	}
	r, _, _ := execute.Call(uintptr(unsafe.Pointer(&op)), uintptr(unsafe.Pointer(&tr)))
	runtime.KeepAlive(data)
	if e := hresult("tree hydration", r); e != nil {
		p.fail(e)
	}
	return 0
}

type TreeRoot struct {
	path                  string
	key                   int64
	contextID             uintptr
	provider              *treeProvider
	callbacks             [5]callbackRegistration
	registered, connected bool
}

func RegisterPreviewTree(path string, plan drive.TreePlan, cache *drive.Cache, source drive.Source) (*TreeRoot, error) {
	return registerPreviewTree(path, plan, cache, source, false)
}

// Only the isolated refresh test can select dehydrating updates.
func registerPreviewTree(path string, plan drive.TreePlan, cache *drive.Cache, source drive.Source, refreshable bool) (f *TreeRoot, err error) {
	if !filepath.IsAbs(path) || len(plan.Entries) > 128 || cache == nil {
		return nil, errors.New("invalid tree fixture")
	}
	entries, e := os.ReadDir(path)
	if e != nil || len(entries) != 0 {
		return nil, errors.New("empty isolated root required")
	}
	p := &treeProvider{byID: map[string]drive.File{}, cache: cache, source: source}
	// Validate the whole plan before registering; reject traversal and duplicate paths.
	paths := map[string]bool{"": true}
	for _, entry := range plan.Entries {
		if len(entry.Path) == 0 || len(entry.Path) > 9 {
			return nil, errors.New("invalid tree path")
		}
		for _, n := range entry.Path {
			if !filepath.IsLocal(n) || filepath.Base(n) != n || n == "." || strings.ContainsAny(n, "/\\:\x00") {
				return nil, errors.New("unsafe tree component")
			}
		}
		joined := strings.ToLower(filepath.Join(entry.Path...))
		parent := filepath.Dir(joined)
		if parent == "." {
			parent = ""
		}
		if !paths[parent] {
			return nil, errors.New("missing directory parent")
		}
		if _, exists := paths[joined]; exists {
			return nil, errors.New("duplicate tree path")
		}
		paths[joined] = entry.Directory
		if !entry.Directory {
			if entry.File.Size == nil || *entry.File.Size < 0 || *entry.File.Size > drive.PreviewMaxBytes || entry.File.ID == "" || len(entry.File.ID) > 512 {
				return nil, errors.New("invalid tree file")
			}
			if _, ok := p.byID[entry.File.ID]; ok {
				return nil, errors.New("duplicate tree file ID")
			}
			p.byID[entry.File.ID] = entry.File
		}
	}
	if _, e = PlatformInfo(); e != nil {
		return nil, e
	}
	root, e := syscall.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	name, _ := syscall.UTF16PtrFromString("HND CloudDrive Tree Preview")
	version, _ := syscall.UTF16PtrFromString("0.1.0-dev.18")
	reg := syncRegistration{Size: uint32(unsafe.Sizeof(syncRegistration{})), Name: name, Version: version, ProviderID: [16]byte{0x61, 0xb0, 0x90, 0x1d, 0x59, 0x2b, 0x48, 0x4b, 0xae, 0x21, 0x93, 0x8c, 0x63, 0x51, 0xc9, 0x02}}
	policies := syncPolicies{Size: uint32(unsafe.Sizeof(syncPolicies{})), Hydration: 2, Population: 3, InSync: 0x100}
	r, _, _ := register.Call(uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&reg)), uintptr(unsafe.Pointer(&policies)), 0)
	runtime.KeepAlive(root)
	runtime.KeepAlive(name)
	runtime.KeepAlive(version)
	if e = hresult("register tree", r); e != nil {
		return nil, e
	}
	f = &TreeRoot{path: path, provider: p, registered: true, contextID: uintptr(treeSequence.Add(1))}
	keep := f
	defer func() {
		if err != nil {
			err = errors.Join(err, keep.Close())
		}
	}()
	treeProviders.Store(f.contextID, p)
	f.callbacks = guardedTreeCallbacks(false)
	r, _, _ = connect.Call(uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&f.callbacks[0])), f.contextID, 0, uintptr(unsafe.Pointer(&f.key)))
	runtime.KeepAlive(root)
	if e = hresult("connect tree", r); e != nil {
		treeProviders.Delete(f.contextID)
		return nil, e
	}
	f.connected = true
	now := time.Now().UnixNano()/100 + 116444736000000000
	for _, entry := range plan.Entries {
		parent := path
		if len(entry.Path) > 1 {
			parent = filepath.Join(append([]string{path}, entry.Path[:len(entry.Path)-1]...)...)
		}
		parent16, e := syscall.UTF16PtrFromString(parent)
		if e != nil {
			return nil, e
		}
		name16, e := syscall.UTF16PtrFromString(entry.Path[len(entry.Path)-1])
		if e != nil {
			return nil, e
		}
		id := []byte(entry.File.ID)
		if len(id) == 0 || len(id) > 512 {
			return nil, errors.New("invalid placeholder identity")
		}
		attr, flags, size := uint32(0x80), uint32(2|8), int64(0)
		if entry.Directory {
			attr = 0x10
			flags = 1 | 2
		} else {
			size = *entry.File.Size
			if refreshable {
				flags = 2
			}
		}
		info := placeholderCreateInfo{Name: name16, Metadata: fsMetadata{Basic: fileBasicInfo{Creation: now, Access: now, Write: now, Change: now, Attributes: attr}, Size: size}, Identity: unsafe.Pointer(&id[0]), IdentityLength: uint32(len(id)), Flags: flags}
		var processed uint32
		r, _, _ = create.Call(uintptr(unsafe.Pointer(parent16)), uintptr(unsafe.Pointer(&info)), 1, 1, uintptr(unsafe.Pointer(&processed)))
		runtime.KeepAlive(parent16)
		runtime.KeepAlive(name16)
		runtime.KeepAlive(id)
		if e = hresult("create tree placeholder", r); e != nil {
			return nil, e
		}
		if e = hresult("tree placeholder result", uintptr(uint32(info.Result))); e != nil {
			return nil, e
		}
		if processed != 1 {
			return nil, fmt.Errorf("tree placeholder not created")
		}
	}
	return f, nil
}
func (f *TreeRoot) Fetches() int64    { return f.provider.fetches.Load() }
func (f *TreeRoot) SetOffline(v bool) { f.provider.offline.Store(v) }
func (f *TreeRoot) FetchError() error {
	f.provider.mu.Lock()
	defer f.provider.mu.Unlock()
	return f.provider.firstErr
}
func (f *TreeRoot) Disconnect() error {
	if !f.connected {
		return nil
	}
	r, _, _ := disconnect.Call(uintptr(f.key))
	if e := hresult("disconnect tree", r); e != nil {
		return e
	}
	treeProviders.Delete(f.contextID)
	f.connected = false
	return f.provider.legacyFence.drain()
}
func (f *TreeRoot) Close() error {
	if e := f.Disconnect(); e != nil {
		return e
	}
	if !f.registered {
		return nil
	}
	root, e := syscall.UTF16PtrFromString(f.path)
	if e != nil {
		return e
	}
	r, _, _ := unregister.Call(uintptr(unsafe.Pointer(root)))
	runtime.KeepAlive(root)
	if e = hresult("unregister tree", r); e != nil {
		return e
	}
	f.registered = false
	return nil
}

// FenceHydration protects the isolated single-file fixture against fetching an obsolete baseline after a local edit.
func (f *TreeRoot) FenceHydration() { f.provider.blockHydration.Store(true) }
