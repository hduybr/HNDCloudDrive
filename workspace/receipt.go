package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"hnd/clouddrive/journal"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// LedgerBinding pins a private workspace receipt store by provider account,
// exact generated folder, and local canonical-directory identity (SHA-256
// supplied by the caller). Authenticating the enrollment is caller work.
type LedgerBinding struct {
	Scope                              Scope
	AccountKey, FolderID, LocalRootKey string
}

type ReceiptLedger struct {
	dir     string
	binding LedgerBinding
	mu      sync.Mutex // caller additionally needs one process owner per workspace
}
type receipt struct {
	Previous string
	Applied  Revision
}

var ErrReceipt = errors.New("unverified or inconsistent local applied-revision receipt")

func validLedgerBinding(b LedgerBinding) bool {
	return identifier.MatchString(b.Scope.Workspace) && identifier.MatchString(b.Scope.Document) &&
		digest.MatchString(b.AccountKey) && identifier.MatchString(b.FolderID) && digest.MatchString(b.LocalRootKey)
}

func OpenReceiptLedger(dir string, b LedgerBinding, initialize bool) (*ReceiptLedger, error) {
	if !validLedgerBinding(b) || !filepath.IsAbs(dir) {
		return nil, ErrReceipt
	}
	if initialize {
		if e := os.Mkdir(dir, 0700); e != nil {
			return nil, e
		}
		if e := writeIntentNoReplace(filepath.Join(dir, "binding.json"), b); e != nil {
			return nil, e
		}
	}
	info, e := os.Lstat(dir)
	if e != nil {
		return nil, e
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, ErrReceipt
	}
	var stored LedgerBinding
	if e = readRecord(filepath.Join(dir, "binding.json"), &stored); e != nil || stored != b {
		return nil, ErrReceipt
	}
	l := &ReceiptLedger{dir: dir, binding: b}
	if _, e = l.Current(); e != nil {
		return nil, e
	}
	return l, nil
}

func (l *ReceiptLedger) Current() (Revision, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, _, e := l.current()
	return r, e
}

func (l *ReceiptLedger) ConfirmUpload(ctx context.Context, r Revision) error {
	return l.ConfirmApply(ctx, r.Parent, r)
}

// ConfirmApply records an already verified filesystem result or cloud write.
// The previous locally applied ID must match exactly; ordering never uses
// clocks. A retry of the last receipt is harmless. Nothing overwrites a
// recorded receipt. Do not call before both identity and bytes are verified.
func (l *ReceiptLedger) ConfirmApply(ctx context.Context, previous string, r Revision) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e := ctx.Err(); e != nil {
		return e
	}
	if !l.valid(r) || (previous != "" && !identifier.MatchString(previous)) {
		return ErrReceipt
	}
	baseline, count, e := l.current()
	if e != nil {
		return e
	}
	if baseline == r {
		return nil
	}
	if baseline.ID != previous || baseline.ID == r.ID {
		return ErrReceipt
	}
	if count >= MaxRevisions {
		return ErrCapacity
	}
	return writeIntentNoReplace(filepath.Join(l.dir, "applied-"+r.ID+".json"), receipt{previous, r})
}

func (l *ReceiptLedger) valid(r Revision) bool {
	return r.Scope == l.binding.Scope && identifier.MatchString(r.ID) && identifier.MatchString(r.ObjectID) && r.Content.valid()
}

// CanPublish ensures an upload can advance the current ledger before a
// write-once cloud object is allocated. Use with a single owner per workspace.
func (l *ReceiptLedger) CanPublish(j journal.Job) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	cur, n, e := l.current()
	if e != nil {
		return e
	}
	if cur.ID == j.ID {
		if cur.Parent == j.BaseVersion && cur.Content == (Content{j.SHA256, j.Size}) {
			return nil
		}
		return ErrReceipt
	}
	if cur.ID != j.BaseVersion {
		return ErrReceipt
	}
	if n >= MaxRevisions {
		return ErrCapacity
	}
	return nil
}

func (l *ReceiptLedger) current() (Revision, int, error) {
	var zero Revision
	var b LedgerBinding
	if e := readRecord(filepath.Join(l.dir, "binding.json"), &b); e != nil || b != l.binding {
		return zero, 0, ErrReceipt
	}
	entries, e := os.ReadDir(l.dir)
	if e != nil {
		return zero, 0, e
	}
	children := map[string]receipt{}
	for _, entry := range entries {
		n := entry.Name()
		if n == "binding.json" || strings.HasPrefix(n, ".intent-") {
			continue
		}
		if !strings.HasPrefix(n, "applied-") || !strings.HasSuffix(n, ".json") || len(children) >= MaxRevisions {
			return zero, 0, ErrReceipt
		}
		var x receipt
		if e = readRecord(filepath.Join(l.dir, n), &x); e != nil || !l.valid(x.Applied) || n != "applied-"+x.Applied.ID+".json" || x.Previous == x.Applied.ID {
			return zero, 0, ErrReceipt
		}
		if _, ok := children[x.Previous]; ok {
			return zero, 0, ErrReceipt
		}
		children[x.Previous] = x
	}
	cur := zero
	for i := 0; i < len(children); i++ {
		next, ok := children[cur.ID]
		if !ok {
			return zero, 0, ErrReceipt
		}
		cur = next.Applied
	}
	if _, ok := children[cur.ID]; ok {
		return zero, 0, ErrReceipt
	}
	return cur, len(children), nil
}
func readRecord(path string, out any) error {
	info, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return ErrReceipt
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	second, e := f.Stat()
	if e != nil || !os.SameFile(info, second) {
		return ErrReceipt
	}
	b, e := io.ReadAll(io.LimitReader(f, 4097))
	if e != nil || len(b) > 4096 || json.Unmarshal(b, out) != nil {
		return ErrReceipt
	}
	return nil
}
