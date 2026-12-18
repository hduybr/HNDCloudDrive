//go:build windows && amd64

package wincloud

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"unsafe"
)

func TestBoundGoogleRootAllowsExplorerRenameButStillDeniesUnjournaledDelete(t *testing.T) {
	if unsafe.Sizeof(renameCallbackParameters{}) != 24 {
		t.Fatal("x64 CFAPI Rename union layout mismatch")
	}
	p, old := isolatedCFAPIMutationDocument(t, "My Drive (Read Only)")
	defer p.fs.Close()
	if e := AllowLocalRenameOnBoundRoot(p); e != nil {
		t.Fatal(e)
	}
	accepted, e := runExternalRenameDelete(t, old, "rename")
	if e != nil || !accepted {
		t.Fatalf("Explorer rename was unexpectedly blocked: %v accepted=%t", e, accepted)
	}
	changed := filepath.Join(p.fs.path, "changed.txt")
	if _, e = os.Lstat(changed); e != nil {
		t.Fatalf("locally renamed placeholder lost: %v", e)
	}
	if _, e = os.Lstat(old); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("stale original path remains")
	}
	_, e = runObservedGuardedMutation(t, p, changed, "delete")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = os.Lstat(changed); e != nil {
		t.Fatal("Delete bypassed Cloud Files recovery guard")
	}
}
func TestBoundGoogleRootRenameRefusesWrongScopes(t *testing.T) {
	if e := AllowLocalRenameOnBoundRoot(&dynamicProjection{}); e == nil {
		t.Fatal("unbound root accepted")
	}
	p, full := isolatedCFAPIMutationDocument(t, "Dynamic Preview")
	defer p.fs.Close()
	if e := AllowLocalRenameOnBoundRoot(p); e == nil {
		t.Fatal("writable synthetic fixture accepted as a bound personal view")
	}
	if _, e := os.Lstat(full); e != nil {
		t.Fatal("rejected test damaged fixture")
	}
}
