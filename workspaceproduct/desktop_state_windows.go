//go:build windows

package workspaceproduct

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"unsafe"

	"golang.org/x/oauth2"
	"golang.org/x/sys/windows"
	"hnd/clouddrive/workspace"
	"hnd/clouddrive/workspace/gdrive"
)

const desktopStatePurpose = "hnd-cloud-drive-desktop-state-v1"
const desktopSeedName = "desktop-enrollment.dpapi"
const desktopReadyName = "desktop-ready.dpapi"
const desktopLocalName = "Workspace"
const desktopInventoryName = "Inventory"
const desktopRemoteName = "Remote"
const desktopAnchorName = "DriveAnchor"
const desktopAnchorSeal = "desktop-drive-anchor.dpapi"

const desktopMaxStateBlob = 8192

var ErrDesktopState = errors.New("desktop workspace enrollment is incomplete, lost, or invalid; no remote operation was started")
var ErrDesktopNotEnrolled = errors.New("desktop workspace has not enrolled a Drive folder")

var desktopPermissionID = regexp.MustCompile("^[A-Za-z0-9_-]{1,512}$")
var desktopWorkspaceID = regexp.MustCompile("^hnd-[0-9a-f]{32}$")

// DesktopState is just the authenticated workspace identity and pinned local
// directories. OAuth credentials, refresh tokens, and file contents do not
// belong here. Call Provision only after confirming the Drive permission ID.
type DesktopState struct {
	dir      string
	seed     desktopSeed
	ready    desktopReady
	local    *workspace.ProductLocal
	testStop func(string) error
}

// Empty activation identifies legacy seals. It never grants a create attempt.
type desktopAnchorRecord struct {
	gdrive.Binding
	Activation string `json:",omitempty"`
}

const desktopActivationPending = "pending-v1"
const desktopActivationSpent = "spent-v1"

type desktopSeed struct {
	Purpose, RootKey, Workspace, PermissionID string
}

type desktopPhase struct {
	Seed         desktopSeed
	Name, DirKey string
	WorkKey      string // only for the native Local workspace
}

type desktopReady struct {
	Seed                     desktopSeed
	Local, Inventory, Remote desktopPhase
}

func (s *DesktopState) WorkspaceID() string  { return s.seed.Workspace }
func (s *DesktopState) PermissionID() string { return s.seed.PermissionID }
func (s *DesktopState) AnchorDir() string    { return filepath.Join(s.dir, desktopAnchorName) }
func (s *DesktopState) LocalRootKey() string { return s.local.LocalRootKey() }
func (s *DesktopState) WorkDir() string      { return s.local.WorkDir() }

func (s *DesktopState) VerifyAccount(permissionID string) error {
	if !desktopPermissionID.MatchString(permissionID) || permissionID != s.seed.PermissionID {
		return ErrScope
	}
	return nil
}

// NativeWorkspace reopens the completed desktop state and reads the anchor
// from that exact reserved location. An anchor with just the same account
// and scope but a different generated Drive folder is not interchangeable.
func (s *DesktopState) NativeWorkspace(anchor *gdrive.TrialState, src oauth2.TokenSource) (NativeWorkspace, error) {
	if anchor == nil || src == nil {
		return NativeWorkspace{}, ErrScope
	}
	fresh, e := OpenDesktopState(s.dir)
	if e != nil || fresh.seed != s.seed || fresh.ready != s.ready {
		return NativeWorkspace{}, ErrDesktopState
	}
	pinned, e := fresh.OpenWorkspaceAnchor()
	if e != nil || pinned.Binding() != anchor.Binding() {
		return NativeWorkspace{}, ErrScope
	}
	return NativeWorkspace{
		StateDir: s.dir, StateKey: s.seed.RootKey,
		RegistryDir: filepath.Join(s.dir, desktopInventoryName), RegistryKey: fresh.ready.Inventory.DirKey,
		RemoteDir: filepath.Join(s.dir, desktopRemoteName), RemoteKey: fresh.ready.Remote.DirKey,
		Local: fresh.local, Anchor: pinned, Source: src,
	}, nil
}

// OpenWorkspaceAnchor differentiates a never enrolled workspace from missing
// or damaged previously enrolled state. The latter must not allocate a new
// Drive folder, even during a foreground Enable flow.
func (s *DesktopState) OpenWorkspaceAnchor() (*gdrive.TrialState, error) {
	canonical, key, release, e := workspace.LockGuardedNTFSDirectory(s.dir)
	if e != nil {
		return nil, ErrDesktopState
	}
	defer release()
	if key != s.seed.RootKey {
		return nil, ErrDesktopState
	}
	return s.openAnchor(canonical)
}

