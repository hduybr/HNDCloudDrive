//go:build windows && amd64

package wincloud

import "testing"

// The test binary must not modify the installed user's startup registry.
func TestFirstLoginBackgroundSyncRequiresInstalledApplication(t *testing.T) {
	if err := EnablePrimaryBackgroundSyncAfterFirstLogin(); err == nil {
		t.Fatal("uninstalled process was allowed to change background-sync startup")
	}
}
