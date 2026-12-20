//go:build windows

package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const guardedNote = "note.txt"
const guardedLimit = 5 * 1024 * 1024

var ErrGuardedLocal = errors.New("isolated workspace file changed, is busy, or could not be verified")

// GuardedLocal is only for fresh, app-created one-file QA peers under a private
// parent. It must not be pointed at arbitrary folders or reused as a user
// sync root. The caller owns the peer and serializes all publisher work with
// local operations, and must resume an unfinished apply before planning.
type GuardedLocal struct {
	work, recovery string
	ledger         *ReceiptLedger
	mu             sync.Mutex
	stopAfter      func(string) error // internal interruption tests only
}

type guardedFileID struct {
	Volume, High, Low uint32
}

type guardedBinding struct {
	Work, Recovery, Receipts string
	Ledger                   LedgerBinding
}

type guardedIntent struct {
	Before   string
	Decision Decision
	Stage    string
	Staged   guardedFileID
	Original guardedFileID
}

type guardedDir struct {
	path, key, volume string
	handles           []windows.Handle
}

func (d *guardedDir) close() {
	for i := len(d.handles) - 1; i >= 0; i-- {
		_ = windows.CloseHandle(d.handles[i])
	}
}

func guardedPathID(i windows.ByHandleFileInformation) guardedFileID {
	// NTFS may tunnel the previous name's creation time onto a moved file.
	// The file index (including NTFS's reuse sequence) survives the move.
	return guardedFileID{i.VolumeSerialNumber, i.FileIndexHigh, i.FileIndexLow}
}

// Hold each traversed NTFS directory without FILE_SHARE_DELETE, rejecting
// reparse points and canonicalizing existing entries by handle. This is a
// local defensive bound for private fixture paths, not a sandbox against a
// hostile administrator or replacement of the volume by the kernel.
func openGuardedDir(path string) (*guardedDir, error) {
	path = filepath.Clean(path)
	vol := filepath.VolumeName(path)
	if len(vol) != 2 || vol[1] != ':' || !filepath.IsAbs(path) || len(path) < 4 {
		return nil, ErrGuardedLocal
	}
	rootPath := vol + string(os.PathSeparator)
	root, e := windows.UTF16PtrFromString(rootPath)
	if e != nil || windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return nil, ErrGuardedLocal
	}
	p := &guardedDir{}
	ok := false
	defer func() {
		if !ok {
			p.close()
		}
	}()
	var i windows.ByHandleFileInformation
	for _, name := range append([]string{""}, strings.Split(path[len(rootPath):], string(os.PathSeparator))...) {
		if name != "" {
			if strings.TrimRight(name, ". ") != name || strings.ContainsAny(name, ":*?") {
				return nil, ErrGuardedLocal
			}
			rootPath = filepath.Join(rootPath, name)
		}
		w, e := windows.UTF16PtrFromString(rootPath)
		if e != nil {
			return nil, ErrGuardedLocal
		}
		h, e := windows.CreateFile(w, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
		if e != nil {
			return nil, e
		}
		p.handles = append(p.handles, h)
		if e = windows.GetFileInformationByHandle(h, &i); e != nil || i.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || i.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return nil, ErrGuardedLocal
		}
	}
	h := p.handles[len(p.handles)-1]
	var fs [32]uint16
	if e = windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))); e != nil || windows.UTF16ToString(fs[:]) != "NTFS" {
		return nil, ErrGuardedLocal
	}
	buf := make([]uint16, 32768)
	n, e := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 1) // VOLUME_NAME_GUID
	if e != nil || int(n) >= len(buf) {
		return nil, ErrGuardedLocal
	}
	p.path = windows.UTF16ToString(buf[:n])
	end := strings.IndexByte(p.path, '}')
	if !strings.HasPrefix(strings.ToLower(p.path), "\\\\?\\volume{") || end < 10 {
		return nil, ErrGuardedLocal
	}
	p.volume = strings.ToLower(p.path[:end+1])
	p.key = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%+v", strings.ToLower(p.path), guardedPathID(i)))))
	ok = true
	return p, nil
}