func (s *DesktopState) expectedScope() workspace.Scope {
	return workspace.Scope{Workspace: s.seed.Workspace, Document: gdrive.WorkspaceIndexDocument}
}

func (s *DesktopState) openAnchor(canonical string) (*gdrive.TrialState, error) {
	var seal desktopAnchorRecord
	if e := readDesktopSeal(filepath.Join(canonical, desktopAnchorSeal), s.seed.RootKey, &seal); e != nil {
		if os.IsNotExist(e) {
			if _, e = os.Lstat(s.AnchorDir()); os.IsNotExist(e) {
				return nil, ErrDesktopNotEnrolled
			}
		}
		return nil, ErrDesktopState
	}
	want := seal.Binding
	if seal.Activation != "" && seal.Activation != desktopActivationPending && seal.Activation != desktopActivationSpent {
		return nil, ErrDesktopState
	}
	if want.Scope != s.expectedScope() || want.PermissionID != s.seed.PermissionID ||
		!desktopPermissionID.MatchString(want.FolderID) || want.FolderID == "pending" {
		return nil, ErrDesktopState
	}
	a, e := gdrive.OpenTrialState(s.AnchorDir(), want.Scope, want.PermissionID)
	if e != nil || a.Binding() != want {
		return nil, ErrDesktopState
	}
	return a, nil
}

// SealWorkspaceAnchor records the exact generated Drive ID before any remote
// activation. It freezes the local anchor and never starts a provider call.
// After a missing/partial previously sealed anchor, do not allocate/reset.
func (s *DesktopState) SealWorkspaceAnchor(b gdrive.Binding) (*gdrive.TrialState, error) {
	if b.Scope != s.expectedScope() || b.PermissionID != s.seed.PermissionID ||
		!desktopPermissionID.MatchString(b.FolderID) || b.FolderID == "pending" {
		return nil, ErrScope
	}
	canonical, key, release, e := workspace.LockGuardedNTFSDirectory(s.dir)
	if e != nil {
		return nil, ErrDesktopState
	}
	defer release()
	if key != s.seed.RootKey {
		return nil, ErrDesktopState
	}
	end, e := (NTFSLease{Dir: s.dir, RootKey: key}).Acquire(context.Background())
	if e != nil {
		return nil, e
	}
	defer end()
	fresh, e := OpenDesktopState(s.dir)
	if e != nil || fresh.seed != s.seed || fresh.ready != s.ready {
		return nil, ErrDesktopState
	}
	if a, e := s.openAnchor(canonical); e == nil {
		if a.Binding() != b {
			return nil, ErrScope
		}
		return a, nil
	} else if !errors.Is(e, ErrDesktopNotEnrolled) {
		return nil, e
	}
	if e = writeDesktopSeal(filepath.Join(canonical, desktopAnchorSeal), key, desktopAnchorRecord{Binding: b, Activation: desktopActivationPending}); e != nil {
		return nil, e
	}
	a, e := gdrive.CreateTrialState(s.AnchorDir(), b)
	if e != nil {
		return nil, ErrDesktopState
	}
	return a, nil
}

// WorkspaceActivationPending admits only the exact authenticated new anchor.
func (s *DesktopState) WorkspaceActivationPending(b gdrive.Binding) (bool, error) {
	return s.workspaceActivation(b, false)
}

// ConsumeWorkspaceActivation atomically spends the authorization before the
// first root create. Once spent, all subsequent verification is read-only even
// after a dropped request or reply. Never treat legacy/missing phase as pending.
func (s *DesktopState) ConsumeWorkspaceActivation(b gdrive.Binding) error {
	pending, err := s.workspaceActivation(b, true)
	if err != nil {
		return err
	}
	if !pending {
		return ErrDesktopState
	}
	return nil
}

