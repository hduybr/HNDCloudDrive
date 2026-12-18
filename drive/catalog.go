package drive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Each account owns its own catalog. Immutable per-version records are
// published only after the corresponding content has been fully verified.
// This is a catalog of local snapshots, not a claim of current remote state.
func (c *Cache) catalogDir(id string) string {
	h := sha256.Sum256([]byte(id))
	return filepath.Join(c.dir, "catalog", hex.EncodeToString(h[:]))
}
func (c *Cache) remember(f File, k string) error {
	v, e := strconv.ParseUint(f.Version, 10, 64)
	if e != nil {
		return errors.New("invalid Drive version")
	}
	dir := c.catalogDir(f.ID)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	target := filepath.Join(dir, fmt.Sprintf("%020d-%s.json", v, k))
	if _, e = os.Stat(target); e == nil {
		return nil
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	tmp, e := os.CreateTemp(dir, ".record-")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if e = json.NewEncoder(tmp).Encode(f); e != nil {
		return e
	}
	if e = tmp.Sync(); e != nil {
		return e
	}
	if e = tmp.Close(); e != nil {
		return e
	}
	return os.Rename(tmp.Name(), target)
}

// OpenCached opens the newest fully cached snapshot of the requested ID,
// without authentication, a network request or any remote mutation.
func (c *Cache) OpenCached(ctx context.Context, id string) (*os.File, File, error) {
	if !validID(id) {
		return nil, File{}, errors.New("invalid Drive file ID")
	}
	dir := c.catalogDir(id)
	entries, e := os.ReadDir(dir)
	if errors.Is(e, os.ErrNotExist) {
		return nil, File{}, errors.New("file not available offline")
	}
	if e != nil {
		return nil, File{}, e
	}
	var latest string
	for _, entry := range entries {
		n := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(n, ".json") {
			continue
		}
		if len(n) != 20+1+64+5 || n[20] != '-' {
			return nil, File{}, errors.New("invalid cached catalog record")
		}
		if _, e = strconv.ParseUint(n[:20], 10, 64); e != nil {
			return nil, File{}, errors.New("invalid cached version")
		}
		if latest != "" && n[:20] == latest[:20] && n != latest {
			return nil, File{}, errors.New("ambiguous cached version")
		}
		if n > latest {
			latest = n
		}
	}
	if latest == "" {
		return nil, File{}, errors.New("file not available offline")
	}
	raw, e := os.ReadFile(filepath.Join(dir, latest))
	if e != nil {
		return nil, File{}, e
	}
	if len(raw) > 1<<20 {
		return nil, File{}, errors.New("cached metadata too large")
	}
	var f File
	if e = json.Unmarshal(raw, &f); e != nil || f.ID != id {
		return nil, File{}, errors.New("invalid cached metadata")
	}
	k, e := key(f)
	if e != nil {
		return nil, File{}, e
	}
	v, e := strconv.ParseUint(f.Version, 10, 64)
	if e != nil || latest != fmt.Sprintf("%020d-%s.json", v, k) {
		return nil, File{}, errors.New("cached metadata identity mismatch")
	}
	r, e := c.Open(ctx, f, nil)
	return r, f, e
}
