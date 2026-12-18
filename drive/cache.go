package drive

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Cache stores only immutable, fully verified binary content, in a directory
// dedicated to one authorized account. Writable workspace data is separate.
// Cache hits never call Drive; callers obtain current metadata independently.
type Cache struct {
	dir                             string
	mu                              sync.Mutex
	trimMu                          sync.Mutex
	locks                           map[string]*cacheLock
	slots                           chan struct{}
	managed                         bool
	limit, stored, reserved         int64
	active, peak, downloads, reuses int
}
type cacheLock struct {
	slot chan struct{}
	refs int
}

type Source interface {
	Download(context.Context, File) (io.ReadCloser, error)
}

// OpenCache retains the original per-version layout. All cache instances
// bound downloads; only an explicitly managed preview enables a quota and
// content-addressed storage. One process owns each cache directory.
func OpenCache(accountDir string) (*Cache, error) {
	return openCache(accountDir, 0, 2, false)
}
func OpenManagedCache(accountDir string, maxBytes int64, parallel int) (*Cache, error) {
	if maxBytes <= 0 || parallel < 1 || parallel > 8 {
		return nil, errors.New("invalid cache policy")
	}
	return openCache(accountDir, maxBytes, parallel, true)
}

type CacheStats struct {
	StoredBytes, ReservedBytes, LimitBytes int64
	Active, Peak, Downloads, Reuses        int
}

func (c *Cache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return CacheStats{c.stored, c.reserved, c.limit, c.active, c.peak, c.downloads, c.reuses}
}
func openCache(accountDir string, maxBytes int64, parallel int, managed bool) (*Cache, error) {
	if accountDir == "" {
		return nil, errors.New("account cache directory required")
	}
	if e := os.MkdirAll(accountDir, 0700); e != nil {
		return nil, e
	}
	c := &Cache{dir: accountDir, locks: make(map[string]*cacheLock), slots: make(chan struct{}, parallel), managed: managed, limit: maxBytes}
	// Conservatively count all top-level regular files, including abandoned
	// downloads. Catalog metadata, workspace and journal have separate storage.
	files, e := os.ReadDir(accountDir)
	if e != nil {
		return nil, e
	}
	for _, f := range files {
		if f.IsDir() {
			continue
		}
		st, e := f.Info()
		if e != nil {
			return nil, e
		}
		if !st.Mode().IsRegular() || st.Size() < 0 || st.Size() > int64(^uint64(0)>>1)-c.stored {
			return nil, errors.New("unsafe cache entry or size")
		}
		c.stored += st.Size()
	}
	return c, nil
}

var ErrCacheBudget = errors.New("cache payload budget exhausted; existing data retained")