func (s *DesktopState) workspaceActivation(b gdrive.Binding, consume bool) (bool, error) {
	canonical, key, release, err := workspace.LockGuardedNTFSDirectory(s.dir)
	if err != nil {
		return false, ErrDesktopState
	}
	defer release()
	if key != s.seed.RootKey {
		return false, ErrDesktopState
	}
	if consume {
		end, e := (NTFSLease{Dir: s.dir, RootKey: key}).Acquire(context.Background())
		if e != nil {
			return false, e
		}
		defer end()
	}
	anchor, err := s.openAnchor(canonical)
	if err != nil || anchor.Binding() != b {
		return false, ErrDesktopState
	}
	path := filepath.Join(canonical, desktopAnchorSeal)
	var seal desktopAnchorRecord
	if err := readDesktopSeal(path, key, &seal); err != nil || seal.Binding != b {
		return false, ErrDesktopState
	}
	switch seal.Activation {
	case "", desktopActivationSpent:
		return false, nil
	case desktopActivationPending:
		if !consume {
			return true, nil
		}
		// The document index must already exist for the same authenticated
		// anchor. Never activate a partially initialized or legacy index.
		if index, err := s.readDocumentIndex(canonical, key); err != nil || index == nil {
			return false, ErrDesktopState
		}
		seal.Activation = desktopActivationSpent
		if err := writeDesktopSealWithMode(path, key, seal, windows.MOVEFILE_WRITE_THROUGH|windows.MOVEFILE_REPLACE_EXISTING); err != nil {
			return false, err
		}
		return true, nil
	default:
		return false, ErrDesktopState
	}
}

// ProvisionDesktopState creates a new protected NTFS state leaf. If a
// previous process has already sealed an enrollment, it may resume that exact
// account and workspace, never generate another identity. An ambiguous
// partial directory is held rather than adopted or erased.
func ProvisionDesktopState(dir, permissionID string) (*DesktopState, error) {
	return desktopProvision(dir, permissionID, nil)
}

func desktopProvision(dir, permissionID string, testStop func(string) error) (*DesktopState, error) {
	dir = filepath.Clean(dir)
	if !desktopPermissionID.MatchString(permissionID) {
		return nil, ErrScope
	}
	created, e := createDesktopRoot(dir)
	if e != nil {
		return nil, e
	}
	canonical, key, done, e := workspace.LockGuardedNTFSDirectory(dir)
	if e != nil {
		return nil, ErrDesktopState
	}
	defer done()
	s := &DesktopState{dir: dir, testStop: testStop}
	seedPath := filepath.Join(canonical, desktopSeedName)
	// Before taking an ownership lock, prove an existing directory is ours.
	// NTFSLease can create its lock file: do not invoke it on an unrelated root.
	if !created {
		if readDesktopSeal(seedPath, key, &s.seed) != nil || !validDesktopSeed(s.seed, key) {
			return nil, ErrDesktopState
		}
		if e = s.VerifyAccount(permissionID); e != nil {
			return nil, e
		}
	}
	end, e := (NTFSLease{Dir: dir, RootKey: key}).Acquire(context.Background())
	if e != nil {
		return nil, e
	}
	defer end()
	if created {
		var randomness [16]byte
		if _, e = rand.Read(randomness[:]); e != nil {
			return nil, ErrDesktopState
		}
		s.seed = desktopSeed{desktopStatePurpose, key, "hnd-" + hex.EncodeToString(randomness[:]), permissionID}
		if e = writeDesktopSeal(seedPath, key, s.seed); e != nil {
			return nil, e
		}
		if e = s.interrupt("enrollment"); e != nil {
			return nil, e
		}
	} else {
		var second desktopSeed
		if readDesktopSeal(seedPath, key, &second) != nil || second != s.seed {
			return nil, ErrDesktopState
		}
	}
	if e = readDesktopSeal(filepath.Join(canonical, desktopReadyName), key, &s.ready); e == nil {
		if e = s.verifyReady(canonical); e != nil {
			return nil, e
		}
		return s, nil
	} else if !os.IsNotExist(e) {
		return nil, ErrDesktopState
	}
	var ready desktopReady
	ready.Seed = s.seed
	for _, child := range []struct {
		name  string
		phase *desktopPhase
	}{{desktopLocalName, &ready.Local}, {desktopInventoryName, &ready.Inventory}, {desktopRemoteName, &ready.Remote}} {
		*child.phase, e = s.provisionChild(canonical, child.name)
		if e != nil {
			return nil, e
		}
	}
	if _, e = os.Lstat(s.AnchorDir()); !os.IsNotExist(e) {
		return nil, ErrDesktopState // cannot be enrolled before local readiness
	}
	if e = writeDesktopSeal(filepath.Join(canonical, desktopReadyName), key, ready); e != nil {
		return nil, e
	}
	s.ready = ready
	if e = s.verifyReady(canonical); e != nil {
		return nil, e
	}
	return s, nil
}

