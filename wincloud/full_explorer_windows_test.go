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
	close(done)
	if f.explorerAction('Z', 0) != 0 {
		t.Fatal("stale drive")
	}
}
