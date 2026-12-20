//go:build windows && amd64

// Package wincloud is the initial native Cloud Files API integration.
// It intentionally registers only fresh, isolated development sync roots.
// No real Google Drive account or production sync is connected yet.
package wincloud

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var dll = syscall.NewLazyDLL("cldapi.dll")
var getPlatform = dll.NewProc("CfGetPlatformInfo")
var register = dll.NewProc("CfRegisterSyncRoot")
var unregister = dll.NewProc("CfUnregisterSyncRoot")
var connect = dll.NewProc("CfConnectSyncRoot")
var disconnect = dll.NewProc("CfDisconnectSyncRoot")
var create = dll.NewProc("CfCreatePlaceholders")
var execute = dll.NewProc("CfExecute")

type Platform struct{ Build, Revision, Integration uint32 }

func hresult(name string, r uintptr) error {
	if int32(r) < 0 {
		return fmt.Errorf("%s failed: HRESULT 0x%08X", name, uint32(r))
	}
	return nil
}

func PlatformInfo() (Platform, error) {
	var p Platform
	if err := getPlatform.Find(); err != nil {
		return p, err
	}
	r, _, _ := getPlatform.Call(uintptr(unsafe.Pointer(&p)))
	return p, hresult("CfGetPlatformInfo", r)
}

// ABI layout follows the Microsoft Windows SDK cfapi.h, x64 only.
type syncRegistration struct {
	Size               uint32
	Name, Version      *uint16
	RootIdentity       unsafe.Pointer
	RootIdentityLength uint32
	FileIdentity       unsafe.Pointer
	FileIdentityLength uint32
	ProviderID         [16]byte
}
type syncPolicies struct {
	Size                                    uint32
	Hydration, HydrationModifier            uint16
	Population, PopulationModifier          uint16
	InSync, HardLink, PlaceholderManagement uint32
}
type callbackRegistration struct {
	Type     uint32
	Callback uintptr
}
type fileBasicInfo struct {
	Creation, Access, Write, Change int64
	Attributes                      uint32
	_                               uint32
}
type fsMetadata struct {
	Basic fileBasicInfo
	Size  int64
}
type placeholderCreateInfo struct {
	Name                  *uint16
	Metadata              fsMetadata
	Identity              unsafe.Pointer
	IdentityLength, Flags uint32
	Result                int32
	USN                   int64
}
type callbackInfo struct {
	Size                   uint32
	Connection             int64
	Context                uintptr
	VolumeGUID, VolumeDOS  *uint16
	VolumeSerial           uint32
	SyncRootFileID         int64
	SyncRootIdentity       uintptr
	SyncRootIdentityLength uint32
	FileID, FileSize       int64
	Identity               unsafe.Pointer
	IdentityLength         uint32
	NormalizedPath         *uint16
	Transfer               int64
	Priority               byte
	Correlation            uintptr
	Process                unsafe.Pointer
	Request                int64
}
type fetchParams struct {
	Size                                                                            uint32
	_                                                                               uint32
	Flags                                                                           uint32
	_                                                                               uint32
	RequiredOffset, RequiredLength, OptionalOffset, OptionalLength, LastDehydration int64
	Reason                                                                          uint32
}
type operationInfo struct {
	Size, Type              uint32
	Connection, Transfer    int64
	Correlation, SyncStatus uintptr
	Request                 int64
}
type transferParams struct {
	Size           uint32
	_              uint32
	Flags          uint32
	Status         int32
	Buffer         unsafe.Pointer
	Offset, Length int64
}

// fixtureProvider is deliberately bounded and in-memory, so the synchronous
// native callback cannot block on Internet or hold arbitrary user data.
type fixtureProvider struct {
	identity []byte
	content  []byte
	fetches  atomic.Int64
	mu       sync.Mutex
	firstErr error
}

func (p *fixtureProvider) error(e error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.firstErr == nil {
		p.firstErr = e
	}
}
func (p *fixtureProvider) fetch(info *callbackInfo, params *fetchParams) uintptr {
	if info == nil || params == nil || info.Size < uint32(unsafe.Sizeof(callbackInfo{})) || params.Size < 32 {
		p.error(errors.New("unexpected CFAPI callback ABI"))
		return 0
	}
	p.fetches.Add(1)
	op := operationInfo{Size: uint32(unsafe.Sizeof(operationInfo{})), Connection: info.Connection, Transfer: info.Transfer, Correlation: info.Correlation, Request: info.Request}
	transfer := transferParams{Size: uint32(unsafe.Sizeof(transferParams{}))}
	// FULL hydration is selected; returning the entire fixture is permitted.
	// Mark no transfer successful if its identity or size is not exactly ours.
	if info.Identity != nil && info.IdentityLength == uint32(len(p.identity)) && bytes.Equal(unsafe.Slice((*byte)(info.Identity), int(info.IdentityLength)), p.identity) && info.FileSize == int64(len(p.content)) {
		transfer.Buffer = unsafe.Pointer(&p.content[0])
		transfer.Length = int64(len(p.content))
	} else {
		p.error(errors.New("CFAPI requested unknown file identity"))
		transfer.Status = -1073741823 // STATUS_UNSUCCESSFUL
		transfer.Offset = params.RequiredOffset
		transfer.Length = params.RequiredLength
	}
	r, _, _ := execute.Call(uintptr(unsafe.Pointer(&op)), uintptr(unsafe.Pointer(&transfer)))
	runtime.KeepAlive(p)
	if e := hresult("CfExecute", r); e != nil {
		p.error(e)
	}
	return 0
}