// OpenDesktopState does not provision, write, invoke a provider, or silently
// replace missing state. An incomplete first run must be resumed by the
// explicit provisioning API after verifying the original Drive account.
func OpenDesktopState(dir string) (*DesktopState, error) {
	dir = filepath.Clean(dir)
	canonical, key, done, e := workspace.LockGuardedNTFSDirectory(dir)
	if e != nil {
		return nil, ErrDesktopState
	}
	defer done()
	s := &DesktopState{dir: dir}
	if readDesktopSeal(filepath.Join(canonical, desktopSeedName), key, &s.seed) != nil ||
		!validDesktopSeed(s.seed, key) ||
		readDesktopSeal(filepath.Join(canonical, desktopReadyName), key, &s.ready) != nil ||
		s.verifyReady(canonical) != nil {
		return nil, ErrDesktopState
	}
	return s, nil
}

func validDesktopSeed(s desktopSeed, key string) bool {
	return s.Purpose == desktopStatePurpose && s.RootKey == key && digest.MatchString(key) &&
		desktopWorkspaceID.MatchString(s.Workspace) && desktopPermissionID.MatchString(s.PermissionID)
}

func (s *DesktopState) verifyReady(canonical string) error {
	if s.ready.Seed != s.seed {
		return ErrDesktopState
	}
	seen := map[string]bool{s.seed.RootKey: true}
	for _, entry := range []struct {
		n string
		p desktopPhase
	}{{desktopLocalName, s.ready.Local}, {desktopInventoryName, s.ready.Inventory}, {desktopRemoteName, s.ready.Remote}} {
		var phase desktopPhase
		if entry.p.Name != entry.n ||
			readDesktopSeal(s.phasePath(canonical, entry.n), s.seed.RootKey, &phase) != nil ||
			phase != entry.p || seen[phase.DirKey] || s.verifyChild(phase) != nil {
			return ErrDesktopState
		}
		seen[phase.DirKey] = true
		if phase.WorkKey != "" {
			if seen[phase.WorkKey] {
				return ErrDesktopState
			}
			seen[phase.WorkKey] = true
		}
	}
	return nil
}

func (s *DesktopState) phasePath(root, name string) string {
	return filepath.Join(root, "desktop-child-"+name+".dpapi")
}

func (s *DesktopState) interrupt(where string) error {
	if s.testStop != nil {
		return s.testStop(where)
	}
	return nil
}

func (s *DesktopState) provisionChild(canonical, name string) (desktopPhase, error) {
	var p desktopPhase
	record := s.phasePath(canonical, name)
	if e := readDesktopSeal(record, s.seed.RootKey, &p); e == nil {
		if p.Name != name || s.verifyChild(p) != nil {
			return desktopPhase{}, ErrDesktopState
		}
		return p, nil
	} else if !os.IsNotExist(e) {
		return desktopPhase{}, ErrDesktopState
	}
	path := filepath.Join(s.dir, name)
	_, exists := os.Lstat(path)
	if !os.IsNotExist(exists) {
		// Native Local can independently prove it already belongs to this
		// random workspace. Generic directories have no such proof and must
		// not be claimed after interruption before their identity was sealed.
		if exists != nil || name != desktopLocalName {
			return desktopPhase{}, ErrDesktopState
		}
		local, e := workspace.OpenProductLocal(path, s.seed.Workspace)
		if e != nil {
			return desktopPhase{}, ErrDesktopState
		}
		f, e := os.Open(local.WorkDir())
		if e != nil {
			return desktopPhase{}, ErrDesktopState
		}
		rows, e := f.ReadDir(1)
		_ = f.Close()
		if len(rows) != 0 || !errors.Is(e, io.EOF) {
			return desktopPhase{}, ErrDesktopState
		}
		s.local = local
	} else {
		if name == desktopLocalName {
			local, e := workspace.CreateProductLocal(path, s.seed.Workspace)
			if e != nil {
				return desktopPhase{}, ErrDesktopState
			}
			s.local = local
		} else if os.Mkdir(path, 0700) != nil {
			return desktopPhase{}, ErrDesktopState
		}
		if e := s.interrupt(name + ":created"); e != nil {
			return desktopPhase{}, e
		}
	}
	key, e := workspace.GuardedLocalRootKey(path)
	if e != nil {
		return desktopPhase{}, ErrDesktopState
	}
	p = desktopPhase{Seed: s.seed, Name: name, DirKey: key}
	if name == desktopLocalName {
		p.WorkKey = s.local.LocalRootKey()
	}
	if writeDesktopSeal(record, s.seed.RootKey, p) != nil {
		return desktopPhase{}, ErrDesktopState
	}
	if e = s.interrupt(name + ":sealed"); e != nil {
		return desktopPhase{}, e
	}
	return p, nil
}

