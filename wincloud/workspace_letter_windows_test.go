//go:build windows && amd64

package wincloud

import (
	"context"
	"testing"
)

func TestWorkspaceLetterRejectsWrongIdentityAndClosedOwner(t *testing.T) {
	var l WorkspaceLetter
	dir := t.TempDir()
	if l.Attach(context.Background(), dir, "wrong") {
		t.Fatal("alias for the wrong identity")
	}
	count := 0
	l.unmap = func() { count++ }
	l.Close()
	l.Close()
	if count != 1 || l.Attach(context.Background(), dir, "wrong") {
		t.Fatal("alias cleanup must be idempotent")
	}
}
