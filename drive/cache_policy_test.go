package drive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestManagedCacheReuseAndBudget(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	c, e := OpenManagedCache(dir, 8, 2)
	if e != nil {
		t.Fatal(e)
	}
	s := &fixtureSource{body: "abcd"}
	f := fixture(s.body, "1")
	check(t, c, f, s, s.body)
	f.Version = "2"
	check(t, c, f, s, s.body)
	if s.count.Load() != 1 || c.Stats().StoredBytes != 4 {
		t.Fatal("metadata version duplicated payload")
	}
	g := fixture("efgh", "1")
	g.ID = "B"
	check(t, c, g, &fixtureSource{body: "efgh"}, "efgh")
	h := fixture("x", "1")
	h.ID = "C"
	miss := &fixtureSource{body: "x"}
	if _, e = c.Open(ctx, h, miss); !errors.Is(e, ErrCacheBudget) || miss.count.Load() != 0 {
		t.Fatalf("quota not enforced: %v", e)
	}
	c, e = OpenManagedCache(dir, 8, 2)
	if e != nil {
		t.Fatal(e)
	}
	check(t, c, f, nil, s.body)
	check(t, c, g, nil, "efgh")
	f.Version = "1"
	check(t, c, f, nil, s.body)
	if c.Stats().StoredBytes != 8 || c.Stats().ReservedBytes != 0 {
		t.Fatal("budget lost across reopen")
	}
}
func TestManagedCacheFailedDownloadReleasesReservation(t *testing.T) {
	c, e := OpenManagedCache(t.TempDir(), 4, 1)
	if e != nil {
		t.Fatal(e)
	}
	f := fixture("abcd", "1")
	if _, e = c.Open(context.Background(), f, &fixtureSource{body: "bad"}); e == nil {
		t.Fatal("partial accepted")
	}
	if s := c.Stats(); s.StoredBytes != 0 || s.ReservedBytes != 0 || s.Active != 0 {
		t.Fatalf("reservation leaked: %+v", s)
	}
	check(t, c, f, &fixtureSource{body: "abcd"}, "abcd")
}

type boundedSource struct {
	active, peak atomic.Int32
	entered      chan struct{}
	release      chan struct{}
}

func (s *boundedSource) Download(ctx context.Context, f File) (io.ReadCloser, error) {
	n := s.active.Add(1)
	defer s.active.Add(-1)
	for {
		old := s.peak.Load()
		if n <= old || s.peak.CompareAndSwap(old, n) {
			break
		}
	}
	select {
	case s.entered <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case <-s.release:
		return io.NopCloser(strings.NewReader("abc")), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func TestManagedCacheParallelLimit(t *testing.T) {
	c, e := OpenManagedCache(t.TempDir(), 64, 2)
	if e != nil {
		t.Fatal(e)
	}
	src := &boundedSource{entered: make(chan struct{}, 8), release: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			f := fixture("abc", "1")
			f.ID = fmt.Sprintf("id%d", i)
			h, e := c.Open(ctx, f, src)
			if e == nil {
				h.Close()
			}
			errs <- e
		}(i)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-src.entered:
		case <-ctx.Done():
			t.Fatal("parallel workers did not enter")
		}
	}
	select {
	case <-src.entered:
		t.Error("too many concurrent downloads")
	case <-time.After(100 * time.Millisecond):
	}
	close(src.release)
	wg.Wait()
	for i := 0; i < 6; i++ {
		if e := <-errs; e != nil {
			t.Fatal(e)
		}
	}
	if c.Stats().Peak != 2 || src.peak.Load() != 2 || c.Stats().StoredBytes != 18 {
		t.Fatal("unexpected concurrency accounting")
	}
}
