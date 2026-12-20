//go:build windows

package gdrive

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"hnd/clouddrive/workspace"
)

const trialSchema = "hnd-cloud-drive-trial-state-v1"
const trialMaxRecords = 64
const trialMaxBlob = 128 << 10
const trialAnchorName = "catalog.anchor"
const trialBindName = "binding.dpapi"
const trialLockName = "owner.lock"
const trialPrefix = "catalog-"

var ErrTrialState = errors.New("private Drive trial state is missing, inconsistent, or unavailable")

// TrialState contains the frozen, generated folder identity and bounded
// complete listings; it never stores an OAuth token. It is for fixture data
// under a caller-created private lab parent, not user folders or production.
type TrialState struct {
	dir string
	key string
	b   Binding
	mu  sync.Mutex
}

type trialRecord struct {
	Schema    string
	RootKey   string
	Binding   Binding
	Index     int
	Previous  [32]byte
	Revisions []workspace.Revision
}

type trialLock struct {
	dir, key string
	h        windows.Handle
	unlock   func()
}

func (l trialLock) close() {
	_ = windows.CloseHandle(l.h)
	l.unlock()
}

func lockTrialState(path string, initialize bool) (trialLock, error) {
	dir, key, release, e := workspace.LockGuardedNTFSDirectory(path)
	if e != nil {
		return trialLock{}, ErrTrialState
	}
	handle, e := trialFile(filepath.Join(dir, trialLockName), true, initialize, 0)
	if e != nil {
		release()
		return trialLock{}, ErrTrialState
	}
	return trialLock{dir, key, handle, release}, nil
}

func trialFile(path string, writing, create bool, share uint32) (windows.Handle, error) {
	name, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return windows.InvalidHandle, ErrTrialState
	}
	access, mode := uint32(windows.GENERIC_READ), uint32(windows.OPEN_EXISTING)
	if writing {
		access |= windows.GENERIC_WRITE
	}
	if create {
		mode = windows.CREATE_NEW
	}
	h, e := windows.CreateFile(name, access, share, nil, mode, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return windows.InvalidHandle, e
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		_ = windows.CloseHandle(h)
		return windows.InvalidHandle, ErrTrialState
	}
	return h, nil
}

func makeTrialDir(path string) error {
	if !filepath.IsAbs(path) || filepath.Base(path) == "." || strings.ContainsAny(filepath.Base(path), ":*? ") {
		return ErrTrialState
	}
	parent, _, release, e := workspace.LockGuardedNTFSDirectory(filepath.Dir(path))
	if e != nil {
		return ErrTrialState
	}
	defer release()
	token, e := windows.OpenCurrentProcessToken()
	if e != nil {
		return ErrTrialState
	}
	defer token.Close()
	user, e := token.GetTokenUser()
	if e != nil {
		return ErrTrialState
	}
	// Disable parent inheritance. Only this Windows user and SYSTEM inherit
	// access to the private source records and generated trial checkpoints.
	sd, e := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if e != nil {
		return ErrTrialState
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	p, e := windows.UTF16PtrFromString(filepath.Join(parent, filepath.Base(path)))
	if e != nil || windows.CreateDirectory(p, &sa) != nil {
		return ErrTrialState // never adopt an existing directory
	}
	return nil
}

// CreateTrialState must succeed before ActivateEnrollment is allowed. The
// directory must not exist; a failed initialization is not reusable.
func CreateTrialState(dir string, binding Binding) (*TrialState, error) {
	if !validBinding(binding) || binding.FolderID == "pending" || makeTrialDir(dir) != nil {
		return nil, ErrTrialState
	}
	lock, e := lockTrialState(dir, true)
	if e != nil {
		return nil, e
	}
	defer lock.close()
	s := &TrialState{dir: dir, key: lock.key, b: binding}
	blob, e := encodeTrial(s.empty(), lock.key)
	if e != nil || writeTrialFile(filepath.Join(lock.dir, trialBindName), blob) != nil {
		return nil, ErrTrialState
	}
	base := sha256.Sum256(blob)
	if e = writeTrialFile(filepath.Join(lock.dir, trialAnchorName), base[:]); e != nil {
		return nil, ErrTrialState
	}
	return s, nil
}

// OpenTrialState authenticates existing state for the caller's known scope and
// Google permission ID. It cannot accept a new folder or empty state after loss.
func OpenTrialState(dir string, scope workspace.Scope, permissionID string) (*TrialState, error) {
	lock, e := lockTrialState(dir, false)
	if e != nil {
		return nil, e
	}
	defer lock.close()
	s := &TrialState{dir: dir, key: lock.key}
	_, record, e := readTrialBinding(lock.dir, lock.key)
	if e != nil || record.Binding.Scope != scope || record.Binding.PermissionID != permissionID {
		return nil, ErrTrialState
	}
	s.b = record.Binding
	if _, _, e = s.load(lock); e != nil {
		return nil, e
	}
	return s, nil
}

func (s *TrialState) Binding() Binding { return s.b }

func (s *TrialState) empty() trialRecord {
	return trialRecord{Schema: trialSchema, RootKey: s.key, Binding: s.b}
}

func (s *TrialState) LoadCatalog() ([]workspace.Revision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lock, e := lockTrialState(s.dir, false)
	if e != nil {
		return nil, e
	}
	defer lock.close()
	g, _, e := s.load(lock)
	return g.Revisions, e
}

// SaveCatalog is the callback for Adapter.CatalogWithCheckpoint. Each changed
// complete listing must extend the previous one exactly, and must be sealed
// and checkpointed before the adapter can return decisions based on it.
func (s *TrialState) SaveCatalog(revisions []workspace.Revision) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	lock, e := lockTrialState(s.dir, false)
	if e != nil {
		return e
	}
	defer lock.close()
	current, digest, e := s.load(lock)
	if e != nil {
		return e
	}
	records, e := checkedRecords(s.b, revisions, current.Revisions)
	if e != nil {
		return e
	}
	if len(records) == len(current.Revisions) {
		return nil
	}
	if current.Index >= trialMaxRecords {
		return workspace.ErrCapacity
	}
	next := s.empty()
	next.Index, next.Previous, next.Revisions = current.Index+1, digest, records
	blob, e := encodeTrial(next, lock.key)
	if e != nil || writeTrialFile(filepath.Join(lock.dir, trialName(next.Index)), blob) != nil {
		return ErrTrialState
	}
	return appendTrialAnchor(lock.dir, next.Index, sha256.Sum256(blob))
}

