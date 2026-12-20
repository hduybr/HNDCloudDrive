//go:build windows

package workspaceproduct

import (
	"context"
	"hnd/clouddrive/workspace"
	"os"
	"path/filepath"
	"testing"
)

func TestProductRegistryNativePersistenceAndFailClosed(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "registry")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	key, err := workspace.GuardedLocalRootKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	reg := NTFSRegistry{Dir: dir, Key: key}
	a, err := DocumentForName("Sample.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	if err = reg.Bind(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err = reg.Bind(ctx, a); err != nil {
		t.Fatal(err)
	}
	b, err := DocumentForName("sample.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	if err = reg.Bind(ctx, b); err == nil {
		t.Fatal("case alias accepted")
	}
	reopened := NTFSRegistry{Dir: dir, Key: key}
	rows, err := reopened.List(ctx)
	if err != nil || len(rows) != 1 || rows[0] != a {
		t.Fatal("bound name lost", err)
	}
	if err = os.WriteFile(filepath.Join(dir, "unexpected.txt"), []byte("do not touch"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = reopened.List(ctx); err == nil {
		t.Fatal("malformed inventory accepted")
	}
	if err = os.Remove(filepath.Join(dir, "unexpected.txt")); err != nil {
		t.Fatal(err)
	}
	if _, err = (NTFSRegistry{Dir: dir, Key: key + "bad"}).List(ctx); err == nil {
		t.Fatal("wrong root accepted")
	}
}
