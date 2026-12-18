//go:build windows && amd64

package wincloud

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMyDriveReopensMissingFileOnlyWhenExactCRecoveryIntentExists(t *testing.T) {
	p, full := isolatedCFAPIMutationDocument(t, "My Drive (Read Only)")
	n := p.state.Applied.Nodes["safe-isolated-file"]
	rootDir := filepath.Dir(p.file)
	q, e := OpenVaultQueue(filepath.Join(rootDir, "recovery-journal"),
		p.state.Account, p.state.Applied.RootID, "isolated-vault-id")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = q.Stage(n); e != nil {
		t.Fatal(e)
	}
	// The isolated test simulates Explorer's callback after Stage: the
	// fsynced receipt already exists when the Windows Delete is approved.
	p.fs.provider.mu.Lock()
	p.fs.provider.stageScopedDelete = func(*callbackInfo) error { return nil }
	p.fs.provider.mu.Unlock()
	accepted, e := runExternalRenameDelete(t, full, "delete")
	if e != nil || !accepted {
		t.Fatalf("generated Windows Delete failed: %v", e)
	}
	if _, e = os.Lstat(full); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("deleted test placeholder unexpectedly present")
	}
	if e = p.fs.Disconnect(); e != nil {
		t.Fatal(e)
	}
	reopened, e := openProjectionNamed(rootDir, p.state.Account, p.state.Applied, nil, false, "My Drive (Read Only)")
	if e != nil {
		t.Fatalf("C: recovery journal was ignored during My Drive reconnect: %v", e)
	}
	defer reopened.fs.Close()
	if _, e = os.Lstat(full); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("reconnect resurrected the locally deleted file")
	}
	records, e := q.Pending()
	if e != nil || len(records) != 1 || records[0].State != "pending" {
		t.Fatal("reconnect consumed or corrupted the pending C: recovery receipt")
	}
}
func TestMyDriveRefusesMissingPlaceholderWithoutCRecoveryIntent(t *testing.T) {
	p, full := isolatedCFAPIMutationDocument(t, "My Drive (Read Only)")
	p.fs.provider.mu.Lock()
	p.fs.provider.stageScopedDelete = func(*callbackInfo) error { return nil }
	p.fs.provider.mu.Unlock()
	accepted, e := runExternalRenameDelete(t, full, "delete")
	if e != nil || !accepted {
		t.Fatalf("generated Windows Delete failed: %v", e)
	}
	if e = p.fs.Disconnect(); e != nil {
		t.Fatal(e)
	}
	if _, e = openProjectionNamed(filepath.Dir(p.file), p.state.Account, p.state.Applied, nil, false,
		"My Drive (Read Only)"); e == nil {
		t.Fatal("My Drive accepted a missing file without a durable exact C: Delete receipt")
	}
	if e = p.fs.Close(); e != nil {
		t.Logf("cleanup disconnected isolated fixture: %v", e)
	}
}
