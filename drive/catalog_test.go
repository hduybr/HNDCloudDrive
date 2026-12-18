package drive

import (
	"context"
	"io"
	"testing"
)

func TestOfflineCatalogSurvivesRestartAndSelectsNewest(t *testing.T) {
	dir := t.TempDir()
	c, e := OpenCache(dir)
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []string{"10", "2"} {
		check(t, c, fixture(v, v), &fixtureSource{body: v}, v)
	}
	reopened, e := OpenCache(dir)
	if e != nil {
		t.Fatal(e)
	}
	r, f, e := reopened.OpenCached(context.Background(), "file_A")
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	b, e := io.ReadAll(r)
	if e != nil || string(b) != "10" || f.Version != "10" {
		t.Fatal("wrong offline snapshot")
	}
}
func TestOfflineCatalogSeparatesAccounts(t *testing.T) {
	a, e := OpenCache(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	b, e := OpenCache(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	check(t, a, fixture("private", "1"), &fixtureSource{body: "private"}, "private")
	if r, _, e := b.OpenCached(context.Background(), "file_A"); e == nil || r != nil {
		t.Fatal("cache leaked between accounts")
	}
}
