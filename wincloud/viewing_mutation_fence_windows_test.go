//go:build windows && amd64

package wincloud

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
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
	// Only fixed, generated names; keep TempDir's path out of CMD grammar.
	name := filepath.Base(path)
	if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 ||
		(name != "original.txt" && name != "changed.txt") {
		return false, errors.New("unsupported isolated fixture path")
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return false, fmt.Errorf("find system command: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
	defer cancel()
	exe := filepath.Join(system, "cmd.exe")
	var cmd *exec.Cmd
	switch action {
	case "rename":
		cmd = exec.CommandContext(ctx, exe, "/d", "/c", "ren", name, "changed.txt")
	case "delete":
		cmd = exec.CommandContext(ctx, exe, "/d", "/c", "del", "/f", "/q", name)
	default:
		return false, fmt.Errorf("unsupported isolated shell action: %q", action)
	}
	cmd.Dir = filepath.Dir(path)
	_, err = cmd.CombinedOutput()
	return classifyExternalMutation(ctx.Err(), err)
}

func classifyExternalMutation(contextErr, runErr error) (bool, error) {
	if contextErr != nil {
		return false, fmt.Errorf("Windows shell operation did not complete: %w", contextErr)
	}
	if runErr == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		// A completed rejection is an observation, not proof of a refusal.
		return false, nil
	}
	return false, fmt.Errorf("Windows shell operation could not run: %w", runErr)
}

// Operations run serially in an isolated test root. A callback from a
// previous attempt is not sufficient evidence for the current attempt.
func runObservedGuardedMutation(t *testing.T, p *dynamicProjection, path, action string) (bool, error) {
	t.Helper()
	before := p.fs.provider.deniedChanges.Load()
	accepted, err := runExternalRenameDelete(t, path, action)
	if err != nil {
		return false, err
	}
	if err := p.fs.FetchError(); err != nil {
		return accepted, fmt.Errorf("%s acknowledgement failed: %w", action, err)
	}
	if p.fs.provider.deniedChanges.Load() <= before {
		return accepted, fmt.Errorf("%s did not reach the fixture guard callback", action)
	}
	return accepted, nil
}

func TestExternalMutationProcessClassification(t *testing.T) {
	launch := &os.PathError{Op: "fork/exec", Path: "fixture-cmd.exe", Err: os.ErrNotExist}
	if ran, err := classifyExternalMutation(nil, launch); ran || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("launch failure lost: ran=%t err=%v", ran, err)
	}
	if ran, err := classifyExternalMutation(context.DeadlineExceeded, &exec.ExitError{}); ran || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout mistaken for a refusal: ran=%t err=%v", ran, err)
	}
	if ran, err := classifyExternalMutation(nil, &exec.ExitError{}); ran || err != nil {
		t.Fatalf("completed nonzero exit misclassified: ran=%t err=%v", ran, err)
	}
	if ran, err := classifyExternalMutation(nil, nil); !ran || err != nil {
		t.Fatalf("ordinary success misclassified: ran=%t err=%v", ran, err)
	}
}

func TestExternalMutationHarnessUsesGeneratedWritableControl(t *testing.T) {
	root := filepath.Join(t.TempDir(), "fixture root with spaces")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "original.txt")
	if err := os.WriteFile(path, []byte("generated harness control"), 0600); err != nil {
		t.Fatal(err)
	}
	if ran, err := runExternalRenameDelete(t, path, "rename"); !ran || err != nil {
		t.Fatalf("control rename failed: ran=%t err=%v", ran, err)
	}
	path = filepath.Join(root, "changed.txt")
	if got, err := os.ReadFile(path); err != nil || string(got) != "generated harness control" {
		t.Fatalf("control rename changed bytes or file missing: %v", err)
	}
	if ran, err := runExternalRenameDelete(t, path, "delete"); !ran || err != nil {
		t.Fatalf("control delete failed: ran=%t err=%v", ran, err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("control not actually deleted: %v", err)
	}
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
		accepted, e := runObservedGuardedMutation(t, p, full, action)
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
