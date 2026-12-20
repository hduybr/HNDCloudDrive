//go:build windows

package workspaceproduct

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"hnd/clouddrive/workspace"
)

// NTFSRegistry is deliberately local to an app-owned private state directory.
// It records the exact filename and derived logical key before any provider
// enrollment. It does not import renamed or preexisting Google Drive files.
// Use it only under the same workspace owner lease as the Coordinator.
type NTFSRegistry struct{ Dir, Key string }

func (r NTFSRegistry) lock() (string, func(), error) {
	canonical, key, release, err := workspace.LockGuardedNTFSDirectory(r.Dir)
	if err != nil {
		return "", nil, ErrInventory
	}
	if key != r.Key {
		release()
		return "", nil, ErrInventory
	}
	return canonical, release, nil
}

func readRegistryEntry(path, key string) (Document, error) {
	var d Document
	a, err := os.Lstat(path)
	if err != nil || !a.Mode().IsRegular() || a.Size() > 512 {
		return d, ErrInventory
	}
	f, err := os.Open(path)
	if err != nil {
		return d, ErrInventory
	}
	defer f.Close()
	b, err := f.Stat()
	if err != nil || !os.SameFile(a, b) {
		return d, ErrInventory
	}
	data, err := io.ReadAll(io.LimitReader(f, 513))
	if err != nil || len(data) > 512 || json.Unmarshal(data, &d) != nil {
		return Document{}, ErrInventory
	}
	x, err := DocumentForName(d.Name)
	if err != nil || x != d || key != d.Key {
		return Document{}, ErrInventory
	}
	return d, nil
}

func (r NTFSRegistry) List(ctx context.Context) ([]Document, error) {
	dir, release, err := r.lock()
	if err != nil {
		return nil, err
	}
	defer release()
	f, err := os.Open(dir)
	if err != nil {
		return nil, ErrInventory
	}
	rows, err := f.ReadDir(MaxDocuments + 1)
	_ = f.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, ErrInventory
	}
	if len(rows) > MaxDocuments {
		return nil, ErrLimit
	}
	out := make([]Document, 0, len(rows))
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := r.Name()
		if !strings.HasSuffix(name, ".json") {
			return nil, ErrInventory
		}
		key := strings.TrimSuffix(name, ".json")
		if !digest.MatchString(key) {
			return nil, ErrInventory
		}
		d, err := readRegistryEntry(filepath.Join(dir, name), key)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}

func (r NTFSRegistry) Bind(ctx context.Context, d Document) error {
	want, err := DocumentForName(d.Name)
	if err != nil || want != d {
		return ErrInventory
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	dir, release, err := r.lock()
	if err != nil {
		return err
	}
	defer release()
	have, err := r.List(ctx)
	if err != nil {
		return err
	}
	for _, old := range have {
		if old.Key == d.Key {
			if old == d {
				return nil
			}
			return ErrInventory
		}
	}
	if len(have) >= MaxDocuments {
		return ErrLimit
	}
	// Stage under the same scope but outside the registry's exact inventory.
	// A process killed mid-write can only leave an inert stage sibling.
	f, err := os.CreateTemp(filepath.Dir(r.Dir), ".hnd-registry-")
	if err != nil {
		return ErrInventory
	}
	temp := f.Name()
	defer os.Remove(temp)
	data, err := json.Marshal(d)
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return ErrInventory
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	dst := filepath.Join(dir, d.Key+".json")
	if os.Link(temp, dst) != nil {
		prior, e := readRegistryEntry(dst, d.Key)
		if e == nil && prior == d {
			return nil
		}
		return ErrInventory
	}
	return nil
}
