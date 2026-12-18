package drive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type fixtureSource struct {
	count atomic.Int32
	body  string
	err   error
}

func (s *fixtureSource) Download(context.Context, File) (io.ReadCloser, error) {
	s.count.Add(1)
	if s.err != nil {
		return nil, s.err
	}
	return io.NopCloser(strings.NewReader(s.body)), nil
}
func fixture(content, version string) File {
	n := int64(len(content))
	h := sha256.Sum256([]byte(content))
	f := File{ID: "file_A", Name: "document.docx", MimeType: "application/octet-stream", Version: version, Size: &n, SHA256: hex.EncodeToString(h[:])}
	f.Capabilities.CanDownload = true
	return f
}
func check(t *testing.T, c *Cache, f File, s Source, want string) {
	t.Helper()
	r, e := c.Open(context.Background(), f, s)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	b, e := io.ReadAll(r)
	if e != nil || string(b) != want {
		t.Fatal("incorrect cache content")
	}
}
func TestCacheConcurrentAndOfflineRestart(t *testing.T) {
	dir := t.TempDir()
	c, e := OpenCache(dir)
	if e != nil {
		t.Fatal(e)
	}
	s := &fixtureSource{body: "sample content"}
	f := fixture(s.body, "1")
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); check(t, c, f, s, s.body) }()
	}
	wg.Wait()
	if s.count.Load() != 1 {
		t.Fatal("redundant downloads")
	}
	reopened, e := OpenCache(dir)
	if e != nil {
		t.Fatal(e)
	}
	check(t, reopened, f, nil, s.body)
	if s.count.Load() != 1 {
		t.Fatal("offline read used network")
	}
}
func TestCacheRetainsOldVersion(t *testing.T) {
	c, e := OpenCache(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	old := fixture("old", "1")
	new := fixture("new", "2")
	check(t, c, old, &fixtureSource{body: "old"}, "old")
	check(t, c, new, &fixtureSource{body: "new"}, "new")
	check(t, c, old, nil, "old")
}
func TestCacheRejectsPartialAndChangedContent(t *testing.T) {
	dir := t.TempDir()
	c, e := OpenCache(dir)
	if e != nil {
		t.Fatal(e)
	}
	f := fixture("good", "1")
	for _, body := range []string{"goo", "evil", "good-extra"} {
		r, e := c.Open(context.Background(), f, &fixtureSource{body: body})
		if r != nil {
			r.Close()
		}
		if e == nil {
			t.Fatal("invalid content accepted")
		}
		items, e := os.ReadDir(dir)
		if e != nil || len(items) != 0 {
			t.Fatal("partial file committed")
		}
	}
	check(t, c, f, &fixtureSource{body: "good"}, "good")
}
func TestOfflineMissAndUnsupported(t *testing.T) {
	c, e := OpenCache(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	f := fixture("good", "1")
	if r, e := c.Open(context.Background(), f, nil); e == nil || r != nil {
		t.Fatal("offline cache miss accepted")
	}
	f.MimeType = "application/vnd.google-apps.document"
	s := &fixtureSource{body: "good"}
	if _, e = c.Open(context.Background(), f, s); !errors.Is(e, ErrUnsupported) {
		t.Fatal(e)
	}
	if s.count.Load() != 0 {
		t.Fatal("unsupported file downloaded")
	}
}
