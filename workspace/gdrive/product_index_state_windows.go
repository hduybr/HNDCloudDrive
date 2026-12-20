//go:build windows

package gdrive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"golang.org/x/oauth2"
)

const productIndexSchema = "hnd-cloud-product-discovery-index-v1"

var ErrProductIndexState = errors.New("protected product document index checkpoint is unavailable or inconsistent")

// ProductIndexState is a separate app-owned Windows DPAPI index directory;
// it never contains OAuth tokens or ordinary Drive listings. Checkpoints are
// monotone and no-replace. This is not a defense against a privileged local
// actor reverting the entire Windows user state and all its files together.
type ProductIndexState struct {
	dir, key string
	anchor   Binding
	mu       sync.Mutex
}

type productIndexRecord struct {
	Schema, RootKey string
	Anchor          Binding
	Index           int
	Previous        [32]byte
	Documents       []IndexedDocument
}

func validProductIndexAnchor(b Binding) bool {
	return validBinding(b) && b.Scope.Document == WorkspaceIndexDocument && b.FolderID != "pending"
}

// CreateProductIndexState initializes only a fresh ACL-protected state dir.
// An interrupted initialization is not eligible for reopening as empty.
func CreateProductIndexState(dir string, anchor Binding) (*ProductIndexState, error) {
	if !validProductIndexAnchor(anchor) || makeTrialDir(dir) != nil {
		return nil, ErrProductIndexState
	}
	lock, e := lockTrialState(dir, true)
	if e != nil {
		return nil, ErrProductIndexState
	}
	defer lock.close()
	s := &ProductIndexState{dir: dir, key: lock.key, anchor: anchor}
	b, e := s.seal(s.record(0, [32]byte{}, nil))
	if e != nil || writeTrialFile(filepath.Join(lock.dir, trialBindName), b) != nil {
		return nil, ErrProductIndexState
	}
	sum := sha256.Sum256(b)
	if writeTrialFile(filepath.Join(lock.dir, trialAnchorName), sum[:]) != nil {
		return nil, ErrProductIndexState
	}
	return s, nil
}

// OpenProductIndexState requires the exact independently authenticated anchor.
// Missing/corrupt state is never interpreted as uninitialized.
func OpenProductIndexState(dir string, anchor Binding) (*ProductIndexState, error) {
	if !validProductIndexAnchor(anchor) {
		return nil, ErrProductIndexState
	}
	lock, e := lockTrialState(dir, false)
	if e != nil {
		return nil, ErrProductIndexState
	}
	defer lock.close()
	s := &ProductIndexState{dir: dir, key: lock.key, anchor: anchor}
	if _, _, e = s.load(lock); e != nil {
		return nil, e
	}
	return s, nil
}

// Binding returns the authenticated immutable parent for factory matching.
func (s *ProductIndexState) Binding() Binding { return s.anchor }

// StorageKey pins the independently protected index directory across restarts.
func (s *ProductIndexState) StorageKey() string { return s.key }

func (s *ProductIndexState) Load() ([]IndexedDocument, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lock, e := lockTrialState(s.dir, false)
	if e != nil {
		return nil, ErrProductIndexState
	}
	defer lock.close()
	r, _, e := s.load(lock)
	if e != nil {
		return nil, e
	}
	return r.Documents, nil
}

// Refresh reads only an authenticated current Drive index. No new names or
// bindings are returned before their durable checkpoint has committed.
func (s *ProductIndexState) Refresh(ctx context.Context, src oauth2.TokenSource) ([]IndexedDocument, error) {
	return s.refresh(ctx, src, http.DefaultTransport)
}