// One callback trampoline per process: Go callback addresses cannot be freed.
var fixtureSequence atomic.Uint64
var fixtureProviders sync.Map
var sharedFetchCallback = syscall.NewCallback(dispatchFetch)

func dispatchFetch(info *callbackInfo, params *fetchParams) uintptr {
	if info == nil || info.Size < uint32(unsafe.Sizeof(callbackInfo{})) {
		return 0
	}
	v, ok := fixtureProviders.Load(info.Context)
	if !ok {
		return 0
	}
	return v.(*fixtureProvider).fetch(info, params)
}

type FixtureRoot struct {
	path                  string
	key                   int64
	contextID             uintptr
	provider              *fixtureProvider
	callbacks             [2]callbackRegistration
	connected, registered bool
}

// RegisterFixture requires a newly created empty directory. It never
// registers arbitrary existing folders, replaces files or removes data.
func RegisterFixture(path string, content []byte) (*FixtureRoot, error) {
	if len(content) == 0 || len(content) > 4<<20 {
		return nil, errors.New("fixture must contain 1 byte to 4 MiB")
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("absolute fixture directory required")
	}
	entries, e := os.ReadDir(path)
	if e != nil {
		return nil, e
	}
	if len(entries) != 0 {
		return nil, errors.New("fixture directory must be empty")
	}
	if _, e = PlatformInfo(); e != nil {
		return nil, e
	}
	root, e := syscall.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	name, _ := syscall.UTF16PtrFromString("HND CloudDrive Development")
	version, _ := syscall.UTF16PtrFromString("0.1.0-dev.4")
	reg := syncRegistration{Size: uint32(unsafe.Sizeof(syncRegistration{})), Name: name, Version: version, ProviderID: [16]byte{0x61, 0xb0, 0x90, 0x1d, 0x59, 0x2b, 0x48, 0x4b, 0xae, 0x21, 0x93, 0x8c, 0x63, 0x51, 0xc9, 0x02}}
	policies := syncPolicies{Size: uint32(unsafe.Sizeof(syncPolicies{})), Hydration: 2, Population: 3, InSync: 0x100}
	r, _, _ := register.Call(uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&reg)), uintptr(unsafe.Pointer(&policies)), 0)
	runtime.KeepAlive(root)
	runtime.KeepAlive(name)
	runtime.KeepAlive(version)
	if e = hresult("CfRegisterSyncRoot", r); e != nil {
		return nil, e
	}
	p := &fixtureProvider{identity: []byte("hnd-development-fixture-v1"), content: bytes.Clone(content)}
	f := &FixtureRoot{path: path, provider: p, registered: true}
	f.contextID = uintptr(fixtureSequence.Add(1))
	fixtureProviders.Store(f.contextID, p)
	f.callbacks = [2]callbackRegistration{{Type: 0, Callback: sharedFetchCallback}, {Type: 0xffffffff}}
	r, _, _ = connect.Call(uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&f.callbacks[0])), f.contextID, 0, uintptr(unsafe.Pointer(&f.key)))
	runtime.KeepAlive(root)
	if e = hresult("CfConnectSyncRoot", r); e != nil {
		fixtureProviders.Delete(f.contextID)
		return nil, errors.Join(e, f.Close())
	}
	f.connected = true
	fileName, _ := syscall.UTF16PtrFromString("HND-test.txt")
	now := time.Now().UnixNano()/100 + 116444736000000000
	info := placeholderCreateInfo{Name: fileName, Metadata: fsMetadata{Basic: fileBasicInfo{Creation: now, Access: now, Write: now, Change: now, Attributes: 0x80}, Size: int64(len(content))}, Identity: unsafe.Pointer(&p.identity[0]), IdentityLength: uint32(len(p.identity)), Flags: 2 | 8}
	var processed uint32
	r, _, _ = create.Call(uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&info)), 1, 1, uintptr(unsafe.Pointer(&processed)))
	runtime.KeepAlive(root)
	runtime.KeepAlive(fileName)
	runtime.KeepAlive(p)
	if e = hresult("CfCreatePlaceholders", r); e == nil {
		e = hresult("placeholder result", uintptr(uint32(info.Result)))
	}
	if e == nil && processed != 1 {
		e = errors.New("placeholder was not created")
	}
	if e != nil {
		return nil, errors.Join(e, f.Close())
	}
	return f, nil
}

func (f *FixtureRoot) File() string   { return filepath.Join(f.path, "HND-test.txt") }
func (f *FixtureRoot) Fetches() int64 { return f.provider.fetches.Load() }
func (f *FixtureRoot) FetchError() error {
	f.provider.mu.Lock()
	defer f.provider.mu.Unlock()
	return f.provider.firstErr
}
func (f *FixtureRoot) Disconnect() error {
	if !f.connected {
		return nil
	}
	r, _, _ := disconnect.Call(uintptr(f.key))
	if e := hresult("CfDisconnectSyncRoot", r); e != nil {
		return e
	}
	fixtureProviders.Delete(f.contextID)
	f.connected = false
	return nil
}

// Close unregisters only the newly registered development root. It does not
// remove the directory or hydrated local data.
func (f *FixtureRoot) Close() error {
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
	if e = hresult("CfUnregisterSyncRoot", r); e != nil {
		return e
	}
	f.registered = false
	return nil
}
