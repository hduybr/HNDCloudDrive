//go:build windows

package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGuardedLocalProcessExitRecovery(t *testing.T) {
	const mode = "HND_QA_TEST_APPLY_EXIT"
	if point := os.Getenv(mode); point != "" {
		work, recovery, receipts := os.Getenv("HND_QA_TEST_WORK"), os.Getenv("HND_QA_TEST_RECOVERY"), os.Getenv("HND_QA_TEST_RECEIPTS")
		rootKey, e := GuardedLocalRootKey(work)
		if e != nil {
			t.Fatal(e)
		}
		ledger, e := OpenReceiptLedger(receipts, LedgerBinding{Scope: Scope{"trial", "note"}, AccountKey: strings.Repeat("a", 64), FolderID: "folder", LocalRootKey: rootKey}, false)
		if e != nil {
			t.Fatal(e)
		}
		a, e := OpenGuardedLocal(work, recovery, ledger, false)
		if e != nil {
			t.Fatal(e)
		}
		a.stopAfter = func(p string) error {
			if p == point {
				os.Exit(86) // deliberately bypass every deferred Close
			}
			return nil
		}
		g := guardedFixture{work, recovery, ledger, a}
		g.apply(t, "b", "a", "base", "next")
		t.Fatal("exit point not reached")
	}
	for _, point := range []string{"displaced", "promoted", "receipt"} {
		t.Run(point, func(t *testing.T) {
			g := newGuardedFixture(t)
			g.apply(t, "a", "", "", "base")
			cmd := exec.Command(os.Args[0], "-test.run=^TestGuardedLocalProcessExitRecovery$")
			cmd.Env = append(os.Environ(), mode+"="+point, "HND_QA_TEST_WORK="+g.work, "HND_QA_TEST_RECOVERY="+g.recovery, "HND_QA_TEST_RECEIPTS="+g.ledger.dir)
			out, e := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(e, &exit) || exit.ExitCode() != 86 {
				t.Fatalf("unexpected child exit: %s %v", out, e)
			}
			a := g.restart(t)
			if e = a.Resume(context.Background()); e != nil {
				t.Fatal(e)
			}
			guardedVerify(t, a, "b", "next")
			guardedBytes(t, filepath.Join(g.recovery, "previous-b.bak"), "base")
		})
	}
}

func TestGuardedLocalRejectsJunctionRoot(t *testing.T) {
	dir := t.TempDir()
	origin := filepath.Join(dir, "origin")
	alias := filepath.Join(dir, "junction")
	if e := os.Mkdir(origin, 0700); e != nil {
		t.Fatal(e)
	}
	body := filepath.Join(origin, "unchanged.txt")
	if e := os.WriteFile(body, []byte("outside"), 0600); e != nil {
		t.Fatal(e)
	}
	out, e := exec.Command("cmd.exe", "/D", "/C", "mklink", "/J", alias, origin).CombinedOutput()
	if e != nil {
		t.Fatalf("could not create generated NTFS junction: %s %v", out, e)
	}
	if _, e = GuardedLocalRootKey(alias); e == nil {
		t.Fatal("accepted a junction as a working directory")
	}
	guardedBytes(t, body, "outside")
}