func (s *ProductIndexState) refresh(ctx context.Context, src oauth2.TokenSource, rt http.RoundTripper) ([]IndexedDocument, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lock, e := lockTrialState(s.dir, false)
	if e != nil {
		return nil, ErrProductIndexState
	}
	defer lock.close()
	prior, previous, e := s.load(lock)
	if e != nil {
		return nil, e
	}
	now, e := listIndexedDocuments(ctx, src, s.anchor, prior.Documents, rt)
	if e != nil {
		return nil, e
	}
	now, e = checkedIndexCheckpoint(s.anchor, now, prior.Documents)
	if e != nil {
		return nil, e
	}
	if len(now) == len(prior.Documents) {
		return now, nil
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	if prior.Index >= maxIndexedDocuments {
		return nil, ErrProductIndexState
	}
	next := s.record(prior.Index+1, previous, now)
	payload, e := s.seal(next)
	if e != nil || writeTrialFile(filepath.Join(lock.dir, trialName(next.Index)), payload) != nil {
		return nil, ErrProductIndexState
	}
	if appendTrialAnchor(lock.dir, next.Index, sha256.Sum256(payload)) != nil {
		return nil, ErrProductIndexState
	}
	return now, nil
}

func (s *ProductIndexState) record(i int, p [32]byte, docs []IndexedDocument) productIndexRecord {
	return productIndexRecord{Schema: productIndexSchema, RootKey: s.key, Anchor: s.anchor, Index: i, Previous: p, Documents: docs}
}

func (s *ProductIndexState) seal(r productIndexRecord) ([]byte, error) {
	raw, e := json.Marshal(r)
	if e != nil {
		return nil, ErrProductIndexState
	}
	b, e := trialProtect(raw, s.key+":product-index", true)
	if e != nil {
		return nil, ErrProductIndexState
	}
	return b, nil
}

func (s *ProductIndexState) unseal(raw []byte) (productIndexRecord, error) {
	var r productIndexRecord
	data, e := trialProtect(raw, s.key+":product-index", false)
	if e != nil {
		return r, ErrProductIndexState
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil || !errors.Is(d.Decode(new(any)), io.EOF) {
		return r, ErrProductIndexState
	}
	return r, nil
}

func (s *ProductIndexState) load(lock trialLock) (productIndexRecord, [32]byte, error) {
	var r productIndexRecord
	var previous [32]byte
	if lock.key != s.key {
		return r, previous, ErrProductIndexState
	}
	anchor, e := readTrialFile(filepath.Join(lock.dir, trialAnchorName), 32*(maxIndexedDocuments+1))
	if e != nil || len(anchor) < 32 || len(anchor)%32 != 0 {
		return r, previous, ErrProductIndexState
	}
	gens := len(anchor) / 32
	// A staged or newer generation without its committed anchor is not an
	// excuse to re-use the previous generation or publish from a stale view.
	f, e := os.Open(lock.dir)
	if e != nil {
		return r, previous, ErrProductIndexState
	}
	names, e := f.Readdirnames(gens + 3)
	e = errors.Join(e, f.Close())
	if e != nil && !errors.Is(e, io.EOF) || len(names) != gens+2 {
		return r, previous, ErrProductIndexState
	}
	allowed := map[string]bool{trialLockName: true, trialAnchorName: true, trialBindName: true}
	for i := 1; i < gens; i++ {
		allowed[trialName(i)] = true
	}
	for _, name := range names {
		if !allowed[name] {
			return r, previous, ErrProductIndexState
		}
		delete(allowed, name)
	}
	if len(allowed) != 0 {
		return r, previous, ErrProductIndexState
	}
	for i := 0; i < gens; i++ {
		name := trialBindName
		if i > 0 {
			name = trialName(i)
		}
		b, e := readTrialFile(filepath.Join(lock.dir, name), trialMaxBlob)
		if e != nil {
			return r, previous, ErrProductIndexState
		}
		sum := sha256.Sum256(b)
		if !bytes.Equal(sum[:], anchor[32*i:32*(i+1)]) {
			return r, previous, ErrProductIndexState
		}
		next, e := s.unseal(b)
		if e != nil || next.Schema != productIndexSchema || next.RootKey != s.key || next.Anchor != s.anchor ||
			next.Index != i || next.Previous != previous || i == 0 && len(next.Documents) != 0 ||
			i > 0 && len(next.Documents) <= len(r.Documents) {
			return r, previous, ErrProductIndexState
		}
		next.Documents, e = checkedIndexCheckpoint(s.anchor, next.Documents, r.Documents)
		if e != nil {
			return r, previous, e
		}
		r, previous = next, sum
	}
	return r, previous, nil
}

func checkedIndexCheckpoint(anchor Binding, proposed, previous []IndexedDocument) ([]IndexedDocument, error) {
	if len(proposed) > maxIndexedDocuments || len(previous) > len(proposed) {
		return nil, ErrProductIndexState
	}
	byKey, byID := map[string]IndexedDocument{}, map[string]bool{}
	for _, d := range proposed {
		key, id := d.Folder.Document.Scope.Document, d.Folder.Document.FolderID
		if !validIndexedDocument(d) || d.Folder.Anchor != anchor || byID[id] || byKey[key] != (IndexedDocument{}) {
			return nil, ErrProductIndexState
		}
		byKey[key] = d
		byID[id] = true
	}
	for _, d := range previous {
		if byKey[d.Folder.Document.Scope.Document] != d {
			return nil, ErrProductIndexState
		}
	}
	out := append([]IndexedDocument(nil), proposed...)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Folder.Document.Scope.Document < out[j].Folder.Document.Scope.Document
	})
	return out, nil
}