func (s *DesktopState) verifyChild(p desktopPhase) error {
	if p.Seed != s.seed || !digest.MatchString(p.DirKey) ||
		p.Name != desktopLocalName && p.Name != desktopInventoryName && p.Name != desktopRemoteName {
		return ErrDesktopState
	}
	path := filepath.Join(s.dir, p.Name)
	key, e := workspace.GuardedLocalRootKey(path)
	if e != nil || key != p.DirKey {
		return ErrDesktopState
	}
	if p.Name != desktopLocalName {
		if p.WorkKey != "" {
			return ErrDesktopState
		}
		return nil
	}
	local, e := workspace.OpenProductLocal(path, s.seed.Workspace)
	if e != nil || local.LocalRootKey() != p.WorkKey {
		return ErrDesktopState
	}
	s.local = local
	return nil
}

func createDesktopRoot(path string) (bool, error) {
	if !filepath.IsAbs(path) || workspace.ValidateProductFilename(filepath.Base(path)) != nil {
		return false, ErrDesktopState
	}
	parent, _, release, e := workspace.LockGuardedNTFSDirectory(filepath.Dir(path))
	if e != nil {
		return false, ErrDesktopState
	}
	defer release()
	token, e := windows.OpenCurrentProcessToken()
	if e != nil {
		return false, ErrDesktopState
	}
	defer token.Close()
	user, e := token.GetTokenUser()
	if e != nil {
		return false, ErrDesktopState
	}
	sd, e := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if e != nil {
		return false, ErrDesktopState
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	n, e := windows.UTF16PtrFromString(filepath.Join(parent, filepath.Base(path)))
	if e != nil {
		return false, ErrDesktopState
	}
	e = windows.CreateDirectory(n, &sa)
	if errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
		return false, nil
	}
	if e != nil {
		return false, ErrDesktopState
	}
	return true, nil
}

func readDesktopSeal(path, root string, value any) error {
	n, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return ErrDesktopState
	}
	h, e := windows.CreateFile(n, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return e
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return ErrDesktopState
	}
	sealed, e := io.ReadAll(io.LimitReader(f, desktopMaxStateBlob+1))
	if e != nil || len(sealed) > desktopMaxStateBlob {
		return ErrDesktopState
	}
	raw, e := desktopProtect(sealed, root, false)
	if e != nil || json.Unmarshal(raw, value) != nil {
		return ErrDesktopState
	}
	return nil
}

func writeDesktopSeal(path, root string, value any) error {
	return writeDesktopSealWithMode(path, root, value, windows.MOVEFILE_WRITE_THROUGH)
}

func writeDesktopSealWithMode(path, root string, value any, mode uint32) error {
	raw, e := json.Marshal(value)
	if e != nil {
		return ErrDesktopState
	}
	sealed, e := desktopProtect(raw, root, true)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".hnd-desktop-")
	if e != nil {
		return ErrDesktopState
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(sealed); e == nil {
		e = f.Sync()
	}
	if errors.Join(e, f.Close()) != nil {
		return ErrDesktopState
	}
	from, e := windows.UTF16PtrFromString(f.Name())
	if e != nil {
		return ErrDesktopState
	}
	to, e := windows.UTF16PtrFromString(path)
	if e != nil || windows.MoveFileEx(from, to, mode) != nil {
		return ErrDesktopState
	}
	return nil
}

// System-owned DPAPI seals the non-token identity to this Windows user and
// application-specific directory identity; no custom crypto/key store.
func desktopProtect(data []byte, root string, protect bool) ([]byte, error) {
	if len(data) == 0 || len(data) > desktopMaxStateBlob {
		return nil, ErrDesktopState
	}
	entropy := []byte(desktopStatePurpose + ":" + root)
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	purpose := windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
	var out windows.DataBlob
	var e error
	if protect {
		e = windows.CryptProtectData(&in, nil, &purpose, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		e = windows.CryptUnprotectData(&in, nil, &purpose, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if out.Data == nil {
		return nil, ErrDesktopState
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	if e != nil || out.Size == 0 || out.Size > desktopMaxStateBlob {
		return nil, ErrDesktopState
	}
	return append([]byte(nil), unsafe.Slice(out.Data, int(out.Size))...), nil
}
