//go:build windows

package workspaceproduct

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"hnd/clouddrive/workspace"
)

func freshLease(t *testing.T) NTFSLease {
	t.Helper()
	d := t.TempDir()
	_, k, c, e := workspace.LockGuardedNTFSDirectory(d)
	if e != nil {
		t.Fatal(e)
	}
	c()
	return NTFSLease{Dir: d, RootKey: k}
}

func TestNativeNTFSLeaseRejectsSecondProcessAndCrashReleases(t *testing.T) {
	ctx := context.Background()
	l := freshLease(t)
	run := func(mode string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestOwnerProcessProbe$")
		cmd.Env = append(os.Environ(), "HND_OWNER_TEST_MODE="+mode, "HND_OWNER_TEST_DIR="+l.Dir, "HND_OWNER_TEST_KEY="+l.RootKey)
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("child ownership probe %s: %s %v", mode, out, e)
		}
	}
	release, e := l.Acquire(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	run("busy")
	release()
	run("exit-with-held-handle")
	next, e := l.Acquire(ctx)
	if e != nil {
		t.Fatal("stale owner after process exit", e)
	}
	next()
}

func TestOwnerProcessProbe(t *testing.T) {
	mode := os.Getenv("HND_OWNER_TEST_MODE")
	if mode == "" {
		t.Skip("only invoked as an isolated child")
	}
	l := NTFSLease{os.Getenv("HND_OWNER_TEST_DIR"), os.Getenv("HND_OWNER_TEST_KEY")}
	closeLease, e := l.Acquire(context.Background())
	switch mode {
	case "busy":
		if !errors.Is(e, ErrBusy) || closeLease != nil {
			t.Fatal("another process obtained a lease")
		}
	case "exit-with-held-handle":
		if e != nil || closeLease == nil {
			t.Fatal("child failed to acquire", e)
		}
		os.Exit(0)
	default:
		t.Fatal("unexpected probe")
	}
}

func TestNativeNTFSLeaseRefusesWrongIdentityAndHardlink(t *testing.T) {
	ctx := context.Background()
	l := freshLease(t)
	bad := l
	bad.RootKey = "bad"
	if _, e := bad.Acquire(ctx); !errors.Is(e, ErrScope) {
		t.Fatal("unbound state acquired", e)
	}
	path := filepath.Join(l.Dir, "generated-empty.txt")
	if e := os.WriteFile(path, nil, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Link(path, filepath.Join(l.Dir, ownerFilename)); e != nil {
		t.Fatal(e)
	}
	if _, e := l.Acquire(ctx); !errors.Is(e, ErrScope) {
		t.Fatal("hardlinked lock accepted", e)
	}
	if data, e := os.ReadFile(path); e != nil || len(data) != 0 {
		t.Fatal("non-lease file touched", e)
	}
}
