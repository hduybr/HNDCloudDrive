//go:build windows && amd64

package wincloud

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"hnd/clouddrive/drive"
)

// A local edit after the Delete allowlist was built must not disappear
// without an immutable local upload snapshot. This is an isolated Windows
// CFAPI test, never a real Google user file.
func TestPersonalDeleteAfterSameSizeLocalEditPreservesUserData(t *testing.T) {
	p, full := isolatedCFAPIMutationDocument(t, "My Drive (Read Only)")
	defer p.fs.Close()
	original := p.state.Applied.Nodes["safe-isolated-file"]
	// Make the generated baseline downloadable so a real same-size write can
	// hydrate and then change the Windows CFAPI dirty state.
	p.source.mu.Lock()
	p.source.source = verifiedBytes{meta: original.File, data: []byte("generated isolated Cloud Files fixture")}
	p.source.mu.Unlock()
	q, err := OpenVaultQueue(filepath.Join(filepath.Dir(p.file), "recovery-journal"),
		p.state.Account, p.state.Applied.RootID, "isolated-recovery-vault")
	if err != nil {
		t.Fatal(err)
	}
	w := &personalWriter{p: p, scope: &drive.MutationScope{Root: drive.File{ID: p.state.Applied.RootID}}, vault: q, vaultID: "isolated-recovery-vault", account: p.state.Account}
	if err = ConfigurePersonalVaultDelete(w); err != nil {
		t.Fatal(err)
	}
	data := bytes.Repeat([]byte("Q"), int(*original.File.Size))
	if err = os.WriteFile(full, data, 0600); err != nil {
		t.Fatalf("could not make local modified CFAPI placeholder: %v", err)
	}
	if info, err := p.inspect(full, original, false); err != nil || !info.dirty {
		t.Fatalf("local edit was not verified dirty: %+v err=%v", info, err)
	}
	accepted, err := runObservedGuardedMutation(t, p, full, "delete")
	if err != nil {
		t.Fatal(err)
	}
	exists, err := pathExists(full)
	if err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatalf("dirty user data disappeared after Delete from stale clean allowlist: pathPresent=%t, commandSucceeded=%t", exists, accepted)
	}
	recs, err := q.Pending()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.State == "moved" || r.State == "pending" {
			t.Fatalf("edited user file was authorized for cloud Recovery without local dirty snapshot: %+v", r)
		}
	}
	got, err := os.ReadFile(full)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(data) {
		t.Fatalf("edited local user bytes changed or lost: got %d bytes", len(got))
	}
}

func TestPersonalCleanBinaryDeleteFailsClosedUntilDurableSnapshotSafe(t *testing.T) {
	p, full := isolatedCFAPIMutationDocument(t, "My Drive (Read Only)")
	defer p.fs.Close()
	q, err := OpenVaultQueue(filepath.Join(filepath.Dir(p.file), "recovery-journal"), p.state.Account, p.state.Applied.RootID, "isolated-recovery-vault")
	if err != nil {
		t.Fatal(err)
	}
	w := &personalWriter{p: p, scope: &drive.MutationScope{Root: drive.File{ID: p.state.Applied.RootID}}, vault: q, vaultID: "isolated-recovery-vault", account: p.state.Account}
	if err = ConfigurePersonalVaultDelete(w); err != nil {
		t.Fatal(err)
	}
	accepted, err := runObservedGuardedMutation(t, p, full, "delete")
	if err != nil {
		t.Fatal(err)
	}
	present, err := pathExists(full)
	if err != nil {
		t.Fatal(err)
	}
	if !present {
		t.Fatal("binary Delete removed a Google file without a durable editable-content snapshot")
	}
	receipts, err := q.Pending()
	if err != nil || len(receipts) != 0 {
		t.Fatalf("binary Delete staged unsafe recovery: %+v %v", receipts, err)
	}
	_ = accepted // cmd.exe can return success despite Cloud Files access denial
}
