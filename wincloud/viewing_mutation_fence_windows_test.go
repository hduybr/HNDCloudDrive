//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"hnd/clouddrive/drive"
)

func isolatedCFAPIMutationDocument(t *testing.T, name string) (*dynamicProjection, string) {
	t.Helper()
	data := []byte("generated isolated Cloud Files fixture")
	h := sha256.Sum256(data)
	size := int64(len(data))
	f := drive.File{ID: "safe-isolated-file", Name: "original.txt", MimeType: "text/plain", Version: "1", Size: &size, SHA256: hex.EncodeToString(h[:])}
	f.Capabilities.CanDownload = true
	desired := drive.NamespaceIndex{
		RootID: "hnd-isolated-only-root", Cursor: "test",
		Nodes: map[string]drive.NamespaceNode{"safe-isolated-file": {
			File:   f,
			Parent: "hnd-isolated-only-root", LocalName: "original.txt",
		}}, Departed: map[string]drive.NamespaceNode{},
	}
	p, e := openProjectionNamed(t.TempDir(), "hnd-isolated-only-account", desired, nil, true, name)
	if e != nil {
		t.Fatal(e)
	}
	report, e := p.reconcile(desired, false)
	if e != nil || report.Created != 1 {
		t.Fatalf("isolated placeholder creation failed: %+v %v", report, e)
	}
	full, e := projectionPath(p.fs.path, p.state.Applied, "safe-isolated-file")
	if e != nil {
		t.Fatal(e)
	}
	return p, full
}

func runExternalRenameDelete(t *testing.T, path, action string) (bool, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch action {
	case "rename":
		cmd = exec.CommandContext(ctx, "cmd.exe", "/d", "/c", "ren", path, "changed.txt")
	case "delete":
		cmd = exec.CommandContext(ctx, "cmd.exe", "/d", "/c", "del", "/f", "/q", path)
	default:
		t.Fatalf("unsupported isolated shell action: %q", action)
	}
	_, e := cmd.CombinedOutput()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return false, errors.New("Windows Shell operation hung waiting for Cloud Files callback")
	}
	return e == nil, nil
}

func TestCloudFilesGuardDeniesExternalDeleteAndRenameWithoutExplorerHang(t *testing.T) {
	if int(unsafe.Sizeof(mutationAck{})) != 16 {
		t.Fatal("Cloud Files union parameter acknowledgement must be x64 aligned")
	}
	p, full := isolatedCFAPIMutationDocument(t, "My Drive (Read Only)")
	defer func() {
		if e := p.fs.Close(); e != nil {
			t.Errorf("isolated personal root unregister failed: %v", e)
		}
	}()
	if !p.fs.provider.denyChanges.Load() {
		t.Fatal("personal root mutation guard not installed")
	}
	for _, action := range []string{"rename", "delete"} {
		accepted, e := runExternalRenameDelete(t, full, action)
		if e != nil {
			t.Fatal(e)
		}
		if accepted && action == "rename" {
			t.Fatalf("Cloud Files guard permitted external rename")
		}
		if _, e = os.Lstat(full); e != nil {
			// cmd.exe DEL may return exit 0 after printing access denied.

			t.Fatalf("personal file missing after refusing %s: %v", action, e)
		}
	}
	if got := p.fs.provider.deniedChanges.Load(); got < 2 {
		t.Fatalf("Windows did not reach both guard callbacks: %d", got)
	}
	if e := p.fs.FetchError(); e != nil {
		t.Fatalf("CfExecute acknowledgement failed: %v", e)
	}
}

// Cloud metadata relocations performed by our own verified sync provider
// must remain possible, while external Explorer operations are denied.
func TestGuardedViewerStillAppliesVerifiedGoogleRename(t *testing.T) {
	p, old := isolatedCFAPIMutationDocument(t, "My Drive (Read Only)")
	defer func() {
		if e := p.fs.Close(); e != nil {
			t.Errorf("close isolated guarded viewer: %v", e)
		}
	}()
	next := copyProjection(p.state.Applied)
	node := next.Nodes["safe-isolated-file"]
	node.File.Name = "remote-renamed.txt"
	node.LocalName = "remote-renamed.txt"
	node.File.Version = "2"
	next.Nodes[node.File.ID] = node
	checked, checkErr := p.inspect(old, p.state.Applied.Nodes[node.File.ID], true)
	t.Logf("pre-rename clean check err=%v info=%+v", checkErr, checked)
	start := time.Now()
	result, e := p.reconcile(next, false)
	if e != nil {
		_, oldState := os.Lstat(old)
		fresh := filepath.Join(p.fs.path, "remote-renamed.txt")
		_, newState := os.Lstat(fresh)
		newInfo, newInfoErr := p.inspect(fresh, node, false)
		t.Logf("post-rename info=%+v err=%v", newInfo, newInfoErr)
		t.Fatalf("verified remote rename blocked: %v old=%v new=%v callbackCount=%d providerErr=%v", e, oldState, newState, p.fs.provider.deniedChanges.Load(), p.fs.FetchError())
	}
	if result.Moved != 1 {
		t.Fatalf("remote rename not reconciled: %+v", result)
	}
	if time.Since(start) > 4*time.Second {
		t.Fatalf("provider rename took too long")
	}
	if _, e = os.Lstat(old); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("old remote path retained after verified rename")
	}
	fresh := filepath.Join(p.fs.path, "remote-renamed.txt")
	if _, e = os.Lstat(fresh); e != nil {
		t.Fatalf("verified new path missing: %v", e)
	}
}

func TestCloudFilesGuardDoesNotBlockGeneratedWritableRoot(t *testing.T) {
	p, full := isolatedCFAPIMutationDocument(t, "Dynamic Preview")
	defer func() {
		if e := p.fs.Close(); e != nil {
			t.Errorf("isolated fixture root unregister failed: %v", e)
		}
	}()
	if p.fs.provider.denyChanges.Load() {
		t.Fatal("writable fixture cannot inherit personal guard")
	}
	accepted, e := runExternalRenameDelete(t, full, "rename")
	if e != nil || !accepted {
		t.Fatalf("fixture rename must remain possible: %v", e)
	}
	renamed := filepath.Join(filepath.Dir(full), "changed.txt")
	if _, e = os.Lstat(renamed); e != nil {
		t.Fatalf("renamed fixture missing: %v", e)
	}
	accepted, e = runExternalRenameDelete(t, renamed, "delete")
	if e != nil || !accepted {
		t.Fatalf("fixture delete must remain possible: %v", e)
	}
	if p.fs.provider.deniedChanges.Load() != 0 {
		t.Fatal("writable fixture invoked deny callback")
	}
}