func GuardedLocalRootKey(workDir string) (string, error) {
	p, e := openGuardedDir(workDir)
	if e != nil {
		return "", e
	}
	defer p.close()
	return p.key, nil
}

type guardedOpen struct {
	work, state, receipts *guardedDir
	lock                  windows.Handle
	binding               guardedBinding
}

func (p guardedOpen) close() {
	if p.lock != windows.InvalidHandle {
		_ = windows.CloseHandle(p.lock)
	}
	for _, d := range []*guardedDir{p.receipts, p.state, p.work} {
		if d != nil {
			d.close()
		}
	}
}

func (a *GuardedLocal) lock() (p guardedOpen, err error) {
	p.lock = windows.InvalidHandle
	defer func() {
		if err != nil {
			p.close()
		}
	}()
	dirs := []string{a.work, a.recovery, a.ledger.dir}
	ptrs := []**guardedDir{&p.work, &p.state, &p.receipts}
	for i, path := range dirs {
		if *ptrs[i], err = openGuardedDir(path); err != nil {
			return p, err
		}
	}
	if p.work.key != a.ledger.binding.LocalRootKey ||
		p.work.volume != p.state.volume || p.work.volume != p.receipts.volume ||
		strings.EqualFold(p.work.path, p.state.path) ||
		strings.EqualFold(p.work.path, p.receipts.path) ||
		strings.EqualFold(p.state.path, p.receipts.path) ||
		!strings.EqualFold(filepath.Dir(p.work.path), filepath.Dir(p.state.path)) ||
		!strings.EqualFold(filepath.Dir(p.work.path), filepath.Dir(p.receipts.path)) {
		return p, ErrGuardedLocal
	}
	p.binding = guardedBinding{p.work.key, p.state.key, p.receipts.key, a.ledger.binding}
	n, e := windows.UTF16PtrFromString(filepath.Join(p.state.path, "apply.lock"))
	if e != nil {
		return p, e
	}
	p.lock, err = windows.CreateFile(n, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return p, err
	}
	var i windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(p.lock, &i) != nil || i.NumberOfLinks != 1 || i.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return p, ErrGuardedLocal
	}
	return p, nil
}

func OpenGuardedLocal(workDir, recoveryDir string, ledger *ReceiptLedger, initialize bool) (*GuardedLocal, error) {
	if ledger == nil || !filepath.IsAbs(workDir) || !filepath.IsAbs(recoveryDir) {
		return nil, ErrGuardedLocal
	}
	if initialize {
		if e := os.Mkdir(recoveryDir, 0700); e != nil {
			return nil, e
		}
	}
	a := &GuardedLocal{work: workDir, recovery: recoveryDir, ledger: ledger}
	p, e := a.lock()
	if e != nil {
		return nil, e
	}
	defer p.close()
	if initialize {
		entries, e := os.ReadDir(p.work.path)
		if e != nil || len(entries) != 0 {
			return nil, ErrGuardedLocal
		}
		rev, e := a.ledger.Current()
		if e != nil || rev != (Revision{}) {
			return nil, ErrGuardedLocal
		}
		if e = writeGuardedRecord(filepath.Join(p.state.path, "guarded-binding.json"), p.binding); e != nil {
			return nil, e
		}
	}
	return a, p.check()
}

func (p guardedOpen) check() error {
	var b guardedBinding
	if e := readGuardedRecord(filepath.Join(p.state.path, "guarded-binding.json"), &b); e != nil || b != p.binding {
		return ErrGuardedLocal
	}
	return nil
}

func readGuardedRecord(name string, v any) error {
	f, _, e := openGuardedFile(name, false)
	if e != nil {
		return e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 4097))
	if e != nil || len(b) > 4096 || json.Unmarshal(b, v) != nil {
		return ErrGuardedLocal
	}
	return nil
}