func checkedRecords(binding Binding, proposed, old []workspace.Revision) ([]workspace.Revision, error) {
	if len(proposed) < len(old) || len(proposed) > trialMaxRecords {
		return nil, workspace.ErrIncomplete
	}
	a := &Adapter{binding: binding}
	all := make(map[string]workspace.Revision, len(proposed))
	revs := make(map[string]bool, len(proposed))
	for _, r := range proposed {
		if !a.validRevision(r) || all[r.ObjectID] != (workspace.Revision{}) || revs[r.ID] {
			return nil, ErrTrialState
		}
		all[r.ObjectID] = r
		revs[r.ID] = true
	}
	for _, r := range old {
		if all[r.ObjectID] != r {
			return nil, workspace.ErrIncomplete
		}
	}
	if _, e := workspace.NewCatalog(binding.Scope, true, proposed); e != nil {
		return nil, e
	}
	out := append([]workspace.Revision(nil), proposed...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func trialName(i int) string { return fmt.Sprintf("%s%03d.dpapi", trialPrefix, i) }

func readTrialBinding(dir, key string) ([]byte, trialRecord, error) {
	raw, e := readTrialFile(filepath.Join(dir, trialBindName), trialMaxBlob)
	if e != nil {
		return nil, trialRecord{}, ErrTrialState
	}
	r, e := decodeTrial(raw, key)
	if e != nil || r.Index != 0 || r.Previous != ([32]byte{}) || len(r.Revisions) != 0 {
		return nil, trialRecord{}, ErrTrialState
	}
	return raw, r, nil
}

// An independent append-only anchor catches disappearance of an acknowledged
// checkpoint, including the latest. A single authenticated successor is
// recoverable after interruption between publishing it and appending a head.
func (s *TrialState) load(lock trialLock) (trialRecord, [32]byte, error) {
	var invalid trialRecord
	var zero [32]byte
	if lock.key != s.key {
		return invalid, zero, ErrTrialState
	}
	raw, current, e := readTrialBinding(lock.dir, lock.key)
	if e != nil || current.Binding != s.b {
		return invalid, zero, ErrTrialState
	}
	base := sha256.Sum256(raw)
	anchor, e := readTrialFile(filepath.Join(lock.dir, trialAnchorName), 32*(1+trialMaxRecords))
	if e != nil || len(anchor) < 32 || len(anchor)%32 != 0 || !bytes.Equal(anchor[:32], base[:]) {
		return invalid, zero, ErrTrialState
	}
	entries, e := os.ReadDir(lock.dir)
	if e != nil || len(entries) > 3+trialMaxRecords+4 {
		return invalid, zero, ErrTrialState
	}
	anchored := len(anchor)/32 - 1
	onDisk := 0
	for _, entry := range entries {
		name := entry.Name()
		if name == trialAnchorName || name == trialBindName || name == trialLockName || strings.HasPrefix(name, ".trial-stage-") {
			continue
		}
		stem, ok := strings.CutSuffix(strings.TrimPrefix(name, trialPrefix), ".dpapi")
		idx, e := strconv.Atoi(stem)
		if !ok || e != nil || idx < 1 || idx > trialMaxRecords || name != trialName(idx) {
			return invalid, zero, ErrTrialState
		}
		onDisk++
	}
	if onDisk < anchored || onDisk > anchored+1 {
		return invalid, zero, ErrTrialState
	}
	head := base
	for i := 1; i <= onDisk; i++ {
		raw, e = readTrialFile(filepath.Join(lock.dir, trialName(i)), trialMaxBlob)
		if e != nil {
			return invalid, zero, ErrTrialState
		}
		next, e := decodeTrial(raw, lock.key)
		if e != nil || next.Index != i || next.Binding != s.b || next.Previous != head {
			return invalid, zero, ErrTrialState
		}
		verified, e := checkedRecords(s.b, next.Revisions, current.Revisions)
		if e != nil || len(verified) <= len(current.Revisions) {
			return invalid, zero, ErrTrialState
		}
		head = sha256.Sum256(raw)
		if i <= anchored {
			if !bytes.Equal(anchor[i*32:(i+1)*32], head[:]) {
				return invalid, zero, ErrTrialState
			}
		} else if e = appendTrialAnchor(lock.dir, i, head); e != nil {
			return invalid, zero, e
		}
		next.Revisions = verified
		current = next
	}
	return current, head, nil
}

func decodeTrial(sealed []byte, key string) (trialRecord, error) {
	var d trialRecord
	payload, e := trialProtect(sealed, key, false)
	if e != nil || json.Unmarshal(payload, &d) != nil || d.Schema != trialSchema ||
		d.RootKey != key || !validBinding(d.Binding) || d.Binding.FolderID == "pending" || len(d.Revisions) > trialMaxRecords {
		return trialRecord{}, ErrTrialState
	}
	return d, nil
}

func encodeTrial(d trialRecord, key string) ([]byte, error) {
	raw, e := json.Marshal(d)
	if e != nil {
		return nil, ErrTrialState
	}
	return trialProtect(raw, key, true)
}

func trialProtect(data []byte, key string, seal bool) ([]byte, error) {
	if len(data) == 0 || len(data) > trialMaxBlob {
		return nil, ErrTrialState
	}
	entropy := []byte(trialSchema + ":" + key)
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	salt := windows.DataBlob{Size: uint32(len(entropy)), Data: &entropy[0]}
	var out windows.DataBlob
	var e error
	if seal {
		e = windows.CryptProtectData(&in, nil, &salt, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		e = windows.CryptUnprotectData(&in, nil, &salt, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if out.Data == nil {
		return nil, ErrTrialState
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	if e != nil || out.Size == 0 || out.Size > trialMaxBlob {
		return nil, ErrTrialState
	}
	return append([]byte(nil), unsafe.Slice(out.Data, int(out.Size))...), nil
}

func readTrialFile(path string, max int64) ([]byte, error) {
	h, e := trialFile(path, false, false, windows.FILE_SHARE_READ)
	if e != nil {
		return nil, ErrTrialState
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, max+1))
	if e != nil || int64(len(raw)) > max {
		return nil, ErrTrialState
	}
	return raw, nil
}

func writeTrialFile(path string, data []byte) error {
	if len(data) == 0 || len(data) > trialMaxBlob {
		return ErrTrialState
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".trial-stage-*")
	if e != nil {
		return ErrTrialState
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	if e = errors.Join(e, f.Close()); e != nil {
		return ErrTrialState
	}
	src, e := windows.UTF16PtrFromString(f.Name())
	if e != nil {
		return ErrTrialState
	}
	dst, e := windows.UTF16PtrFromString(path)
	if e != nil || windows.MoveFileEx(src, dst, windows.MOVEFILE_WRITE_THROUGH) != nil {
		return ErrTrialState // no replacement flag
	}
	return nil
}

func appendTrialAnchor(dir string, index int, digest [32]byte) error {
	path := filepath.Join(dir, trialAnchorName)
	h, e := trialFile(path, true, false, 0)
	if e != nil {
		return ErrTrialState
	}
	f := os.NewFile(uintptr(h), path)
	offset, e := f.Seek(0, io.SeekEnd)
	if e != nil || offset != int64(index*32) {
		_ = f.Close()
		return ErrTrialState
	}
	if _, e = f.Write(digest[:]); e == nil {
		e = f.Sync()
	}
	if errors.Join(e, f.Close()) != nil {
		return ErrTrialState
	}
	return nil
}
