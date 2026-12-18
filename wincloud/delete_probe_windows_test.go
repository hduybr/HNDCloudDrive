//go:build windows && amd64

package wincloud

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestGuardRequiredEvenOnRecentBuild(t *testing.T) {
	calls := 0
	failed := func() error { calls++; return errDeleteIgnored }
	if platformPermission(Platform{Build: 19041}, failed) == nil || calls != 0 {
		t.Fatal("legacy platform admitted or probed")
	}
	if !errors.Is(platformPermission(Platform{Build: 26100}, failed), errDeleteIgnored) || calls != 1 {
		t.Fatal("ignored failed probe")
	}
	if platformPermission(Platform{Build: 26100}, func() error { return nil }) != nil {
		t.Fatal("healthy platform blocked")
	}
}
func TestRefusalNeedsCallbackIdentityAndBytes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sample")
	want := []byte("one")
	if e := os.WriteFile(file, want, 0600); e != nil {
		t.Fatal(e)
	}
	old, e := snapshotFileInfo(file)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.Rename(file, file+".old"); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(file, want, 0600); e != nil {
		t.Fatal(e)
	}
	other, e := snapshotFileInfo(file)
	if e != nil {
		t.Fatal(e)
	}
	if verifyRefusal(old, old, 1, want, want) != nil {
		t.Fatal("unchanged file rejected")
	}
	for _, e := range []error{
		verifyRefusal(old, nil, 1, want, want),
		verifyRefusal(old, other, 1, want, want),
		verifyRefusal(old, old, 0, want, want),
		verifyRefusal(old, old, 1, want, []byte("two")),
	} {
		if e == nil {
			t.Fatal("invalid refusal accepted")
		}
	}
}