func writeGuardedRecord(name string, v any) error {
	f, e := os.CreateTemp(filepath.Dir(name), "record-*.tmp")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = json.NewEncoder(f).Encode(v); e == nil {
		e = f.Sync()
	}
	if e = errors.Join(e, f.Close()); e != nil {
		return e
	}
	from, e := windows.UTF16PtrFromString(f.Name())
	if e != nil {
		return e
	}
	to, e := windows.UTF16PtrFromString(name)
	if e != nil {
		return e
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH) // never replace
}

func openGuardedFile(name string, rename bool) (*os.File, guardedFileID, error) {
	n, e := windows.UTF16PtrFromString(name)
	if e != nil {
		return nil, guardedFileID{}, e
	}
	access, share := uint32(windows.GENERIC_READ), uint32(windows.FILE_SHARE_READ)
	if rename {
		access |= windows.DELETE // the current file handle itself is renamed
	}
	h, e := windows.CreateFile(n, access, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return nil, guardedFileID{}, e
	}
	var i windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &i) != nil || i.NumberOfLinks != 1 || i.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		_ = windows.CloseHandle(h)
		return nil, guardedFileID{}, ErrGuardedLocal
	}
	f := os.NewFile(uintptr(h), name)
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, guardedFileID{}, ErrGuardedLocal
	}
	return f, guardedPathID(i), nil
}

func guardedSnapshot(ctx context.Context, f *os.File) (Content, []byte, error) {
	if e := ctx.Err(); e != nil {
		return Content{}, nil, e
	}
	if _, e := f.Seek(0, io.SeekStart); e != nil {
		return Content{}, nil, e
	}
	b, e := io.ReadAll(io.LimitReader(f, guardedLimit+1))
	if e != nil || len(b) > guardedLimit {
		return Content{}, nil, ErrGuardedLocal
	}
	return Content{fmt.Sprintf("%x", sha256.Sum256(b)), int64(len(b))}, b, ctx.Err()
}

func (p guardedOpen) intention() (guardedIntent, error) {
	var x guardedIntent
	e := readGuardedRecord(filepath.Join(p.state.path, "pending.json"), &x)
	return x, e
}

func (a *GuardedLocal) Read(ctx context.Context) (Local, []byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, e := a.lock()
	if e != nil {
		return Local{}, nil, e
	}
	defer p.close()
	if e = p.check(); e != nil {
		return Local{}, nil, e
	}
	cur, e := a.ledger.Current()
	if e != nil {
		return Local{}, nil, e
	}
	l := Local{Applied: cur.ID}
	_, e = p.intention()
	if e == nil {
		l.Pending = true
	} else if !os.IsNotExist(e) {
		return l, nil, e
	}
	f, _, e := openGuardedFile(filepath.Join(p.work.path, guardedNote), false)
	if os.IsNotExist(e) {
		return l, nil, ctx.Err()
	}
	if e != nil {
		return l, nil, e
	}
	defer f.Close()
	l.Present = true
	c, b, e := guardedSnapshot(ctx, f)
	l.Content = c
	return l, b, e
}

// Rename this exact already-open and checked inode with ReplaceIfExists=false.
// Destination paths live in directories that remain locked for the operation.
func guardedRename(f *os.File, dst string) error {
	type renameLayout struct {
		flags uint32
		root  windows.Handle
		bytes uint32
		name  uint16
	}
	u, e := windows.UTF16FromString(dst)
	if e != nil {
		return e
	}
	var layout renameLayout
	nameOffset := int(unsafe.Offsetof(layout.name))
	n := (len(u) - 1) * 2
	b := make([]byte, int(unsafe.Sizeof(layout))+n)
	binary.LittleEndian.PutUint32(b[int(unsafe.Offsetof(layout.bytes)):], uint32(n))
	for i, c := range u[:len(u)-1] {
		binary.LittleEndian.PutUint16(b[nameOffset+i*2:], c)
	}
	return windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileRenameInfo, &b[0], uint32(len(b)))
}