func (c *Cache) admit(ctx context.Context, n int64) (func(bool), error) {
	select {
	case c.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	c.mu.Lock()
	if n < 0 || n > int64(^uint64(0)>>1)-c.stored-c.reserved || (c.limit > 0 && (c.stored > c.limit || c.reserved > c.limit-c.stored || n > c.limit-c.stored-c.reserved)) {
		c.mu.Unlock()
		<-c.slots
		return nil, ErrCacheBudget
	}
	c.reserved += n
	c.active++
	c.downloads++
	if c.active > c.peak {
		c.peak = c.active
	}
	c.mu.Unlock()
	return func(keep bool) {
		c.mu.Lock()
		c.reserved -= n
		if keep {
			c.stored += n
		}
		c.active--
		c.mu.Unlock()
		<-c.slots
	}, nil
}

// The legacy key stays in the catalog. Managed caches additionally resolve
// SHA256-addressed blobs per file ID; metadata-only versions share bytes.
// Older per-version files remain readable and are never silently removed.
func (c *Cache) contentKey(f File, legacy string) string {
	if !c.managed || f.SHA256 == "" {
		return legacy
	}
	sum := sha256.Sum256([]byte("hnd-cache-content-v1\x00" + f.ID + "\x00" + strconv.FormatInt(*f.Size, 10) + "\x00" + strings.ToLower(f.SHA256)))
	return hex.EncodeToString(sum[:])
}
func key(f File) (string, error) {
	if !validID(f.ID) || f.Version == "" || f.Size == nil || *f.Size < 0 || f.Trashed || !f.Capabilities.CanDownload || strings.HasPrefix(f.MimeType, "application/vnd.google-apps.") {
		return "", ErrUnsupported
	}
	if _, err := strconv.ParseUint(f.Version, 10, 64); err != nil {
		return "", errors.New("invalid Drive version")
	}
	checksum := f.SHA256
	size := 32
	if checksum == "" {
		checksum = f.MD5
		size = 16
	}
	b, e := hex.DecodeString(checksum)
	if e != nil || len(b) != size {
		return "", errors.New("remote content checksum unavailable")
	}
	sum := sha256.Sum256([]byte(f.ID + "\x00" + f.Version + "\x00" + strconv.FormatInt(*f.Size, 10) + "\x00" + strings.ToLower(checksum)))
	return hex.EncodeToString(sum[:]), nil
}
func (c *Cache) lock(ctx context.Context, k string) (func(), error) {
	c.mu.Lock()
	l := c.locks[k]
	if l == nil {
		l = &cacheLock{slot: make(chan struct{}, 1)}
		c.locks[k] = l
	}
	l.refs++
	c.mu.Unlock()
	drop := func() {
		c.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(c.locks, k)
		}
		c.mu.Unlock()
	}
	select {
	case l.slot <- struct{}{}:
		return func() { <-l.slot; drop() }, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}
func (c *Cache) Open(ctx context.Context, f File, src Source) (*os.File, error) {
	k, e := key(f)
	if e != nil {
		return nil, e
	}
	content := c.contentKey(f, k)
	unlock, e := c.lock(ctx, content)
	if e != nil {
		return nil, e
	}
	defer unlock()
	target := filepath.Join(c.dir, content+".blob")
	candidates := []string{target}
	if content != k {
		candidates = append(candidates, filepath.Join(c.dir, k+".blob"))
	}
	for _, candidate := range candidates {
		if cached, e := os.Open(candidate); e == nil {
			st, err := cached.Stat()
			if err == nil && st.Mode().IsRegular() && st.Size() == *f.Size {
				{
					// Both legacy and managed snapshots can suffer same-size damage.
					h := sha256.New()
					md := md5.New()
					n, err := io.Copy(io.MultiWriter(h, md), cached)
					if err != nil || n != *f.Size || (f.SHA256 != "" && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), f.SHA256)) || (f.MD5 != "" && !strings.EqualFold(hex.EncodeToString(md.Sum(nil)), f.MD5)) {
						cached.Close()
						return nil, ErrRemoteChanged
					}
					if _, err = cached.Seek(0, io.SeekStart); err != nil {
						cached.Close()
						return nil, err
					}
				}
				if err := c.remember(f, k); err != nil {
					cached.Close()
					return nil, err
				}
				c.mu.Lock()
				c.reuses++
				c.mu.Unlock()
				return cached, nil
			}
			cached.Close()
			// Never silently overwrite invalid cached data.
			return nil, errors.New("invalid cached file size")
		} else if !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
	}
	if src == nil {
		return nil, errors.New("file not available offline")
	}
	finish, e := c.admit(ctx, *f.Size)
	if e != nil {
		return nil, e
	}
	keep := false
	defer func() { finish(keep) }()
	body, e := src.Download(ctx, f)
	if e != nil {
		return nil, e
	}
	defer body.Close()
	tmp, e := os.CreateTemp(c.dir, ".download-")
	if e != nil {
		return nil, e
	}
	defer func() {
		tmp.Close()
		if err := os.Remove(tmp.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
			keep = true
		}
	}()
	sha := sha256.New()
	md := md5.New() // Drive compatibility checksum, not used for authentication.
	n, e := io.CopyN(io.MultiWriter(tmp, sha, md), body, *f.Size)
	if e != nil || n != *f.Size {
		return nil, errors.New("incomplete Drive download")
	}
	var extra [1]byte
	if n, e := io.ReadFull(body, extra[:]); n != 0 || !errors.Is(e, io.EOF) {
		return nil, ErrRemoteChanged
	}
	if f.SHA256 != "" && !strings.EqualFold(f.SHA256, hex.EncodeToString(sha.Sum(nil))) {
		return nil, ErrRemoteChanged
	}
	if f.MD5 != "" && !strings.EqualFold(f.MD5, hex.EncodeToString(md.Sum(nil))) {
		return nil, ErrRemoteChanged
	}
	if e = tmp.Sync(); e != nil {
		return nil, e
	}
	if e = tmp.Close(); e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	if e = os.Rename(tmp.Name(), target); e != nil {
		return nil, e
	}
	keep = true // published payload counts even if catalog persistence fails
	if e = c.remember(f, k); e != nil {
		return nil, e
	}
	return os.Open(target)
}
