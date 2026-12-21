//go:build windows && amd64

package wincloud

import (
	"strings"
	"testing"
)

func TestFullExplorerFilter(t *testing.T) {
	done := make(chan struct{})
	drives := []FullDrive{{Letter: "C", Ready: true, Mounted: true}, {Letter: "Z", Ready: true, Mounted: true, Email: "qa@example.org", MountDone: done}, {Letter: "Y", Mounted: true}, {Letter: "X", Ready: true, Mounted: true, Shared: true, MountDone: done}}
	root, files := explorerFilters(drives)
	if strings.ContainsAny(strings.ReplaceAll(root, "System.ItemPathDisplay", ""), "CY") || !strings.Contains(root, "X:") || strings.Contains(files, "X:") || !strings.Contains(files, "Z:") {
		t.Fatal(root, files)
	}
	f := fullWindow{view: FullView{Drives: drives}}
	if f.explorerAction('Z', 0) != ExplorerAccount(drives[1].Email) || f.explorerAction('X', 0) != 0 || f.explorerAction('D', 0) != 0 {
		t.Fatal("account mismatch")
	}
	drives[1].QuickKey = ExplorerAccount("provider-id")
	if f.explorerAction('Z', 2) != 0 {
		t.Fatal("busy")
	}
	drives[1].Idle = true
	if f.explorerAction('Z', 2) != drives[1].QuickKey || f.explorerAction('X', 2) != 0 {
		t.Fatal("key")
	}
	drives[1].Local = true
	_, files = explorerFilters(drives)
	if f.explorerAction('Z', 2) != 0 || f.explorerAction('Z', 0) != 0 || strings.Contains(files, "Z:") {
		t.Fatal("local view treated as cloud")
	}
	drives[1].Local = false
	close(done)
	if f.explorerAction('Z', 2) != 0 {
		t.Fatal("stale local command")
	}
	if f.explorerAction('Z', 0) != 0 {
		t.Fatal("stale drive")
	}
}