func stageGuarded(ctx context.Context, p guardedOpen, body io.Reader, want Content) (string, guardedFileID, error) {
	f, e := os.CreateTemp(p.state.path, "stage-*.tmp")
	if e != nil {
		return "", guardedFileID{}, e
	}
	tmp := f.Name()
	saved := false
	defer func() {
		if !saved {
			_ = os.Remove(tmp)
		}
	}()
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, guardedLimit+1))
	if e == nil && (n != want.Size || fmt.Sprintf("%x", h.Sum(nil)) != want.SHA256 || n > guardedLimit) {
		e = ErrGuardedLocal
	}
	if e == nil {
		e = ctx.Err()
	}
	if e == nil {
		e = f.Sync()
	}
	if e = errors.Join(e, f.Close()); e != nil {
		return "", guardedFileID{}, e
	}
	sf, id, e := openGuardedFile(tmp, false)
	if e != nil {
		return "", guardedFileID{}, e
	}
	defer sf.Close()
	got, _, e := guardedSnapshot(ctx, sf)
	if e != nil || got != want {
		return "", guardedFileID{}, ErrGuardedLocal
	}
	saved = true
	return filepath.Base(tmp), id, nil
}

func validGuardedDecision(l *ReceiptLedger, d Decision) bool {
	return d.Action == Pull && l.valid(d.Head) && d.Head.Content.Size <= guardedLimit &&
		len(d.Heads) == 0 && (d.RequireAbsent && d.ExpectedApplied == "" && d.Expected == (Content{}) ||
		!d.RequireAbsent && identifier.MatchString(d.ExpectedApplied) && d.Expected.valid() && d.Expected.Size <= guardedLimit)
}

// Apply stages and verifies the entire body before inspecting the working
// file, records durable intent before moving it, and records the receipt only
// while the new working inode remains pinned and its bytes reverify.
func (a *GuardedLocal) Apply(ctx context.Context, d Decision, body io.Reader) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if body == nil || !validGuardedDecision(a.ledger, d) {
		return ErrGuardedLocal
	}
	p, e := a.lock()
	if e != nil {
		return e
	}
	defer p.close()
	if e = p.check(); e != nil {
		return e
	}
	if _, e = p.intention(); !os.IsNotExist(e) {
		return ErrGuardedLocal // explicitly resume first; never supersede an intent
	}
	cur, count, e := a.applyState()
	if e != nil {
		return e
	}
	if count >= MaxRevisions {
		return ErrCapacity
	}
	if cur.ID != d.ExpectedApplied || cur.Content != d.Expected || cur.ID == d.Head.ID {
		return ErrGuardedLocal
	}
	stage, staged, e := stageGuarded(ctx, p, body, d.Head.Content)
	if e != nil {
		return e
	}
	keepStage := false
	defer func() {
		if !keepStage {
			_ = os.Remove(filepath.Join(p.state.path, stage))
		}
	}()
	var orig guardedFileID
	f, id, e := openGuardedFile(filepath.Join(p.work.path, guardedNote), true)
	if d.RequireAbsent {
		if e == nil {
			_ = f.Close()
		}
		if !os.IsNotExist(e) {
			return ErrGuardedLocal
		}
	} else {
		if e != nil {
			return e
		}
		got, _, er := guardedSnapshot(ctx, f)
		_ = f.Close()
		if er != nil || got != d.Expected {
			return ErrGuardedLocal
		}
		orig = id
	}
	x := guardedIntent{Before: cur.ID, Decision: d, Stage: stage, Staged: staged, Original: orig}
	if e = ctx.Err(); e != nil {
		return e
	}
	// Keep the stage even if the commit result is ambiguous.
	keepStage = true
	if e = writeGuardedRecord(filepath.Join(p.state.path, "pending.json"), x); e != nil {
		return e
	}
	if a.stopAfter != nil {
		if e = a.stopAfter("intent"); e != nil {
			return e
		}
	}
	return a.finish(ctx, p, x)
}

