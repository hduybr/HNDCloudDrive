//go:build windows && amd64

package wincloud

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

func TestTrayNativeLayout(t *testing.T) {
	if unsafe.Sizeof(trayNotify{}) != 976 || unsafe.Sizeof(trayClass{}) != 80 || unsafe.Sizeof(trayMsg{}) != 48 {
		t.Fatal("unexpected native layout")
	}
}
func TestTrayStartupOption(t *testing.T) {
	var nonce [8]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		t.Fatal(e)
	}
	p := `Software\HNDCloudDriveTrayTest-` + hex.EncodeToString(nonce[:])
	k, exists, e := registry.CreateKey(registry.CURRENT_USER, p, registry.QUERY_VALUE|registry.SET_VALUE)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		k.Close()
		if !exists {
			registry.DeleteKey(registry.CURRENT_USER, p)
		}
	}()
	if exists {
		t.Fatal("test registry key unexpectedly exists")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "HND Preview.exe")
	cfg := filepath.Join(dir, "OAuth Config.json")
	for _, v := range []string{exe, cfg} {
		if e = os.WriteFile(v, []byte("test only"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	cmd, e := startupCommand(exe, cfg)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(cmd, `" --worker-tray "`) {
		t.Fatal("paths not quoted")
	}
	if e = startupSet(k, startupValue, cmd, true); e != nil {
		t.Fatal(e)
	}
	if yes, e := startupState(k, startupValue, cmd); e != nil || !yes {
		t.Fatal("startup setting not verified")
	}
	if e = startupSet(k, startupValue, cmd+" extra", false); e == nil {
		t.Fatal("unowned entry was accepted")
	}
	if e = startupSet(k, startupValue, cmd, false); e != nil {
		t.Fatal(e)
	}
	if yes, e := startupState(k, startupValue, cmd); e != nil || yes {
		t.Fatal("startup setting not cleared")
	}
}
func TestTrayStatusReflectsConflicts(t *testing.T) {
	if !strings.Contains(statusText(WorkerReport{Conflicts: 2, Pending: 1}, "idle"), "2 xung đột") {
		t.Fatal("conflict hidden")
	}
	if !strings.Contains(statusText(WorkerReport{Pending: 3}, "deferred"), "3 chờ") {
		t.Fatal("pending hidden")
	}
}
