//go:build windows && amd64

package wincloud

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"hnd/clouddrive/journal"
)

func TestCloudABI(t *testing.T) {
	for _, v := range []struct {
		name      string
		got, want uintptr
	}{
		{"registration", unsafe.Sizeof(syncRegistration{}), 72}, {"policies", unsafe.Sizeof(syncPolicies{}), 24},
		{"callback registration", unsafe.Sizeof(callbackRegistration{}), 16},
		{"placeholder metadata", unsafe.Sizeof(fsMetadata{}), 48},
		{"placeholder creation", unsafe.Sizeof(placeholderCreateInfo{}), 88},
		{"callback info", unsafe.Sizeof(callbackInfo{}), 152},
		{"transfer params", unsafe.Sizeof(transferParams{}), 40},
		{"operation info", unsafe.Sizeof(operationInfo{}), 48},
	} {
		if v.got != v.want {
			t.Errorf("%s ABI size %d want %d", v.name, v.got, v.want)
		}
	}
}

func TestNativePlaceholderOfflineEdit(t *testing.T) {
	p, e := PlatformInfo()
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("CFAPI platform: %+v", p)
	dir := t.TempDir()
	content := bytes.Repeat([]byte("HND fixture data\r\n"), 512)
	f, e := RegisterFixture(dir, content)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := f.Close(); e != nil {
			t.Error(e)
		}
	})
	before, e := os.Stat(f.File())
	if e != nil || before.Size() != int64(len(content)) {
		t.Fatal("incorrect placeholder metadata", e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// Use a separate process, as ordinary editors and Explorer will do.
	cmd := exec.CommandContext(ctx, "cmd.exe", "/d", "/c", "type", f.File())
	b, e := cmd.Output()
	if e != nil {
		t.Fatalf("external hydration failed: %v, callback: %v", e, f.FetchError())
	}
	if !bytes.Equal(b, content) {
		t.Fatalf("hydrated content mismatch: got %d want %d", len(b), len(content))
	}
	if f.Fetches() < 1 || f.FetchError() != nil {
		t.Fatalf("native hydration not proven: count %d err %v", f.Fetches(), f.FetchError())
	}
	t.Logf("native hydration callback count: %d", f.Fetches())
	if e = f.Disconnect(); e != nil {
		t.Fatal(e)
	}
	b, e = os.ReadFile(f.File())
	if e != nil || !bytes.Equal(b, content) {
		t.Fatal("offline read failed", e)
	}
	edited := []byte("Saved locally while sync provider disconnected\r\n")
	if e = os.WriteFile(f.File(), edited, 0600); e != nil {
		t.Fatal("offline write failed", e)
	}
	b, e = os.ReadFile(f.File())
	if e != nil || !bytes.Equal(b, edited) {
		t.Fatal("offline save mismatch", e)
	}
	queueDir := filepath.Join(t.TempDir(), "journal")
	q, e := journal.Open(queueDir)
	if e != nil {
		t.Fatal(e)
	}
	in, e := os.Open(f.File())
	if e != nil {
		t.Fatal(e)
	}
	j, e := q.Stage("HND-test.txt", "1", in)
	in.Close()
	if e != nil {
		t.Fatal(e)
	}
	reopened, e := journal.Open(queueDir)
	if e != nil {
		t.Fatal(e)
	}
	pending, e := reopened.Pending()
	if e != nil || len(pending) != 1 || pending[0] != j {
		t.Fatal("saved snapshot not durable", e)
	}
	sum := sha256.Sum256(edited)
	if j.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatal("saved snapshot integrity mismatch")
	}
	if e = f.Close(); e != nil {
		t.Fatal(e)
	}
	in, e = os.Open(f.File())
	if e != nil {
		t.Fatal("unregister lost local edit", e)
	}
	defer in.Close()
	final, e := io.ReadAll(in)
	if e != nil || !bytes.Equal(final, edited) {
		t.Fatal("local edit lost after unregister", e)
	}
}

func TestRefuseExistingDirectory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "existing.txt")
	if e := os.WriteFile(path, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	if f, e := RegisterFixture(dir, []byte("test")); e == nil || f != nil {
		t.Fatal("nonempty root accepted")
	}
	b, e := os.ReadFile(path)
	if e != nil || string(b) != "keep" {
		t.Fatal("existing file changed")
	}
}
