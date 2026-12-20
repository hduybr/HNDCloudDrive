//go:build windows && amd64

package wincloud

import "testing"

func TestWorkspaceWakeCoalescesEdits(t *testing.T) {
	b := WorkspaceWorkerBackend{configured: true, wake: make(chan struct{}, 1)}
	for i := 0; i < 50; i++ {
		b.InvalidateLocalChanges()
	}
	if len(b.wake) != 1 || !b.dirty || b.generation != 50 {
		t.Fatal("edits lost or not coalesced")
	}
}
func TestWorkspaceVolumeAliases(t *testing.T) {
	guid := "\\\\?\\Volume{aaaaaaaa-1111-2222-3333-444444444444}\\App\\Files"
	dos := "C:\\App\\Files"
	for _, tc := range []struct {
		s  string
		ok bool
	}{
		{"\\??\\Volume{aaaaaaaa-1111-2222-3333-444444444444}\\App\\Files", true},
		{"\\??\\C:\\App\\Files", true}, {"\\??\\D:\\App\\Files", false}, {"\\??\\C:\\App\\Files2", false}, {"\\??\\Volume{bbbbbbbb-1111-2222-3333-444444444444}\\App\\Files", false},
	} {
		if workspaceAliasMatches(tc.s, guid, dos) != tc.ok {
			t.Fatal(tc.s)
		}
	}
}
