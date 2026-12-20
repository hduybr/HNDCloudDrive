package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"hnd/clouddrive/journal"
)

const maxPublishBytes int64 = 5 << 20

var ErrObjectMissing = errors.New("confirmed missing created-object identity")

// Store exposes no update or delete method. A production adapter must honor a
// reserved ID on create, verify actual folder/account scope and distinguish
// a confirmed absence from network failures or permission denial.
type Store interface {
	Reserve(context.Context, Scope) (string, error)
	Read(context.Context, Scope, string) (Revision, io.ReadCloser, error)
	Create(context.Context, Revision, io.Reader) error
}

// Publisher handles one generated document in a private test workspace.
// IntentDir is app-owned and single-worker; it is not a user import path.
// Revision IDs follow durable journal IDs; object IDs come from Reserve.
type Publisher struct {
	Scope        Scope
	DocumentName string
	IntentDir    string
	Provider     Store
	// BeforeAck must durably record the applied revision in a real workspace.
	BeforeAck     func(context.Context, Revision) error
	BeforePublish func(journal.Job) error
}

func (p Publisher) Put(ctx context.Context, j journal.Job, src io.Reader) error {
	if p.Provider == nil || !identifier.MatchString(p.Scope.Workspace) || !identifier.MatchString(p.Scope.Document) ||
		!identifier.MatchString(j.ID) || j.Path != p.DocumentName || p.DocumentName == "" || !filepath.IsLocal(p.DocumentName) ||
		strings.ContainsAny(p.DocumentName, "/\\:") || (!identifier.MatchString(j.BaseVersion) && j.BaseVersion != "") ||
		j.BaseVersion == j.ID || j.Size < 0 || j.Size > maxPublishBytes || !digest.MatchString(j.SHA256) {
		return invalidInput
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Validate and freeze the bounded snapshot before a write-once ID can be
	// poisoned by a short reader or by bytes changing after journal validation.
	if src == nil {
		return invalidInput
	}
	data, err := io.ReadAll(io.LimitReader(src, j.Size+1))
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != j.Size || hex.EncodeToString(sum[:]) != j.SHA256 {
		return ErrInvalidGraph
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(p.IntentDir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return invalidInput
	}
	if p.BeforePublish != nil {
		if e := p.BeforePublish(j); e != nil {
			return e
		}
	}
	intent := filepath.Join(p.IntentDir, j.ID+".json")
	expected := Revision{Scope: p.Scope, ID: j.ID, Parent: j.BaseVersion, Content: Content{j.SHA256, j.Size}}
	saved, err := readIntent(intent)
	if errors.Is(err, os.ErrNotExist) {
		objectID, e := p.Provider.Reserve(ctx, p.Scope)
		if e != nil {
			return e
		}
		if !identifier.MatchString(objectID) {
			return invalidInput
		}
		expected.ObjectID = objectID
		if e = writeIntentNoReplace(intent, expected); e != nil {
			return e
		}
		saved, err = readIntent(intent)
	}
	if err != nil {
		return err
	}
	expected.ObjectID = saved.ObjectID
	if !identifier.MatchString(saved.ObjectID) || saved != expected {
		return ErrInvalidGraph
	}

	if binder, ok := p.Provider.(interface{ BindPendingRevision(Revision) error }); ok {
		if err = binder.BindPendingRevision(expected); err != nil {
			return err
		}
	}
	// The first read handles a previous create whose response was lost. No
	// fallback to name lookup or a newly reserved ID is allowed on ambiguity.
	err = p.verify(ctx, expected)
	if err == nil {
		return p.record(ctx, expected)
	}
	if !errors.Is(err, ErrObjectMissing) {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = p.Provider.Create(ctx, expected, bytes.NewReader(data)); err != nil {
		return err
	}
	if err = p.verify(ctx, expected); err != nil {
		return err
	}
	return p.record(ctx, expected)
}

func (p Publisher) record(ctx context.Context, r Revision) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.BeforeAck != nil {
		return p.BeforeAck(ctx, r)
	}
	return nil // fixture-only callers can omit the receipt
}

func (p Publisher) verify(ctx context.Context, r Revision) error {
	got, body, e := p.Provider.Read(ctx, p.Scope, r.ObjectID)
	if e != nil {
		if body != nil {
			_ = body.Close()
		}
		return e
	}
	if body == nil {
		return ErrInvalidGraph
	}
	if got != r {
		_ = body.Close()
		return ErrInvalidGraph
	}
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(body, r.Content.Size+1))
	e = errors.Join(e, body.Close())
	if e != nil {
		return e
	}
	if n != r.Content.Size || hex.EncodeToString(h.Sum(nil)) != r.Content.SHA256 {
		return ErrInvalidGraph
	}
	return ctx.Err()
}

func readIntent(path string) (out Revision, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return out, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4096 {
		return out, ErrInvalidGraph
	}
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer f.Close()
	info2, e := f.Stat()
	if e != nil || !os.SameFile(info, info2) {
		return out, ErrInvalidGraph
	}
	raw, e := io.ReadAll(io.LimitReader(f, 4097))
	if e != nil || len(raw) > 4096 || json.Unmarshal(raw, &out) != nil {
		return out, ErrInvalidGraph
	}
	return out, nil
}

func writeIntentNoReplace(path string, r any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".intent-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(r); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}