func (a *GuardedLocal) applyState() (Revision, int, error) {
	a.ledger.mu.Lock()
	defer a.ledger.mu.Unlock()
	return a.ledger.current()
}

// Resume never needs a provider stream: the hash-verified stage or published
// inode, the exact preserved original, and the previous receipt decide what
// is safe. An intervening edit or unrelated destination makes it hold.
func (a *GuardedLocal) Resume(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, e := a.lock()
	if e != nil {
		return e
	}
	defer p.close()
	if e = p.check(); e != nil {
		return e
	}
	x, e := p.intention()
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	return a.finish(ctx, p, x)
}

func (a *GuardedLocal) finish(ctx context.Context, p guardedOpen, x guardedIntent) error {
	d := x.Decision
	if !validGuardedDecision(a.ledger, d) || x.Before != d.ExpectedApplied || !strings.HasPrefix(x.Stage, "stage-") || !strings.HasSuffix(x.Stage, ".tmp") ||
		filepath.Base(x.Stage) != x.Stage || strings.ContainsAny(x.Stage, ":*?") ||
		x.Staged == (guardedFileID{}) || d.RequireAbsent != (x.Original == (guardedFileID{})) {
		return ErrGuardedLocal
	}
	pending := filepath.Join(p.state.path, "pending.json")
	cur, count, e := a.applyState()
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if cur == d.Head {
		// Receipt already committed. Any later working change is a local edit,
		// not permission to resume this rename or restore a deleted file.
		return os.Remove(pending)
	}
	if count >= MaxRevisions {
		return ErrCapacity
	}
	if cur.ID != x.Before || cur.Content != d.Expected {
		return ErrGuardedLocal
	}
	target := filepath.Join(p.work.path, guardedNote)
	backup := filepath.Join(p.state.path, "previous-"+d.Head.ID+".bak")
	f, actual, e := openGuardedFile(target, true)
	if e != nil && !os.IsNotExist(e) {
		return e
	}
	if f != nil {
		defer f.Close()
	}
	readExact := func(f *os.File, want Content) error {
		got, _, e := guardedSnapshot(ctx, f)
		if e != nil || got != want {
			return ErrGuardedLocal
		}
		return nil
	}
	verifyBackup := func() error {
		b, id, e := openGuardedFile(backup, false)
		if e != nil {
			return ErrGuardedLocal
		}
		defer b.Close()
		if id != x.Original {
			return ErrGuardedLocal
		}
		return readExact(b, d.Expected)
	}
	var committed *os.File
	if f != nil && actual == x.Staged {
		if !d.RequireAbsent {
			if e = verifyBackup(); e != nil {
				return e
			}
		}
		committed = f
	} else {
		sf, id, e := openGuardedFile(filepath.Join(p.state.path, x.Stage), true)
		if e != nil {
			return e
		}
		defer sf.Close()
		if id != x.Staged || readExact(sf, d.Head.Content) != nil {
			return ErrGuardedLocal
		}
		if d.RequireAbsent {
			if f != nil {
				return ErrGuardedLocal
			}
		} else if f != nil {
			if actual != x.Original || readExact(f, d.Expected) != nil {
				return ErrGuardedLocal
			}
			if e = guardedRename(f, backup); e != nil {
				return e
			}
			if a.stopAfter != nil {
				if e = a.stopAfter("displaced"); e != nil {
					return e
				}
			}
		} else if e = verifyBackup(); e != nil {
			return e
		}
		if e = guardedRename(sf, target); e != nil {
			return e // raced editor creation is never overwritten
		}
		committed = sf
		if a.stopAfter != nil {
			if e = a.stopAfter("promoted"); e != nil {
				return e
			}
		}
	}
	if e = readExact(committed, d.Head.Content); e != nil {
		return e
	}
	if e = a.ledger.ConfirmApply(ctx, x.Before, d.Head); e != nil {
		return e
	}
	if a.stopAfter != nil {
		if e = a.stopAfter("receipt"); e != nil {
			return e
		}
	}
	return os.Remove(pending)
}
